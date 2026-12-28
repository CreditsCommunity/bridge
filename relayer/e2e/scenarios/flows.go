// The flows suites (plan Task 39): what the smoke does, then the steps of spec 16.1 that need the real contracts, in
// suites of their own bridges. votes, epoch, release and faults-chain together apply every certificate type (types.go).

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
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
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

// votesFlows is what takes two days and the votes: the applications and proposals, a decision, a relayer leaving, a
// false claim. It stands on a user's deposit, withdrawal and buy.
func votesFlows(e *harness.Env) []Scenario {
	g := &governance{}
	return append(userPath(e, "genesis", "deposit-and-conversion", "withdrawal"),
		Scenario{"two-days", func(ctx context.Context) (string, error) { return twoDays(ctx, e) }},
		Scenario{"proposal-and-application", func(ctx context.Context) (string, error) { return g.votes(ctx, e) }},
		Scenario{"decision-and-outcome", func(ctx context.Context) (string, error) { return g.execute(ctx, e) }},
		Scenario{"leave", func(ctx context.Context) (string, error) { return leave(ctx, e, len(e.Relayers)-1) }},
		Scenario{"false-claim", func(ctx context.Context) (string, error) {
			return falseClaim(ctx, e, len(e.Relayers)-2, 10*time.Minute)
		}},
		Scenario{"books", func(ctx context.Context) (string, error) { return books(ctx, e, len(e.Relayers)-2) }},
		Scenario{"certificate-types", func(ctx context.Context) (string, error) { return types(ctx, e, "votes") }},
	)
}

// releaseFlows is a member leaving and getting its bond back, which takes the 30 days after its exit.
func releaseFlows(e *harness.Env) []Scenario {
	// e is nil while the list is only asked for (relayer-e2e checks the suite's name so)
	i := func() int { return len(e.Relayers) - 1 }
	// the bond as the member had it before it left
	var had units.CS
	return []Scenario{
		named(smoke(e), "genesis"),
		{"leave", func(ctx context.Context) (string, error) {
			b, _, err := e.Ten.Bonds.Bond(ctx, e.NodeWallet(i()))
			if err != nil {
				return "", err
			}
			had = b.BondCS
			return leave(ctx, e, i())
		}},
		{"bond-release", func(ctx context.Context) (string, error) { return bondRelease(ctx, e, i(), had) }},
		{"certificate-types", func(ctx context.Context) (string, error) { return types(ctx, e, "release") }},
	}
}

// named is the scenario of list with that name.
func named(list []Scenario, name string) Scenario {
	return list[slices.IndexFunc(list, func(s Scenario) bool { return s.Name == name })]
}

// nextStop is the offset from t0 of the next moment a day has something to do: Attest charges two things for every day
// it is called on, the conditions, which a relayer reads in the day's first hour only, and yesterday's report, which it
// tries at midnight, before the day is over at a deep block, and again an hour later.
func nextStop(e *harness.Env) int64 {
	const dayMs = 86_400_000
	now := e.Now().UnixMilli()
	day := now / dayMs * dayMs
	for _, s := range []int64{day + 5*60_000, day + 70*60_000} {
		if s > now {
			return s - e.T0Ms
		}
	}
	return day + dayMs + 5*60_000 - e.T0Ms
}

// jumpTo jumps to the offset from t0, at once, and waits for the relayers' cycles.
func jumpTo(ctx context.Context, e *harness.Env, offset int64) error {
	d := time.Duration(offset-(e.Now().UnixMilli()-e.T0Ms)) * time.Millisecond
	return e.Live(ctx, d, d, 0)
}

// twoDays lives to the second midnight: the day of the genesis ends with its trades, so its band is certified, and the
// next one with its conditions.
func twoDays(ctx context.Context, e *harness.Env) (string, error) {
	const dayMs = 86_400_000
	first := (e.Now().UnixMilli()/dayMs+1)*dayMs + 5*60_000 - e.T0Ms
	for _, stop := range []int64{first, first + 65*60_000, first + dayMs} {
		if err := jumpTo(ctx, e, stop); err != nil {
			return "", err
		}
		if stop == first {
			if err := conditionsRead(ctx, e, uint64(e.Now().UnixMilli()/dayMs), 5*time.Minute); err != nil {
				return "", err
			}
		}
	}
	if err := waitApplied(ctx, e, 10*time.Minute, cert.ConditionsDay, cert.BandDay); err != nil {
		return "", err
	}
	return "two midnights lived: a day's conditions and a day's band applied", nil
}

