package loops_test

// Room in Exchange's claims table (spec 7.6): a new claim of a buy or a conversion is taken only below 768, so from
// 128 claims up the relayers deliver claims below 0.1 CS younger than 30 days too.

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const testTurn = 15 * time.Second

// pressure is a cluster with a full table's worth of credits: their ids follow one another, as Exchange's window asks.
type pressure struct {
	*xcluster
	credit uint64
}

func (x *pressure) nextCredit() uint64 {
	x.credit++
	return x.credit - 1
}

// fill gives n wallets, from first, a claim of 0.05 CS by buying from one ask, gap apart.
func (x *pressure) fill(t *testing.T, first, n int, gap time.Duration) (ws [][32]byte) {
	t.Helper()
	x.sell(t, wallet(30000+first), units.CS(n+1)*20*cs, 100_000)
	for i := range n {
		w := wallet(first + i)
		x.relayCredit(t, x.nextCredit(), 1, w, smallClaim, 0)
		ws = append(ws, w)
		x.W.Advance(gap)
	}
	return ws
}

// convert applies a conversion of 1 csUSDC to w and returns its credit and claim.
func (x *pressure) convert(t *testing.T, w [32]byte) (uint64, units.CS) {
	t.Helper()
	id := x.nextCredit()
	x.sell(t, wallet(40000+int(id)), 20*cs, 100_000)
	x.relayCredit(t, id, 1, w, usd, 0)
	c, err := x.W.Exchange(0).CsClaimable(ctx, w)
	must(t, err)
	return id, c
}

func (x *xcluster) claimCount(t *testing.T) (n int) {
	t.Helper()
	for {
		l, err := x.W.Exchange(0).Claims(ctx, n, 100)
		must(t, err)
		if n += len(l); len(l) < 100 {
			return n
		}
	}
}

// step is one DeliverStep of each of the relayers, then the clock goes on by d.
func (x *xcluster) step(t *testing.T, d time.Duration, relayers ...int) {
	t.Helper()
	for _, i := range relayers {
		x.deliver(t, i)
	}
	x.W.Advance(d)
}

type swept map[string]struct {
	NotBeforeMs int64
	Refusals    int
}

func (x *xcluster) swept(t *testing.T, i int) swept {
	t.Helper()
	raw, ok, err := x.Envs[i].Store.Report("deliveries")
	must(t, err)
	var b struct{ Swept swept }
	if ok {
		must(t, json.Unmarshal(raw, &b))
	}
	return b.Swept
}

func newPressure(t *testing.T, n int) *pressure {
	t.Helper()
	x := newExchange(t, n)
	for _, e := range x.Envs {
		e.L.Cfg.Credits.SubmitTurn.Duration = testTurn
	}
	return &pressure{xcluster: x}
}

// TestFullClaimTableMakesRoomForConversions: with 768 claims of buyers a conversion buys nothing; the relayers deliver
// until the table is below 128, and the next conversion gets its CS.
func TestFullClaimTableMakesRoomForConversions(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	x.fill(t, 2000, 768, 0)
	if _, got := x.convert(t, wallet(9000)); got != 0 || x.claimCount(t) != 768 {
		t.Fatal("the table is not what stops the conversion", got, x.claimCount(t))
	}
	for range 40 {
		x.step(t, 61*time.Second, 0, 1, 2)
	}
	if n := x.claimCount(t); n != 127 {
		t.Fatal("claims", n)
	}
	if n := total(x.delivered(t)); n != 641 {
		t.Fatal("delivered", n)
	}
	if _, got := x.convert(t, wallet(9001)); got == 0 {
		t.Fatal("the conversion bought nothing")
	}
}

