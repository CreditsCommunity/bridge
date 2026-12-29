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
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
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
	// AlarmBondWithdrawable is critical: this relayer's bond is cleared and still in Bonds, where a majority can slash it.
	AlarmBondWithdrawable = "bond-withdrawable"
	// AlarmVersionUnadmitted is a running build whose hash Registry does not admit: its digests, attestations and
	// applications are refused. Its signatures still count, so it is not critical.
	AlarmVersionUnadmitted = "version-unadmitted"
	// AlarmBondsWallets is Bonds' wallet table at nine tenths of its bound.
	AlarmBondsWallets = "bonds-wallets"
	// AlarmMintUnverified is an evicted mint record that no archived record shows: it cannot be compared.
	AlarmMintUnverified = "mint-unverified"
	// AlarmWithdrawalsHeld: a suspicion is open (mint-beyond-deposits, mint-hash, i1, queue, unknown-claim), so this
	// relayer signs no withdrawal.
	AlarmWithdrawalsHeld = "withdrawals-held"
	// AlarmShortfallVoid is critical: a shortfall is open and only alarms, for a voidShortfall to apply.
	AlarmShortfallVoid = "shortfall-void"
	// AlarmSlashedMemberInSet is a genuinely slashed member still in Bonds' copy: Registry has to apply its Slashed.
	AlarmSlashedMemberInSet = "slashed-member-in-set"
	// AlarmShortfallPast is a shortfall of Token whose range has applied since.
	AlarmShortfallPast = "shortfall-past"
)

const (
	// checkBudget bounds one check, so that a slow one delays the others and the pause by no more.
	checkBudget        = 10 * time.Second
	watchdogBlindAfter = time.Hour
	shortfallPastFor   = 7 * 24 * time.Hour
	// wayOutFor is how long a shortfall only alarms once Token is unpaused under one voidShortfall.
	wayOutFor = 6 * time.Hour
	// polygonWait is how long a mint may be beyond the deposits of a source that has not passed its time, before the
	// check is incomplete.
	polygonWait = 5 * time.Minute
	// kindVoidShortfall is Gov's kind of that decision.
	kindVoidShortfall = 13
	// polygonAhead is how far a finalized Polygon block may be newer than the node's last block for the two to be
	// compared: a node further behind would not yet show what the vault already paid.
	polygonAhead = 10 * time.Second
	// polygonStepBack is how far the watchdog goes back from the finalized block to the node's head; further than
	// that the node is behind.
	polygonStepBack = 2 * time.Minute
	waitingLogEvery = time.Minute
	watchdogReport  = "watchdog/state"
	watchdogFlag    = "watchdogFailing"
	// watchdogNotCritical: no failure of the last run that found one was critical (Repause)
	watchdogNotCritical = "watchdogNotCritical"
)

// errNotYet is a check that is not complete: catching up, or a suspicion not yet at depth. No alarm, not clean.
var errNotYet = errors.New("loops: watchdog: not complete yet")

// guard is what the last run found, kept in Env for MayUnpauseToken and CanSign.
type guard struct {
	shortfallRead, shortfall bool
	mismatchRead, mismatch   bool
	// failing are the checks that failed, by name.
	failing []string
	// slashes are those matched with their record, kept when `unbonded` was the only failure of a complete run.
	slashes *matchedSlashes
}

// matchedSlashes are the slash ids below next but the unmatched ones.
type matchedSlashes struct {
	next      uint64
	unmatched map[uint64]bool
}

// slashMatched says that the watchdog of this cycle failed for `unbonded` alone and has matched slash id.
func (e *Env) slashMatched(id uint64) bool {
	m := e.guard.slashes
	return m != nil && id < m.next && !m.unmatched[id]
}

// matched says that checkSlashes is done with slash id: its record matches, or it needs none (slashUnbound).
func (l *wdLedger) matched(id uint64) bool {
	_, bad := l.BadSlash[id]
	return id < l.NextSlash && !l.Slashes[id] && !bad
}

// matchedNow is what slashMatched reads.
func (l *wdLedger) matchedNow() *matchedSlashes {
	m := &matchedSlashes{next: l.NextSlash, unmatched: maps.Clone(l.Slashes)}
	for id := range l.BadSlash {
		m.unmatched[id] = true
	}
	return m
}

