//go:build faults && acceptance

package acceptance_test

import (
	"slices"
	"strconv"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// 512 burns and 520 sales to the exchange in one minute: every record is certified, in order, and nothing is lost.
func TestBurstsNothingLost(t *testing.T) {
	t.Parallel()
	const burns, sales, wallets = 512, 520, 65
	c := newCluster(t, options{})
	c.run(2)
	for i := range wallets {
		c.W.Deposit(wallet(i), 50*usdc, 0)
	}
	c.until("funded", 120, func() bool {
		for i := range wallets {
			if c.balance(wallet(i)) == 0 {
				return false
			}
		}
		return true
	})
	c.run(10)
	for i := range burns {
		_, err := c.W.BurnForEvm(wallet(i%wallets), 5*usdc, evmUser(1))
		if err != nil {
			t.Fatal(i, err, c.W.LastRefusal(), c.balance(wallet(i%wallets)))
		}
	}
	for i := range sales {
		_, err := c.W.ToExchange(wallet(i%wallets), usdc, 0)
		must(t, err)
	}
	debits := func() uint64 {
		d, err := c.W.Token(0).Debits(ctx)
		must(t, err)
		return d.Next
	}
	// Custody keeps the last records only: what counts is that each was recorded
	recorded := func() int { return c.applied(cert.Burn) }
	for k := range 600 {
		c.step()
		if k%20 == 0 {
			t.Log(k, "burns recorded", recorded(), "debits", debits())
		}
		if recorded() == burns && debits() >= sales {
			break
		}
	}
	if recorded() != burns || debits() < sales {
		t.Fatal("lost: burns recorded", recorded(), "debits", debits())
	}
	var order []uint64
	for _, r := range c.W.Relays(cert.Burn) {
		if r.Outcome == "applied" {
			id, err := strconv.ParseUint(r.Key, 10, 64)
			must(t, err)
			order = append(order, id)
		}
	}
	if len(order) != burns || !slices.IsSorted(order) {
		t.Fatal("not each once and in order", len(order), slices.IsSorted(order))
	}
}
