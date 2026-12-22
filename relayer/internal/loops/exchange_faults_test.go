//go:build faults

package loops_test

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// TestFalseCreditFaultBoundedByCaps: a majority signs a credit of 500,000; Exchange applies it as one that buys
// nothing above MAX_CREDIT, and its debit is void in Token, which keeps the credit's residual in EXCHANGE (I23).
func TestFalseCreditFaultBoundedByCaps(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 5)
	for i, e := range x.Envs {
		if i < 3 {
			e.fault(t, "false-cert=ExchangeCredit")
			// fault restarted the relayer: its archive goes back in
			x.rewire(i)
		}
	}
	x.sell(t, wallet(1), 1000*cs, 100_000)
	u := wallet(7)
	x.toExchange(t, u, 50*usd)
	held, ok, err := x.W.Token(0).Credit(ctx, 0)
	must(t, err)
	if !ok || held.Residual == 0 {
		t.Fatal("no residual", held)
	}
	x.settle(t)
	for _, e := range x.Envs[:3] {
		e.refresh(t)
		must(t, loops.CreditStep(ctx, e.L))
	}
	x.pipe(t)
	a, err := x.W.Exchange(0).CreditApplied(ctx, 0)
	must(t, err)
	if a.Amount != 500_000*usd || a.Spent != 0 {
		t.Fatalf("%+v (%v)", a, x.W.Relays(cert.ExchangeCredit))
	}
	x.W.Advance(40 * time.Second)
	x.settle(t)
	for i := range 5 {
		x.debitStep(t, i)
	}
	x.pipe(t)
	d := x.tokenDebits(t)
	after, _, err := x.W.Token(0).Credit(ctx, 0)
	must(t, err)
	s, err := x.W.Token(0).Shortfalls(ctx)
	must(t, err)
	if d.Next != 1 || d.Void != 1 || d.Paid != 0 || s.Count != 0 || after.Residual != held.Residual {
		t.Fatal(d, s, held.Residual, after.Residual)
	}
}

// rewire gives a restarted relayer its archive again.
func (x *xcluster) rewire(i int) {
	arch := x.arch
	x.wire(x.Envs[i])
	arch[i] = x.arch[len(x.arch)-1]
	x.arch = arch
}