// wdState is what the watchdog keeps between runs.
type wdState struct {
	// Suspects is, by check, the head at which an unconfirmed failure was first seen.
	Suspects map[string]int64 `json:"suspects,omitempty"`
	// Waiting are the checks last logged as waiting, and WaitingLoggedMs when.
	Waiting         string `json:"waiting,omitempty"`
	WaitingLoggedMs int64  `json:"waitingLoggedMs,omitempty"`
	// Blind is, by check, since when it has not completed, by this relayer's clock: a node that is down or whose
	// head stands still has no time of its own to count the hour with (review F3-5). The name it had while it was
	// kept in node time is not read: such an entry is blind since now.
	Blind map[string]int64 `json:"blindSince,omitempty"`
	// SuspectMs is, by check, the node's time when the failure of Suspects was first seen.
	SuspectMs map[string]int64 `json:"suspectMs,omitempty"`
	// Aged is, by check and id, when each suspicion of a comparison with Polygon was first seen.
	Aged map[string]map[uint64]aged `json:"aged,omitempty"`
	// Range is the refused debit range of the shortfall; SeenVoid is, by proposal, the fromId of the range refused
	// when its voidShortfall was first seen pending.
	Range     *shortRange       `json:"range,omitempty"`
	SeenVoid  map[uint64]int64  `json:"seenVoid,omitempty"`
	Evidenced map[string]bool   `json:"evidenced,omitempty"`
	CopyLag   map[string]int64  `json:"copyLag,omitempty"` // by target, since when behind
	Missing   map[string]int64  `json:"missing,omitempty"` // by channel/key, first seen missing
	Low       map[string]uint64 `json:"low,omitempty"`     // by channel, the lowest id not yet received
	FullMs    int64             `json:"fullMs,omitempty"`  // since when every Applied slot is taken
	// FreeSinceMs is when the own bond was first found cleared.
	FreeSinceMs int64           `json:"freeSinceMs,omitempty"`
	CertSeq     uint64          `json:"certSeq,omitempty"` // the certificates taken up
	Tracked     map[string]bool `json:"tracked,omitempty"` // by channel/key, those not yet seen delivered
	// PastCount and PastMs are the shortfalls seen resolved, and when.
	PastCount int64           `json:"pastCount,omitempty"`
	PastMs    int64           `json:"pastMs,omitempty"`
	Flagged   map[string]bool `json:"flagged,omitempty"` // channel mismatches already evidenced
	GovNext   uint64          `json:"govNext,omitempty"` // proposals taken up
	Gov       map[uint64]bool `json:"gov,omitempty"`     // decisions not yet applied everywhere
	// FlagNext is where in the flags of all relayers the next run goes on; FlagsOff are the old off flags found that
	// Registry has not received, by source and wallet.
	FlagNext int                `json:"flagNext,omitempty"`
	FlagsOff map[string]flagOff `json:"flagsOff,omitempty"`
}

// flagOff is an old off flag: its certificate's key and its time.
type flagOff struct {
	Key  string `json:"key"`
	AtMs int64  `json:"atMs"`
}

// aged is the first sight of one suspicion: the node's head, for depth, and the node's time, for Polygon's finalized
// block. Both are of the newest first sight: after an uncertain block they are taken again.
type aged struct {
	Head  int64 `json:"head"`
	Ms    int64 `json:"ms"`
	First int64 `json:"first,omitempty"` // of the very first sight, and kept: how long it has waited
}

// since is when the suspicion was first seen.
func (a aged) since() int64 {
	if a.First == 0 {
		return a.Ms
	}
	return a.First
}

// shortRange is what is kept of one refused range: the gap at the first sight, the first run that saw Token unpaused
// under a voidShortfall (0: none yet), whether the way out is closed for good and the last answer.
type shortRange struct {
	FromID  int64 `json:"fromId"`
	Gap     int64 `json:"gap"`
	HasGap  bool  `json:"hasGap,omitempty"`
	FromMs  int64 `json:"fromMs,omitempty"`
	Closed  bool  `json:"closed,omitempty"`
	Relaxed bool  `json:"relaxed,omitempty"`
}

// Wait is a check of the watchdog that is not complete yet: since when, and why.
type Wait struct {
	Check   string
	SinceMs int64
	Why     string
}

// Published is what status.json may say of the checks that wait.
func Published(waits []Wait) (out []publish.StatusWait) {
	for _, w := range waits {
		out = append(out, publish.StatusWait{Check: w.Check, SinceMs: w.SinceMs})
	}
	return out
}

