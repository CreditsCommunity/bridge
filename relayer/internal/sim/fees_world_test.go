package sim_test

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// A mint order waiting while the rate is cut or raised keeps its fee, and Token takes it: supply = minted − burnt with
// the fees in the fund; a withdrawal pays the rate of its own time.
func TestBridgeFeeWaitingOrdersAndRateChanges(t *testing.T) {
	w := world(3, 0)
	ids := []uint64{w.Deposit(user(1), 1000*usd, 0), w.Deposit(user(2), 1000*usd, 0)}
	for _, id := range ids {
		f := w.MintFact(id)
		must(t, w.Mint(0).Mint(ctx, f, w.Sign(f, 0, 1).Sigs))
	}
	apply := func(id uint64) {
		t.Helper()
		o, _, err := w.Mint(0).Order(ctx, id)
		must(t, err)
		r, err := w.Token(0).Relay(ctx, w.Sign(o.Fact(), 0, 1))
		applied(t, w, r, err)
	}
	first, _, err := w.Mint(0).Order(ctx, ids[0])
	must(t, err)
	if first.Fee < 5*usd { // 0.5 % of 1,000, and the conversion's swap fee
		t.Fatalf("fee %v", first.Fee)
	}
	cut := decide(t, w, "param", "bridgeFeeRate", "0", seq(2))
	relay(t, w, w.Token(0), cut, seq(2))
	apply(ids[0])
	raise := decide(t, w, "param", "bridgeFeeRate", "0.01", seq(2))
	r, err := w.Token(0).Relay(ctx, w.Sign(raise, 0, 1))
	must(t, err)
	if r.Answer != "pending" {
		t.Fatalf("%+v", r)
	}
	apply(ids[1])
	a, err := w.Token(0).Accounts(ctx)
	must(t, err)
	// a slice may have moved part of the fund to EXCHANGE, beside the two conversions
	in := 2 * (first.Fee + first.Conversion)
	if a.Fund+a.Exchange != in || a.Supply != 2000*usd {
		t.Fatalf("%+v", a)
	}
	// cut in force: the minimum alone
	wid, err := w.BurnForEvm(user(1), 100*usd, evmUser)
	must(t, err)
	b, _, err := w.Token(0).Burn(ctx, wid)
	must(t, err)
	if b.Amount != 100*usd-50_000 {
		t.Fatalf("burn %v", b.Amount)
	}
	w.Advance(week)
	must(t, w.Token(0).Register(ctx))
	wid, err = w.BurnForEvm(user(1), 100*usd, evmUser)
	must(t, err)
	b, _, err = w.Token(0).Burn(ctx, wid)
	must(t, err)
	if b.Amount != units.CsUSDC(99*usd) {
		t.Fatalf("burn %v", b.Amount)
	}
	a, err = w.Token(0).Accounts(ctx)
	must(t, err)
	if a.Supply != 2000*usd-(100*usd-50_000)-99*usd || a.Fund+a.Exchange != in+50_000+usd {
		t.Fatalf("%+v", a)
	}
}
