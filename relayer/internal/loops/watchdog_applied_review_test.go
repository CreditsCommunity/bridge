package loops_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// epochOneCloses reports epoch 1 and closes it.
func (c *cluster) epochOneCloses(t *testing.T) {
	t.Helper()
	advanceTo(t, c.W, 2, 20*time.Minute)
	for _, src := range allSources {
		relayRewards(t, c.W, mustFactOf(t)(cert.NewParticipation(1, src, partRows(c.W, 100, 100, 100, 79))), 0, 1)
	}
	advanceTo(t, c.W, 2, 72*time.Hour)
	c.Envs[0].closeAfterDelay(t)
	acc, err := c.W.Rewards(0).Accounting(ctx, 1)
	must(t, err)
	if !acc.Closed || acc.Parts == 0 {
		t.Fatalf("%+v", acc)
	}
}

func (c *cluster) falsePart(t *testing.T, epoch uint64) {
	t.Helper()
	f, err := cert.NewPayout(epoch, 5, []cert.Share{{Wallet: user(9), Ppb: 100}})
	must(t, err)
	if _, err := c.W.Exchange(0).Relay(ctx, c.W.Sign(f, 0, 1)); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
}

// looksClean runs the relayer over several depths and wants no failure; the last run complete.
func (c *cluster) looksClean(t *testing.T, e *env) {
	t.Helper()
	var w runOutcome
	for i := range 4 {
		w = c.clocked(t, e, 1)
		for _, x := range w.found {
			t.Fatalf("run %d: honest work fails %s %v", i, x.Check, x.Details)
		}
		deepen(c.W)
	}
	if w.err != nil {
		t.Fatal(w.err)
	}
}

// More than 1,024 orders wait for Token; in every run one more deposit is minted between the reading of Mint's end
// and of its orders. The counts read along do not match, so nothing is judged.
func TestMintDuringABacklog(t *testing.T) {
	t.Parallel()
	c, e, tp := tapped(t)
	ids := c.deposited(1110)
	for id, o := range c.mintAll(t, c.mintSigned(ids[:1100], 0, 1), ids[:1100]) {
		data, err := json.Marshal(o)
		must(t, err)
		must(t, e.Store.PutRecord("orders", id, data, 1, true))
	}
	next, in := 1100, false
	for range 4 {
		n := 0
		tp.before = func(read string) {
			if in || read != "Mint.OrdersFrom" {
				return
			}
			if n++; n == 1 {
				in = true
				c.mintAll(t, c.mintSigned(ids[next:next+1], 0, 1), ids[next:next+1])
				next, in = next+1, false
			}
		}
		for _, f := range c.clocked(t, e, 1).found {
			t.Fatal("honest work fails", f)
		}
		deepen(c.W)
	}
}

// After an accepted false part, the next honest part on its way makes the counts equal.
func TestAcceptedExtraPartThenAnHonestOne(t *testing.T) {
	t.Parallel()
	c, e, _ := paidEpoch(t)
	c.payParts(t, 0, 1, []int{0, 1})
	advanceTo(t, c.W, 2, 20*time.Minute)
	c.falsePart(t, 1)
	for range 4 {
		c.clocked(t, e, 1)
		deepen(c.W)
	}
	accept(t, e, "applied-differs", 3)
	c.looksClean(t, e)
	c.epochOneCloses(t)
	c.looksClean(t, e)
}

// After an accepted credit that Token never made, an honest credit on its way makes the counts equal.
func TestAcceptedExtraCreditThenAnHonestOne(t *testing.T) {
	t.Parallel()
	c, e, _ := tapped(t)
	ids := c.converted(t, 1)
	next := c.allCredits(t, 0, nil)
	r, _, err := c.W.Token(0).Credit(ctx, ids[0])
	must(t, err)
	f, err := cert.NewExchangeCredit(next+7, r.Kind, user(8), r.Amount, r.Price)
	must(t, err)
	_, err = c.W.Exchange(0).Relay(ctx, c.W.Sign(f, 0, 1))
	must(t, err)
	c.wantDiffers(t, e)
	accept(t, e, "applied-differs", 2)
	if w := c.honest(t, e, 2); len(w.found) != 0 {
		t.Fatal("not accepted", w.found)
	}
	_, err = c.W.ToExchange(user(9), 2*usd, 0)
	must(t, err)
	for i := range 4 {
		for _, x := range c.honest(t, e, 1).found {
			t.Fatalf("run %d: an honest credit on its way fails %v", i, x)
		}
		deepen(c.W)
	}
}

