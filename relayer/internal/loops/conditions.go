package loops

import (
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
	// remoteTimeout bounds each exchange with a candidate's node, fullNodeBudget the whole check of one.
	remoteTimeout  = 10 * time.Second
	fullNodeBudget = 20 * time.Second
	maxVoterSends  = 16
	voterPage      = 100
	maxVoters      = 1024

	stateConditions = "attest/conditions"
	stateVoters     = "attest/voters"
)

// conditionsState is the payload of a day, read once.
type conditionsState struct {
	Day     uint64
	Payload string
	LastMs  int64
	Done    bool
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
// Unknown when Bonds cannot be read. In Bootstrap, before any bond can be locked, "bound" counts (spec 5.14 step 3).
func (e *Env) BondElement(ctx context.Context, nodeWallet [32]byte, signer common.Address, bootstrap bool) cert.Tri {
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
// entry unknown: read in the first hour of the UTC day, one payload a day, sent again hourly until Attest answers,
// while the day can still be attested (today or yesterday).
func (e *Env) ConditionsStep(ctx context.Context) error {
	e.warnExpiring(ctx)
	if e.Ten.Attest == nil || e.Ten.Registry == nil || !e.memberOf(cert.TargetAttest) {
		return nil
	}
	now := e.View.NowMs
	today := uint64(now / dayMillis)
	var st conditionsState
	if err := e.loadState(stateConditions, &st); err != nil {
		return err
	}
	if st.Day != today && now%dayMillis < readWindowMs {
		payload, ok, err := e.readConditions(ctx, today)
		if err != nil {
			return err
		}
		if ok {
			st = conditionsState{Day: today, Payload: payload}
			if err := e.saveState(stateConditions, st); err != nil {
				return err
			}
		}
	}
	if st.Payload == "" || st.Done || st.Day+1 < today || st.LastMs != 0 && now-st.LastMs < resendAfterMs {
		return nil
	}
	st.LastMs = now
	if err := e.saveState(stateConditions, st); err != nil {
		return err
	}
	answer, err := e.Ten.Attest.Attest(ctx, st.Day, kindConditions, st.Payload, e.Version)
	if err != nil {
		e.log().Warn("attest: conditions not taken", "day", st.Day, "error", err)
		return nil
	}
	st.Done = answer == "accepted" || strings.HasPrefix(answer, "pending ")
	return e.saveState(stateConditions, st)
}

// readConditions reads the conditions of day; false while nothing may be read yet. A value that cannot be read is
// unknown; only Registry's list or this node's own blocks failing put the whole reading off.
func (e *Env) readConditions(ctx context.Context, day uint64) (string, bool, error) {
	deep, ok := e.deepSeq()
	if !ok {
		return "", false, nil
	}
	head, err := attest.FirstBlockAtOrAfter(ctx, e.Chain, int64(day)*dayMillis, e.Health.Head)
	if err != nil {
		return "", false, fmt.Errorf("loops: %w", err)
	}
	if head > deep {
		return "", false, nil // every relayer asks for the same blocks: wait until it is deep
	}
	first, err := e.Chain.Block(ctx, head)
	if err != nil {
		return "", false, fmt.Errorf("loops: block %d: %w", head, err)
	}
	relayers, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return "", false, fmt.Errorf("loops: %w", err)
	}
	relayers = slices.DeleteFunc(relayers, func(r contracts.Relayer) bool { return !attested(r.Status) })
	if len(relayers) == 0 {
		return "", false, nil
	}
	if e.Cfg.Relayer.AllowHTTPPeers && e.DialRemote == nil {
		e.log().Warn("attest: allow_http_peers: the full-node check dials any address a candidate names")
	}
	rule, ruleOK := e.delegationRule(ctx)
	entries := make([]attest.ConditionEntry, len(relayers))
	var wg sync.WaitGroup
	for i, r := range relayers {
		entries[i].RelayerID = r.ID
		if r.NodeWallet == e.Self.NodeWallet {
			continue // never of oneself
		}
		entries[i].D = e.delegationsOf(ctx, r.NodeWallet, rule, ruleOK)
		trust, err := e.Ten.Attest.Trust(ctx, r.NodeWallet)
		switch {
		case err != nil:
			e.log().Warn("attest: getTrust", "relayer", r.ID, "error", err)
		case trust.Trusted >= 0:
			entries[i].T = triOf(trust.Trusted == 1)
		}
		entries[i].B = e.BondElement(ctx, r.NodeWallet, r.EvmSigner, false)
		seqs := attest.ChallengeSeqs(uint32(day), r.ID, first.Hash, head, e.Cfg.Relayer.FullNodeMinAge)
		if len(seqs) == 0 || r.NodeAPI == "" {
			continue
		}
		// all at once, so that unreachable candidates do not add up
		wg.Add(1)
		go func() {
			defer wg.Done()
			bounded, cancel := context.WithTimeout(ctx, fullNodeBudget)
			defer cancel()
			entries[i].F = attest.CheckFullNode(bounded, e.Chain, e.dialRemote(r.NodeAPI), seqs)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return "", false, fmt.Errorf("loops: %w", ctx.Err())
	}
	return attest.ConditionsPayload(entries), true, nil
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
	if len(chunks) == 0 || st.Day+1 < today || st.LastMs != 0 && now-st.LastMs < resendAfterMs ||
		len(st.Done) != len(chunks) || len(st.Answered) != len(chunks) || !slices.Contains(st.Done, false) {
		return nil
	}
	st.LastMs = now
	sends := 0
	for i, payload := range chunks {
		if st.Done[i] || sends >= maxVoterSends {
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
			continue
		}
		st.Done[i], st.Answered[i] = answer == "accepted", true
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
