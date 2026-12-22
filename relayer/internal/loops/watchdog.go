package loops

// The watchdog of spec 7.5, the last line of defence for users' funds. Each check reads what it needs itself, so that
// it depends on no other loop, runs under its own budget and recovers from its own panic. A failure is paused for as
// soon as its check returns, before the later checks run. "Could not read" is never a failure of the bridge: it only
// keeps WatchdogOK false. A failure that rests on two readings that are not one atomic view (two contracts, or Credits
// and Polygon) is believed only when it still stands one confirmation depth later.

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// Failure is one failed check of the watchdog. Critical ones also make a pause another relayer started a full one.
type Failure struct {
	Check    string
	Critical bool
	Details  map[string]string
}

// The alarms of the watchdog. The pause checks of spec 7.5 raise "watchdog-failure"; the others never pause.
const (
	AlarmWatchdogFailure    = "watchdog-failure"
	AlarmWatchdogUnreadable = "watchdog-unreadable"
	// AlarmWatchdogBlind is critical: a check could not be completed for watchdogBlindAfter.
	AlarmWatchdogBlind       = "watchdog-blind"
	AlarmUnboundKeys         = "unbound-keys"
	AlarmCopyLag             = "copy-lag"
	AlarmRelayLag            = "relay-lag"
	AlarmSlashWithheld       = "slash-withheld"
	AlarmFlagOffUnrelayed    = "flag-off-unrelayed"
	AlarmChannelMismatch     = "channel-mismatch"
	AlarmChannelLag          = "channel-lag"
	AlarmTimedReads          = "timed-reads"
	AlarmBondBar             = "bond-bar"
	AlarmDecisionUndelivered = "decision-undelivered"
	AlarmApplicationsFull    = "applications-full"
	// AlarmBondsWallets is Bonds' wallet table at nine tenths of its bound.
	AlarmBondsWallets = "bonds-wallets"
	// AlarmMintUnverified is an evicted mint record that no archived record shows: it cannot be compared.
	AlarmMintUnverified = "mint-unverified"
	// AlarmShortfallPast is a shortfall of Token whose range has applied since.
	AlarmShortfallPast = "shortfall-past"
)

const (
	// checkBudget bounds one check, so that a slow one delays the others and the pause by no more.
	checkBudget        = 10 * time.Second
	watchdogBlindAfter = time.Hour
	shortfallPastFor   = 7 * 24 * time.Hour
	// polygonAhead is how far a finalized Polygon block may be newer than the node's last block for the two to be
	// compared: a node further behind would not yet show what the vault already paid.
	polygonAhead   = 10 * time.Second
	watchdogReport = "watchdog/state"
	watchdogFlag   = "watchdogFailing"
)

// errNotYet is a check that is not complete: catching up, or a suspicion not yet at depth. No alarm, not clean.
var errNotYet = errors.New("loops: watchdog: not complete yet")

// guard is what the last run found, kept in Env for MayUnpauseToken.
type guard struct {
	shortfallRead, shortfall bool
	mismatchRead, mismatch   bool
}

// wdState is what the watchdog keeps between runs.
type wdState struct {
	// Suspects is, by check, the head at which an unconfirmed failure was first seen.
	Suspects map[string]int64 `json:"suspects,omitempty"`
	// Blind is, by check, since when it has not completed (node time).
	Blind     map[string]int64 `json:"blind,omitempty"`
	Evidenced map[string]bool  `json:"evidenced,omitempty"`
	// HeldMs is when signing was last held, by a failure; PausedMs when Token was last seen paused: a record's relay
	// SLA counts from no earlier where the relayers could not have delivered it.
	Held   span `json:"held"`
	Paused span `json:"paused"`
	// PausedOn says Token was paused at the last run.
	PausedOn bool `json:"pausedOn,omitempty"`

	CopyLag map[string]int64  `json:"copyLag,omitempty"` // by target, since when behind
	Missing map[string]int64  `json:"missing,omitempty"` // by channel/key, first seen missing
	Low     map[string]uint64 `json:"low,omitempty"`     // by channel, the lowest id not yet received
	FullMs  int64             `json:"fullMs,omitempty"`  // since when every Applied slot is taken
	CertSeq uint64            `json:"certSeq,omitempty"` // the certificates taken up
	Tracked map[string]bool   `json:"tracked,omitempty"` // by channel/key, those not yet seen delivered
	// PastCount and PastMs are the shortfalls seen resolved, and when.
	PastCount int64           `json:"pastCount,omitempty"`
	PastMs    int64           `json:"pastMs,omitempty"`
	Flagged   map[string]bool `json:"flagged,omitempty"` // channel mismatches already evidenced
	GovNext   uint64          `json:"govNext,omitempty"` // proposals taken up
	Gov       map[uint64]bool `json:"gov,omitempty"`     // decisions not yet applied everywhere
}

