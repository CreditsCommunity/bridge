//go:build faults && acceptance

// The scenarios of spec §12.4. Seven relayers unless stated: T 4, majority 4, U 5.
package acceptance_test

import (
	"slices"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// "T − 1 relayers offline: nothing minted, recorded or paid; resumes on return."
func TestTMinus1Offline(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	c.fund(user(1), 100*usdc)

	c.stop(3, 4, 5, 6) // T 4: three run
	deposit := c.W.Deposit(user(2), 50*usdc, 0)
	withdrawal, err := c.W.BurnForEvm(user(1), 10*usdc, evmUser(1))
	must(t, err)
	c.run(30)
	if c.W.Minted(deposit) || c.W.Credited(deposit) || c.balance(user(2)) != 0 {
		t.Fatal("minted by three relayers", c.W.Relays(cert.Mint))
	}
	if _, ok := c.W.Record(withdrawal); ok {
		t.Fatal("recorded by three relayers", c.W.Relays(cert.Burn))
	}
	if err := c.pay(withdrawal); err == nil || c.W.Paid(withdrawal) {
		t.Fatal("paid by three relayers")
	}

	c.start(3, 4, 5, 6)
	c.until("all applied", 40, func() bool {
		_, recorded := c.W.Record(withdrawal)
		return c.W.Credited(deposit) && recorded && len(c.claimFiles(withdrawal)) >= 4
	})
	// 50 less the bridge fee (0.25) and the conversion's budget (2 %, at least 1), of which what bought nothing returns
	if b := c.balance(user(2)); !c.W.Minted(deposit) || b < 48*usdc+750_000 || b > 50*usdc {
		t.Fatal("the deposit is not the user's", c.balance(user(2)))
	}
	must(t, c.pay(withdrawal))
	if !c.W.Paid(withdrawal) {
		t.Fatal("not paid", c.W.LastRefusal())
	}
}

const (
	// cs is one CS in its smallest unit; price is a CS price inside the first band (the conservative 0.1 csUSDC).
	cs    = 1_000_000
	price = 100_000
)

// pauseFull is PauseState.Kind of a full pause (two distinct pausers).
const pauseFull = 2

// "One relayer signs a false claim: anyone proves it in Custody, also while Token is paused; the honest majority relays
// FalseClaim; Bonds slashes; Registry and Gov follow by Slashed."
func TestOneFalseClaimSlashed(t *testing.T) {
	t.Parallel()
	const liar = 6
	c := newCluster(t, options{faults: map[int]string{liar: "false-claim=collude"}})

	// the false claim is published first; then two relayers pause Token in full, and only then the others look
	c.publishFirst(liar)
	must(t, c.W.Token(0).PauseCall(ctx, "acceptance"))
	must(t, c.W.Token(1).PauseCall(ctx, "acceptance"))
	if p := c.W.PauseState(); p.Kind != pauseFull {
		t.Fatalf("Token is not paused in full: %+v", p)
	}

	liarWallet, liarSigner := c.N[liar].wallet(), c.N[liar].signer()
	c.until("slashed in Bonds and followed by Registry and Gov", 40, func() bool {
		return c.W.Slashed(liarWallet) && len(c.appliedTo(cert.Slashed, cert.TargetRegistry)) > 0 &&
			len(c.appliedTo(cert.Slashed, cert.TargetGov)) > 0
	})
	if p := c.W.PauseState(); p.Kind != pauseFull {
		t.Fatalf("the pause is over, the proof was not made under it: %+v", p)
	}
	rec, ok, err := c.W.Custody(0).FalseClaimOf(ctx, liarSigner)
	must(t, err)
	if !ok {
		t.Fatal("no false claim in Custody for the liar", rec)
	}
	proof, ok, err := c.W.Custody(0).FalseClaim(ctx, rec)
	must(t, err)
	if !ok || proof.FalseID != rec || proof.Signer != liarSigner {
		t.Fatalf("false claim %d: %+v", rec, proof)
	}
	relayed := c.appliedTo(cert.FalseClaim, cert.TargetBonds)
	if len(relayed) != 1 || relayed[0] == liar {
		t.Fatalf("FalseClaim applied by %v: %+v", relayed, c.W.Relays(cert.FalseClaim))
	}
	if got := c.W.Status(liar); got != "Slashed" {
		t.Fatalf("Registry holds the liar as %q", got)
	}
	for _, x := range c.N[:liar] {
		if c.W.Slashed(x.wallet()) || c.W.Status(x.i) != "Active" {
			t.Fatalf("honest relayer %d: slashed or %s", x.i, c.W.Status(x.i))
		}
	}
}

// A genuine slash does not stop the bridge: the slashed member is certified out of the set and mints go on (the
// watchdog's rule for Bonds' copy, spec 7.5).
func TestSlashedMemberLeavesTheSet(t *testing.T) {
	t.Parallel()
	const liar = 6
	c := newCluster(t, options{faults: map[int]string{liar: "false-claim=collude"}})
	c.publishFirst(liar)
	left := func() bool {
		if p := c.W.PauseState(); p.Kind != 0 {
			c.dump()
			t.Fatalf("Token is paused: %+v", p)
		}
		return c.W.Status(liar) == "Slashed" && len(c.appliedTo(cert.Slashed, cert.TargetGov)) > 0 &&
			c.W.CopyNonce(cert.TargetBonds) > 0 && c.W.CopyNonce(cert.TargetToken) > 0 &&
			c.W.CopyNonce(cert.TargetMint) > 0
	}
	c.until("out of the set of Registry, Bonds, Token and Mint", 60, left)
	c.run(3)
	if !c.W.Slashed(c.N[liar].wallet()) {
		t.Fatal("not slashed")
	}
	c.fund(user(1), 100*usdc)
	if p := c.W.PauseState(); p.Kind != 0 {
		t.Fatalf("Token is paused: %+v", p)
	}
	for _, x := range c.N[:liar] {
		if x.alarm("watchdog-failure") || x.alarm("slashed-member-in-set") {
			t.Fatalf("relayer %d: %v", x.i, x.r.Alarms())
		}
	}
}

// Four members of seven (T 4) slashed at once: the bridge pauses, Slashed is certified all the same, the set shrinks
// and the failure ends. A FalseClaim of the fourth needs its victim's own signature, which its software never gives:
// the four are slashed by hand, with every key.
func TestTSlashedAtOnceLeaveTheSet(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	for _, i := range []int{3, 4, 5, 6} {
		c.slashByHand(i)
	}
	c.until("paused", 10, func() bool { return c.W.PauseState().Kind != 0 })
	c.until("four slashed members out of the set", 80, func() bool {
		return len(c.appliedTo(cert.Slashed, cert.TargetRegistry)) == 4 && c.W.CopyNonce(cert.TargetBonds) > 0 &&
			c.W.CopyNonce(cert.TargetToken) > 0
	})
	c.until("the failure over", 20, func() bool {
		return !c.N[0].alarm("watchdog-failure") && !c.N[1].alarm("watchdog-failure") &&
			!c.N[2].alarm("watchdog-failure")
	})
}

// Slashed withheld: after 24 hours the slashed member still in the set pauses the bridge; released, it leaves.
func TestSlashedWithheldPausesAfterADay(t *testing.T) {
	t.Parallel()
	const liar = 6
	c := newCluster(t, options{faults: map[int]string{0: "withhold=Slashed", 1: "withhold=Slashed",
		2: "withhold=Slashed", 3: "withhold=Slashed", liar: "false-claim=collude"}})
	c.publishFirst(liar)
	c.until("slashed in Bonds", 40, func() bool { return c.W.Slashed(c.N[liar].wallet()) })
	c.run(10)
	if p := c.W.PauseState(); p.Kind != 0 || len(c.appliedTo(cert.Slashed, cert.TargetRegistry)) != 0 ||
		!c.N[4].alarm("slashed-member-in-set") {
		t.Fatalf("pause %+v, alarms %v", p, c.N[4].r.Alarms())
	}
	c.jump(24 * time.Hour)
	c.until("paused", 20, func() bool { return c.W.PauseState().Kind != 0 })
	for _, i := range []int{0, 1, 2, 3} {
		c.N[i].restartWith("")
	}
	c.until("certified and out of Bonds' copy", 60, func() bool {
		return c.W.Status(liar) == "Slashed" && c.W.CopyNonce(cert.TargetBonds) > 0
	})
}

// "N − T + 1 relayers withhold every relay: mints, Burn records, buys and payouts wait; nothing moves wrongly; users
// keep their Token balances."
func TestWithheldRelaysNMinusTPlus1(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	c.fund(user(1), 100*usdc)
	c.fund(user(2), 100*usdc)
	c.W.SetBalance(user(3), 1_000*cs)
	ask, err := c.W.Ask(user(3), 100*cs, price)
	must(t, err)
	c.run(30) // the conversions of the two deposits have bought or returned
	before := c.balance(user(2))

	for _, i := range []int{3, 4, 5, 6} {
		c.N[i].restartWith("withhold=all")
	}
	deposit := c.W.Deposit(user(4), 50*usdc, 0)
	withdrawal, err := c.W.BurnForEvm(user(1), 10*usdc, evmUser(1))
	must(t, err)
	credit, err := c.W.ToExchange(user(2), 5*usdc, price)
	must(t, err)
	applied := c.applied(cert.ExchangeCredit)
	left := c.balance(user(1))
	c.run(40)
	_, recorded := c.W.Record(withdrawal)
	if c.W.Minted(deposit) || recorded || c.applied(cert.ExchangeCredit) != applied || c.balance(user(4)) != 0 {
		t.Fatalf("moved by three: minted %v, recorded %v, credit %d of ask %d", c.W.Minted(deposit), recorded, credit, ask)
	}
	if c.balance(user(1)) != left || c.balance(user(2)) != before-5*usdc {
		t.Fatal("a user's balance changed", c.balance(user(1)), c.balance(user(2)))
	}

	for _, i := range []int{3, 4, 5, 6} {
		c.N[i].restartWith("")
	}
	c.until("resumed", 60, func() bool {
		_, recorded := c.W.Record(withdrawal)
		return c.W.Credited(deposit) && recorded && c.applied(cert.ExchangeCredit) > applied &&
			len(c.claimFiles(withdrawal)) >= 4
	})
	must(t, c.pay(withdrawal))
}

// "Peers' HTTPS unreachable: signatures exchanged through post; mints continue."
func TestHTTPSDownPostChannel(t *testing.T) {
	t.Parallel()
	down := map[int]string{}
	for i := range 7 {
		down[i] = "no-https"
	}
	c := newCluster(t, options{faults: down})
	c.run(2)
	c.fund(user(1), 100*usdc)
	for _, x := range c.N {
		if ids, err := x.pub.ClaimIndex(); err != nil || len(ids) != 0 {
			t.Fatal("published over HTTP", ids, err)
		}
	}
	posts := 0
	txs, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetRegistry), 0, 100)
	must(t, err)
	for _, tx := range txs {
		if tx.Method == "post" {
			posts++
		}
	}
	if posts < 4 {
		t.Fatal("posts in Registry's history:", posts)
	}
}