// conditionsRead waits until every relayer has attested the conditions of day (sentBy). They are read in the first hour
// of the day only: the clock must not leave it before.
func conditionsRead(ctx context.Context, e *harness.Env, day uint64, within time.Duration) error {
	return sentBy(ctx, e, within, fmt.Sprintf("the conditions of day %d to be attested", day), e.Contracts.Attest, "attest",
		day, func(r credits.ContractTx) bool {
			return len(r.Params) > 1 && r.Params[1].VString != nil && *r.Params[1].VString == "conditions"
		})
}

// dayDone is conditionsRead and the wait for every relayer's report of the day before, the other duty of a day that
// Attest charges: a relayer reports yesterday, and an older day only while nobody's report of it was accepted.
func dayDone(ctx context.Context, e *harness.Env, day uint64, within time.Duration) error {
	if err := conditionsRead(ctx, e, day, within); err != nil {
		return err
	}
	return sentBy(ctx, e, within, fmt.Sprintf("the reports of day %d to be sent", day-1), e.Contracts.Attest, "attest",
		day-1, func(r credits.ContractTx) bool {
			return len(r.Params) > 1 && r.Params[1].VString != nil && *r.Params[1].VString == "participation"
		})
}

// digestsSent waits until every relayer has sent its digest of hour (sentBy). Tally takes one until the next hour ends.
func digestsSent(ctx context.Context, e *harness.Env, hour uint64, within time.Duration) error {
	return sentBy(ctx, e, within, fmt.Sprintf("the digests of hour %d to be sent", hour), e.Contracts.Tally, "submitDigest",
		hour, func(credits.ContractTx) bool { return true })
}

