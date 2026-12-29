//go:build faults && acceptance

package acceptance_test

import (
	"encoding/binary"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// wallet is the Credits wallet of the n-th user of a crowd.
func wallet(n int) (w [32]byte) {
	w[0] = 0xed
	binary.BigEndian.PutUint16(w[30:], uint16(n))
	return w
}

// 1,000 toExchange(1) from 200 wallets fill the table of open credits (1,024, a quarter kept for a wallet's first;
// the bounds of CsUsdcToken): each accepted one pays at least 0.05 to the fund, the 9th of a wallet is refused `limit`,
// and afterwards a deposit is still credited.
func TestToExchangeSpamThenDeposit(t *testing.T) {
	t.Parallel()
	const wallets, each = 200, 5
	c := newCluster(t, options{})
	c.run(2)
	for i := range wallets {
		c.W.Deposit(wallet(i), 10*usdc, 0)
	}
	c.until("all wallets funded", 80, func() bool { return c.balance(wallet(wallets-1)) > 0 && c.balance(wallet(0)) > 0 })
	c.run(10)
	spender := wallet(wallets)
	c.fund(spender, 20*usdc)
	// each deposit opened one credit already, the conversion for gas
	for range 7 {
		_, err := c.W.ToExchange(spender, usdc, 0)
		must(t, err)
	}
	if _, err := c.W.ToExchange(spender, usdc, 0); err == nil || !strings.Contains(c.W.LastRefusal(), "limit") {
		t.Fatal("a 9th open credit:", err, c.W.LastRefusal())
	}
	before, err := c.W.Token(0).Accounts(ctx)
	must(t, err)
	accepted := 0
	for range each {
		for i := range wallets {
			if _, err := c.W.ToExchange(wallet(i), usdc, 0); err == nil {
				accepted++
			}
		}
	}
	after, err := c.W.Token(0).Accounts(ctx)
	must(t, err)
	// past three quarters of the table only a wallet's first is taken, and by then every wallet has one; the spender's
	// 8 are open with them
	if accepted != 1024-256-8 {
		t.Fatal("accepted", accepted, c.W.LastRefusal())
	}
	if paid := after.Fund - before.Fund; paid < units.CsUSDC(accepted)*50_000 {
		t.Fatal("paid", paid, "for", accepted)
	}
	// the bridge goes on: a deposit mints and its conversion buys or returns
	late := wallet(wallets + 1)
	c.W.SetBalance(user(9), 10*cs)
	_, err = c.W.Ask(user(9), 10*cs, price)
	must(t, err)
	id := c.W.Deposit(late, 5*usdc, price)
	c.until("the late deposit credited", 40, func() bool { return c.W.Credited(id) })
	c.run(40)
	if got, _ := c.W.Chain().Balance(ctx, late); got == 0 && c.balance(late) == 0 || c.paused() {
		t.Fatal("neither bought nor returned; paused", c.paused())
	}
}