// wdRun is one run.
type wdRun struct {
	waits []Wait
	e     *Env
	s     wdState
	l     wdLedger
	h     credits.Health
	// invariant is what the run found about I1; custody and claims say that the ledger is up to date.
	invariant InvariantState
	custody   bool
	// final are the finalized header read last in the running check.
	final *types.Header
	// broken is what newRun could not read.
	broken []error
	// channels and sets are read once a run for the checks that share them; reads counts the readings of channels.
	channels map[cert.Target]endsRead
	sets     map[cert.Target]contracts.CopySet
	reads    int
}

type wdCheck struct {
	name string
	// alarmOnly is a check that never pauses: one that cannot be read does not stop signing.
	alarmOnly bool
	// atOnce is a check of one contract's state now: it needs no head time.
	atOnce bool
	run    func(context.Context) ([]Failure, error)
}

func (r *wdRun) checks() []wdCheck {
	return []wdCheck{
		{name: "mint-mismatch", atOnce: true, run: r.checkMismatch},
		{name: "ledger", atOnce: true, run: r.checkAccounts},
		{name: "custody", run: r.checkCustody},
		// before debits, whose reading of Token's channels it makes in its own order
		{name: "applied", run: r.checkApplied},
		{name: "debits", run: r.checkDebits},
		{name: "i1", run: r.checkI1},
		{name: "mints", run: r.checkMints},
		{name: "orders", run: r.checkOrders},
		{name: "genesis", atOnce: true, run: r.checkGenesis},
		// fabricated-slash first: bonds reads which slashes it has matched
		{name: "fabricated-slash", run: r.checkSlashes},
		{name: "bonds", atOnce: true, run: r.checkBondsHealth},
		{name: "signed-burn-removed", run: r.checkSigned},
		{name: "copies", run: r.checkCopies},
		{name: "spurious", atOnce: true, run: r.checkSpurious},
		// Everything above enters what a step or the gate reads of the run; below is only said, and runs once that
		// result is out (WatchdogStep)
		{name: "records", alarmOnly: true, run: r.checkRecords},
		{name: "channels", alarmOnly: true, run: r.checkChannels},
		{name: "flags", alarmOnly: true, run: r.checkFlags},
		{name: "decisions", alarmOnly: true, run: r.checkDecisions},
		{name: "applications", alarmOnly: true, run: r.checkApplications},
		{name: "bonds-wallets", alarmOnly: true, run: r.checkBondsWallets},
		{name: "own-bond", alarmOnly: true, run: r.checkOwnBond},
		{name: "budgets", alarmOnly: true, run: r.checkBudgets},
		{name: "held-views", alarmOnly: true, run: r.checkHeldViews},
	}
}