// TestBelow128ClaimsNothingChanges: 127 claims of a day are left alone; with one more, the oldest alone goes out.
func TestBelow128ClaimsNothingChanges(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	ws := x.fill(t, 2000, 127, time.Second)
	x.jump(t, dayDur)
	for range 4 {
		x.step(t, 61*time.Second, 0, 1, 2)
	}
	if n := total(x.delivered(t)); n != 0 || len(x.swept(t, 0)) != 0 {
		t.Fatal(n, len(x.swept(t, 0)))
	}
	x.fill(t, 2600, 1, 0)
	x.step(t, 61*time.Second, 0)
	if s := x.swept(t, 0); len(s) != 1 {
		t.Fatal("turns drawn", len(s))
	}
	for range 4 {
		x.step(t, 61*time.Second, 0, 1, 2)
	}
	if m := x.delivered(t); total(m) != 1 || m[ws[0]] != 1 {
		t.Fatal(total(m), m[ws[0]])
	}
}

// TestPressureLeavesAClaimTenMinutes: below 256 claims a claim younger than 10 minutes is its owner's to collect.
func TestPressureLeavesAClaimTenMinutes(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	old := x.fill(t, 2000, 3, 0)
	x.W.Advance(5 * time.Minute)
	x.fill(t, 2100, 252, 0) // 255 claims
	for range 3 {
		x.step(t, 61*time.Second, 0)
	}
	if n := total(x.delivered(t)); n != 0 {
		t.Fatal("delivered before 10 minutes", n)
	}
	x.W.Advance(2 * time.Minute)
	x.step(t, 61*time.Second, 0)
	x.step(t, 0, 0)
	m := x.delivered(t)
	if total(m) != 3 || m[old[0]] != 1 || m[old[1]] != 1 || m[old[2]] != 1 {
		t.Fatal("not the three of 10 minutes", total(m))
	}
}

// TestFrom256ClaimsNoMinimumAge: from 256 claims up the youngest go out too.
func TestFrom256ClaimsNoMinimumAge(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	x.fill(t, 2000, 256, 0)
	x.step(t, 61*time.Second, 0)
	x.step(t, 0, 0)
	if n := total(x.delivered(t)); n != 16 {
		t.Fatal(n)
	}
}

// TestUndeliverableClaimsHoldNoPlaceUnderPressure: 600 claims of contracts, the oldest, and the 30 behind them.
func TestUndeliverableClaimsHoldNoPlaceUnderPressure(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	bad := x.fill(t, 2000, 600, 0)
	for _, w := range bad {
		x.W.MarkContract(w)
	}
	x.W.Advance(time.Second)
	honest := x.fill(t, 3000, 30, 0)
	x.W.Advance(time.Hour)
	x.jump(t, 0)
	// 600 refusals are 38 steps of 16, and each step comes 61 s after the one before: the first refused are due again
	// after 10, and are not to go before those never tried
	steps := 0
	for ; steps < 60; steps++ {
		x.step(t, 61*time.Second, 0)
		m, gone := x.delivered(t), 0
		for _, w := range honest {
			gone += m[w]
		}
		if gone == len(honest) {
			break
		}
	}
	t.Log("steps", steps+1)
	if steps == 60 {
		t.Fatal("the deliverable claims did not go out")
	}
	for _, w := range honest {
		if n := x.delivered(t)[w]; n != 1 {
			t.Fatal("delivered", n)
		}
	}
	x.step(t, 0, 0) // the last sent are seen to be gone
	if n := len(x.swept(t, 0)); n > x.claimCount(t) {
		t.Fatal("back-off of more claims than there are", n)
	}
}

// TestPressureTurnIsTheSameForEveryRelayer: a claim that only the pressure rule selects has its turn by the wallet and
// its time, so of seven relayers exactly one goes at once.
func TestPressureTurnIsTheSameForEveryRelayer(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 7)
	x.fill(t, 2000, 136, 0)
	x.jump(t, time.Hour)
	for i := range 7 {
		x.deliver(t, i)
	}
	first := x.swept(t, 0)
	if len(first) != 9 {
		t.Fatal("selected", len(first))
	}
	now := x.Envs[0].L.View.NowMs
	for k := range first {
		atOnce := 0
		for i := range 7 {
			d, ok := x.swept(t, i)[k]
			if !ok {
				t.Fatal("not selected by", i)
			}
			if d.NotBeforeMs == now+1 {
				atOnce++
			}
		}
		if atOnce != 1 {
			t.Fatal("relayers that go at once", atOnce)
		}
	}
}