// differThenUnseen is a false part seen once, then a part this relayer never sees: payouts cannot be judged again.
func differThenUnseen(t *testing.T) (*cluster, *env) {
	t.Helper()
	c, e, tp := paidEpoch(t)
	tp.unseen = true
	c.falsePart(t, 0)
	if w := c.clocked(t, e, 1); len(w.found) != 0 || w.err == nil {
		t.Fatal(w.found, w.err)
	}
	c.epochOneCloses(t)
	return c, e
}

// A difference that stood its depth with no replaced block fails and can be accepted, though no run judges it again.
func TestDifferenceOfAChannelNoLongerJudged(t *testing.T) {
	t.Parallel()
	c, e := differThenUnseen(t)
	var w runOutcome
	for range 3 {
		deepen(c.W)
		w = c.clocked(t, e, 1)
	}
	if !w.seen[appliedFailure] {
		t.Fatal("neither fails nor is complete", w.seen, w.err, blocked(t, e, 3))
	}
	accept(t, e, "applied-differs", 3)
	if w := c.clocked(t, e, 2); len(w.found) != 0 || w.err != nil || !e.alarm(loops.AlarmPayoutsUnverified) {
		t.Fatal(w.found, w.err, w.seen)
	}
}

// One that a replaced block reaches is dropped, and only the alarm stays.
func TestDifferenceReachedByAReplacedBlockOfAChannelNoLongerJudged(t *testing.T) {
	t.Parallel()
	c, e := differThenUnseen(t)
	c.W.ReplaceCreditsBlock(e.L.Health.Head)
	// seen before a jump primes the stored hashes again
	deepen(c.W)
	must(t, e.L.Refresh(ctx))
	if e.L.Health.LastUncertain == 0 {
		t.Fatal("the replaced block was not seen")
	}
	var w runOutcome
	for range 3 {
		deepen(c.W)
		w = c.clocked(t, e, 1)
	}
	if len(w.found) != 0 || w.err != nil || !e.alarm(loops.AlarmPayoutsUnverified) {
		t.Fatal(w.found, w.err, w.seen)
	}
}

// A reading that failed is not a channel that can no longer be judged: the difference waits for one.
func TestDifferenceNotReadDoesNotStand(t *testing.T) {
	t.Parallel()
	c, e, tp := tapped(t)
	ids := c.converted(t, 1)
	r, _, err := c.W.Token(0).Credit(ctx, ids[0])
	must(t, err)
	f, err := cert.NewExchangeCredit(c.allCredits(t, 0, nil)+7, r.Kind, user(8), r.Amount, r.Price)
	must(t, err)
	_, err = c.W.Exchange(0).Relay(ctx, c.W.Sign(f, 0, 1))
	must(t, err)
	if w := c.honest(t, e, 1); w.seen[appliedFailure] {
		t.Fatal(w.seen)
	}
	tp.broken = true
	for range 3 {
		deepen(c.W)
		c.jump(t, 20*time.Second)
		must(t, e.L.Refresh(ctx))
		found, err := loops.RunWatchdog(ctx, e.L)
		if len(found) != 0 || err == nil {
			t.Fatal(found, err)
		}
	}
}

// A source gone for one run and back: the id is compared again.
func TestSourceGoneForARun(t *testing.T) {
	t.Parallel()
	for name, matching := range map[string]bool{"matching": true, "differing": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, e, tp := tapped(t)
			c.applies(t, 2)
			c.quietRun(t, e)
			id := c.W.Deposit(user(1), 1000*usd, 0)
			c.finalize()
			o := c.mintAll(t, c.mintSigned([]uint64{id}, 0, 1), []uint64{id})[id]
			c.relayOrders(t, []contracts.OrderRecord{o}, 0, 1)
			tp.altered = map[uint64]bool{id: true}
			if w := c.honest(t, e, 1); w.err == nil {
				t.Fatal(w.seen)
			}
			// gone, before the first sight has stood a depth
			tp.gone = map[uint64]bool{id: true}
			if found, _ := loops.RunWatchdog(ctx, e.L); len(found) != 0 {
				t.Fatal(found)
			}
			tp.gone = nil
			if matching {
				tp.altered = nil
			}
			var w runOutcome
			for range 3 {
				deepen(c.W)
				w = c.honest(t, e, 1)
			}
			if matching && (w.seen[appliedFailure] || w.err != nil) {
				t.Fatal(w.seen, w.err)
			}
			if !matching {
				if !w.seen[appliedFailure] {
					t.Fatal("never compared again", w.seen, w.err)
				}
				named(t, e, 1, dec(id))
			}
		})
	}
}
