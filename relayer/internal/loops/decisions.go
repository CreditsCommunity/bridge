package loops

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// The alarms of the decision step.
const (
	// AlarmDecisionContradiction is Gov's getters contradicting each other, or a decision no certificate takes.
	// Nothing is signed for it.
	AlarmDecisionContradiction = "decision-contradiction"
	// AlarmUpholdNoRecord is an appealed slash whose false-claim record cannot exist (slashUnbound).
	AlarmUpholdNoRecord = "uphold-without-record"
)

// Decision kinds as GovParams numbers them.
const (
	dkParam       = 1
	dkAdmit       = 2
	dkRetire      = 3
	dkCap         = 5
	dkBlock       = 9
	dkMigration   = 10
	dkConflict    = 11
	dkReserve     = 12
	dkBondRelease = 14
)

const (
	govBookReport = "gov/book"
	// govReads bounds the getDecision calls of one step, govChecks the paid getProposal reads.
	govReads  = 64
	govChecks = 8
	// govClosed is how long an id that never gives a decision is read: the 14 days of voting, the 21 to execute it
	// and a day.
	govClosed = 36 * dayMillis
	// govKept is how long a signed decision stays known, for the pipeline to tell what superseded it.
	govKept = 60 * dayMillis
	// govMaxNew bounds the ids taken up in one step.
	govMaxNew = 256
	// decisionAge is the age at which no target takes a subject it never saw (spec 5.4, plan Decision 34).
	decisionAge = 14 * dayMillis
)

type govItem struct {
	SeenMs int64
	Rec    *contracts.DecisionRec `json:",omitempty"`
	// Checked: getProposal showed it executed with the votes its kind needs.
	Checked bool `json:",omitempty"`
	// Subject is kind|key|value of a proposal read with getProposal; it never changes.
	Subject string `json:",omitempty"`
	Done    bool   `json:",omitempty"`
	// Reread: Rec was dropped once because getProposal did not agree with it, and read again (review F3-6).
	Reread bool `json:",omitempty"`
}

type govBook struct {
	// Next is the first id not taken up; Items are those below it that are open or remembered.
	Next  uint64
	Turn  uint64
	Items map[uint64]*govItem
}

func (e *Env) govBookLoad() (*govBook, error) {
	b := &govBook{}
	if err := e.loadReport(govBookReport, b); err != nil {
		return nil, err
	}
	if b.Items == nil {
		b.Items = map[uint64]*govItem{}
	}
	return b, nil
}

// loadReport reads the JSON report name into v, leaving v as it is when there is none.
func (e *Env) loadReport(name string, v any) error {
	raw, ok, err := e.Store.Report(name)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if ok {
		if err := json.Unmarshal(raw, v); err != nil {
			return fmt.Errorf("loops: %s: %w", name, errors.Join(store.ErrCorrupt, err))
		}
	}
	return nil
}

func (e *Env) saveReport(name string, v any) error {
	raw, err := json.Marshal(v)
	if err == nil {
		err = e.Store.PutReport(name, raw)
	}
	if err != nil {
		return fmt.Errorf("loops: %s: %w", name, err)
	}
	return nil
}

func decisionFact(d contracts.DecisionRec) (cert.Fact, error) {
	return cert.NewDecision(cert.DecisionValues{ProposalID: d.ProposalID, Kind: d.Kind, Seq: d.Seq,
		ExecutedAt: d.ExecutedAt, Targets: d.Targets}, d.Key, d.Value)
}

// Decisions are the executed decisions read from Gov; the pipeline's Deps.Decisions.
func (e *Env) Decisions(context.Context) ([]cert.Fact, error) {
	b, err := e.govBookLoad()
	if err != nil {
		return nil, err
	}
	var out []cert.Fact
	for _, id := range sortedGovIDs(b.Items) {
		if d := b.Items[id].Rec; d != nil {
			if f, err := decisionFact(*d); err == nil {
				out = append(out, f)
			}
		}
	}
	return out, nil
}

