package loops_test

// Bought CS go straight to the wallet (spec 7.6, revision 9.34): every claim of at least 0.1 CS is delivered once it
// has been left alone for a minute; a smaller one is not worth the delivery before 30 days.

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// TestBoughtCsIsDeliveredAfterAMinute: not before, and one deliverCs of three relayers, whose sends are not seen until
// they are sealed. The wallet holds CS of its own.
func TestBoughtCsIsDeliveredAfterAMinute(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	ws := x.claims(t, 2000, 1) // a second old
	x.W.SetBalance(ws[0], 5*cs)
	q := &deliveryQueue{nowMs: x.W.NowMs}
	for _, e := range x.Envs {
		e.L.Cfg.Credits.SubmitTurn.Duration = testTurn
		e.L.Ten.Exchange = pendingDeliveries{e.L.Ten.Exchange, q}
	}
	x.ticks(t, q, 57*time.Second, 0, 1, 2)
	if q.made != 0 {
		t.Fatal("sent before a minute", q.made)
	}
	x.ticks(t, q, 90*time.Second, 0, 1, 2)
	if q.made != 1 || x.claimed(t, ws) != 0 {
		t.Fatal("calls", q.made, "left", x.claimed(t, ws))
	}
}

// TestCreditsOfOneBatchGiveOneDelivery: each credit starts the minute again.
func TestCreditsOfOneBatchGiveOneDelivery(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	ws := x.claims(t, 2000, 1)
	for i := range 3 {
		x.step(t, 40*time.Second, 0)
		x.relayCredit(t, uint64(1+i), 0, ws[0], usd/2, 0)
	}
	if n := total(x.delivered(t)); n != 0 {
		t.Fatal("sent while the claim grows", n)
	}
	for range 3 {
		x.step(t, 61*time.Second, 0)
	}
	if m := x.delivered(t); m[ws[0]] != 1 || total(m) != 1 || x.claimed(t, ws) != 0 {
		t.Fatal(total(m), x.claimed(t, ws))
	}
}

// TestOnlyFromATenthOfCsBefore30Days: 0.1 CS goes out, 0.09999 waits 30 days.
func TestOnlyFromATenthOfCsBefore30Days(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	worth := x.claimsOf(t, 2000, 1, 10_000)
	small := x.claimsOf(t, 2100, 1, 9_999)
	for w, want := range map[[32]byte]units.CS{worth[0]: 100_000, small[0]: 99_990} {
		if c, err := x.W.Exchange(0).CsClaimable(ctx, w); err != nil || c != want {
			t.Fatal("claim", c, err)
		}
	}
	x.jump(t, time.Hour)
	for range 3 {
		x.step(t, 61*time.Second, 0)
	}
	if m := x.delivered(t); m[worth[0]] != 1 || total(m) != 1 {
		t.Fatal(m[worth[0]], m[small[0]])
	}
	x.jump(t, 30*dayDur)
	for range 3 {
		x.step(t, 61*time.Second, 0)
	}
	if m := x.delivered(t); m[small[0]] != 1 || total(m) != 2 {
		t.Fatal(total(m), m[small[0]])
	}
}

// TestRefusedClaimsHoldNoPlaceAtRest: 20 claims of contracts whose back-off is over go after those never tried, also
// with room in the table.
func TestRefusedClaimsHoldNoPlaceAtRest(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	for _, w := range x.claims(t, 2000, 20) {
		x.W.MarkContract(w)
	}
	x.jump(t, 2*time.Minute)
	for range 3 { // draws, then 16, then the other 4
		x.step(t, 61*time.Second, 0)
	}
	if n := total(x.delivered(t)); n != 20 {
		t.Fatal("tried", n)
	}
	x.jump(t, 11*time.Minute) // the back-off of all 20 is over
	honest := x.claims(t, 2100, 16)
	x.jump(t, 2*time.Minute)
	for range 2 {
		x.step(t, 0, 0)
		x.W.Advance(61 * time.Second)
	}
	m, gone := x.delivered(t), 0
	for _, w := range honest {
		gone += m[w]
	}
	if gone != len(honest) {
		t.Fatal("never tried, and waiting behind the refused", gone)
	}
}
