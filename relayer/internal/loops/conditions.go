package loops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/attest"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// AlarmDelegationExpiring: a delegation this node wallet counts on ends within 30 days (spec 8.5).
const AlarmDelegationExpiring = "delegation-expiring"

const (
	// readWindowMs is the first hour of a UTC day, when conditions and voters are read (block time).
	readWindowMs = 3_600_000
	// The candidates are read in parts, so that the reading does not hold the cycle: one step starts at most
	// partCandidates of them, and none after defaultPartBudget, which also bounds each full-node check.
	partCandidates    = 8
	defaultPartBudget = 5 * time.Second
	// remoteTimeout bounds each exchange with a candidate's node.
	remoteTimeout = defaultPartBudget
	maxVoterSends = 16
	voterPage     = 100
	maxVoters     = 1024

	stateConditions = "attest/conditions"
	stateVoters     = "attest/voters"
)

// candidate is a relayer whose conditions are read.
type candidate struct {
	ID         uint64
	NodeWallet [32]byte
	EvmSigner  common.Address
	EvmWallet  common.Address // Registry's
	NodeAPI    string
	Status     uint8
}

// member reports a relayer that is or was of the signer set (Active or Inactive), not an applicant.
func (c candidate) member() bool { return c.Status != contracts.RelayerApplied }

// conditionsState is the reading of a day's conditions, and what was done with it.
type conditionsState struct {
	Day        uint64
	Head       int64       // the first block of the day
	Candidates []candidate // Active first, then by id
	Entries    []attest.ConditionEntry
	LastMs     int64
	Refused    bool // a call of the day was refused: nothing of ours is recorded by it
	Done       bool // Attest recorded our payload, which stays
}

// votersState is the verdicts of a day, read once, and what Tally answered of each chunk.
type votersState struct {
	Day      uint64
	Verdicts []attest.VoterVerdict // sorted by wallet
	Answered []bool                // "pending k": recorded, not decided
	Done     []bool
	LastMs   int64
}

// delegationRule is that of Attest's parameters; the default without Attest. false: they cannot be read.
func (e *Env) delegationRule(ctx context.Context) (attest.DelegationRule, bool) {
	if e.Ten.Attest == nil {
		return attest.DefaultRule, true
	}
	p, err := e.Ten.Attest.Params(ctx)
	if err == nil {
		var r attest.DelegationRule
		if r, err = attest.RuleFromParams(p); err == nil {
			return r, true
		}
	}
	e.log().Warn("attest: delegation parameters", "error", err)
	return attest.DelegationRule{}, false
}

// delegationsOf is the D condition of wallet: Unknown when it or the rule cannot be read.
func (e *Env) delegationsOf(ctx context.Context, wallet [32]byte, r attest.DelegationRule, ruleOK bool) cert.Tri {
	if !ruleOK {
		return cert.Unknown
	}
	ds, err := e.Chain.Delegations(ctx, wallet)
	if err != nil {
		e.log().Warn("attest: delegations", "error", err)
		return cert.Unknown
	}
	return triOf(attest.CountDelegations(ds, wallet, e.View.NowMs/1000, r).OK)
}

func triOf(ok bool) cert.Tri {
	if ok {
		return cert.True
	}
	return cert.False
}

// warnExpiring raises delegation-expiring for this node wallet's own delegations.
func (e *Env) warnExpiring(ctx context.Context) {
	ds, err := e.Chain.Delegations(ctx, e.Self.NodeWallet)
	if err != nil {
		e.log().Warn("attest: own delegations", "error", err)
		return
	}
	v := attest.CountDelegations(ds, e.Self.NodeWallet, e.View.NowMs/1000, attest.DefaultRule)
	if len(v.ExpiringWithin30d) > 0 {
		var sum units.CS
		for _, d := range v.ExpiringWithin30d {
			sum += d.Sum
		}
		e.alarm(AlarmDelegationExpiring, "delegations", len(v.ExpiringWithin30d), "cs", sum.String())
	}
}

