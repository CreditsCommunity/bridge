package loops_test

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// What a target applied against what its source issued (spec 7.5, applied-differs): T colluders, identities 0 and 1,
// make a target apply a record its source never issued; relayer 2 is honest.

const appliedFailure = "FAILURE applied-differs"

// applies are n orders of new deposits of user 9, issued by Mint and applied in Token.
func (c *cluster) applies(t *testing.T, n int) {
	t.Helper()
	ids := c.deposited(n)
	orders := c.mintAll(t, c.mintSigned(ids, 0, 1), ids)
	for _, id := range ids {
		c.relayOrders(t, []contracts.OrderRecord{orders[id]}, 0, 1)
	}
}

// falseOrder is the order of a new deposit of user 1, relayed to Token with another recipient, user 9.
func (c *cluster) falseOrder(t *testing.T) {
	t.Helper()
	victim := c.W.Deposit(user(1), 1000*usd, 0)
	c.finalize()
	o := c.mintAll(t, c.mintSigned([]uint64{victim}, 0, 1), []uint64{victim})[victim]
	o.To = user(9)
	c.relayOrders(t, []contracts.OrderRecord{o}, 0, 1)
}

// wantDiffers runs the honest relayer and wants the difference to fail, and to stay failed after a restart.
func (c *cluster) wantDiffers(t *testing.T, e *env) {
	t.Helper()
	w := c.honest(t, e, 8)
	if !w.seen[appliedFailure] || e.L.WatchdogOK {
		t.Fatal("no failure:", w.seen, w.err)
	}
	e.restart()
	if w = c.honest(t, e, 8); !w.seen[appliedFailure] || e.L.WatchdogOK {
		t.Fatal("after a restart:", w.seen, w.err)
	}
}

func TestFalseOrderInToken(t *testing.T) {
	t.Parallel()
	c, e := started(t)
	c.falseOrder(t)
	c.wantDiffers(t, e)
}

// The counters never agree: orders of Mint stay on their way, before and after the false one.
func TestFalseOrderInTokenAmongOrdersOnTheirWay(t *testing.T) {
	t.Parallel()
	c, e := started(t)
	waiting := func() {
		ids := c.deposited(3)
		c.mintAll(t, c.mintSigned(ids, 0, 1), ids)
	}
	waiting()
	c.applies(t, 2)
	c.falseOrder(t)
	waiting()
	c.wantDiffers(t, e)
}

// The thief burns what the false order paid him: the honest relayer never signs his claim. The same run without the
// falsehood signs it.
func TestThiefOfAFalseOrderGetsNoHonestSignature(t *testing.T) {
	t.Parallel()
	for name, to := range map[string][32]byte{"honest": user(1), "thief": user(9)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := funded(t, 3)
			e := c.Envs[2]
			victim := c.W.Deposit(user(1), 1000*usd, 0)
			c.finalize()
			o := c.mintAll(t, c.mintSigned([]uint64{victim}, 0, 1), []uint64{victim})[victim]
			o.To = to
			c.relayOrders(t, []contracts.OrderRecord{o}, 0, 1)
			id, err := c.W.BurnForEvm(to, 500*usd, evmUser)
			if err != nil {
				t.Fatalf("burn: %v (%s)", err, c.W.LastRefusal())
			}
			b, _, err := c.W.Token(0).Burn(ctx, id)
			must(t, err)
			f, err := cert.NewBurn(id, b.Kind, b.From, b.To, b.Amount, b.CreditsTo, b.Fallback)
			must(t, err)
			if _, err := c.W.Custody(0).Relay(ctx, c.W.Sign(f, 0, 1)); err != nil {
				t.Fatalf("%v (%s)", err, c.W.LastRefusal())
			}
			failed := false
			for range 12 {
				c.jump(t, 20*time.Second)
				c.archive(t)
				watch(t, e)
				failed = failed || len(failures(e)) != 0
				must(t, loops.WithdrawalStep(ctx, e.L))
				deepen(c.W)
			}
			_, signed, err := e.Store.SignedWithdrawal(id)
			must(t, err)
			if signed != (name == "honest") || failed != (name == "thief") {
				t.Fatal("signed", signed, "failed", failed, e.L.Alarms)
			}
		})
	}
}

