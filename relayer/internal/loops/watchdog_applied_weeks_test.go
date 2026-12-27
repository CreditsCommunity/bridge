package loops_test

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// payParts delivers every part of Rewards' epoch ep to Exchange, signed by signers.
func (c *cluster) payParts(t *testing.T, ep, parts uint64, signers []int) {
	t.Helper()
	for n := range uint32(parts) {
		p, ok, err := c.W.Rewards(0).Payout(ctx, ep, n)
		must(t, err)
		if !ok {
			t.Fatal("no part of", ep, n)
		}
		rows, err := payoutShares(p)
		must(t, err)
		f, err := cert.NewPayout(ep, n, rows)
		must(t, err)
		if _, err := c.W.Exchange(0).Relay(ctx, c.W.Sign(f, signers...)); err != nil {
			t.Fatal(err, c.W.LastRefusal())
		}
	}
}

// Ten honest weeks, with credits, orders and payouts flowing and some always on their way; a part nobody delivers; a
// relayer down for four of them and back; a replaced stretch; a set change. Nothing differs, and no run stays not
// complete.
func TestHonestWeeks(t *testing.T) {
	t.Parallel()
	for _, members := range []int{2, 7} {
		t.Run(strconv.Itoa(members)+" eligible", func(t *testing.T) {
			t.Parallel()
			honestWeeks(t, members)
		})
	}
}

func honestWeeks(t *testing.T, eligible int) {
	const (
		weeks, unpaid, replaced, setChange = 10, 3, 4, 6
		awayFrom, awayTo                   = 2, 6
	)
	founders := max(4, eligible)
	c := newClusterOf(t, sim.Options{Relayers: founders, Founders: founders, Spares: 1})
	donors(c)
	advanceTo(t, c.W, 0, time.Minute)
	for _, e := range c.Envs {
		e.run(t, loops.PayeesStep)
	}
	var signers []int
	for i := range founders/2 + 2 {
		signers = append(signers, i)
	}
	done := make([]uint64, founders)
	for i := range done {
		if i < eligible {
			done[i] = 100
		}
	}
	steady, back := c.Envs[1], c.Envs[2]
	view := func() {
		f, err := cert.NewVaultView(uint64(c.W.NowMs()/3_600_000), cert.VaultValues{})
		must(t, err)
		if _, err := c.W.Mint(0).Relay(ctx, c.W.Sign(f, signers...)); err != nil {
			t.Fatal("view", err, c.W.LastRefusal())
		}
	}
	// a wallet for each week's credit, with CS to send
	view()
	var funds []uint64
	for ep := range weeks {
		funds = append(funds, c.W.Deposit(user(byte(10+ep)), 100*usd, 0))
	}
	c.finalize()
	for _, o := range c.mintAll(t, c.mintSigned(funds, signers...), funds) {
		c.relayOrders(t, []contracts.OrderRecord{o}, signers...)
	}
	look := func(ep int, when string) {
		for _, e := range []*env{steady, back} {
			if e == back && ep >= awayFrom && ep < awayTo {
				continue
			}
			var w runOutcome
			for range 4 {
				w = c.clocked(t, e, 1)
				for _, f := range w.found {
					// after the set change the copies this test leaves alone lag, which is another check's business
					if f.Check == "copies" {
						continue
					}
					t.Fatalf("relayer %d, epoch %d, %s: %s %v", e.I, ep, when, f.Check, f.Details)
				}
				deepen(c.W)
			}
			if w.err != nil {
				t.Fatalf("relayer %d, epoch %d, %s: not complete: %v", e.I, ep, when, w.err)
			}
		}
	}
	for ep := range weeks {
		advanceTo(t, c.W, ep+1, 20*time.Minute)
		if ep > 0 {
			for _, x := range c.Envs {
				x.run(t, loops.PayeesStep)
			}
		}
		if ep == replaced {
			c.W.ReplaceCreditsBlock(steady.L.Health.Head)
			deepen(c.W)
			// seen before a jump primes the stored hashes again
			must(t, steady.L.Refresh(ctx))
			if steady.L.Health.LastUncertain == 0 {
				t.Fatal("the replaced block was not seen")
			}
		}
		if ep == setChange {
			// the last member rotates its key: Registry records set 1, and the copies take it
			c.rotate(t, founders-1, newKey(t))
			rec, ok, err := c.W.Registry(0).SignerSetRecord(ctx, -1)
			must(t, err)
			if !ok || rec.Nonce != 1 {
				t.Fatalf("%+v", rec)
			}
			f, err := cert.NewSignerSet(rec.Nonce, rec.Members, rec.FreezeFounders)
			must(t, err)
			set := c.W.Sign(f, signers...)
			for _, target := range []cert.Target{cert.TargetToken, cert.TargetExchange, cert.TargetMint, cert.TargetRewards} {
				if _, err := c.W.Ten(0).Target(target).Relay(ctx, set); err != nil {
					t.Fatal(target, err, c.W.LastRefusal())
				}
			}
			// its old key signs no longer
			signers = slices.DeleteFunc(signers, func(i int) bool { return i == founders-1 })
		}
		view()
		// last week's order and credit arrive, this week's stay on their way through the first look
		ids := c.deposited(2)
		orders := c.mintAll(t, c.mintSigned(ids, signers...), ids)
		id, err := c.W.ToExchange(user(byte(10+ep)), 2*usd, 0)
		if err != nil {
			t.Fatal(err, "|", c.W.LastRefusal())
		}
		credit, _, err := c.W.Token(0).Credit(ctx, id)
		must(t, err)
		for _, src := range allSources {
			relayRewards(t, c.W, mustFactOf(t)(cert.NewParticipation(uint64(ep), src, partRows(c.W, 100, done...))),
				signers...)
		}
		c.pipe(t)
		c.Envs[0].closeAfterDelay(t)
		acc, err := c.W.Rewards(0).Accounting(ctx, uint64(ep))
		must(t, err)
		if !acc.Closed {
			// without every payee list it closes after its wait
			advanceTo(t, c.W, ep+1, 72*time.Hour)
			view()
			c.Envs[0].closeAfterDelay(t)
			acc, err = c.W.Rewards(0).Accounting(ctx, uint64(ep))
			must(t, err)
		}
		if !acc.Closed || acc.Parts == 0 {
			t.Fatalf("epoch %d: %+v", ep, acc)
		}
		look(ep, "on its way")
		c.relayOrders(t, []contracts.OrderRecord{orders[ids[0]]}, signers...)
		_, err = c.W.Exchange(0).Relay(ctx, c.W.Sign(credit.Fact(), signers...))
		must(t, err)
		if ep != unpaid {
			c.payParts(t, uint64(ep), acc.Parts, signers)
		}
		look(ep, "delivered")
		c.relayOrders(t, []contracts.OrderRecord{orders[ids[1]]}, signers...)
	}
}