// BondElement is the B condition of the relayer of nodeWallet whose key Registry records as signer (spec 5.9.1):
// Unknown when Bonds cannot be read. evmWallet is the one an applicant names in Registry, zero for a member: a bond
// of another wallet fails B, for no key could be rotated into it. In Bootstrap, before any bond can be locked, "bound" counts (spec 5.14 step 3).
func (e *Env) BondElement(ctx context.Context, nodeWallet [32]byte, signer, evmWallet common.Address,
	bootstrap bool) cert.Tri {
	if e.Ten.Bonds == nil {
		return cert.Unknown
	}
	params, err := e.Ten.Bonds.Params(ctx)
	var amount units.CS
	if err == nil {
		amount, err = units.ParseCS(params["bondAmount"])
	}
	var (
		bond contracts.Bond
		key  contracts.KeyRec
		ok   bool
	)
	if err == nil {
		bond, ok, err = e.Ten.Bonds.Bond(ctx, nodeWallet)
	}
	if err == nil && ok {
		key, ok, err = e.Ten.Bonds.Key(ctx, signer)
	}
	if err != nil {
		e.log().Warn("attest: Bonds", "error", err)
		return cert.Unknown
	}
	if !ok {
		return cert.False // no bond, or the key is bound to none
	}
	if evmWallet != (common.Address{}) && bond.EvmWallet != evmWallet {
		return cert.False
	}
	if bootstrap {
		bond.Locked = true
	}
	return attest.BondTri(bond, amount, key, signer)
}

func (e *Env) dialRemote(addr string) credits.Chain {
	if e.DialRemote != nil {
		return e.DialRemote(addr)
	}
	return e.DialCandidate(addr)
}

// DialCandidate is the node API a relayer record names, which the applicant chose: only an address of the public
// internet that is not this machine's is dialled (the peers' rule), unless allow_http_peers (tests and private
// networks) opens all. A refused address is unreachable, so F is unknown.
func (e *Env) DialCandidate(addr string) credits.Chain {
	if e.Cfg.Relayer.AllowHTTPPeers {
		return credits.Dial(addr, remoteTimeout)
	}
	return credits.DialStranger(addr, remoteTimeout, publish.ControlOutside)
}

// ConditionsStep attests the four conditions of every Applied, Active and Inactive relayer (spec 5.9.1, 8.5), its own
// entry unknown: read in the first hour of the UTC day, a part each step, one payload a day. It is sent again hourly
// until Attest answers, while the day can still be attested (today or yesterday). Attest refuses a whole payload for
// one id it does not hold, so each send names only those it holds.
func (e *Env) ConditionsStep(ctx context.Context) error {
	e.warnExpiring(ctx)
	if e.Ten.Attest == nil || e.Ten.Registry == nil || !e.memberOf(cert.TargetAttest) {
		return nil
	}
	now := e.View.NowMs
	today := uint64(now / dayMillis)
	reading := now%dayMillis < readWindowMs
	var st conditionsState
	if err := e.loadState(stateConditions, &st); err != nil {
		return err
	}
	if st.Day != today && reading {
		started, ok, err := e.startConditions(ctx, today)
		if err != nil {
			return err
		}
		if ok {
			st = started
			if err := e.saveState(stateConditions, st); err != nil {
				return err
			}
		}
	}
	if st.Done || len(st.Candidates) == 0 || len(st.Entries) > len(st.Candidates) || st.Day+1 < today {
		return nil
	}
	if len(st.Entries) < len(st.Candidates) {
		if st.Day == today && reading {
			if err := e.readPart(ctx, &st); err != nil {
				return err
			}
		} else {
			// the hour is over: what is missing is unknown
			for _, c := range st.Candidates[len(st.Entries):] {
				st.Entries = append(st.Entries, attest.ConditionEntry{RelayerID: c.ID})
			}
		}
		if err := e.saveState(stateConditions, st); err != nil {
			return err
		}
		if len(st.Entries) < len(st.Candidates) {
			return nil
		}
	}
	if st.LastMs != 0 && now-st.LastMs < resendAfterMs || !e.verdictOK() || !e.mirrorHolds(ctx, cert.TargetAttest) {
		return nil
	}
	before := st.LastMs
	st.LastMs = now
	if err := e.saveState(stateConditions, st); err != nil {
		return err
	}
	entries := e.heldEntries(ctx, st)
	// nothing sent: no wait, unless there was nothing to send, which paid reads found
	unsent := func() error {
		st.LastMs = before
		return e.saveState(stateConditions, st)
	}
	if ctx.Err() != nil {
		return errors.Join(fmt.Errorf("loops: %w", ctx.Err()), unsent())
	}
	// the reading may have taken long
	if len(entries) == 0 {
		return nil
	}
	if !e.verdictOK() {
		return unsent()
	}
	answer, err := e.Ten.Attest.Attest(ctx, st.Day, kindConditions, attest.ConditionsPayload(entries), e.Version)
	if err != nil {
		e.log().Warn("attest: conditions not taken", "day", st.Day, "error", err)
		if notSent(err) {
			return unsent()
		}
		st.Refused = st.Refused || errors.Is(err, contracts.ErrRefused)
	} else {
		st.Done = answer == "accepted" || strings.HasPrefix(answer, "pending ")
	}
	return e.saveState(stateConditions, st)
}

