//go:build faults && acceptance

package acceptance_test

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

// H2, P3: four colluders sign an ExchangeCredit above the caps: Exchange takes it and buys nothing with it. Within them Exchange buys for a credit Token
// does not hold: the debits are void, no shortfall, I23 holds and nothing pauses.
func TestMajorityFalseCredit(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	c.fund(user(1), 100*usdc)
	c.run(30)
	for _, i := range span(3, 7) {
		c.N[i].restartWith("false-cert=ExchangeCredit")
	}
	credit, err := c.W.ToExchange(user(1), 5*usdc, price)
	must(t, err)
	c.until("the false credit applied", 30, func() bool {
		_, err := c.W.Exchange(0).CreditApplied(ctx, credit)
		return err == nil
	})
	applied, err := c.W.Exchange(0).CreditApplied(ctx, credit)
	must(t, err)
	if applied.Amount != 500_000*usdc || applied.Spent != 0 {
		t.Fatalf("above the caps: %+v", applied)
	}
	for _, i := range span(3, 7) {
		c.N[i].restartWith("")
	}
	c.W.SetBalance(user(3), 1_000*cs)
	_, err = c.W.Ask(user(3), 100*cs, price)
	must(t, err)
	debits, err := c.W.Token(0).Debits(ctx)
	must(t, err)
	f, err := cert.NewExchangeCredit(40, 1, user(9), 5*usdc, price)
	must(t, err)
	_, err = c.W.Exchange(3).Relay(ctx, c.W.Sign(f, 3, 4, 5, 6))
	must(t, err)
	// every relayer finds a credit Exchange applied and Token never made (channel 2 of applied-differs) and signs no
	// debit until its operator accepts that one difference
	c.until("the applied credit found", 30, func() bool {
		return c.failedCheck(0, "applied-differs") && c.failedCheck(1, "applied-differs") && c.failedCheck(2, "applied-differs")
	})
	if d, err := c.W.Token(0).Debits(ctx); err != nil || d.Next != debits.Next {
		t.Fatal("debits applied while the difference stands", d, debits, err)
	}
	c.run(3)
	for i := range c.N {
		c.do(i, control.Op{Kind: "accept-incident", Check: "applied-differs", ID: 2, Reason: "the false credit"})
	}
	c.run(5)
	for i := range c.N {
		if vault, _ := c.vaultPaused(); vault || c.paused() {
			c.do(i, control.Op{Kind: "unpause", Contract: "all"})
			c.run(1)
		}
	}
	c.until("the debits of the false credit are applied", 60, func() bool {
		d, err := c.W.Token(0).Debits(ctx)
		must(t, err)
		end, err := c.W.Exchange(0).NextDebitID(ctx)
		must(t, err)
		return end > debits.Next+1 && d.Next == end
	})
	sf, err := c.W.Token(0).Shortfalls(ctx)
	must(t, err)
	a, err := c.W.Token(0).Accounts(ctx)
	must(t, err)
	if sf.Count != 0 || a.Exchange != a.Residuals || c.paused() {
		t.Fatal(sf, a.Exchange, a.Residuals, c.paused())
	}
	// the maker's CS is gone and nobody was paid for it
	if got := c.balance(user(3)); got != 0 {
		t.Fatal("a void debit paid the maker", got)
	}
}

// Plan Decision 31: at N = 7, a cycle an hour: fewer than 50 timed reads per relayer and day. Ten days, not the
// plan's 30, which take the job past its time: they hold the end of a week, its lists, the close two days later and the
// payout, after which the days repeat. What only comes after 30 days (conditions, BondClear) is not measured here.
func TestTimedReadsWithinBudget(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.backed() // the conditions hold, so that the daily and weekly steps have their work
	c.run(2)
	c.fund(user(1), 100*usdc)
	last := make([]int, 7)
	for i := range last {
		last[i] = c.W.TimedReads(i)
	}
	worst := 0
	for day := range 10 {
		for range 24 {
			c.jump(time.Hour - round)
			c.step()
		}
		for i := range last {
			n := c.W.TimedReads(i)
			if n-last[i] >= 50 {
				t.Fatalf("day %d, relayer %d: %d timed reads", day, i, n-last[i])
			}
			worst, last[i] = max(worst, n-last[i]), n
		}
	}
	if c.applied(cert.Payout) == 0 {
		t.Fatal("no week was paid in these days")
	}
	t.Log("most timed reads in a day:", worst)
}

// §3.3 item 32: R7 leaves; its BondClear is signed only from 30 days after the exit, waits while 3 of 7 are silent,
// and then releases the bond.
func TestHonestLeaverBondClear(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	const leaver = 6
	c.do(leaver, control.Op{Kind: "leave"})
	released := func() bool { return c.W.BondReleased(c.N[leaver].wallet()) }
	days := func(n, d int) {
		for range n {
			c.jump(time.Duration(d) * 24 * time.Hour)
			c.run(6)
		}
	}
	c.run(10)
	days(3, 8) // 24 days
	if c.applied(cert.BondClear) != 0 || released() {
		t.Fatal("cleared before 30 days")
	}
	c.stop(3, 4, 5)
	days(2, 8) // 40 days
	if c.applied(cert.BondClear) != 0 || released() {
		t.Fatal("cleared by four of seven")
	}
	c.start(3, 4, 5)
	days(2, 1)
	c.until("released", 40, released)
}

// drop-copy=Attest on all: the other copies follow two set changes, Attest stays at its old members; the lag alarms
// after an hour and pauses after a day; cleared, Attest takes both sets in order.
func TestCopySeveralSetsBehind(t *testing.T) {
	t.Parallel()
	drop := map[int]string{}
	for i := range 7 {
		drop[i] = "drop-copy=Attest"
	}
	c := newCluster(t, options{faults: drop})
	c.run(2)
	at := c.W.CopyNonce(cert.TargetAttest)
	token := c.W.CopyNonce(cert.TargetToken)
	for k, i := range []int{6, 5} {
		c.do(i, control.Op{Kind: "leave"})
		c.until("the set left Token", 30, func() bool { return c.W.CopyNonce(cert.TargetToken) == token+uint64(k)+1 })
	}
	if c.W.CopyNonce(cert.TargetAttest) != at {
		t.Fatal("Attest moved", c.W.CopyNonce(cert.TargetAttest))
	}
	c.jump(61 * time.Minute)
	c.run(3)
	if !c.N[0].alarm("copy-lag") || c.paused() {
		t.Fatal("after an hour: alarm", c.N[0].alarm("copy-lag"), "paused", c.paused())
	}
	c.jump(24 * time.Hour)
	c.until("paused", 20, c.paused)
	if !c.N[0].failed("copies") {
		t.Fatal(c.N[0].logs.tail(5))
	}
	for _, x := range c.N {
		x.restartWith("")
	}
	c.until("Attest caught up", 30, func() bool { return c.W.CopyNonce(cert.TargetAttest) == token+2 })
	var order []string
	for _, r := range c.W.Relays(cert.SignerSet) {
		if r.Target == cert.TargetAttest && r.Outcome == "applied" {
			order = append(order, r.Key)
		}
	}
	if len(order) != 2 || order[0] >= order[1] {
		t.Fatal("not both sets in order", order)
	}
}