// "A majority certifies a Burn that differs from Token's request: the watchdog pauses; the victim's request is counted
// for reimbursement."
func TestMajorityFalseBurn(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	c.fund(user(1), 100*usdc)
	for _, i := range []int{3, 4, 5, 6} {
		c.N[i].restartWith("false-cert=Burn")
	}
	withdrawal, err := c.W.BurnForEvm(user(1), 10*usdc, evmUser(1))
	must(t, err)
	c.until("recorded and paused", 40, func() bool {
		_, recorded := c.W.Record(withdrawal)
		return recorded && c.paused()
	})
	record, _ := c.W.Record(withdrawal)
	request, ok, err := c.W.Token(0).Burn(ctx, withdrawal)
	must(t, err)
	if !ok || record.To == request.To || request.To != evmUser(1) {
		t.Fatalf("record to %s, request to %s (kept %v)", record.To, request.To, ok)
	}
	c.run(5)
	for _, x := range c.N[:3] {
		if !x.failed("burn-record-differs") {
			t.Fatalf("relayer %d: %s", x.i, x.logs.tail(5))
		}
	}
	// the request stays in Token, for the reserve; three honest relayers give no claim of either payment to T
	if err := c.pay(withdrawal); err == nil || c.W.Paid(withdrawal) {
		t.Fatal("paid")
	}

	// the colluders gone and the incident accepted, the bridge opens again and pays a later withdrawal. Their
	// relayers are installed anew: a store that signed the false record keeps failing (signed-burn-removed).
	for _, i := range []int{3, 4, 5, 6} {
		c.N[i].stop()
		c.N[i].dir = t.TempDir()
		c.N[i].restartWith("")
	}
	c.run(3)
	for i := range c.N {
		c.do(i, control.Op{Kind: "accept-incident", Check: "burn-record-differs", ID: withdrawal,
			Reason: "the colluders are gone"})
	}
	c.run(5)
	for i := range c.N {
		if vault, _ := c.vaultPaused(); vault || c.paused() {
			c.do(i, control.Op{Kind: "unpause", Contract: "all"})
			c.run(1)
		}
	}
	c.until("unpaused", 40, func() bool {
		p, _ := c.vaultPaused()
		return !p && !c.paused()
	})
	later, err := c.W.BurnForEvm(user(1), 10*usdc, evmUser(1))
	must(t, err)
	c.until("the later withdrawal paid", 60, func() bool { return c.pay(later) == nil })
	if !c.W.Paid(later) || c.W.Paid(withdrawal) {
		c.dump()
		t.Fatal(c.W.Paid(later), c.W.Paid(withdrawal))
	}
}