func sortedGovIDs(m map[uint64]*govItem) []uint64 {
	ids := make([]uint64, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// DecisionStep reads Gov's executed decisions, signs those whose checks of the Certificate duties hold and has each
// carried to its targets, and votes to uphold the appealed slashes whose record exists. One proposal that cannot be
// read or checked stays for a later step and stops nothing else.
func DecisionStep(ctx context.Context, e *Env) error {
	if e.Ten.Gov == nil || e.View.NowMs == 0 {
		return nil
	}
	b, err := e.govBookLoad()
	if err != nil {
		return err
	}
	var errs []error
	if err := e.scanGov(ctx, b); err != nil {
		errs = append(errs, err)
	}
	checks := govChecks
	for _, id := range sortedGovIDs(b.Items) {
		it := b.Items[id]
		if it.Done || it.Rec == nil {
			continue
		}
		if err := e.decide(ctx, b, it, &checks); err != nil {
			errs = append(errs, fmt.Errorf("loops: decision %d: %w", id, err))
		}
	}
	if err := e.uphold(ctx, b); err != nil {
		errs = append(errs, err)
	}
	e.pruneBook(b)
	if err := e.saveReport(govBookReport, b); err != nil {
		return err
	}
	cursor := b.Next
	for id, it := range b.Items {
		if !it.Done {
			cursor = min(cursor, id)
		}
	}
	if err := e.Store.SetCursor(store.CurProposalScan, cursor); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return errors.Join(errs...)
}

// scanGov takes up the ids up to Gov's nextId and asks getDecision of those not yet decided, a bounded number a step.
func (e *Env) scanGov(ctx context.Context, b *govBook) error {
	raw, err := e.Ten.Gov.StateRaw(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	next, err := contracts.ParseGovState(raw)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if len(b.Items) == 0 && b.Next == 0 {
		if b.Next, err = e.Store.Cursor(store.CurProposalScan); err != nil {
			return fmt.Errorf("loops: %w", err)
		}
	}
	for n := 0; b.Next < next.NextID && n < govMaxNew; n++ {
		b.Items[b.Next] = &govItem{SeenMs: e.View.NowMs}
		b.Next++
	}
	var open []uint64
	for _, id := range sortedGovIDs(b.Items) {
		if it := b.Items[id]; !it.Done && it.Rec == nil {
			open = append(open, id)
		}
	}
	if len(open) == 0 {
		return nil
	}
	approved, err := e.Ten.Gov.Approved(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	var errs []error
	start := int(b.Turn % uint64(len(open)))
	for i := range min(govReads, len(open)) {
		id := open[(start+i)%len(open)]
		it := b.Items[id]
		d, ok, err := e.Ten.Gov.Decision(ctx, id)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("loops: getDecision %d: %w", id, err))
		case ok && d.ProposalID != id:
			e.alarm(AlarmDecisionContradiction, "critical", true, "proposalId", id, "answered", d.ProposalID)
		case ok:
			it.Rec = &d
		case slices.ContainsFunc(approved, func(a contracts.VaultAction) bool { return a.ProposalID == id }):
			it.Done = true // a vault action without a target: UpdatesStep signs it
		case e.View.NowMs-it.SeenMs > govClosed:
			it.Done = true
		}
	}
	b.Turn += govReads
	return errors.Join(errs...)
}

func (e *Env) pruneBook(b *govBook) {
	for id, it := range b.Items {
		if it.Done && (it.Rec == nil || e.View.NowMs-int64(it.Rec.ExecutedAt) > govKept) {
			delete(b.Items, id)
		}
	}
}

// decide signs the decision of it once its checks hold.
func (e *Env) decide(ctx context.Context, b *govBook, it *govItem, checks *int) error {
	d := *it.Rec
	if e.View.NowMs-int64(d.ExecutedAt) > govKept {
		it.Done = true // long past what any target takes
		return nil
	}
	f, err := decisionFact(d)
	if err != nil {
		e.alarm(AlarmDecisionContradiction, "critical", true, "proposalId", d.ProposalID, "error", err)
		it.Done = true
		return nil
	}
	deepMs, ok, err := e.deepTimeMs(ctx)
	if err != nil || !ok || int64(d.ExecutedAt) > deepMs {
		return err
	}
	if !it.Checked {
		if *checks == 0 {
			return nil
		}
		*checks--
		if ok, err := e.checkProposal(ctx, it, f); !ok || err != nil {
			return err
		}
	}
	allowed, err := e.decisionAllowed(ctx, d)
	if err != nil {
		e.log().Warn("decision: not at hand", "proposalId", d.ProposalID, "error", err)
		return nil
	}
	if !allowed {
		return nil
	}
	lowering := !e.WatchdogOK && e.lowersRiskNow(ctx, d)
	if !e.CanSign(cert.Decision, lowering) {
		return nil
	}
	if err := e.expiredDecision(ctx, f, d); err != nil {
		return err
	}
	seq, ok := e.deepSeq()
	if !ok {
		return nil
	}
	signing := ctx
	if lowering {
		signing = pipeline.WithLowering(ctx)
	}
	err = e.Pipe.Sign(signing, pipeline.Item{Fact: f, Seq: seq, Targets: d.Targets})
	switch {
	case errors.Is(err, store.ErrConflict):
		e.alarm(AlarmCertConflict, "proposalId", d.ProposalID, "error", err)
		it.Done = true
		return nil
	case errors.Is(err, pipeline.ErrQueueFull):
		return nil
	case err != nil:
		return err
	}
	if _, signed, err := e.signed(cert.Decision, f.Key()); err != nil || !signed {
		return err
	}
	it.Done = true
	return nil
}

// checkProposal reads getProposal, once per executed proposal: it must show the decision's own subject, executed,
// and, while Gov's copy is the one that stood then, the votes its kind needs. A contradiction is critical; a
// proposal that cannot be read is left for later.
func (e *Env) checkProposal(ctx context.Context, it *govItem, f cert.Fact) (bool, error) {
	d := *it.Rec
	p, ok, err := e.Ten.Gov.Proposal(ctx, d.ProposalID)
	switch {
	case err != nil:
		e.log().Warn("decision: getProposal", "proposalId", d.ProposalID, "error", err)
		return false, nil
	case !ok:
		e.log().Warn("decision: Gov no longer shows the proposal", "proposalId", d.ProposalID)
		return false, nil
	}
	// a reserve reimbursement and a voidShortfall carry their list after the proposal's value
	sameValue := p.Value == d.Value || p.HasList && strings.HasPrefix(d.Value, p.Value+"|")
	if p.ID != d.ProposalID || p.Status != "executed" || p.Kind != decisionKindName(d.Kind) || p.Key != d.Key ||
		!sameValue || p.Seq != d.Seq || p.ExecutedAtMs != int64(d.ExecutedAt) {
		// the record was read at the head, perhaps in a block that was replaced since: it is read once more, now that
		// its time is deep, before the two getters are said to contradict each other (review F3-6)
		if !it.Reread {
			it.Rec, it.Checked, it.Reread = nil, false, true
			e.log().Warn("decision: getProposal does not show the record kept, it is read again", "proposalId",
				d.ProposalID)
			return false, nil
		}
		e.alarm(AlarmDecisionContradiction, "critical", true, "proposalId", d.ProposalID, "status", p.Status,
			"kind", p.Kind, "key", p.Key, "value", p.Value)
		return false, nil
	}
	// Gov checked the bar when it executed. Its copy may have changed since, so the votes are counted only against
	// the copy that stood then.
	set := e.View.Copies[cert.TargetGov]
	if n := len(set.Members); n > 0 && set.AppliedAtMs < int64(d.ExecutedAt) &&
		p.Yes < uint64(cert.Need(f, cert.ThresholdsOf(n))) {
		e.alarm(AlarmDecisionContradiction, "critical", true, "proposalId", d.ProposalID, "yes", p.Yes, "members", n)
		return false, nil
	}
	it.Checked, it.Subject = true, p.Kind+"|"+p.Key+"|"+p.Value
	return true, nil
}

var decisionKindNames = []string{"", "param", "admitVersion", "retireVersion", "price", "cap", "gasParams",
	"minDeposit", "bond", "block", "migration", "conflict", "reserve", "voidShortfall", "bondRelease"}

func decisionKindName(kind uint8) string {
	if int(kind) < len(decisionKindNames) {
		return decisionKindNames[kind]
	}
	return ""
}

// expiredDecision raises decision-expired, with the command that proposes it again, for a decision 14 days old that
// no target has seen. The pipeline drops it for those targets (Decision 34).
func (e *Env) expiredDecision(ctx context.Context, f cert.Fact, d contracts.DecisionRec) error {
	if e.View.NowMs-int64(d.ExecutedAt) < decisionAge {
		return nil
	}
	for _, t := range d.Targets {
		c := e.Ten.Target(t)
		if c == nil {
			continue
		}
		done, err := c.CertDone(ctx, cert.Decision, f.Key())
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		if done.State == "none" {
			e.alarm(pipeline.AlarmDecisionExpired, "proposalId", d.ProposalID, "target", t.String(),
				"command", ProposeCommand(decisionKindName(d.Kind), d.Key, d.Value))
		}
	}
	return nil
}

// decisionAllowed is the check of the Certificate duties that a kind needs beside the votes. false with no error is
// a plain "not yet"; an error is an input that cannot be read now.
func (e *Env) decisionAllowed(ctx context.Context, d contracts.DecisionRec) (bool, error) {
	switch d.Kind {
	case dkMigration:
		if e.Ten.Token == nil {
			return false, errors.New("no Token")
		}
		raw, err := e.Ten.Token.StateRaw(ctx)
		if err != nil {
			return false, err
		}
		state, err := contracts.ParseTokenState(raw)
		if err != nil || !state.Blocked {
			return false, err
		}
		view, _, err := e.Ten.Token.VaultView(ctx)
		return err == nil && view.WithdrawOnly, err
	case dkReserve:
		id, part, _ := strings.Cut(d.Key, ":")
		if d.Value == "uphold" {
			return e.upholdAllowed(ctx, id)
		}
		if part != "p" || d.Value != "prover" {
			return true, nil
		}
		s, err := e.slashOf(ctx, id)
		if err != nil {
			return false, err
		}
		// Once upheld, appealAt holds the uphold's time (Decision 35).
		return s.Upheld || s.AppealAt == 0, nil
	case dkBondRelease:
		return e.bondReleaseAllowed(ctx, d.Key)
	}
	return true, nil
}

func (e *Env) slashOf(ctx context.Context, id string) (contracts.SlashRec, error) {
	n, err := strconv.ParseUint(id, 10, 63)
	if err != nil || e.Ten.Bonds == nil {
		return contracts.SlashRec{}, fmt.Errorf("slash %q: not readable", id)
	}
	s, ok, err := e.Ten.Bonds.Slash(ctx, n)
	if err == nil && !ok {
		err = fmt.Errorf("slash %d: Bonds shows none", n)
	}
	return s, err
}

// upholdAllowed: the false-claim record the slash came from is in Custody or, once evicted, in the archive checked by
// replay (spec 9.8, review N-2).
func (e *Env) upholdAllowed(ctx context.Context, id string) (bool, error) {
	s, err := e.slashOf(ctx, id)
	if err != nil {
		return false, err
	}
	if s.FalseID < 0 {
		e.alarm(AlarmUpholdNoRecord, "critical", true, "slashId", s.SlashID)
		return false, nil
	}
	if e.Ten.Custody == nil {
		return false, errors.New("no Custody")
	}
	r, ok, err := e.Ten.Custody.FalseClaim(ctx, uint64(s.FalseID))
	if err != nil {
		return false, err
	}
	if !ok {
		if e.Records == nil {
			return false, errors.New("no archive")
		}
		rec, err := e.Records.Get(ctx, archive.FalseClaims, uint64(s.FalseID))
		if err != nil {
			return false, fmt.Errorf("false claim %d: %w", s.FalseID, err)
		}
		if rec.FalseClaim == nil {
			return false, fmt.Errorf("false claim %d: no record", s.FalseID)
		}
		r = *rec.FalseClaim
	}
	if r.FalseID != uint64(s.FalseID) || r.Signer != s.Signer || r.Prover != s.Prover {
		e.alarm(AlarmDecisionContradiction, "critical", true, "slashId", s.SlashID, "falseId", s.FalseID)
		return false, nil
	}
	return true, nil
}

// ---- end of life -----------------------------------------------------------------------------

const (
	endOfLifeEarly = 365 * dayMillis
	endOfLifeFull  = 730 * dayMillis
	exitDelay      = 30 * dayMillis
	eolReport      = "gov/eol"
)

// bondReleaseAllowed is the whole end-of-life rule of spec 5.6.5 in this relayer's own reading.
func (e *Env) bondReleaseAllowed(ctx context.Context, key string) (bool, error) {
	if e.Ten.Bonds == nil || e.Finalized == nil || e.Vault == nil {
		return false, errors.New("no Bonds or vault")
	}
	approved, err := e.Ten.Gov.Approved(ctx)
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(approved, func(a contracts.VaultAction) bool { return a.Kind == "block" })
	if i < 0 {
		return false, errors.New("no block in getApproved")
	}
	blockedAt := approved[i].ExecutedAtMs
	age := e.View.NowMs - blockedAt
	now, err := e.Vault.Values(ctx, e.Finalized.Number.Uint64())
	if err != nil {
		return false, e.evmError(err)
	}
	afterBlock := int64(e.Finalized.Time)*1000 > blockedAt
	if key == "final" {
		return age >= endOfLifeFull || afterBlock && now.UserUsdc == 0, nil
	}
	if age < endOfLifeEarly {
		return false, nil
	}
	if age < endOfLifeFull {
		base, err := e.userUsdcBase(ctx, blockedAt)
		if err != nil {
			return false, err
		}
		if !afterBlock || big.NewInt(0).Mul(big.NewInt(int64(now.UserUsdc)), big.NewInt(100)).
			Cmp(big.NewInt(base)) >= 0 {
			return false, nil
		}
	}
	k, err := base58.Decode(key)
	if err != nil || len(k) != 32 {
		return false, fmt.Errorf("node wallet %q", key)
	}
	node := [32]byte(k)
	members := e.View.Copies[cert.TargetBonds].Members
	if len(members) == 0 || slices.ContainsFunc(members, func(m cert.Member) bool { return m.NodeWallet == node }) {
		return false, nil
	}
	bond, ok, err := e.Ten.Bonds.Bond(ctx, node)
	if err != nil || !ok {
		return false, err
	}
	if bond.SlashID >= 0 || bond.RemovedFromVaultAt <= 0 || e.View.NowMs < bond.RemovedFromVaultAt+exitDelay ||
		bond.ExitNonce < 0 || bond.ClearedExitNonce != bond.ExitNonce {
		return false, nil
	}
	view, _, err := e.Ten.Bonds.VaultView(ctx)
	return err == nil && view.SignerNonce >= uint64(bond.ExitNonce), err
}

// userUsdcBase is the larger of the vault's userUsdc at the block and at the first hour that shows the vault
// withdraw-only, read once and kept.
func (e *Env) userUsdcBase(ctx context.Context, blockedAtMs int64) (int64, error) {
	var kept struct{ Base, BlockedAtMs int64 }
	if err := e.loadReport(eolReport, &kept); err != nil {
		return 0, err
	}
	if kept.BlockedAtMs == blockedAtMs {
		return kept.Base, nil
	}
	valuesAt := func(second uint64) (cert.VaultValues, error) {
		h, err := e.Polygon.HeaderAtOrBefore(ctx, second, e.Finalized)
		if err != nil {
			return cert.VaultValues{}, e.evmError(err)
		}
		v, err := e.Vault.Values(ctx, h.Number.Uint64())
		if err != nil {
			return v, fmt.Errorf("the vault at %d: %w", second, e.evmError(err))
		}
		return v, nil
	}
	values, err := valuesAt(uint64(blockedAtMs / 1000))
	if err != nil {
		return 0, err
	}
	// the first hour after the block whose view is withdraw-only; the vault never leaves that state
	low, high := uint64(blockedAtMs/1000)/3600+1, e.Finalized.Time/3600
	if low > high {
		return 0, errors.New("no vault view of a blocked hour yet")
	}
	view, err := valuesAt(high * 3600)
	if err != nil {
		return 0, err
	}
	if !view.WithdrawOnly {
		return 0, errors.New("no vault view of a blocked hour yet")
	}
	for low < high {
		mid := low + (high-low)/2
		v, err := valuesAt(mid * 3600)
		if err != nil {
			return 0, err
		}
		if v.WithdrawOnly {
			high, view = mid, v
		} else {
			low = mid + 1
		}
	}
	kept.Base, kept.BlockedAtMs = max(int64(values.UserUsdc), int64(view.UserUsdc)), blockedAtMs
	return kept.Base, e.saveReport(eolReport, kept)
}

// ---- lowering --------------------------------------------------------------------------------

func (e *Env) lowersRiskNow(ctx context.Context, d contracts.DecisionRec) bool {
	var params map[string]string
	if d.Kind == dkParam && len(d.Targets) > 0 {
		if c := e.Ten.Target(d.Targets[0]); c != nil {
			p, err := c.Params(ctx)
			if err != nil {
				e.log().Warn("decision: getParams", "proposalId", d.ProposalID, "error", err)
				return false
			}
			params = p
		}
	}
	return LowersRisk(d.Kind, d.Key, d.Value, params)
}

// LowersRisk reports whether a decision only lowers risk, so that it is signed while the watchdog fails (spec 7.5):
// a block, a version retired, a conflict resolution, a cap not above the present ones, and a parameter the target's
// own contract holds as lowering. params are the present values: a target's getParams, or "cap" and "dailyCap" of
// the vault. What is not known to lower does not.
func LowersRisk(kind uint8, key, value string, params map[string]string) bool {
	switch kind {
	case dkRetire, dkBlock, dkConflict:
		return true
	case dkCap:
		c, daily, ok := strings.Cut(value, "|")
		return ok && notAbove(c, params["cap"]) && notAbove(daily, params["dailyCap"])
	case dkParam:
		switch key {
		case "minDeposit":
			return false
		// a stricter attestation or a deeper proof is the lowering side
		case "delegationMin", "minDonors", "creditsConfirmations":
			return notAbove(params[key], value)
		}
		return notAbove(value, params[key])
	}
	return false
}

// notAbove reports a <= b, false when either is not a number.
func notAbove(a, b string) bool {
	x, ok := new(big.Rat).SetString(a)
	y, ok2 := new(big.Rat).SetString(b)
	return ok && ok2 && x.Cmp(y) <= 0
}

// ---- uphold ----------------------------------------------------------------------------------

const (
	upholdReport = "gov/uphold"
	// upholdReads bounds the getSlash reads of a step; upholdAhead is how far past Bonds' next slash id they look,
	// for the slashes its hourly snapshot does not count yet.
	upholdReads, upholdAhead = 32, 8
	// snapshotNextSlash is the word of Bonds' snapshot holding the next slash id (spec 7.6).
	snapshotNextSlash = 3
	// appealWindow is how long after an appeal the slash waits for an uphold (spec 5.6.4).
	appealWindow = 60 * dayMillis
	upholdRetry  = 3_600_000
	upholdJitter = 120_000
)

type upholdState struct {
	// Proposal is the uphold proposal voted or to be voted; nil until one is found or made.
	Proposal *uint64 `json:",omitempty"`
	Voted    bool    `json:",omitempty"`
	// AtMs is when to act next.
	AtMs int64 `json:",omitempty"`
}

type upholdBook struct {
	Next, Turn uint64
	Slashes    map[uint64]*upholdState
}

// uphold votes for keeping every appealed slash whose false-claim record exists, proposing it when no one has: the
// slash comes back after 60 days otherwise (spec 5.6.4, review L-b). Bonds' getSlash names them, so it needs no
// Slashed that reached Gov.
func (e *Env) uphold(ctx context.Context, b *govBook) error {
	if e.Ten.Bonds == nil {
		return nil
	}
	u := &upholdBook{}
	if err := e.loadReport(upholdReport, u); err != nil {
		return err
	}
	if u.Slashes == nil {
		u.Slashes = map[uint64]*upholdState{}
	}
	var errs []error
	next, err := e.nextSlashID(ctx)
	if err != nil {
		errs = append(errs, err)
	}
	u.Next = max(u.Next, next)
	span := u.Next + upholdAhead
	checks := govChecks
	for i := range min(upholdReads, span) {
		id := (u.Turn + i) % span
		s, ok, err := e.Ten.Bonds.Slash(ctx, id)
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: getSlash %d: %w", id, err))
			continue
		}
		if !ok {
			continue
		}
		u.Next = max(u.Next, id+1)
		if s.Upheld || s.AppealAt == 0 || e.View.NowMs >= s.AppealAt+appealWindow {
			delete(u.Slashes, id)
			continue
		}
		if u.Slashes[id] == nil {
			u.Slashes[id] = &upholdState{}
		}
	}
	u.Turn = (u.Turn + min(upholdReads, span)) % span
	for _, id := range sortedSlashIDs(u.Slashes) {
		if err := e.upholdOne(ctx, b, id, u.Slashes[id], &checks); err != nil {
			errs = append(errs, fmt.Errorf("loops: uphold of slash %d: %w", id, err))
		}
	}
	if err := e.saveReport(upholdReport, u); err != nil {
		return err
	}
	return errors.Join(errs...)
}

// nextSlashID is the next slash id of Bonds' latest snapshot, 0 before any.
func (e *Env) nextSlashID(ctx context.Context) (uint64, error) {
	snaps, err := e.Ten.Bonds.Snapshot(ctx)
	if err != nil {
		return 0, fmt.Errorf("loops: Bonds' snapshot: %w", err)
	}
	if len(snaps) == 0 {
		return 0, nil
	}
	words := snaps[len(snaps)-1].Words
	if len(words) <= snapshotNextSlash {
		return 0, errors.New("loops: Bonds' snapshot is short")
	}
	w := words[snapshotNextSlash]
	n := binary.BigEndian.Uint64(w[24:])
	if [24]byte(w[:24]) != ([24]byte{}) || n > math.MaxInt64 {
		return 0, errors.New("loops: Bonds' snapshot: next slash id out of range")
	}
	return n, nil
}

func sortedSlashIDs(m map[uint64]*upholdState) []uint64 {
	ids := make([]uint64, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (e *Env) upholdOne(ctx context.Context, b *govBook, slash uint64, st *upholdState, checks *int) error {
	now := e.View.NowMs
	if now < st.AtMs {
		return nil
	}
	key := strconv.FormatUint(slash, 10)
	allowed, err := e.upholdAllowed(ctx, key)
	if err != nil {
		e.log().Warn("uphold: not at hand", "slashId", slash, "error", err)
		return nil
	}
	if !allowed {
		return nil
	}
	if st.Proposal == nil {
		id, found, executed, unread := e.findUphold(ctx, b, "reserve|"+key+"|uphold", checks)
		switch {
		case executed:
			return nil
		case found:
			st.Proposal = &id
		case unread:
			return nil
		case st.AtMs == 0:
			st.AtMs = now + e.Rand.Int63n(upholdJitter)
			if now < st.AtMs {
				return nil
			}
		}
	}
	st.AtMs = now + upholdRetry
	if st.Proposal == nil {
		id, err := e.Ten.Gov.Propose(ctx, "reserve", key, "uphold")
		if err != nil {
			return err
		}
		st.Proposal, st.Voted = &id, false
	}
	if !st.Voted {
		answer, err := e.Ten.Gov.Vote(ctx, *st.Proposal, true)
		if err != nil {
			return e.upholdStatus(ctx, st)
		}
		st.Voted = true
		if answer == "passed" {
			_, err = e.Ten.Gov.Execute(ctx, *st.Proposal)
		}
		return err
	}
	return e.upholdStatus(ctx, st)
}

// upholdStatus reads the proposal back: a refused call gives no reason (Decision 36).
func (e *Env) upholdStatus(ctx context.Context, st *upholdState) error {
	p, ok, err := e.Ten.Gov.Proposal(ctx, *st.Proposal)
	if err != nil {
		return err
	}
	switch {
	case !ok || p.Status == "failed" || p.Status == "expired":
		st.Proposal, st.Voted = nil, false
	case p.Status == "passed":
		_, err = e.Ten.Gov.Execute(ctx, *st.Proposal)
	}
	return err
}

// findUphold looks among the proposals Gov holds for a live uphold of subject: open or passed. executed says a
// decision of it is still on its way, so none is to be proposed; unread that some proposal is not read yet. A failed
// or expired proposal is dead and remembered so.
func (e *Env) findUphold(ctx context.Context, b *govBook, subject string, checks *int) (id uint64, found,
	executed, unread bool) {
	// a decision no target takes any more does not stand in the way of another
	carried := func(atMs int64) bool { return e.View.NowMs-atMs < decisionAge }
	for _, n := range sortedGovIDs(b.Items) {
		it := b.Items[n]
		if d := it.Rec; d != nil {
			executed = executed || d.Kind == dkReserve && "reserve|"+d.Key+"|"+d.Value == subject &&
				carried(int64(d.ExecutedAt))
			continue
		}
		if it.Done || it.Subject != "" && it.Subject != subject {
			continue
		}
		if *checks == 0 {
			unread = true
			continue
		}
		*checks--
		p, ok, err := e.Ten.Gov.Proposal(ctx, n)
		if err != nil {
			unread = true
			continue
		}
		if !ok {
			continue
		}
		it.Subject = p.Kind + "|" + p.Key + "|" + p.Value
		if it.Subject != subject {
			continue
		}
		switch p.Status {
		case "open", "passed":
			if !found {
				id, found = n, true
			}
		case "executed":
			executed = executed || carried(p.ExecutedAtMs)
		default:
			it.Done = true
		}
	}
	return id, found, executed, unread
}
