package sim

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// getCreditWindow reads no block time (spec 9.30): a free getter, at the hour of Exchange's last call.
func TestSimCreditWindowIsThatOfTheLastCall(t *testing.T) {
	w := NewWorld(Options{})
	x := w.Exchange(0)
	_, _, ceil := w.Band()
	w.SetBalance(wallet(2), 1_000*oneCS)
	if _, err := w.Ask(wallet(2), 100*oneCS, ceil); err != nil {
		t.Fatal(err)
	}
	if _, err := x.Relay(bctx, w.Sign(creditFact(0, 1, wallet(1), 10*usdc), both...)); err != nil {
		t.Fatal(err)
	}
	spent := func() units.CsUSDC {
		t.Helper()
		c, err := x.CreditWindow(bctx)
		if err != nil {
			t.Fatal(err)
		}
		return c.Applied24h
	}
	w.AdvanceCreditsBlocks(1)
	held := spent()
	if held == 0 {
		t.Fatal("nothing spent")
	}
	w.Advance(25 * time.Hour)
	if got := spent(); got != held {
		t.Fatalf("the room grew without a call: %v, was %v", got, held)
	}
	if err := x.Register(bctx); err != nil {
		t.Fatal(err)
	}
	w.AdvanceCreditsBlocks(1)
	if got := spent(); got != 0 {
		t.Fatalf("after a call: %v", got)
	}
	if w.TimedReads(0) != 0 {
		t.Fatal("a read was paid")
	}
}