// "MintOrder withheld by N − T + 1: the deposit waits in Mint; released, the orders apply in any order."
func TestMintOrderWithheld(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	c.fund(user(1), 100*usdc)
	c.run(30) // what its conversion did not spend returns
	before := c.balance(user(1))
	for _, i := range []int{3, 4, 5, 6} {
		c.N[i].restartWith("withhold=MintOrder")
	}
	first := c.W.Deposit(user(2), 50*usdc, 0)
	second := c.W.Deposit(user(3), 60*usdc, 0)
	c.until("minted", 30, func() bool { return c.W.Minted(first) && c.W.Minted(second) })
	c.run(20)
	if c.W.Credited(first) || c.W.Credited(second) || c.balance(user(2)) != 0 || c.balance(user(1)) != before {
		t.Fatal("credited, or another's funds touched")
	}
	for _, i := range []int{3, 4, 5, 6} {
		c.N[i].restartWith("")
	}
	c.until("both credited", 40, func() bool { return c.W.Credited(first) && c.W.Credited(second) })
}

// "A huge maxPrice deposit (from before the vault refused it): minted at the clamped price, the orders behind it flow."
func TestHugeMaxPriceDeposit(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	huge := c.W.DepositOld(user(1), 100*usdc, 1<<62)
	next := c.W.Deposit(user(2), 50*usdc, 0)
	c.until("both credited", 40, func() bool { return c.W.Credited(huge) && c.W.Credited(next) })
	if got := c.W.MintFact(huge).Fields; !slices.Contains(got, "1000000000000") {
		t.Fatal("the price is not clamped", got)
	}
}