// span is a time during which records could not be delivered: one made inside it counts its SLA from its end.
type span struct {
	From int64 `json:"from,omitempty"`
	To   int64 `json:"to,omitempty"`
}

func (s span) start(t int64) int64 {
	if s.From != 0 && t >= s.From && t <= s.To {
		return s.To
	}
	return t
}

// extend takes in that the hold is on now; on says it was on at the last run too.
func (s *span) extend(now int64, on bool) {
	if !on || s.From == 0 {
		s.From = now
	}
	s.To = now
}

// wdRun is one run.
type wdRun struct {
	e *Env
	s wdState
	l wdLedger
	h credits.Health
	// invariant is what the run found about I1; custody and claims say that the ledger is up to date.
	invariant InvariantState
	custody   bool
	// final are the finalized header read last in the running check.
	final *types.Header
	// broken is what newRun could not read.
	broken []error
}

type wdCheck struct {
	name string
	// atOnce is a check of one contract's state now: it needs no head time.
	atOnce bool
	run    func(context.Context) ([]Failure, error)
}

func (r *wdRun) checks() []wdCheck {
	return []wdCheck{
		{"mint-mismatch", true, r.checkMismatch},
		{"ledger", true, r.checkAccounts},
		{"custody", false, r.checkCustody},
		{"i1", false, r.checkI1},
		{"mints", false, r.checkMints},
		{"orders", false, r.checkOrders},
		{"genesis", true, r.checkGenesis},
		{"bonds", true, r.checkBondsHealth},
		{"fabricated-slash", false, r.checkSlashes},
		{"signed-burn-removed", false, r.checkSigned},
		{"copies", false, r.checkCopies},
		{"records", false, r.checkRecords},
		{"channels", false, r.checkChannels},
		{"flags", false, r.checkFlags},
		{"decisions", false, r.checkDecisions},
		{"applications", false, r.checkApplications},
		{"bonds-wallets", false, r.checkBondsWallets},
		{"budgets", false, r.checkBudgets},
		{"spurious", true, r.checkSpurious},
	}
}

// newRun reads what the last run kept and the node's head. What cannot be read stops no check that does not need it:
// the error is in r.broken, and the run is not complete.
func (e *Env) newRun(ctx context.Context) *wdRun {
	r := &wdRun{e: e, h: e.Health}
	if err := e.loadReport(watchdogReport, &r.s); err != nil {
		r.s, r.broken = wdState{}, append(r.broken, err)
	}
	if err := e.loadReport(watchdogLedger, &r.l); err != nil {
		r.l, r.broken = wdLedger{}, append(r.broken, err)
	}
	r.l.init()
	if r.s.CopyLag == nil {
		r.s.CopyLag = map[string]int64{}
	}
	if r.s.Missing == nil {
		r.s.Missing = map[string]int64{}
	}
	if r.s.Low == nil {
		r.s.Low = map[string]uint64{}
	}
	if r.s.Tracked == nil {
		r.s.Tracked = map[string]bool{}
	}
	if r.s.Flagged == nil {
		r.s.Flagged = map[string]bool{}
	}
	if r.s.Gov == nil {
		r.s.Gov = map[uint64]bool{}
	}
	if r.s.Suspects == nil {
		r.s.Suspects = map[string]int64{}
	}
	if r.s.Blind == nil {
		r.s.Blind = map[string]int64{}
	}
	if r.s.Evidenced == nil {
		r.s.Evidenced = map[string]bool{}
	}
	if r.h.Head == 0 && e.Watch != nil { // Refresh failed: the Credits checks run all the same
		h, err := e.Watch.Update(ctx)
		if err != nil {
			r.broken = append(r.broken, fmt.Errorf("loops: watchdog: %w", err))
		}
		r.h = h
	}
	return r
}