// newRun reads what the last run kept and the node's head. What cannot be read stops no check that does not need it:
// the error is in r.broken, and the run is not complete.
func (e *Env) newRun(ctx context.Context) *wdRun {
	r := &wdRun{e: e, h: e.Health}
	if err := e.loadReport(watchdogReport, &r.s); err != nil {
		r.s, r.broken = wdState{}, append(r.broken, err)
	}
	if _, made, err := e.Store.Report(watchdogLedger); err == nil && !made {
		r.l.MintNew = true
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
	if r.s.SuspectMs == nil {
		r.s.SuspectMs = map[string]int64{}
	}
	if r.s.Aged == nil {
		r.s.Aged = map[string]map[uint64]aged{}
	}
	if r.s.SeenVoid == nil {
		r.s.SeenVoid = map[uint64]int64{}
	}
	if r.s.Blind == nil {
		r.s.Blind = map[string]int64{}
	}
	if r.s.Evidenced == nil {
		r.s.Evidenced = map[string]bool{}
	}
	if r.h.Head == 0 && e.Watch != nil { // Refresh failed: the Credits checks run all the same
		read := e.Clock.Now() // before the node is read, as in Refresh
		h, err := e.Watch.Update(ctx)
		if err != nil {
			r.broken = append(r.broken, fmt.Errorf("loops: watchdog: %w", err))
		}
		r.h, e.headReadAt = h, read
	}
	return r
}

// part are the checks that only alarm, or all the others.
func (r *wdRun) part(alarmOnly bool) []wdCheck {
	return slices.DeleteFunc(r.checks(), func(c wdCheck) bool { return c.alarmOnly != alarmOnly })
}

// run runs checks in their order; failed is called with each check's failures at once. The error says the run was not complete.
func (r *wdRun) run(ctx context.Context, checks []wdCheck,
	failed func([]Failure) error) (all []Failure, incomplete error) {
	e := r.e
	errs := slices.Clone(r.broken)
	for _, c := range checks {
		var found []Failure
		var err error
		now := e.Clock.Now().UnixMilli()
		if c.atOnce || r.h.Head != 0 {
			found, err = r.guarded(ctx, c)
		} else {
			err = errors.New("loops: watchdog: the node's head is not known")
		}
		switch {
		case err == nil:
			delete(r.s.Blind, c.name)
		case e.stopped():
			// cut by the stop: the check has not been blind since now
			errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
		default:
			if !c.alarmOnly {
				errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
			}
			since, ok := r.s.Blind[c.name]
			if !ok || since == 0 {
				since = now
				r.s.Blind[c.name] = now
			}
			if errors.Is(err, errNotYet) && !c.alarmOnly {
				r.waits = append(r.waits, Wait{Check: c.name, SinceMs: since, Why: err.Error()})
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
	if r.e.checkHook != nil {
		if handled, found, err := r.e.checkHook(c.name); handled {
			return found, err
		}
	}
	return c.run(ctx)
}

func (r *wdRun) save() error {
	err := r.e.saveReport(watchdogReport, r.s)
	if lerr := r.e.saveReport(watchdogLedger, r.l); lerr != nil {
		return errors.Join(err, lerr)
	}
	return errors.Join(err, r.signBack())
}

// signBack moves the signing back to the ids the saved ledger no longer holds as false. Not before it is saved: a
// withdrawal step that reads the ledger as it was would pass an id again and move the cursor past it for good. Doing
// it twice, after a crash before the second save, does no harm.
func (r *wdRun) signBack() error {
	if len(r.l.SignAgain) == 0 {
		return nil
	}
	for _, id := range sortedKeys(r.l.SignAgain) {
		if err := r.e.signAgain(id); err != nil {
			return err
		}
		delete(r.l.SignAgain, id)
	}
	return r.e.saveReport(watchdogLedger, r.l)
}

// seenMs is the node's time of an observation made now: the head's time and what has passed here since the head was
// read (a monotonic duration). The head alone is older than what was read after it, so a finalized block could be later
// than it and still older than the observation.
func (r *wdRun) seenMs() int64 {
	if r.e.headReadAt.IsZero() {
		return r.h.HeadTimeMs
	}
	return r.h.HeadTimeMs + max(0, r.e.Clock.Now().Sub(r.e.headReadAt).Milliseconds())
}

// confirmed reports that the failure of name, seen now if bad, has stood for one confirmation depth.
func (r *wdRun) confirmed(name string, bad bool) bool {
	if !bad {
		delete(r.s.Suspects, name)
		delete(r.s.SuspectMs, name)
		return false
	}
	first, ok := r.s.Suspects[name]
	if !ok || first <= r.h.LastUncertain || first > r.h.Head {
		r.s.Suspects[name], r.s.SuspectMs[name] = r.h.Head, r.seenMs()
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

// verdictPolygon is verdictAt for a comparison of Credits with Polygon: a source that lags shows what the vault had
// before, so the suspicion counts only at a finalized block newer than the node's time when it was first seen. A source
// that stays behind ends in watchdog-blind, never in a pause.
func (r *wdRun) verdictPolygon(name string, critical bool, details map[string]string) ([]Failure, error) {
	out, err := r.verdictAt(name, critical, details)
	if len(out) > 0 && !r.finalAfter(r.s.SuspectMs[name]) {
		return nil, fmt.Errorf("%w: %s waits for a newer finalized block", errNotYet, name)
	}
	return out, err
}

// sight is the first sight of the suspicion of id under name, kept now if there is none; false when the list is
// full: the oldest stay.
func (r *wdRun) sight(name string, id uint64) (aged, bool) {
	a, ok := r.s.Aged[name][id]
	if ok {
		if a.Head <= r.h.LastUncertain || a.Head > r.h.Head {
			a.Head, a.First, a.Ms = r.h.Head, a.since(), r.seenMs()
			r.s.Aged[name][id] = a
		}
		return a, true
	}
	if len(r.s.Aged[name]) >= wdAged {
		return aged{}, false
	}
	if r.s.Aged[name] == nil {
		r.s.Aged[name] = map[uint64]aged{}
	}
	a = aged{Head: r.h.Head, Ms: r.seenMs()}
	r.s.Aged[name][id] = a
	return a, true
}

// overdue says that the suspicion has stood for a confirmation depth and that a finalized block later than its first
// sight has been read: with it still there, no lag of a source explains it.
func (r *wdRun) overdue(a aged) bool {
	return r.h.Head-a.Head >= r.e.Cfg.Credits.Confirmations && r.finalAfter(a.Ms)
}

// verdictIDs is verdictPolygon for a check of ids, each aged by itself: it fails for those overdue, and those that
// have cleared leave. One that quiet allows for a while holds back nothing: a deposit a lagging source has not shown.
func (r *wdRun) verdictIDs(name string, ids map[uint64]bool, quiet time.Duration,
	details func(failed map[uint64]bool) map[string]string) ([]Failure, error) {
	for id := range r.s.Aged[name] {
		if !ids[id] {
			delete(r.s.Aged[name], id)
		}
	}
	failed := map[uint64]bool{}
	waiting := false
	for _, id := range sortedKeys(ids) {
		a, ok := r.sight(name, id)
		switch {
		case !ok:
		case r.overdue(a):
			failed[id] = true
		case r.finalAfter(a.Ms) || time.Duration(r.h.HeadTimeMs-a.since())*time.Millisecond >= quiet:
			waiting = true
		}
	}
	if len(failed) > 0 {
		return []Failure{{Check: name, Critical: true, Details: details(failed)}}, nil
	}
	if waiting {
		return nil, fmt.Errorf("%w: %s is not yet at depth", errNotYet, name)
	}
	return nil, nil
}

// finalAfter says whether the finalized block read in this check is newer than the node time ms.
func (r *wdRun) finalAfter(ms int64) bool { return r.final != nil && int64(r.final.Time)*1000 > ms }

// polygon reads the finalized block both sources agree on, after the Credits readings it is compared with. The
// comparison is with Polygon as it was at the node's head: of a finalized block newer than the head by more than
// polygonAhead, its newest ancestor within it is taken (final too, and the same in both sources); what is left out is
// read by a later run. A finalized block more than polygonStepBack beyond that says the node is behind.
func (r *wdRun) polygon(ctx context.Context) (uint64, error) {
	if r.e.Polygon == nil || r.e.Vault == nil {
		return 0, errors.New("loops: watchdog: no vault")
	}
	h, err := r.e.Polygon.CommonFinalized(ctx)
	if err != nil {
		return 0, r.e.evmError(err)
	}
	limit := r.h.HeadTimeMs + polygonAhead.Milliseconds()
	if over := int64(h.Time)*1000 - limit; over > polygonStepBack.Milliseconds() {
		return 0, fmt.Errorf("loops: watchdog: the node is behind Polygon's finalized block %s", h.Number)
	} else if over > 0 {
		if h, err = r.e.Polygon.HeaderAtOrBefore(ctx, uint64(max(limit, 0)/1000), h); err != nil {
			return 0, r.e.evmError(err)
		}
	}
	r.final = h
	return h.Number.Uint64(), nil
}

// RunWatchdog runs every check of spec 7.5 and gives the failures; the error says that a check was not complete.
// It raises the alarms and pauses nothing.
func RunWatchdog(ctx context.Context, e *Env) ([]Failure, error) {
	e.guard = guard{}
	r := e.newRun(ctx)
	all, incomplete := r.run(ctx, r.checks(), nil)
	return all, errors.Join(incomplete, r.save())
}

// Failing are the checks the cycle's watchdog failed for.
func Failing(e *Env) []string { return slices.Clone(e.guard.failing) }

// WatchdogStep runs the watchdog, pauses for each failure as it is found, sets WatchdogOK and Invariant, publishes
// the evidence and the status. The cycle runs it right after Refresh. WatchdogOK is true only after a complete run
// without a failure. The checks that only alarm run last: e.OnJudged, when set, is called between, when all that a
// step or the gate reads of the run is set and kept; none of it changes after.
func WatchdogStep(ctx context.Context, e *Env) error {
	e.WatchdogOK, e.Invariant, e.guard = false, InvariantUnknown, guard{}
	r := e.newRun(ctx)
	for _, err := range r.broken {
		e.alarm(AlarmWatchdogUnreadable, "error", err)
	}
	var errs []error
	// one pause a cycle: again only when a later failure is critical and none before it was
	paused, critical := false, false
	found, incomplete := r.run(ctx, r.part(false), func(f []Failure) error {
		if e.OnFailure != nil {
			e.OnFailure()
		}
		// kept first: a crash in the pause must not lose that signing is stopped
		err := e.Store.SetFlag(watchdogFlag, true)
		worse := slices.ContainsFunc(f, func(x Failure) bool { return x.Critical })
		if worse {
			err = errors.Join(err, e.Store.SetFlag(watchdogNotCritical, false))
		}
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
	for _, f := range found {
		e.guard.failing = append(e.guard.failing, f.Check)
	}
	slices.Sort(e.guard.failing)
	e.guard.failing = slices.Compact(e.guard.failing)
	// a run with a check left out cannot say that nothing critical failed
	if failing && incomplete == nil {
		not := !slices.ContainsFunc(found, func(x Failure) bool { return x.Critical })
		if err := e.Store.SetFlag(watchdogNotCritical, not); err != nil {
			errs = append(errs, err)
		}
	}
	if incomplete == nil {
		for check := range r.s.Evidenced {
			if !slices.ContainsFunc(found, func(f Failure) bool { return f.Check == check }) {
				delete(r.s.Evidenced, check)
			}
		}
	}
	e.WatchdogOK = !failing && incomplete == nil
	if failing && incomplete == nil && !slices.ContainsFunc(found, func(f Failure) bool { return f.Check != "unbonded" }) {
		e.guard.slashes = r.l.matchedNow()
	}
	e.Waits = r.waits
	r.logWaits()
	e.openSuspicion = r.suspects()
	if e.openSuspicion {
		e.alarm(AlarmWithdrawalsHeld, "mints", idList(r.l.Beyond))
	}
	if e.WatchdogOK && !e.openSuspicion {
		if err := e.Store.SetFlag(watchdogFlag, false); err != nil {
			errs = append(errs, err)
		}
	}
	if err := r.save(); err != nil {
		errs = append(errs, err)
	}
	if err := r.noteIncidents(); err != nil {
		errs = append(errs, err)
	}
	if e.OnJudged != nil {
		e.OnJudged()
	}
	// what only alarms: no failure, nothing that a step or the gate reads
	r.run(ctx, r.part(true), nil)
	// no failure of the bridge's: said, not paused for
	look, done := e.OwnTime(ctx, admittedLook)
	if admitted := e.BuildAdmitted(look); admitted != nil && !*admitted {
		e.alarm(AlarmVersionUnadmitted, "running", e.Version)
	}
	done()
	// what those checks keep; the ledger is none of theirs
	if err := e.saveReport(watchdogReport, r.s); err != nil {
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

// logWaits says which checks wait, when their names change and then once a minute.
func (r *wdRun) logWaits() {
	names := make([]string, len(r.waits))
	for i, w := range r.waits {
		names[i] = w.Check
	}
	key := strings.Join(names, ",")
	now := r.h.HeadTimeMs
	if key == r.s.Waiting && (key == "" || now-r.s.WaitingLoggedMs < waitingLogEvery.Milliseconds()) {
		return
	}
	if key == "" {
		r.e.log().Info("watchdog: nothing waits")
	}
	for _, w := range r.waits {
		r.e.log().Info("watchdog: waiting", "check", w.Check, "sinceMs", w.SinceMs, "why", w.Why)
	}
	r.s.Waiting, r.s.WaitingLoggedMs = key, now
}

// suspects says whether a comparison of the money with Polygon is open: read from what is kept, so that a run that
// could not look again clears nothing. No withdrawal is signed meanwhile.
func (r *wdRun) suspects() bool {
	_, i1 := r.s.Suspects["i1"]
	claims := len(unaccepted(r, "unknown-claim", r.l.BadClaims))
	if i1 {
		claims = len(r.l.BadClaims)
	}
	return i1 || len(r.l.Beyond)+len(unaccepted(r, "mint-hash", r.l.BadMints))+claims+len(r.l.BadQueue) > 0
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
	s := publish.Status{Watchdog: "ok", Version: e.Version, AtMs: r.h.HeadTimeMs, Waits: Published(r.waits)}
	switch {
	case failing:
		s.Watchdog = "failing"
	case !complete:
		s.Watchdog = "unknown"
	}
	s.Incidents = PublishedIncidents(e.Store)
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
	var gap *int64
	if aerr == nil {
		g := int64(a.Residuals) - int64(a.Exchange)
		gap = &g
	}
	relaxed, werr := r.wayOut(ctx, sf, refused, derr == nil, debits.Next, gap)
	errs = append(errs, werr)
	complete := errors.Join(errs...) == nil
	e.guard.shortfallRead, e.guard.shortfall = open || complete, open && !relaxed
	var out []Failure
	if open && !relaxed {
		out = append(out, Failure{Check: "shortfalls", Details: details})
	}
	if complete && !open {
		r.s.Range = nil
		if sf.Count > 0 {
			r.past(sf.Count)
		}
	}
	if aerr == nil && a.Exchange != a.Residuals && !relaxed {
		out = append(out, Failure{Check: "i23", Critical: true, Details: details})
	}
	return out, errors.Join(errs...)
}

// wayOut says whether the shortfall only alarms for a voidShortfall to apply (spec 3.3 item 28): Token applies it
// only unpaused, so the pause must be lifted while the shortfall is open. One refused range has one such time, for
// wayOutFor from the first run that sees Token unpaused with a decision it honours, and one gap, the one at the first
// sight of the shortfall: a larger gap or the time over close it for good, whatever other decisions there are. What
// cannot be read keeps the last answer while the gap is not known to have grown and the time is not over; gap is nil
// and refused unknown (!known) when they could not be read.
func (r *wdRun) wayOut(ctx context.Context, sf contracts.Shortfalls, refused, known bool, next uint64,
	gap *int64) (bool, error) {
	e, now := r.e, r.h.HeadTimeMs
	g := r.s.Range
	// the range is its fromId: the refused debit may move inside it
	if g != nil && g.FromID != sf.FromID {
		g = nil
	}
	if refused {
		if g == nil {
			g = &shortRange{FromID: sf.FromID}
			r.s.Range = g
		}
	}
	if g == nil || known && !refused {
		return false, nil
	}
	if gap != nil {
		if !g.HasGap {
			g.Gap, g.HasGap = *gap, true
		}
		g.Closed = g.Closed || *gap > g.Gap
	}
	g.Closed = g.Closed || g.FromMs != 0 && now-g.FromMs >= wayOutFor.Milliseconds()
	var honoured bool
	var err error
	if refused {
		// read even with the way out closed: a decision is known for its range by being seen pending with it
		honoured, err = r.honoured(ctx, sf, next)
	}
	switch {
	case g.Closed || gap != nil && *gap < 0:
		g.Relaxed = false
		return false, err
	case now == 0 || gap == nil || !known || err != nil: // with the node's head unknown, the last answer
		if g.Relaxed {
			r.voidAlarm(sf)
		}
		return g.Relaxed, err
	case !honoured:
		g.Relaxed = false
		return false, nil
	}
	p, err := e.Ten.Token.Pause(ctx)
	if err != nil {
		return g.Relaxed, err
	}
	if p.Kind == 0 && g.FromMs == 0 {
		g.FromMs = now
	}
	g.Relaxed = true
	r.voidAlarm(sf)
	return true, nil
}

func (r *wdRun) voidAlarm(sf contracts.Shortfalls) {
	r.e.alarm(AlarmShortfallVoid, "critical", true, "count", sf.Count, "fromId", sf.FromID)
}

// honoured says whether Token holds, its 7 days passed, or has applied a voidShortfall it honours for the refused
// range: one that arrived while this range was refused and names one of its ids still to come.
func (r *wdRun) honoured(ctx context.Context, sf contracts.Shortfalls, next uint64) (bool, error) {
	e, now := r.e, r.h.HeadTimeMs
	if e.Ten.Gov == nil {
		return false, nil
	}
	raw, err := e.Ten.Gov.StateRaw(ctx)
	if err != nil {
		return false, err
	}
	state, err := contracts.ParseGovState(raw)
	if err != nil {
		return false, err
	}
	found := false
	for n, id := 0, state.NextID; id > 0 && n < wdPerRun; n++ {
		id--
		d, ok, err := e.Ten.Gov.Decision(ctx, id)
		if err != nil {
			return false, err
		}
		if !ok || d.Kind != kindVoidShortfall {
			continue
		}
		from := uint64(sf.FromID)
		if !slices.ContainsFunc(strings.Split(d.Value, ","), func(s string) bool {
			x, err := strconv.ParseUint(s, 10, 64)
			return err == nil && x >= next && x >= from && x-from < debitRange
		}) {
			continue
		}
		cd, err := e.Ten.Token.CertDone(ctx, cert.Decision, d.Fact().Key())
		if err != nil {
			return false, err
		}
		seen, ok := r.s.SeenVoid[id]
		if !ok && cd.State == "pending" {
			seen, ok = sf.FromID, true
			r.s.SeenVoid[id] = seen
		}
		if !ok || seen != sf.FromID {
			continue
		}
		due := cd.State == "pending" && cd.UntilMs != 0 && cd.UntilMs <= now
		found = found || due || cd.State == "applied" && len(sf.Voided) > 0
	}
	for id := range r.s.SeenVoid {
		if id+wdPerRun < state.NextID {
			delete(r.s.SeenVoid, id)
		}
	}
	return found, nil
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
// and pause only from T of them on (SPEC-AMEND 7.5). A genuinely slashed member stays in the copy until Registry
// applies its Slashed: see slashedMembers.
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
	unbonded, unjudged := r.slashedMembers(ctx, h.Unbonded)
	if len(unbonded) > 0 {
		out = append(out, Failure{Check: "unbonded", Details: map[string]string{"nodeWallets": walletList(unbonded)}})
	}
	found, err := r.unboundKeys(ctx, h)
	return append(out, found...), errors.Join(unjudged, err)
}

// slashedInSetFor is how long a genuinely slashed member may stay in Bonds' copy before it pauses as unbonded.
const slashedInSetFor = 24 * time.Hour

// slashedMembers are the unbonded members that fail the check. Left out are those whose slash is matched with
// Custody's record and younger than slashedInSetFor, and those younger whose slash is not judged yet (the error is
// then errNotYet), while the two are together fewer than T of the copy: T keys with nothing at stake could sign
// anything.
func (r *wdRun) slashedMembers(ctx context.Context, unbonded [][32]byte) (failing [][32]byte, err error) {
	b := r.e.Ten.Bonds
	var out [][32]byte // left out
	var waiting []error
	var errs []error
	for _, w := range unbonded {
		bond, ok, err := b.Bond(ctx, w)
		if err != nil || !ok || bond.SlashID < 0 {
			failing, errs = append(failing, w), append(errs, err)
			continue
		}
		id := uint64(bond.SlashID)
		s, ok, err := b.Slash(ctx, id)
		_, bad := r.l.BadSlash[id]
		switch {
		case err != nil || !ok || bad:
			failing, errs = append(failing, w), append(errs, err)
		case r.h.HeadTimeMs == 0 || r.h.HeadTimeMs-int64(s.SlashedAt) >= slashedInSetFor.Milliseconds():
			failing = append(failing, w)
		case !r.l.matched(id):
			out, waiting = append(out, w), append(waiting, fmt.Errorf("%w: slash %d is not matched yet", errNotYet, id))
		default:
			out = append(out, w)
		}
		if r.l.matched(id) {
			r.e.alarm(AlarmSlashedMemberInSet, "nodeWallet", walletList([][32]byte{w}), "slashId", id,
				"sinceMs", s.SlashedAt)
		}
	}
	if len(out) > 0 {
		set, err := b.CopySet(ctx, -1)
		if err == nil && len(set.Members) == 0 {
			err = errors.New("loops: watchdog: Bonds shows no signer set")
		}
		if err != nil || len(out) >= cert.ThresholdsOf(len(set.Members)).T {
			return append(failing, out...), errors.Join(append(errs, err)...)
		}
	}
	return failing, errors.Join(append(errs, waiting...)...)
}

// unboundKeys is the part of checkBondsHealth on keys Bonds has not bound.
func (r *wdRun) unboundKeys(ctx context.Context, h contracts.BondsHealth) (out []Failure, err error) {
	b := r.e.Ten.Bonds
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

// BuildAdmitted reports whether Registry admits the running build's hash, nil while that is not known: Registry is not
// read, or holds no version yet.
func (e *Env) BuildAdmitted(ctx context.Context) *bool {
	if e.Ten.Registry == nil || e.Version == "" {
		return nil
	}
	versions, err := e.Ten.Registry.Versions(ctx)
	if err != nil || len(versions) == 0 {
		return nil
	}
	admitted := slices.Contains(versions, e.Version)
	return &admitted
}