// Decision 25: CorruptChannel("burns") makes every honest relayer alarm channel-mismatch, with no pause and the flows
// going on; a target that loses two records shows lag 2 and them as missing, and "resend burns" repairs it. Burns are
// applied in order, so the two lost are the last two.
func TestChannelMismatchAlarmAndResend(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	c.fund(user(1), 100*usdc)
	var ids []uint64
	for range 2 {
		id, err := c.W.BurnForEvm(user(1), 10*usdc, evmUser(1))
		must(t, err)
		ids = append(ids, id)
	}
	// several members relay one certificate: the target loses each of them
	for range 14 {
		for _, x := range c.N {
			c.W.DropRelay("burns", "0")
			c.W.DropRelay("burns", "1")
			x.cycle()
		}
		c.W.Advance(round)
	}
	burns := func() (lag uint64, missing []string) {
		list, err := control.NewService(c.N[0].r, control.Options{}).Alignment(ctx)
		must(t, err)
		for _, a := range list {
			if a.Channel == "burns" {
				return a.Lag, a.Missing
			}
		}
		t.Fatal("no burns channel", list)
		return 0, nil
	}
	if lag, missing := burns(); lag != 2 || !slices.Equal(missing, []string{"0", "1"}) {
		t.Fatalf("lag %d, missing %v", lag, missing)
	}
	c.do(0, control.Op{Kind: "resend", Channel: "burns"})
	c.until("received", 30, func() bool { lag, _ := burns(); return lag == 0 })
	for _, id := range ids {
		if _, ok := c.W.Record(id); !ok {
			t.Fatal("not recorded", id)
		}
	}
	if c.paused() {
		t.Fatal("paused by a channel")
	}

	c.W.CorruptChannel("burns")
	c.until("every relayer alarms", 70, func() bool {
		for _, x := range c.N {
			if !x.alarm("channel-mismatch") {
				return false
			}
		}
		return true
	})
	if c.paused() {
		t.Fatal("paused by a channel")
	}
	after := c.fund(user(2), 50*usdc)
	id, err := c.W.BurnForEvm(user(2), 10*usdc, evmUser(2))
	must(t, err)
	c.until("flows go on", 40, func() bool { _, ok := c.W.Record(id); return ok && c.W.Credited(after) })
}