// run runs every check; failed is called with each check's failures at once. The error says the run was not complete.
func (r *wdRun) run(ctx context.Context, failed func([]Failure) error) (all []Failure, incomplete error) {
	e := r.e
	errs := slices.Clone(r.broken)
	for _, c := range r.checks() {
		var found []Failure
		var err error
		now := r.h.HeadTimeMs
		if c.atOnce || r.h.Head != 0 {
			found, err = r.guarded(ctx, c)
		} else {
			err = errors.New("loops: watchdog: the node's head is not known")
		}
		switch {
		case err == nil:
			delete(r.s.Blind, c.name)
		default:
			errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
			since, ok := r.s.Blind[c.name]
			if !ok || since == 0 {
				since = now
				r.s.Blind[c.name] = now
			}
			if !errors.Is(err, errNotYet) {
				e.alarm(AlarmWatchdogUnreadable, "check", c.name, "error", err)
			}
			if since != 0 && now-since >= watchdogBlindAfter.Milliseconds() {
				e.alarm(AlarmWatchdogBlind, "critical", true, "check", c.name, "sinceMs", since, "error", err)
			}
		}
		if len(found) == 0 {
			continue
		}
		all = append(all, found...)
		for _, f := range found {
			e.alarm(AlarmWatchdogFailure, "critical", f.Critical, "check", f.Check, "details", f.Details)
		}
		if failed != nil {
			if err := failed(found); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return all, errors.Join(errs...)
}

// guarded runs one check under its budget and turns a panic into its error.
func (r *wdRun) guarded(ctx context.Context, c wdCheck) (found []Failure, err error) {
	ctx, cancel := context.WithTimeout(ctx, checkBudget)
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			found, err = nil, fmt.Errorf("loops: watchdog: panic: %v", p)
		}
	}()
	return c.run(ctx)
}

func (r *wdRun) save() error {
	return errors.Join(r.e.saveReport(watchdogReport, r.s), r.e.saveReport(watchdogLedger, r.l))
}

// confirmed reports that the failure of name, seen now if bad, has stood for one confirmation depth.
func (r *wdRun) confirmed(name string, bad bool) bool {
	if !bad {
		delete(r.s.Suspects, name)
		return false
	}
	first, ok := r.s.Suspects[name]
	if !ok || first <= r.h.LastUncertain || first > r.h.Head {
		r.s.Suspects[name] = r.h.Head
		return false
	}
	return r.h.Head-first >= r.e.Cfg.Credits.Confirmations
}

// verdictAt is the answer of a check of one failure that needs depth: the failure, or errNotYet while it waits.
func (r *wdRun) verdictAt(name string, critical bool, details map[string]string) ([]Failure, error) {
	if !r.confirmed(name, details != nil) {
		if details != nil {
			return nil, fmt.Errorf("%w: %s is not yet at depth", errNotYet, name)
		}
		return nil, nil
	}
	return []Failure{{Check: name, Critical: critical, Details: details}}, nil
}