// startConditions lists the candidates of day; false while nothing may be read yet.
func (e *Env) startConditions(ctx context.Context, day uint64) (conditionsState, bool, error) {
	var none conditionsState
	deep, ok := e.deepSeq()
	if !ok {
		return none, false, nil
	}
	head, err := attest.FirstBlockAtOrAfter(ctx, e.Chain, int64(day)*dayMillis, e.Health.Head)
	if err != nil {
		return none, false, fmt.Errorf("loops: %w", err)
	}
	if head > deep {
		return none, false, nil // every relayer asks for the same blocks: wait until it is deep
	}
	relayers, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return none, false, fmt.Errorf("loops: %w", err)
	}
	st := conditionsState{Day: day, Head: head}
	for _, r := range relayers {
		if attested(r.Status) {
			st.Candidates = append(st.Candidates, candidate{ID: r.ID, NodeWallet: r.NodeWallet, EvmSigner: r.EvmSigner,
				EvmWallet: r.EvmWallet, NodeAPI: r.NodeAPI, Status: r.Status})
		}
	}
	slices.SortFunc(st.Candidates, func(a, b candidate) int {
		if x, y := a.Status == contracts.RelayerActive, b.Status == contracts.RelayerActive; x != y {
			if x {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if len(st.Candidates) == 0 {
		return none, false, nil
	}
	if e.Cfg.Relayer.AllowHTTPPeers && e.DialRemote == nil {
		e.log().Warn("attest: allow_http_peers: the full-node check dials any address a candidate names")
	}
	return st, true, nil
}

func (e *Env) partBudget() time.Duration {
	if e.PartBudget > 0 {
		return e.PartBudget
	}
	return defaultPartBudget
}

// readPart reads the next candidates of st. A value that cannot be read is unknown; only this node's own block
// failing puts the part off.
func (e *Env) readPart(ctx context.Context, st *conditionsState) error {
	start, budget := time.Now(), e.partBudget()
	first, err := e.Chain.Block(ctx, st.Head)
	if err != nil {
		return fmt.Errorf("loops: block %d: %w", st.Head, err)
	}
	rule, ruleOK := e.delegationRule(ctx)
	part := st.Candidates[len(st.Entries):]
	entries := make([]attest.ConditionEntry, min(len(part), partCandidates))
	var wg sync.WaitGroup
	n := 0
	for ; n < len(entries) && (n == 0 || time.Since(start) < budget); n++ {
		c, out := part[n], &entries[n]
		out.RelayerID = c.ID
		if c.NodeWallet == e.Self.NodeWallet {
			continue // never of oneself
		}
		out.D = e.delegationsOf(ctx, c.NodeWallet, rule, ruleOK)
		trust, err := e.Ten.Attest.Trust(ctx, c.NodeWallet)
		switch {
		case err != nil:
			e.log().Warn("attest: getTrust", "relayer", c.ID, "error", err)
		case trust.Trusted >= 0:
			out.T = triOf(trust.Trusted == 1)
		}
		var wallet common.Address
		if !c.member() {
			wallet = c.EvmWallet
		}
		out.B = e.BondElement(ctx, c.NodeWallet, c.EvmSigner, wallet, false)
		seqs := attest.ChallengeSeqs(uint32(st.Day), c.ID, first.Hash, st.Head, e.Cfg.Relayer.FullNodeMinAge)
		if len(seqs) == 0 || c.NodeAPI == "" {
			continue
		}
		// all at once, so that unreachable candidates do not add up
		wg.Add(1)
		go func() {
			defer wg.Done()
			bounded, cancel := context.WithTimeout(ctx, budget)
			defer cancel()
			out.F = attest.CheckFullNode(bounded, e.Chain, e.dialRemote(c.NodeAPI), seqs)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return fmt.Errorf("loops: %w", ctx.Err())
	}
	st.Entries = append(st.Entries, entries[:n]...)
	return nil
}

// heldEntries are the entries of the ids that Attest's mirror holds as subjects: one other has the whole payload
// refused (Attest.java "mismatch: subject"). Where neither read tells, an applicant is left out, and an Active or
// Inactive relayer stays until a call of the day was refused.
func (e *Env) heldEntries(ctx context.Context, st conditionsState) []attest.ConditionEntry {
	held, settled := make([]bool, len(st.Candidates)), make([]bool, len(st.Candidates))
	for i, c := range st.Candidates {
		held[i], settled[i] = e.appliedStatus(ctx, c)
	}
	start := time.Now()
	for i, c := range st.Candidates {
		if !settled[i] && time.Since(start) < e.partBudget() {
			held[i], settled[i] = e.mirrorRecord(ctx, c)
		}
	}
	var out []attest.ConditionEntry
	var left []uint64
	for i, c := range st.Candidates {
		if settled[i] && held[i] || !settled[i] && c.member() && !st.Refused {
			out = append(out, st.Entries[i])
		} else {
			left = append(left, c.ID)
		}
	}
	if len(left) > 0 {
		e.log().Warn("attest: conditions leave out relayers Attest does not hold as subjects, or may not", "day", st.Day,
			"relayers", left)
	}
	return out
}

// appliedStatus is the free evidence: with the latest RelayerStatus of c applied, Attest holds its id with that
// status.
func (e *Env) appliedStatus(ctx context.Context, c candidate) (held, settled bool) {
	s, ok, err := e.Ten.Registry.RelayerStatus(ctx, c.NodeWallet)
	if err != nil || !ok || s.RelayerID != c.ID {
		return false, false
	}
	f, err := cert.NewRelayerStatus(s)
	if err != nil {
		return false, false
	}
	done, err := e.Ten.Attest.CertDone(ctx, cert.RelayerStatus, f.Key())
	if err != nil || done.State != "applied" {
		return false, false
	}
	return attested(s.Status), true
}

// mirrorRecord asks the paid getConditions, within the day's budget of paid reads (Decision 31).
func (e *Env) mirrorRecord(ctx context.Context, c candidate) (held, settled bool) {
	got, err := e.Ten.Attest.Conditions(ctx, c.ID)
	switch {
	case errors.Is(err, contracts.ErrNoRecord):
		return false, true
	case err != nil:
		e.log().Warn("attest: getConditions", "relayer", c.ID, "error", err)
		return false, false
	}
	return attested(got.Status) && got.NodeWallet == c.NodeWallet, true
}

// VotersStep attests to Tally the eligibility of every registered voter (spec 5.9.2): read in the first hour of the
// UTC day, sent in chunks. Tally has no getter of the pending tallies, so a chunk it did not answer is sent again
// hourly, and one it answered "pending" until getVoter shows what this relayer said, while the day can be attested.
func (e *Env) VotersStep(ctx context.Context) error {
	if e.Ten.Tally == nil || !e.memberOf(cert.TargetTally) {
		return nil
	}
	now := e.View.NowMs
	today := uint64(now / dayMillis)
	var st votersState
	if err := e.loadState(stateVoters, &st); err != nil {
		return err
	}
	if st.Day != today && now%dayMillis < readWindowMs {
		if _, ok := e.deepSeq(); ok {
			verdicts, ok, err := e.readVoters(ctx)
			if err != nil {
				return err
			}
			if ok {
				n := len(attest.VotersChunks(verdicts))
				st = votersState{Day: today, Verdicts: verdicts, Answered: make([]bool, n), Done: make([]bool, n)}
				if err := e.saveState(stateVoters, st); err != nil {
					return err
				}
			}
		}
	}
	chunks := attest.VotersChunks(st.Verdicts)
	if !e.verdictOK() || len(chunks) == 0 || st.Day+1 < today || st.LastMs != 0 && now-st.LastMs < resendAfterMs ||
		len(st.Done) != len(chunks) || len(st.Answered) != len(chunks) || !slices.Contains(st.Done, false) ||
		!e.mirrorHolds(ctx, cert.TargetTally) {
		return nil
	}
	before := st.LastMs
	st.LastMs = now
	sends, lost := 0, 0
	for i, payload := range chunks {
		if st.Done[i] || sends >= maxVoterSends || !e.verdictOK() {
			continue
		}
		if st.Answered[i] && e.decided(ctx, st.Verdicts, i, len(chunks), st.Day) {
			st.Done[i] = true
			continue
		}
		if err := e.saveState(stateVoters, st); err != nil {
			return err
		}
		sends++
		answer, err := e.Ten.Tally.SubmitVoters(ctx, st.Day, i, payload, e.Version)
		if err != nil {
			e.log().Warn("attest: voters not taken", "day", st.Day, "chunk", i, "error", err)
			if notSent(err) {
				lost++
			}
			continue
		}
		st.Done[i], st.Answered[i] = answer == "accepted", true
	}
	// nothing sent: no wait
	if sends == lost && (lost > 0 || ctx.Err() != nil || !e.verdictOK()) {
		st.LastMs = before
	}
	return e.saveState(stateVoters, st)
}

// decided reports that getVoter shows every definite verdict of chunk i (of n) as this relayer gave it.
func (e *Env) decided(ctx context.Context, verdicts []attest.VoterVerdict, i, n int, day uint64) bool {
	// the chunks of VotersChunks: 64 wallets each but the last
	first, last := i*64, len(verdicts)
	if i < n-1 {
		last = first + 64
	}
	for _, v := range verdicts[min(first, len(verdicts)):min(last, len(verdicts))] {
		if v.Eligible == cert.Unknown {
			continue
		}
		got, err := e.Ten.Tally.Voter(ctx, v.Wallet)
		if errors.Is(err, contracts.ErrNoRecord) {
			continue // no longer registered
		}
		if err != nil {
			e.log().Warn("attest: getVoter", "error", err)
			return false
		}
		if v.Eligible == cert.True && (got.Eligible != 1 || got.LastPositiveDay < int64(day)) ||
			v.Eligible == cert.False && got.Eligible != 0 {
			return false
		}
	}
	return true
}

// readVoters is the verdict of every registered voter, sorted by wallet; false while the list cannot be read.
func (e *Env) readVoters(ctx context.Context) ([]attest.VoterVerdict, bool, error) {
	var voters []contracts.VoterState
	for from := 0; from < maxVoters; {
		page, err := e.Ten.Tally.Voters(ctx, from, voterPage)
		if err != nil {
			return nil, false, fmt.Errorf("loops: %w", err)
		}
		voters = append(voters, page...)
		if len(page) < voterPage {
			break
		}
		next := int(page[len(page)-1].Slot) + 1
		if next <= from {
			return nil, false, fmt.Errorf("loops: voters not by slot")
		}
		from = next
	}
	rule, ruleOK := e.delegationRule(ctx)
	if !ruleOK {
		return nil, false, nil
	}
	out := make([]attest.VoterVerdict, len(voters))
	for i, v := range voters {
		out[i] = attest.VoterVerdict{Wallet: v.Wallet, Eligible: e.delegationsOf(ctx, v.Wallet, rule, true)}
	}
	if ctx.Err() != nil {
		return nil, false, fmt.Errorf("loops: %w", ctx.Err())
	}
	slices.SortFunc(out, func(a, b attest.VoterVerdict) int { return slices.Compare(a.Wallet[:], b.Wallet[:]) })
	return out, true, nil
}