// §7.10 "Effect": N − T + 1 relayers withhold one certificate type. That certificate is not applied, every other flow
// goes on, and released it is applied, which also shows that the scenario does produce it. BondClear is withheld by 3.
// Slashed has its own scenario (TestSlashedWithheldPausesAfterADay).
func TestWithheldPerType(t *testing.T) {
	t.Parallel()
	// more says that ty has been applied again since now
	more := func(c *cluster, ty cert.Type) func() bool {
		n := c.applied(ty)
		return func() bool { return c.applied(ty) > n }
	}
	trade := func(c *cluster) {
		c.W.SetBalance(user(3), 1_000*cs)
		_, err := c.W.Ask(user(3), 100*cs, price)
		must(c.t, err)
		_, err = c.W.ToExchange(user(1), 5*usdc, price)
		must(c.t, err)
	}
	four := []int{3, 4, 5, 6}
	cases := []struct {
		ty       cert.Type
		by       []int
		withhold string // the faults of those who withhold, "" for withhold=<ty>
		// act makes the fact and says when its certificate has been applied
		act func(c *cluster) func() bool
		// time, if set, lets the days pass that the fact needs
		time func(c *cluster)
		// spares are identities in no set; setup prepares the cluster before anything is withheld
		spares int
		setup  func(c *cluster)
		// late, if set, is what the fact still needs once those who withheld are honest again
		late func(c *cluster)
	}{
		{ty: cert.SignerSet, by: four, act: func(c *cluster) func() bool {
			nonce := c.W.CopyNonce(cert.TargetToken)
			c.do(2, control.Op{Kind: "leave"})
			return func() bool { return c.W.CopyNonce(cert.TargetToken) > nonce }
		}},
		{ty: cert.VaultView, by: four, act: func(c *cluster) func() bool {
			done := more(c, cert.VaultView)
			c.jump(time.Hour)
			return done
		}},
		{ty: cert.Mint, by: four, act: func(c *cluster) func() bool {
			id := c.W.Deposit(user(2), 50*usdc, 0)
			return func() bool { return c.W.Minted(id) }
		}},
		{ty: cert.MintOrder, by: four, act: func(c *cluster) func() bool {
			id := c.W.Deposit(user(2), 50*usdc, 0)
			return func() bool { return c.W.Credited(id) }
		}},
		{ty: cert.Burn, by: four, act: func(c *cluster) func() bool {
			id, err := c.W.BurnForEvm(user(1), 10*usdc, evmUser(1))
			must(c.t, err)
			return func() bool { _, ok := c.W.Record(id); return ok }
		}},
		{ty: cert.ExchangeCredit, by: four, act: func(c *cluster) func() bool {
			done := more(c, cert.ExchangeCredit)
			trade(c)
			return done
		}},
		{ty: cert.ExchangeDebits, by: four, act: func(c *cluster) func() bool {
			done := more(c, cert.ExchangeDebits)
			trade(c)
			return done
		}},
		{ty: cert.RelayerStatus, by: four, act: func(c *cluster) func() bool {
			done := more(c, cert.RelayerStatus)
			c.do(2, control.Op{Kind: "leave"})
			return done
		}},
		// the victim never signs its own FalseClaim: of the six others, three withhold it
		{ty: cert.FalseClaim, by: four, withhold: "withhold=FalseClaim", act: func(c *cluster) func() bool {
			done := more(c, cert.FalseClaim)
			c.N[6].restartWith("false-claim=collude,withhold=FalseClaim")
			c.publishFirst(6)
			return done
		}},
		{ty: cert.BandDay, by: four, act: func(c *cluster) func() bool { return more(c, cert.BandDay) },
			time: func(c *cluster) {
				for range 3 {
					c.jump(24 * time.Hour)
					c.run(6)
				}
			}},
		{ty: cert.BondClear, by: []int{4, 5, 6}, act: func(c *cluster) func() bool {
			c.do(2, control.Op{Kind: "leave"})
			return func() bool { return c.W.BondReleased(c.N[2].wallet()) }
		}, time: func(c *cluster) {
			for range 6 {
				c.jump(8 * 24 * time.Hour)
				c.run(6)
			}
		}},
		{ty: cert.Decision, by: four, act: func(c *cluster) func() bool {
			done := more(c, cert.Decision)
			c.decideAdmit("9.9.9")
			return done
		}},
		{ty: cert.VoteOutcome, by: four, spares: 1, act: func(c *cluster) func() bool {
			done := more(c, cert.VoteOutcome)
			id := c.apply(7)
			c.run(10)
			for i := range c.N {
				if _, decided, err := c.W.Tally(0).VoteOutcome(ctx, id); err == nil && !decided {
					c.do(i, control.Op{Kind: "vote-application", ID: id, Yes: true})
				}
			}
			return done
		}, time: func(c *cluster) {
			c.jump(14*24*time.Hour + time.Hour)
			c.run(10)
		}},
		{ty: cert.RelayerFlag, by: four, act: func(c *cluster) func() bool {
			done := more(c, cert.RelayerFlag)
			c.unfoundedPause(1)
			return done
		}},
		// lists are signed in the first day of a week and relayed once it has ended
		{ty: cert.Payees, by: four, setup: (*cluster).donors, act: func(c *cluster) func() bool {
			c.week() // the lists of the week before were signed by all
			return more(c, cert.Payees)
		}, time: (*cluster).week, late: (*cluster).week},
		{ty: cert.ConditionsDay, by: four, setup: (*cluster).backed, act: func(c *cluster) func() bool {
			done := more(c, cert.ConditionsDay)
			c.live(50) // Attest lists a day from the second one on
			return done
		}, time: func(c *cluster) { c.live(24) }},
		// a payout needs a week lived: Rewards pays nobody whose hours it did not see
		{ty: cert.Participation, by: four, setup: (*cluster).donors, act: func(c *cluster) func() bool {
			done := more(c, cert.Participation)
			c.closeWeek()
			return done
		}},
		{ty: cert.Payout, by: four, setup: (*cluster).donors, act: func(c *cluster) func() bool {
			done := more(c, cert.Payout)
			c.closeWeek()
			return done
		}},
	}
	for _, x := range cases {
		t.Run(x.ty.Name(), func(t *testing.T) {
			t.Parallel()
			c := newCluster(t, options{Options: sim.Options{Spares: x.spares}})
			if x.setup != nil {
				x.setup(c)
			}
			c.run(2)
			c.fund(user(1), 100*usdc)
			c.run(30) // the conversion of the deposit has bought or returned
			faulty := x.withhold
			if faulty == "" {
				faulty = "withhold=" + x.ty.Name()
			}
			for _, i := range x.by {
				c.N[i].restartWith(faulty)
			}
			done := x.act(c)
			c.run(20)
			if x.time != nil {
				x.time(c)
			}
			if done() {
				t.Fatal("applied while withheld", c.W.Relays(x.ty))
			}
			switch x.ty {
			case cert.FalseClaim: // Token is paused: nothing else to see flow
			case cert.Mint, cert.MintOrder:
				id, err := c.W.BurnForEvm(user(1), 10*usdc, evmUser(1))
				must(t, err)
				c.until("a withdrawal goes on", 40, func() bool { _, ok := c.W.Record(id); return ok })
			default:
				c.fund(user(5), 40*usdc)
			}
			for _, i := range x.by {
				if x.ty == cert.FalseClaim && i == 6 {
					continue // already its own fault
				}
				c.N[i].restartWith("")
			}
			if x.time != nil {
				c.run(6) // what is signed within a week is signed before it ends
				x.time(c)
			}
			if x.late != nil {
				x.late(c)
			}
			c.until("applied once released", 60, done)
		})
	}
}