// polygon reads the finalized block both sources agree on, after the Credits readings it is compared with, and
// refuses one newer than the node's last block by more than polygonAhead.
func (r *wdRun) polygon(ctx context.Context) (uint64, error) {
	if r.e.Polygon == nil || r.e.Vault == nil {
		return 0, errors.New("loops: watchdog: no vault")
	}
	h, err := r.e.Polygon.CommonFinalized(ctx)
	if err != nil {
		return 0, r.e.evmError(err)
	}
	if int64(h.Time)*1000 > r.h.HeadTimeMs+polygonAhead.Milliseconds() {
		return 0, fmt.Errorf("loops: watchdog: the node is behind Polygon's finalized block %s", h.Number)
	}
	r.final = h
	return h.Number.Uint64(), nil
}

// RunWatchdog runs every check of spec 7.5 and gives the failures; the error says that a check was not complete.
// It raises the alarms and pauses nothing.
func RunWatchdog(ctx context.Context, e *Env) ([]Failure, error) {
	e.guard = guard{}
	r := e.newRun(ctx)
	all, incomplete := r.run(ctx, nil)
	return all, errors.Join(incomplete, r.save())
}

// WatchdogStep runs the watchdog, pauses for each failure as it is found, sets WatchdogOK and Invariant, publishes
// the evidence and the status. The cycle runs it right after Refresh. WatchdogOK is true only after a complete run
// without a failure.
func WatchdogStep(ctx context.Context, e *Env) error {
	e.WatchdogOK, e.Invariant, e.guard = false, InvariantUnknown, guard{}
	r := e.newRun(ctx)
	for _, err := range r.broken {
		e.alarm(AlarmWatchdogUnreadable, "error", err)
	}
	var errs []error
	wasFailing, err := e.Store.Flag(watchdogFlag)
	if err != nil {
		errs = append(errs, fmt.Errorf("loops: %w", err))
	}
	// one pause a cycle: again only when a later failure is critical and none before it was
	paused, critical := false, false
	found, incomplete := r.run(ctx, func(f []Failure) error {
		// kept first: a crash in the pause must not lose that signing is stopped
		err := e.Store.SetFlag(watchdogFlag, true)
		worse := slices.ContainsFunc(f, func(x Failure) bool { return x.Critical })
		if !paused || worse && !critical {
			paused, critical = true, critical || worse
			if err := e.pauseFor(ctx, f, r.h.HeadTimeMs); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(err, r.evidence(f))
	})
	e.Invariant = r.invariant
	failing := len(found) > 0
	if failing && r.h.HeadTimeMs != 0 {
		r.s.Held.extend(r.h.HeadTimeMs, wasFailing)
	}
	if incomplete == nil {
		for check := range r.s.Evidenced {
			if !slices.ContainsFunc(found, func(f Failure) bool { return f.Check == check }) {
				delete(r.s.Evidenced, check)
			}
		}
	}
	e.WatchdogOK = !failing && incomplete == nil
	if e.WatchdogOK {
		if err := e.Store.SetFlag(watchdogFlag, false); err != nil {
			errs = append(errs, err)
		}
	}
	if err := r.save(); err != nil {
		errs = append(errs, err)
	}
	if err := r.status(ctx, failing, incomplete == nil); err != nil {
		errs = append(errs, err)
	}
	if incomplete != nil && !errors.Is(incomplete, errNotYet) {
		e.log().Warn("watchdog: not complete", "error", incomplete)
	}
	return errors.Join(errs...)
}

// evidence publishes each failure once while it stands.
func (r *wdRun) evidence(found []Failure) error {
	var errs []error
	for _, f := range found {
		if r.s.Evidenced[f.Check] {
			continue
		}
		if err := r.publish(f); err != nil {
			errs = append(errs, err)
			continue
		}
		r.s.Evidenced[f.Check] = true
	}
	return errors.Join(errs...)
}

// publish writes one evidence file.
func (r *wdRun) publish(f Failure) error {
	e := r.e
	if e.Pub == nil {
		return nil
	}
	var block uint64
	if r.final != nil {
		block = r.final.Number.Uint64()
	} else if e.Finalized != nil {
		block = e.Finalized.Number.Uint64()
	}
	err := e.Pub.PutEvidence(publish.Evidence{Check: f.Check, Critical: f.Critical, Details: f.Details,
		CreditsHead: r.h.Head, PolygonBlock: block, AtMs: r.h.HeadTimeMs})
	if err != nil {
		return fmt.Errorf("loops: watchdog: evidence: %w", err)
	}
	return nil
}

// status publishes status.json.
func (r *wdRun) status(ctx context.Context, failing, complete bool) error {
	e := r.e
	if e.Pub == nil {
		return nil
	}
	s := publish.Status{Watchdog: "ok", Version: e.Version, AtMs: r.h.HeadTimeMs}
	switch {
	case failing:
		s.Watchdog = "failing"
	case !complete:
		s.Watchdog = "unknown"
	}
	s.Alarms = slices.Clone(e.Alarms)
	if e.Pipe != nil {
		s.Alarms = append(s.Alarms, e.Pipe.Alarms()...)
	}
	slices.Sort(s.Alarms)
	s.Alarms = slices.Compact(s.Alarms)
	if fees, err := e.Store.FeesSince(e.Clock.Now().Add(-24 * time.Hour).UnixMilli()); err == nil {
		s.FeesCS24h = fees.String()
	}
	ctx, cancel := context.WithTimeout(ctx, checkBudget)
	defer cancel()
	if v, err := e.Chain.Balance(ctx, e.Self.NodeWallet); err == nil {
		s.BalanceCS = v.String()
	}
	if e.Submitter != nil {
		if v, err := e.Submitter.Balance(ctx); err == nil {
			s.SubmitterPOL = new(big.Rat).SetFrac(v, big.NewInt(1_000_000_000_000_000_000)).FloatString(6)
		}
	}
	if err := e.Pub.PutStatus(s); err != nil {
		return fmt.Errorf("loops: watchdog: status: %w", err)
	}
	return nil
}

// ---- the checks of one contract's state ----------------------------------------------------------------------

func (r *wdRun) checkMismatch(ctx context.Context) ([]Failure, error) {
	e := r.e
	e.guard.mismatchRead = false
	if e.Ten.Mint == nil {
		return nil, nil
	}
	m, open, err := e.Ten.Mint.Mismatch(ctx)
	if err != nil {
		return nil, err
	}
	e.guard.mismatchRead, e.guard.mismatch = true, open
	if !open {
		return nil, nil
	}
	return []Failure{{Check: "mint-mismatch", Critical: true, Details: map[string]string{"depositId": dec(m.DepositID),
		"hashA": hexHash(m.HashA), "hashB": hexHash(m.HashB)}}}, nil
}

// checkAccounts is I23 and the shortfalls of Token (spec 7.5, 5.5.2; plan Decision 16). A shortfall is open while the
// range Token refused has not applied (the next debit id is not past its fromId), or EXCHANGE holds less than the open
// residuals. Once the range applies only the counter stays, and that is an alarm for 7 days.
func (r *wdRun) checkAccounts(ctx context.Context) ([]Failure, error) {
	e := r.e
	e.guard.shortfallRead = false
	if e.Ten.Token == nil {
		return nil, nil
	}
	sf, err := e.Ten.Token.Shortfalls(ctx)
	if err != nil {
		return nil, err
	}
	var errs []error
	debits, derr := e.Ten.Token.Debits(ctx)
	refused := derr == nil && sf.Count > 0 && sf.FromID >= 0 && debits.Next <= uint64(sf.FromID)
	if derr != nil && sf.Count > 0 {
		errs = append(errs, derr)
	}
	a, aerr := e.Ten.Token.Accounts(ctx)
	short := aerr == nil && a.Exchange < a.Residuals
	errs = append(errs, aerr)
	details := map[string]string{"count": strconv.FormatInt(sf.Count, 10), "fromId": strconv.FormatInt(sf.FromID, 10),
		"debitId": strconv.FormatInt(sf.DebitID, 10)}
	if aerr == nil {
		details["exchange"], details["residuals"] = a.Exchange.String(), a.Residuals.String()
	}
	open := refused || short
	complete := errors.Join(errs...) == nil
	e.guard.shortfallRead, e.guard.shortfall = open || complete, open
	var out []Failure
	if open {
		out = append(out, Failure{Check: "shortfalls", Details: details})
	}
	if complete && !open && sf.Count > 0 {
		r.past(sf.Count)
	}
	if aerr == nil && a.Exchange != a.Residuals {
		out = append(out, Failure{Check: "i23", Critical: true, Details: details})
	}
	return out, errors.Join(errs...)
}

// past raises the alarm of shortfalls that are resolved, for 7 days from when they were first seen so.
func (r *wdRun) past(count int64) {
	now := r.h.HeadTimeMs
	if count != r.s.PastCount && now != 0 {
		r.s.PastCount, r.s.PastMs = count, now
	}
	if count != r.s.PastCount || now-r.s.PastMs < shortfallPastFor.Milliseconds() {
		r.e.alarm(AlarmShortfallPast, "count", count)
	}
}

func (r *wdRun) checkGenesis(ctx context.Context) ([]Failure, error) {
	var first [32]byte
	var from string
	var absent []string
	details := map[string]string{}
	differ := false
	var errs []error
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		c := r.e.Ten.Target(t)
		if c == nil {
			continue
		}
		g, ok, err := c.Genesis(ctx)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", t, err))
			continue
		case !ok:
			absent = append(absent, t.String())
			continue
		}
		details[t.String()] = hexHash(g)
		if from == "" {
			first, from = g, t.String()
		} else if g != first {
			differ = true
		}
	}
	// before the genesis none has one; a contract that lacks it while others have one is not a mismatch yet
	if from != "" && len(absent) > 0 {
		errs = append(errs, fmt.Errorf("no genesis at %s", strings.Join(absent, ",")))
	}
	if differ {
		return []Failure{{Check: "genesis", Critical: true, Details: details}}, errors.Join(errs...)
	}
	return nil, errors.Join(errs...)
}