// sentBy waits until contract has taken a call of method for period from every relayer, at most within; without a
// majority of them it is an error. What a relayer sends once a period is made in the slow loop, and the cycles that
// Live waits for are those of the guard.
func sentBy(ctx context.Context, e *harness.Env, within time.Duration, what, contract, method string, period uint64,
	is func(credits.ContractTx) bool) error {
	var by map[[32]byte]bool
	err := e.Wait(ctx, within, what, func() (bool, error) {
		rows, err := contractRows(ctx, e, contract)
		if err != nil {
			return false, err
		}
		by = map[[32]byte]bool{}
		for _, r := range rows {
			if r.Method == method && r.Succeeded() && len(r.Params) > 0 && r.Params[0].VLong != nil &&
				*r.Params[0].VLong == int64(period) && is(r) {
				by[r.Source] = true
			}
		}
		return len(by) >= len(e.Relayers), fmt.Errorf("%d of %d relayers", len(by), len(e.Relayers))
	})
	if err != nil && ctx.Err() == nil && len(by) > len(e.Relayers)/2 {
		e.Logf("going on: %v", err)
		return nil
	}
	return err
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
// A prover reads 64 claim files a minute of all peers together: with many withdrawals it needs longer than within.
func falseClaim(ctx context.Context, e *harness.Env, i int, within time.Duration) (string, error) {
	if err := e.StopRelayer(i); err != nil {
		return "", err
	}
	if err := e.StartRelayer(i, "false-claim", ""); err != nil {
		return "", err
	}
	// nobody submits the claim, and a member's claim index is read once a clock hour: the faulted relayer is given two
	// cycles to sign and serve it, then the clock moves an hour
	for _, d := range []time.Duration{time.Second, time.Hour} {
		if err := e.Live(ctx, d, d, 0); err != nil {
			return "", err
		}
	}
	err := e.Wait(ctx, within, "the false signer to be slashed", func() (bool, error) {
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
	return fmt.Sprintf("relayer %d's false claim, which nobody submitted, proven at the next hourly read: FalseClaim and "+
		"Slashed applied", i+1), nil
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

// epoch lives epoch 1 to its end and past the 2 days after which Rewards closes it with what arrived, and wants it
// paid. The genesis' own epoch has no CS in its pot: the buyback's budget is set at an epoch's roll from the fees held
// by then. So it is jumped over, and a deposit at the start of epoch 1 brings a mint and the pot's first slice. Tally's
// participation is not signed here (it takes the digests of every hour of the epoch); Attest's and Mint's are.
func epoch(ctx context.Context, e *harness.Env) (string, error) {
	const epochMs, dayMs, ep = 7 * 86_400_000, 86_400_000, 1
	const start, end = ep * epochMs, (ep + 1) * epochMs
	at := func() int64 { return e.Now().UnixMilli() - e.T0Ms }
	// the midnight before the epoch starts, so that every day of it that Attest charges is lived
	before := (e.T0Ms+start)/dayMs*dayMs + 5*60_000 - e.T0Ms
	if at() >= before {
		return "", fmt.Errorf("the suite is %d hours into epoch 0, too late to live epoch %d", at()/3_600_000, ep)
	}
	if err := jumpTo(ctx, e, before); err != nil {
		return "", err
	}
	if err := dayDone(ctx, e, uint64(e.Now().UnixMilli()/dayMs), 12*time.Minute); err != nil {
		return "", err
	}
	var sources uint8
	// upTo jumps to target, stopping where a day has something to do, and logs what Rewards holds of the epoch
	upTo := func(target int64) error {
		for at() < target {
			// one executor for the epoch's two weeks answers so slowly at its end that no relayer has a verdict
			if _, err := e.FreshExecutor(ctx); err != nil {
				return err
			}
			if err := jumpTo(ctx, e, min(nextStop(e), target)); err != nil {
				return err
			}
			// a member is paid only with 80 % of its duties done, and these are among them
			if now := e.Now().UnixMilli(); now%dayMs >= 5*60_000 && now%dayMs < 45*60_000 {
				if err := dayDone(ctx, e, uint64(now/dayMs), 12*time.Minute); err != nil {
					return err
				}
			}
			a, err := e.Ten.Rewards.Accounting(ctx, ep)
			e.Logf("hour %d of epoch %d: accounting %+v %v", (at()-start)/3_600_000, ep, a, err)
			sources |= a.Sources
			// what each source holds of the members, done:expected, which decides who Rewards pays
			for name, read := range map[string]func(context.Context, uint64) (string, error){
				"Attest": e.Ten.Attest.Participation, "Mint": e.Ten.Mint.Participation,
				"Tally": e.Ten.Tally.Participation,
			} {
				if text, err := read(ctx, ep); err != nil || text != "" {
					e.Logf("participation of %s: %s %v", name, text, err)
				}
			}
		}
		return nil
	}
	if err := upTo(start + 60_000); err != nil {
		return "", err
	}
	// what is left of the genesis' ask is at its price, and the band has left it behind: after 3 days without a trade of
	// 100 CS the reference falls 5 % a day, and from the seventh day the ceiling is below that price, so no slice buys. A
	// seller asks again at the reference, where the conversion below trades too and holds it
	market, err := e.Ten.Exchange.Market(ctx)
	if err != nil {
		return "", err
	}
	seller := harness.TestWallet("seller")
	if err := e.Credits.Transfer(ctx, e.Master, seller.Public(), 600*cs); err != nil {
		return "", err
	}
	if err := e.Ask(ctx, seller, 500*cs, market.Ref.String()); err != nil {
		return "", err
	}
	user := harness.TestWallet("user")
	id, err := e.DepositUSDC(ctx, harness.TestUser("depositor"), deposit, user.Public(), 30_000)
	if err != nil {
		return "", err
	}
	if err := e.WaitMinted(ctx, id); err != nil {
		return "", err
	}
	// past the end; then to the next day, whose first call of Attest closes its source: the members have to certify and
	// relay the participation before the 2 days are over, which is waited for, and then the payout
	for _, target := range []int64{end + 60_000, end + dayMs + 3_600_000} {
		if err := upTo(target); err != nil {
			return "", err
		}
	}
	// seen now, while the epoch is open: the clock stands for the two days Rewards keeps it so
	if err := seeOpen(func(t cert.Type) error { return waitEpoch(ctx, e, 12*time.Minute, t, ep) }); err != nil {
		return "", err
	}
	// one source's Participation applied is not yet the other's
	if err := e.Wait(ctx, 12*time.Minute, "Rewards to have Attest's and Mint's participation", func() (bool, error) {
		a, err := e.Ten.Rewards.Accounting(ctx, ep)
		if err != nil {
			return false, err
		}
		sources |= a.Sources
		return sources&attestAndMint == attestAndMint, fmt.Errorf("the accounting is %+v", a)
	}); err != nil {
		return "", err
	}
	stayed, held, err := members(ctx, e)
	if err != nil {
		return "", err
	}
	if err := upTo(end + 2*dayMs + 3_600_000); err != nil {
		return "", err
	}
	if err := waitEpoch(ctx, e, 15*time.Minute, cert.Payout, ep); err != nil {
		return "", err
	}
	a, err := e.Ten.Rewards.Accounting(ctx, ep)
	if err != nil {
		return "", err
	}
	pot, err := e.Ten.Exchange.Pot(ctx, ep)
	if err != nil {
		return "", err
	}
	if err := paidOut(a, sources, pot, len(stayed)); err != nil {
		return "", err
	}
	// what was credited is a claim, or with the wallet once a relayer delivered it
	err = e.Wait(ctx, 8*time.Minute, "every member that stayed to have more CS", func() (bool, error) {
		_, now, err := members(ctx, e)
		if err != nil {
			return false, err
		}
		for _, i := range stayed {
			if now[i] <= held[i] {
				return false, fmt.Errorf("relayer %d's return wallet holds and claims %s CS, as before", i+1, now[i])
			}
		}
		return true, nil
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("epoch %d paid: %d members eligible, sources %d, %s CS of a pot of %s", ep, a.Eligible, sources,
		pot.Paid, pot.Pot), nil
}

// members are the founders that have not left, and per founder what its return wallet holds and can claim.
func members(ctx context.Context, e *harness.Env) (stayed []int, cs map[int]units.CS, err error) {
	cs = map[int]units.CS{}
	for i := range e.Relayers {
		b, ok, err := e.Ten.Bonds.Bond(ctx, e.NodeWallet(i))
		if err != nil || !ok {
			return nil, nil, fmt.Errorf("Bonds holds no bond of relayer %d: %v", i+1, err)
		}
		if b.ExitNonce >= 0 || b.SlashID >= 0 {
			continue
		}
		held, err := e.Credits.Node.Balance(ctx, b.CsReturn)
		if err != nil {
			return nil, nil, err
		}
		claim, err := e.Ten.Exchange.CsClaimable(ctx, b.CsReturn)
		if err != nil {
			return nil, nil, err
		}
		stayed, cs[i] = append(stayed, i), held+claim
	}
	return stayed, cs, nil
}

// seeOpen waits for the certificates of an epoch that Rewards answers applied for only until it closes (late after).
func seeOpen(wait func(cert.Type) error) error {
	for _, t := range []cert.Type{cert.Participation, cert.Payees} {
		if err := wait(t); err != nil {
			return err
		}
	}
	return nil
}

// attestAndMint are the bits of those sources in Rewards' accounting.
const attestAndMint = 1 | 2

// paidOut is why an epoch's accounting and pot are not those of a payout to the stayed members: all of them eligible,
// Attest and Mint among the sources seen, and the pot credited but for the floors of the shares.
func paidOut(a contracts.Accounting, sources uint8, pot contracts.Pot, stayed int) error {
	// 10^9/eligible leaves at most eligible parts in 10^9, and each of the at most 64 lines of a part one unit
	rounding := pot.Pot/1_000_000_000*units.CS(a.Eligible) + units.CS(a.Eligible) + 64
	switch {
	case !a.Closed || a.Eligible != uint64(stayed):
		return fmt.Errorf("the accounting is %+v, %d members stayed", a, stayed)
	case sources&attestAndMint != attestAndMint:
		return fmt.Errorf("Rewards had the sources %d, not Attest's and Mint's", sources)
	case pot.Pot <= 0:
		return fmt.Errorf("the pot of the epoch is empty: %+v", pot)
	case pot.Paid > pot.Pot || pot.Pot-pot.Paid > rounding:
		return fmt.Errorf("paid %s CS of a pot of %s", pot.Paid, pot.Pot)
	}
	return nil
}

// waitEpoch waits until every published certificate of t for the epoch is applied, at least one.
func waitEpoch(ctx context.Context, e *harness.Env, timeout time.Duration, t cert.Type, ep uint64) error {
	return e.Wait(ctx, timeout, fmt.Sprintf("the %s of epoch %d to be applied", t.Name(), ep), func() (bool, error) {
		published, err := e.Published()
		if err != nil {
			return false, err
		}
		of := map[string]cert.Fact{}
		for key, f := range published[t] {
			if strings.HasPrefix(key, strconv.FormatUint(ep, 10)+":") {
				of[key] = f
			}
		}
		n, err := appliedOf(ctx, map[cert.Type]map[string]cert.Fact{t: of}, certDoneOf(e))
		if err != nil {
			return false, err
		}
		return len(of) > 0 && n[t] == len(of), fmt.Errorf("%d of %d applied", n[t], len(of))
	})
}

// epochFlows is one lived epoch and its payout, on a genesis and one minted deposit.
func epochFlows(e *harness.Env) []Scenario {
	list := smoke(e)
	return []Scenario{named(list, "genesis"), named(list, "deposit-and-conversion"),
		{"epoch", func(ctx context.Context) (string, error) { return epoch(ctx, e) }},
		{"certificate-types", func(ctx context.Context) (string, error) { return types(ctx, e, "epoch") }},
	}
}

// bondRelease lives the 30 days after relayer i's exit, has its BondClear applied and takes the bond back: all of it to
// its return wallet, the call's fee being the node wallet's.
func bondRelease(ctx context.Context, e *harness.Env, i int, had units.CS) (string, error) {
	node := e.NodeWallet(i)
	bond := func() (contracts.Bond, error) {
		b, ok, err := e.Ten.Bonds.Bond(ctx, node)
		if err == nil && !ok {
			err = fmt.Errorf("Bonds holds no bond of relayer %d", i+1)
		}
		return b, err
	}
	// every relayer pauses for a set that is hours behind: the clock moves only once the vault and the copies hold the
	// one without this member
	if err := waitSetWithout(ctx, e, node); err != nil {
		return "", err
	}
	// Bonds learns that the vault holds the set without it from a vault view, one an hour: the clock is moved past the
	// next ones
	if err := e.Live(ctx, 2*time.Hour, time.Hour, 0); err != nil {
		return "", err
	}
	err := e.Wait(ctx, 8*time.Minute, "the vault to be seen without its key", func() (bool, error) {
		b, err := bond()
		return b.RemovedFromVaultAt > 0, err
	})
	if err != nil {
		return "", err
	}
	// a pause adds its length to the date and nothing lifts one here
	if err := unpaused(ctx, e); err != nil {
		return "", err
	}
	b, err := bond()
	if err != nil {
		return "", err
	}
	// one jump, to when Bonds' record makes it due: nothing of the 30 days is needed
	due := clearDue(b)
	if err := jumpTo(ctx, e, due+5*60_000-e.T0Ms); err != nil {
		return "", err
	}
	// a relayer looks at a leaving bond once an hour of chain time: what it was not ready for at its first look it sees
	// again only after the clock has moved an hour
	for look := 1; ; look++ {
		err = e.Wait(ctx, 5*time.Minute, "the BondClear to be applied", func() (bool, error) {
			b, err = bond()
			return b.ClearedExitNonce == b.ExitNonce, err
		})
		if err == nil || look == 4 || ctx.Err() != nil {
			break
		}
		if jumpErr := e.Live(ctx, 61*time.Minute, 61*time.Minute, 0); jumpErr != nil {
			return "", jumpErr
		}
	}
	if err != nil {
		err = fmt.Errorf("%w: due at %s, the clock at %s", err, time.UnixMilli(due).UTC(), e.Now().UTC())
		return "", err
	}
	if err := waitApplied(ctx, e, 8*time.Minute, cert.BondClear); err != nil {
		return "", err
	}
	params, err := e.Ten.Bonds.Params(ctx)
	if err != nil {
		return "", err
	}
	amount, err := units.ParseCS(params["bondAmount"])
	if err != nil {
		return "", err
	}
	if err := wholeBond(had, b.BondCS, amount); err != nil {
		return "", err
	}
	before, err := e.Credits.Node.Balance(ctx, b.CsReturn)
	if err != nil {
		return "", err
	}
	if out, err := e.Ctl(ctx, i, "withdraw-bond"); err != nil {
		return "", fmt.Errorf("withdraw-bond: %s: %w", out, err)
	}
	err = e.Wait(ctx, 8*time.Minute, "the bond on the return wallet", func() (bool, error) {
		after, err := e.Credits.Node.Balance(ctx, b.CsReturn)
		if err != nil {
			return false, err
		}
		return after-before == b.BondCS, fmt.Errorf("it gained %s CS of %s", after-before, b.BondCS)
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("relayer %d's BondClear applied 30 days after its exit; withdraw-bond returned %s CS, to the "+
		"unit, to its return wallet", i+1, b.BondCS), nil
}

// wholeBond is why the bond held at BondClear is not the whole one: had is what the member had before it left, which is
// Bonds' bondAmount.
func wholeBond(had, held, amount units.CS) error {
	if had != amount || held != had {
		return fmt.Errorf("the member had a bond of %s CS before it left and Bonds holds %s; bondAmount is %s", had,
			held, amount)
	}
	return nil
}

// waitSetWithout waits until Registry's newest set is without node and the vault and every copy hold it.
func waitSetWithout(ctx context.Context, e *harness.Env, node [32]byte) error {
	return e.Wait(ctx, 8*time.Minute, "the vault and the copies to hold the set without it", func() (bool, error) {
		set, _, err := e.Ten.Registry.SignerSetRecord(ctx, -1)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(set.Members, func(m cert.Member) bool { return m.NodeWallet == node }) {
			return false, fmt.Errorf("Registry's set %d still holds it", set.Nonce)
		}
		copies := map[cert.Target]uint64{}
		for _, t := range cert.Targets(cert.Fact{Type: cert.SignerSet}) {
			c, err := e.Ten.Target(t).CopySet(ctx, -1)
			if err != nil {
				return false, err
			}
			copies[t] = c.Nonce
		}
		vault, err := e.VaultNonce(ctx)
		if err != nil {
			return false, err
		}
		err = setHeld(set.Nonce, vault, copies)
		return err == nil, err
	})
}

// setHeld is why the vault or a copy does not hold the set of nonce.
func setHeld(nonce, vault uint64, copies map[cert.Target]uint64) error {
	if vault < nonce {
		return fmt.Errorf("the vault holds set %d, not %d", vault, nonce)
	}
	for t, held := range copies {
		if held < nonce {
			return fmt.Errorf("%s holds set %d, not %d", t, held, nonce)
		}
	}
	return nil
}

// clearDue is when Bonds' record makes the BondClear of an exit due, no pause counted: 30 days after the later of the
// exit and the removal from the vault, on a whole hour (spec, Decision 28).
func clearDue(b contracts.Bond) int64 {
	const hourMs, delayMs = 3_600_000, 30 * 86_400_000
	return (max(b.ExitAtMs, b.RemovedFromVaultAt) + delayMs + hourMs - 1) / hourMs * hourMs
}

// unpaused is why Token or the vault is paused.
func unpaused(ctx context.Context, e *harness.Env) error {
	p, err := e.Ten.Token.Pause(ctx)
	if err != nil {
		return err
	}
	vault, err := e.VaultPaused(ctx)
	if err != nil {
		return err
	}
	if p.Kind != 0 || vault {
		return fmt.Errorf("something paused: Token at level %d, the vault %v", p.Kind, vault)
	}
	return nil
}

// books wants what the suite leaves behind to agree: the nine copies at Registry's set, the csUSDC in circulation and
// the users' USDC in the vault, and both ends of every channel as each running relayer reads them. The relayer that was
// stopped is left out.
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
	}
	return fmt.Sprintf("set %d on the nine copies; %s csUSDC, held for users; %d channel ends aligned on every "+
		"running relayer", nonce, supply, channels), nil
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
				if state == "applied" {
					n[t]++
					break
				}
			}
		}
	}
	return n, nil
}

// certDoneOf is getCertDone on the contracts of e, with what was already seen applied.
func certDoneOf(e *harness.Env) certDone {
	if e.SeenApplied == nil {
		e.SeenApplied = map[string]bool{}
	}
	return remembered(e.SeenApplied, func(ctx context.Context, target cert.Target, t cert.Type, key string) (string, error) {
		cd, err := e.Ten.Target(target).CertDone(ctx, t, key)
		return cd.State, err
	})
}

// remembered is done, answering applied for what seen says it has answered applied before: a contract may forget it
// (Bonds does a BondClear once the bond is withdrawn).
func remembered(seen map[string]bool, done certDone) certDone {
	return func(ctx context.Context, target cert.Target, t cert.Type, key string) (string, error) {
		at := target.String() + " " + t.Name() + " " + key
		if seen[at] {
			return "applied", nil
		}
		state, err := done(ctx, target, t, key)
		if err == nil && state == "applied" {
			seen[at] = true
		}
		return state, err
	}
}

// applied counts the certificates of each published type that a contract has applied.
func applied(ctx context.Context, e *harness.Env) (map[cert.Type]int, map[cert.Type]map[string]cert.Fact, error) {
	published, err := e.Published()
	if err != nil {
		return nil, nil, err
	}
	n, err := appliedOf(ctx, published, certDoneOf(e))
	if err != nil {
		return nil, nil, err
	}
	if _, ok, err := e.Ten.Registry.Genesis(ctx); err != nil {
		return nil, nil, err
	} else if ok {
		n[cert.Genesis]++
	}
	// BootstrapConditions is never published: each applicant sends its own to Registry
	if n[cert.BootstrapConditions], err = e.BootstrapRows(ctx); err != nil {
		return nil, nil, err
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