// TestTurnIsForgottenWhenThePressureEnds: a turn drawn and not used is drawn again the next time, not long due.
func TestTurnIsForgottenWhenThePressureEnds(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	ws := x.fill(t, 2000, 131, time.Second)
	x.jump(t, time.Hour)
	x.step(t, time.Minute, 0) // draws
	if n := len(x.swept(t, 0)); n != 4 {
		t.Fatal("turns drawn", n)
	}
	// the owners of the youngest collect theirs
	for _, w := range ws[127:] {
		must(t, x.W.Exchange(1).DeliverCs(ctx, w))
	}
	x.step(t, 0, 0)
	if n := len(x.swept(t, 0)); n != 0 || total(x.delivered(t)) != 4 {
		t.Fatal("turns kept", n, total(x.delivered(t)))
	}
}

// TestSevenRelayersPayOnceForEachSweptClaim: 300 claims of 30 days and 127 younger ones; seven relayers in turn pay 300 calls.
func TestSevenRelayersPayOnceForEachSweptClaim(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 7)
	old := x.fill(t, 2000, 300, 0)
	x.W.Advance(31 * dayDur)
	x.fill(t, 3000, 127, 0)
	x.jump(t, time.Hour)
	for range 80 {
		x.step(t, testTurn, 0, 1, 2, 3, 4, 5, 6)
	}
	m := x.delivered(t)
	for _, w := range old {
		if m[w] != 1 {
			t.Fatal("calls for a claim", m[w])
		}
	}
	if total(m) != 300 || x.claimCount(t) != 127 {
		t.Fatal(total(m), x.claimCount(t))
	}
}

// TestDepositorIsNotSweptBeforeItsTurn: a queued depositor's claim is the depositor path's, also from 256 claims up
// where the youngest are swept.
func TestDepositorIsNotSweptBeforeItsTurn(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	// the depositor's claim is the oldest: the first that the pressure rule would take
	depositor := wallet(9000)
	credit, got := x.convert(t, depositor)
	if got == 0 {
		t.Fatal("no claim")
	}
	x.W.Advance(time.Minute)
	x.fill(t, 2000, 255, 0)
	must(t, x.Envs[0].Store.PutReport("deliveries",
		[]byte(`{"Depositors":{"`+base58.Encode(depositor[:])+`":{"Credit":`+strconv.FormatUint(credit, 10)+`}}}`)))
	x.jump(t, time.Hour)
	x.deliver(t, 0)
	if _, ok := x.swept(t, 0)[base58.Encode(depositor[:])]; ok {
		t.Fatal("swept beside its queue")
	}
	x.W.Advance(3 * time.Minute)
	x.deliver(t, 0)
	// the depositor goes first of the step's 16
	if m := x.delivered(t); m[depositor] != 1 || total(m) != 16 {
		t.Fatal(m[depositor], total(m))
	}
}

// TestDepositorsDeliveryCountsForTheRoom: at 128 claims the depositor's delivery brings the table below, and no other
// claim goes.
func TestDepositorsDeliveryCountsForTheRoom(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	x.fill(t, 2000, 127, 0)
	depositor := wallet(9000)
	credit, got := x.convert(t, depositor)
	if got == 0 {
		t.Fatal("no claim")
	}
	x.jump(t, time.Hour)
	// its turn comes a minute after the step that draws the others'
	x.Envs[0].refresh(t)
	must(t, x.Envs[0].Store.PutReport("deliveries", []byte(`{"Depositors":{"`+base58.Encode(depositor[:])+
		`":{"Credit":`+strconv.FormatUint(credit, 10)+`,"NotBeforeMs":`+
		strconv.FormatInt(x.Envs[0].L.View.NowMs+60_000, 10)+`}}}`)))
	x.step(t, 3*time.Minute, 0)
	if n := total(x.delivered(t)); n != 0 || len(x.swept(t, 0)) != 1 {
		t.Fatal("not one turn drawn and nothing sent", n, len(x.swept(t, 0)))
	}
	x.step(t, 0, 0)
	if m := x.delivered(t); total(m) != 1 || m[depositor] != 1 {
		t.Fatal(total(m), m[depositor])
	}
}