// checkBondsHealth: a member without a held, locked bond pauses at once; keys Bonds has not bound are a critical alarm,
// and pause only from T of them on (SPEC-AMEND 7.5).
func (r *wdRun) checkBondsHealth(ctx context.Context) ([]Failure, error) {
	b := r.e.Ten.Bonds
	if b == nil {
		return nil, nil
	}
	h, err := b.Health(ctx)
	if err != nil {
		return nil, err
	}
	var out []Failure
	if len(h.Unbonded) > 0 {
		out = append(out, Failure{Check: "unbonded", Details: map[string]string{"nodeWallets": walletList(h.Unbonded)}})
	}
	if len(h.UnboundKeys) == 0 {
		return out, nil
	}
	r.e.alarm(AlarmUnboundKeys, "critical", true, "nodeWallets", walletList(h.UnboundKeys))
	set, err := b.CopySet(ctx, -1)
	if err == nil && len(set.Members) == 0 {
		err = errors.New("loops: watchdog: Bonds shows no signer set")
	}
	if err != nil {
		return out, err
	}
	if len(h.UnboundKeys) >= cert.ThresholdsOf(len(set.Members)).T {
		out = append(out, Failure{Check: "unbound-keys",
			Details: map[string]string{"nodeWallets": walletList(h.UnboundKeys)}})
	}
	return out, nil
}

// checkSpurious is the fault spurious-pause.
func (r *wdRun) checkSpurious(context.Context) ([]Failure, error) {
	if !r.e.Faults.Has(faults.SpuriousPause) {
		return nil, nil
	}
	return []Failure{{Check: faults.SpuriousPause}}, nil
}

func dec(v uint64) string { return strconv.FormatUint(v, 10) }

func walletList(w [][32]byte) string {
	s := make([]string, len(w))
	for i := range w {
		s[i] = base58.Encode(w[i][:])
	}
	return strings.Join(s, ",")
}
