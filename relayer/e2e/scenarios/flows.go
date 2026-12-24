// The flows suites (plan Task 39): what the smoke does, then the steps of spec 16.1 that need the real contracts, in two
// suites of their own bridges; the second ends with every certificate type applied.

package scenarios

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// userPath is the smoke's genesis, ctl, deposit and withdrawal, then the user's buy and claim.
func userPath(e *harness.Env, names ...string) (out []Scenario) {
	list := smoke(e)
	for _, name := range names {
		out = append(out, list[slices.IndexFunc(list, func(s Scenario) bool { return s.Name == name })])
	}
	return append(out, Scenario{"exchange-buy-and-claim",
		func(ctx context.Context) (string, error) { return buyAndClaim(ctx, e) }})
}

// flows is what a user does, and the rotation of a relayer's key.
func flows(e *harness.Env) []Scenario {
	return append(userPath(e, "genesis", "ctl", "deposit-and-conversion", "withdrawal"),
		Scenario{"rotation", func(ctx context.Context) (string, error) { return rotation(ctx, e) }},
		Scenario{"books", func(ctx context.Context) (string, error) { return books(ctx, e, -1) }},
	)
}

// epochFlows is what takes the votes' days: the applications and proposals, a relayer leaving, a whole epoch, a
// decision, a false claim. It stands on a user's deposit, withdrawal and buy, and at its end every certificate type has
// an applied certificate in its own history (the false claim's slash changes the signer set).
func epochFlows(e *harness.Env) []Scenario {
	g := &governance{}
	return append(userPath(e, "genesis", "deposit-and-conversion", "withdrawal"),
		Scenario{"proposal-and-application", func(ctx context.Context) (string, error) { return g.votes(ctx, e) }},
		Scenario{"leave", func(ctx context.Context) (string, error) { return leave(ctx, e, len(e.Relayers)-1) }},
		Scenario{"epoch", func(ctx context.Context) (string, error) { return epoch(ctx, e) }},
		Scenario{"decision-and-outcome", func(ctx context.Context) (string, error) { return g.execute(ctx, e) }},
		Scenario{"false-claim", func(ctx context.Context) (string, error) {
			return falseClaim(ctx, e, len(e.Relayers)-2)
		}},
		Scenario{"books", func(ctx context.Context) (string, error) { return books(ctx, e, len(e.Relayers)-2) }},
		Scenario{"certificate-types", func(ctx context.Context) (string, error) { return types(ctx, e) }},
	)
}

// buyAndClaim has the user of the smoke buy CS with csUSDC, and claim it: it holds CS, so nobody delivers it.
func buyAndClaim(ctx context.Context, e *harness.Env) (string, error) {
	user := harness.TestWallet("user")
	before, err := e.Credits.Node.Balance(ctx, user.Public())
	if err != nil {
		return "", err
	}
	id, err := e.ToExchange(ctx, user, "5", harness.ConservativePrice)
	if err != nil {
		return "", err
	}
	var claim units.CS
	err = e.Wait(ctx, 8*time.Minute, "the CS bought to be claimable", func() (bool, error) {
		claim, err = e.Ten.Exchange.CsClaimable(ctx, user.Public())
		return claim > 0, err
	})
	if err != nil {
		return "", err
	}
	if err := e.Call(ctx, user, e.Contracts.Exchange, "claimCs"); err != nil {
		return "", err
	}
	after, err := e.Credits.Node.Balance(ctx, user.Public())
	if err != nil || after <= before {
		return "", fmt.Errorf("claimCs moved the balance from %s to %s: %v", before, after, err)
	}
	return fmt.Sprintf("credit %d: %s CS bought with 5 csUSDC and claimed", id, claim), nil
}