// credit is a credit Token really made, of a user whose deposit was applied; it is not yet in Exchange.
func (c *cluster) credit(t *testing.T) (uint64, contracts.CreditRecord) {
	t.Helper()
	c.applies(t, 1)
	id, err := c.W.ToExchange(user(9), 2*usd, 0)
	if err != nil {
		t.Fatalf("toExchange: %v (%s)", err, c.W.LastRefusal())
	}
	r, ok, err := c.W.Token(0).Credit(ctx, id)
	must(t, err)
	if !ok {
		t.Fatal("no credit", id)
	}
	return id, r
}

func TestFalseExchangeCredit(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(id *uint64, r *contracts.CreditRecord){
		"wallet": func(_ *uint64, r *contracts.CreditRecord) { r.Wallet = user(8) },
		"amount": func(_ *uint64, r *contracts.CreditRecord) { r.Amount *= 100 },
		"id never made": func(id *uint64, r *contracts.CreditRecord) {
			*id += 7
			r.Wallet = user(8)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, e := started(t)
			id, r := c.credit(t)
			if w := c.honest(t, e, 3); w.seen[appliedFailure] || w.err != nil {
				t.Fatal("before:", w.seen, w.err)
			}
			change(&id, &r)
			f, err := cert.NewExchangeCredit(id, r.Kind, r.Wallet, r.Amount, r.Price)
			must(t, err)
			if _, err := c.W.Exchange(0).Relay(ctx, c.W.Sign(f, 0, 1)); err != nil {
				t.Fatalf("relay: %v (%s)", err, c.W.LastRefusal())
			}
			c.wantDiffers(t, e)
		})
	}
}

func TestFalsePayoutPart(t *testing.T) {
	t.Parallel()
	c, e := started(t)
	advanceTo(t, c.W, 1, 20*time.Minute)
	c.jump(t, 20*time.Second)
	f, err := cert.NewPayout(0, 0, []cert.Share{{Wallet: user(9), Ppb: 1_000_000_000}})
	must(t, err)
	if _, err := c.W.Exchange(0).Relay(ctx, c.W.Sign(f, 0, 1)); err != nil {
		t.Fatalf("relay: %v (%s)", err, c.W.LastRefusal())
	}
	if w := c.clocked(t, e, 8); !w.seen[appliedFailure] || e.L.WatchdogOK {
		t.Fatal("no failure:", w.seen, w.err)
	}
	e.restart()
	if w := c.clocked(t, e, 8); !w.seen[appliedFailure] || e.L.WatchdogOK {
		t.Fatal("after a restart:", w.seen, w.err)
	}
}

// clocked is honest with the clock of the epochs, which the genesis command gives and without which payouts are not
// judged.
func (c *cluster) clocked(t *testing.T, e *env, n int) runOutcome {
	t.Helper()
	w := runOutcome{seen: map[string]bool{}}
	for range n {
		c.jump(t, 20*time.Second)
		must(t, e.L.Refresh(ctx))
		e.L.View.Genesis = &cert.GenesisValues{T0: uint64(genesisT0(t, e.W))}
		w.found, w.err = loops.RunWatchdog(ctx, e.L)
		for _, x := range w.found {
			w.seen["FAILURE "+x.Check] = true
		}
		e.L.WatchdogOK = w.err == nil && len(w.found) == 0
	}
	return w
}

// One copy takes, at the nonce the others are at, a set with another member.
func TestFalseSetInOneCopy(t *testing.T) {
	t.Parallel()
	c := newClusterOf(t, sim.Options{Relayers: 3, Founders: 3, Spares: 1})
	c.jump(t, time.Hour)
	c.view(t, cert.VaultValues{}, c.W.Mint(0))
	e := c.Envs[2]
	watch(t, e)
	relay := func(s cert.Signed, to ...contracts.Common) {
		for _, x := range to {
			if _, err := x.Relay(ctx, s); err != nil {
				t.Fatalf("relay: %v (%s)", err, c.W.LastRefusal())
			}
		}
	}
	x := c.W.Ten(0)
	relay(c.W.Sign(c.W.SignerSetFact(1, []int{0, 1, 2}, false), 0, 1),
		x.Token, x.Mint, x.Custody, x.Bonds, x.Exchange, x.Attest, x.Tally, x.Rewards)
	relay(c.W.Sign(c.W.SignerSetFact(1, []int{0, 2, 3}, false), 0, 1), x.Gov)
	c.wantDiffers(t, e)
}
