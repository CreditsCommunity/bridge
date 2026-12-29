//go:build faults && acceptance

package acceptance_test

import (
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// At N = 14, T is 7 and the majority 8: a vote outcome signed by seven colluders is refused, and the applicant is not
// activated. With one signature more the same outcome applies, so the refusal is for the count.
func TestVoteOutcomeAtTBelowMajorityRefused(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: sim.Options{Relayers: 14, Spares: 1}})
	c.run(2)
	id := c.apply(14)
	c.run(10)
	must(t, c.W.Tally(0).VoteApplication(ctx, id, true))
	for i := 1; i < 14; i++ {
		if _, decided, err := c.W.Tally(0).VoteOutcome(ctx, id); err == nil && !decided {
			must(t, c.W.Tally(i).VoteApplication(ctx, id, true))
		}
	}
	f, ok, err := c.W.Tally(0).VoteOutcome(ctx, id)
	must(t, err)
	if !ok {
		t.Fatal("no outcome", c.W.LastRefusal())
	}
	before := c.W.Status(14)
	if _, err := c.W.Registry(0).Relay(ctx, c.W.Sign(f, span(0, 7)...)); err == nil {
		t.Fatal("seven signatures applied it")
	}
	if r := c.W.LastRefusal(); !strings.Contains(r, "signature") || c.W.Status(14) != before {
		t.Fatal(r, before, c.W.Status(14))
	}
	_, err = c.W.Registry(0).Relay(ctx, c.W.Sign(f, span(0, 8)...))
	must(t, err)
}

// Review C-2: deposits made while the block is decided but not yet at the vault are all credited.
func TestBlockWithPendingMintOrders(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	id := c.proposed("block", "")
	var ids []uint64
	for i := range 20 {
		ids = append(ids, c.W.Deposit(wallet(i), 10*usdc, 0))
	}
	c.do(0, control.Op{Kind: "execute", ID: id})
	c.until("the vault closed to deposits", 60, func() bool {
		_, err := c.W.TryDeposit(wallet(99), 10*usdc, 0)
		return err != nil
	})
	c.until("every deposit credited", 100, func() bool {
		for _, d := range ids {
			if !c.W.Credited(d) {
				return false
			}
		}
		return true
	})
}