// rotation has the second relayer take a new signing key: Bonds and Registry, then the new set on the nine copies and
// on the vault.
func rotation(ctx context.Context, e *harness.Env) (string, error) {
	const i = 1
	refunds, err := e.Refunds(ctx)
	if err != nil {
		return "", err
	}
	path, err := e.NewSignerKey(ctx, i)
	if err != nil {
		return "", err
	}
	if out, err := e.CtlSigned(ctx, i, "rotate-signer", "--new-key", path); err != nil {
		return "", fmt.Errorf("rotate-signer: %s: %w", out, err)
	}
	if err := e.UseSignerKey(i, path); err != nil {
		return "", err
	}
	err = e.Wait(ctx, 8*time.Minute, "set 1 on the nine copies and the vault", func() (bool, error) {
		for _, t := range cert.Targets(cert.Fact{Type: cert.SignerSet}) {
			cd, err := e.Ten.Target(t).CertDone(ctx, cert.SignerSet, "1")
			if err != nil || cd.State == "none" {
				return false, fmt.Errorf("%s: %s %v", t, cd.State, err)
			}
		}
		n, err := e.VaultNonce(ctx)
		if err != nil || n < 1 {
			return false, err
		}
		after, err := e.Refunds(ctx)
		return after > refunds, fmt.Errorf("the vault has refunded %d submissions since the rotation began", after-refunds)
	})
	if err != nil {
		return "", err
	}
	return "relayer 2 signs with its new key; the nine copies and the vault hold the set; the submitter was refunded", nil
}

// governance is what votes opened and the rest of the suite sees through.
type governance struct{ proposal, applicant uint64 }

// nextVersion is the build the suite's proposal admits: Gov takes its execution as soon as it has passed, where a
// parameter's waits for the 14 days of the vote, which the suite does not live.
const nextVersion = "e2e-next"

// votes has the founders propose in Gov to admit a version, vote for it, and vote for the application of one more
// relayer. Both pass with the founders' yes: neither needs the 14 days of its vote.
func (g *governance) votes(ctx context.Context, e *harness.Env) (string, error) {
	if _, err := e.Ctl(ctx, 0, "propose", "admitVersion", nextVersion, ""); err != nil {
		return "", err
	}
	var err error
	if g.proposal, err = proposalOf(ctx, e, "admitVersion", nextVersion); err != nil {
		return "", err
	}
	if g.applicant, err = e.Apply(ctx); err != nil {
		return "", err
	}
	voted, decided := 0, false
	for i := range e.Relayers {
		if _, err := e.Ctl(ctx, i, "vote", "proposal", strconv.FormatUint(g.proposal, 10), "yes"); err != nil {
			return "", err
		}
		// the applicant's record reaches Tally by a RelayerStatus: until then a vote is refused; after the vote that
		// makes the rule hold, Tally takes no more
		err := e.Wait(ctx, 8*time.Minute, "Tally to take a vote for the application", func() (bool, error) {
			a, ok, err := e.Ten.Tally.Application(ctx, g.applicant)
			if err != nil {
				return false, err
			}
			if decided = ok && a.Decided != 0; decided {
				return true, nil
			}
			_, err = e.Ctl(ctx, i, "vote", "application", strconv.FormatUint(g.applicant, 10), "yes")
			if err == nil {
				voted++
			}
			return err == nil, err
		})
		if err != nil {
			return "", err
		}
	}
	if !decided {
		a, _, err := e.Ten.Tally.Application(ctx, g.applicant)
		if err != nil {
			return "", err
		}
		decided = a.Decided != 0
	}
	if !decided {
		return "", fmt.Errorf("application %d is not decided after %d yes votes", g.applicant, voted)
	}
	return fmt.Sprintf("proposal %d voted by the founders; application %d passed with %d of them", g.proposal,
		g.applicant, voted), nil
}

// execute has the passed proposal executed: its decision and the vote's outcome are then certified and applied.
func (g *governance) execute(ctx context.Context, e *harness.Env) (string, error) {
	err := e.Wait(ctx, 8*time.Minute, "the proposal to be passed", func() (bool, error) {
		p, _, err := e.Ten.Gov.Proposal(ctx, g.proposal)
		if err != nil {
			return false, err
		}
		return p.Status == "passed" || p.Status == "executed", fmt.Errorf("it is %s", p.Status)
	})
	if err != nil {
		return "", err
	}
	if p, _, err := e.Ten.Gov.Proposal(ctx, g.proposal); err != nil || p.Status != "executed" {
		if _, err := e.Ctl(ctx, 0, "execute", strconv.FormatUint(g.proposal, 10)); err != nil {
			return "", err
		}
	}
	if err := waitApplied(ctx, e, 8*time.Minute, cert.Decision, cert.VoteOutcome); err != nil {
		return "", err
	}
	return fmt.Sprintf("proposal %d passed and applied; the outcome of application %d applied", g.proposal,
		g.applicant), nil
}

// falseClaim has relayer i sign a false claim: the others prove it, and it is slashed.
func falseClaim(ctx context.Context, e *harness.Env, i int) (string, error) {
	if err := e.StopRelayer(i); err != nil {
		return "", err
	}
	if err := e.StartRelayer(i, "false-claim", ""); err != nil {
		return "", err
	}
	err := e.Wait(ctx, 10*time.Minute, "the false signer to be slashed", func() (bool, error) {
		b, ok, err := e.Ten.Bonds.Bond(ctx, e.NodeWallet(i))
		return ok && b.SlashID >= 0, err
	})
	if err != nil {
		return "", err
	}
	if err := waitApplied(ctx, e, 8*time.Minute, cert.FalseClaim, cert.Slashed); err != nil {
		return "", err
	}
	// a slashed relayer signs nothing more that counts
	if err := e.StopRelayer(i); err != nil {
		return "", err
	}
	return fmt.Sprintf("relayer %d's false claim proven: FalseClaim and Slashed applied", i+1), nil
}

// leave has relayer i leave the set; its bond is cleared later.
func leave(ctx context.Context, e *harness.Env, i int) (string, error) {
	if out, err := e.CtlSigned(ctx, i, "leave"); err != nil {
		return "", fmt.Errorf("leave: %s: %w", out, err)
	}
	err := e.Wait(ctx, 8*time.Minute, "Bonds to take the leave", func() (bool, error) {
		b, ok, err := e.Ten.Bonds.Bond(ctx, e.NodeWallet(i))
		return ok && b.ExitNonce >= 0, err
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("relayer %d left", i+1), nil
}

// epoch lives the epoch it starts in, the genesis' own, to its end and past the 2 days after which Rewards closes it
// with what arrived, a day at a jump: the members attest once a day, and a suite has an hour. Tally's participation is
// not signed here (it takes the digests of every hour of the epoch); Attest's and Mint's are.
func epoch(ctx context.Context, e *harness.Env) (string, error) {
	const epochMs, dayMs = 7 * 86_400_000, 86_400_000
	at := func() int64 { return e.Now().UnixMilli() - e.T0Ms }
	ep := at() / epochMs
	end := (ep + 1) * epochMs
	// live jumps to target, or a day ahead if that is nearer, and logs what Rewards holds of the epoch
	live := func(target int64) error {
		// Attest charges two things for every day it is called on: the conditions, which a relayer reads in the day's
		// first hour only, and yesterday's report, which it tries at midnight, before the day is over at a deep block,
		// and again an hour later. So each jump stops at the next of those two moments
		now := e.Now().UnixMilli()
		day, stop := now/dayMs*dayMs, int64(0)
		for _, s := range []int64{day + 5*60_000, day + 70*60_000, day + dayMs + 5*60_000} {
			if s > now {
				stop = s
				break
			}
		}
		step := time.Duration(min(stop-e.T0Ms, target)-at()) * time.Millisecond
		if err := e.Live(ctx, step, step, 0); err != nil {
			return err
		}
		a, err := e.Ten.Rewards.Accounting(ctx, uint64(ep))
		e.Logf("hour %d of epoch %d: accounting %+v %v", (at()-ep*epochMs)/3_600_000, ep, a, err)
		// what each source holds of the members, done:expected, which decides who Rewards pays
		for name, read := range map[string]func(context.Context, uint64) (string, error){
			"Attest": e.Ten.Attest.Participation, "Mint": e.Ten.Mint.Participation, "Tally": e.Ten.Tally.Participation,
		} {
			if text, err := read(ctx, uint64(ep)); err != nil || text != "" {
				e.Logf("participation of %s: %s %v", name, text, err)
			}
		}
		return nil
	}
	upTo := func(target int64) error {
		for at() < target {
			if err := live(target); err != nil {
				return err
			}
		}
		return nil
	}
	// past the end; then to the next day, whose first call of Attest closes its source: the members have to certify and
	// relay the participation before the 2 days are over, which is waited for, and then the payout
	for _, target := range []int64{end + 60_000, end + dayMs + 3_600_000} {
		if err := upTo(target); err != nil {
			return "", err
		}
	}
	if err := waitApplied(ctx, e, 12*time.Minute, cert.Participation); err != nil {
		return "", err
	}
	if err := upTo(end + 2*dayMs + 3_600_000); err != nil {
		return "", err
	}
	if err := waitApplied(ctx, e, 15*time.Minute, cert.Participation, cert.Payees, cert.Payout); err != nil {
		return "", err
	}
	a, err := e.Ten.Rewards.Accounting(ctx, uint64(ep))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("epoch %d lived: %+v", ep, a), nil
}

// payoutFlows is one lived epoch and its payout, on a genesis and one minted deposit.
func payoutFlows(e *harness.Env) []Scenario {
	list := smoke(e)
	var out []Scenario
	for _, name := range []string{"genesis", "deposit-and-conversion"} {
		out = append(out, list[slices.IndexFunc(list, func(s Scenario) bool { return s.Name == name })])
	}
	return append(out, Scenario{"epoch", func(ctx context.Context) (string, error) { return epoch(ctx, e) }})
}

// timedReadsPerDay is the relayers' budget, the default of their configuration.
const timedReadsPerDay = 500

// books wants what the suite leaves behind to agree: the nine copies at Registry's set, the csUSDC in circulation and
// the users' USDC in the vault, both ends of every channel as each running relayer reads them, and their timed reads
// within budget. The relayer that was stopped is left out.
func books(ctx context.Context, e *harness.Env, stopped int) (string, error) {
	var nonce uint64
	var supply units.CsUSDC
	err := e.Wait(ctx, 8*time.Minute, "the copies and the vault to agree", func() (bool, error) {
		set, _, err := e.Ten.Registry.SignerSetRecord(ctx, -1)
		if err != nil {
			return false, err
		}
		nonce = set.Nonce
		for _, t := range cert.Targets(cert.Fact{Type: cert.SignerSet}) {
			c, err := e.Ten.Target(t).CopySet(ctx, -1)
			if err != nil || c.Nonce != nonce {
				return false, fmt.Errorf("%s holds set %d, Registry %d: %v", t, c.Nonce, nonce, err)
			}
		}
		if supply, err = e.Ten.Token.TotalSupply(ctx); err != nil {
			return false, err
		}
		held, err := e.VaultUserUsdc(ctx)
		if err != nil {
			return false, err
		}
		return held.IsUint64() && held.Uint64() == uint64(supply),
			fmt.Errorf("%s csUSDC in circulation, %s units for users in the vault", supply, held)
	})
	if err != nil {
		return "", err
	}
	channels := 0
	for i := range e.Relayers {
		if i == stopped {
			continue
		}
		var err error
		if channels, err = aligned(ctx, e, i); err != nil {
			return "", err
		}
		out, err := e.Ctl(ctx, i, "status")
		if err != nil {
			return "", err
		}
		var status control.Status
		if err := json.Unmarshal(out, &status); err != nil {
			return "", fmt.Errorf("%w: %s", err, out)
		}
		if status.TimedReads > timedReadsPerDay {
			return "", fmt.Errorf("relayer %d made %d timed reads today, more than %d", i+1, status.TimedReads,
				timedReadsPerDay)
		}
	}
	return fmt.Sprintf("set %d on the nine copies; %s csUSDC, held for users; %d channel ends aligned on every "+
		"running relayer; timed reads within %d", nonce, supply, channels, timedReadsPerDay), nil
}

// aligned waits until relayer i sees nothing missing on any channel and the accumulators equal where the counters are,
// and returns how many ends there are. A counter behind is not a failure: a record that a later one replaced (a
// relayer's earlier status) is never delivered, so its target counts fewer.
func aligned(ctx context.Context, e *harness.Env, i int) (channels int, err error) {
	err = e.Wait(ctx, 8*time.Minute, fmt.Sprintf("relayer %d to see every channel aligned", i+1), func() (bool, error) {
		out, err := e.Ctl(ctx, i, "alignment")
		if err != nil {
			return false, err
		}
		var list []loops.Alignment
		if err := json.Unmarshal(out, &list); err != nil {
			return false, fmt.Errorf("%w: %s", err, out)
		}
		for _, a := range list {
			if len(a.Missing) > 0 || a.AccMatch != nil && !*a.AccMatch {
				row, _ := json.Marshal(a)
				return false, fmt.Errorf("%s", row)
			}
		}
		channels = len(list)
		return channels > 0, nil
	})
	return channels, err
}

// certDone is a contract's getCertDone.
type certDone func(ctx context.Context, target cert.Target, t cert.Type, key string) (string, error)

// appliedOf counts, by type, the published certificates that one of their targets has applied.
func appliedOf(ctx context.Context, published map[cert.Type]map[string]cert.Fact, done certDone) (map[cert.Type]int,
	error) {
	n := map[cert.Type]int{}
	for t, facts := range published {
		for key, fact := range facts {
			if t == cert.Genesis {
				continue
			}
			// only the targets of the type: the others refuse its name
			for _, target := range cert.Targets(fact) {
				state, err := done(ctx, target, t, key)
				if err != nil {
					return nil, fmt.Errorf("getCertDone %s %s on %s: %w", t.Name(), key, target, err)
				}
				if state != "none" {
					n[t]++
					break
				}
			}
		}
	}
	return n, nil
}

// applied counts the certificates of each published type that a contract has applied.
func applied(ctx context.Context, e *harness.Env) (map[cert.Type]int, map[cert.Type]map[string]cert.Fact, error) {
	published, err := e.Published()
	if err != nil {
		return nil, nil, err
	}
	n, err := appliedOf(ctx, published, func(ctx context.Context, target cert.Target, t cert.Type, key string) (string,
		error) {
		cd, err := e.Ten.Target(target).CertDone(ctx, t, key)
		return cd.State, err
	})
	if err != nil {
		return nil, nil, err
	}
	if _, ok, err := e.Ten.Registry.Genesis(ctx); err != nil {
		return nil, nil, err
	} else if ok {
		n[cert.Genesis]++
	}
	return n, published, nil
}

// waitApplied waits until each of types has an applied certificate.
func waitApplied(ctx context.Context, e *harness.Env, timeout time.Duration, types ...cert.Type) error {
	return e.Wait(ctx, timeout, fmt.Sprintf("applied certificates of %v", names(types)), func() (bool, error) {
		n, published, err := applied(ctx, e)
		if err != nil {
			return false, err
		}
		for _, t := range types {
			if n[t] == 0 {
				return false, fmt.Errorf("no %s applied (%d published)", t.Name(), len(published[t]))
			}
		}
		return true, nil
	})
}

func names(types []cert.Type) (out []string) {
	for _, t := range types {
		out = append(out, t.Name())
	}
	return out
}

// proposalOf waits for Gov's newest proposal of kind and key: ctl does not print the id of the one it made.
func proposalOf(ctx context.Context, e *harness.Env, kind, key string) (uint64, error) {
	var id uint64
	err := e.Wait(ctx, 4*time.Minute, "the proposal to be in Gov", func() (bool, error) {
		for next := uint64(0); next < 16; next++ {
			p, ok, err := e.Ten.Gov.Proposal(ctx, next)
			if err != nil {
				return false, err
			}
			if ok && p.Kind == kind && p.Key == key {
				id = next
				return true, nil
			}
		}
		return false, fmt.Errorf("no %s proposal for %s", kind, key)
	})
	return id, err
}

// types wants every certificate type applied: read with getCertDone on the contracts, for the keys the relayers
// published.
func types(ctx context.Context, e *harness.Env) (string, error) {
	n, published, err := applied(ctx, e)
	if err != nil {
		return "", err
	}
	var seen, missing []string
	for t := cert.SignerSet; t <= cert.MintOrder; t++ {
		if n[t] == 0 {
			missing = append(missing, fmt.Sprintf("%s (%d published)", t.Name(), len(published[t])))
		} else {
			seen = append(seen, fmt.Sprintf("%s=%d", t.Name(), n[t]))
		}
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("no applied certificate of %s; applied: %s", strings.Join(missing, ", "),
			strings.Join(seen, " "))
	}
	return "all applied: " + strings.Join(seen, " "), nil
}
