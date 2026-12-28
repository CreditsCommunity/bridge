package loops_test

// The queue of depositors holds every one whose claim Exchange holds: a depositor has no CS for the fee of claimCs, so
// one that leaves the queue waits 30 days (spec 7.6).

import (
	"strconv"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// wave is n deposits at once, taken through the chains until each is converted, by relayers that queue them.
func wave(t *testing.T, x *xcluster, first, n int) (ws [][32]byte) {
	t.Helper()
	x.sell(t, wallet(30000+first), 1_000_000*cs, 100_000)
	for i := range n {
		ws = append(ws, wallet(first+i))
		x.W.Deposit(ws[i], 5*usd, 0)
	}
	x.finalize()
	before := x.claimCount(t)
	for range 100 {
		x.run(t, 1)
		x.settle(t)
		for _, e := range x.Envs {
			e.refresh(t)
			must(t, loops.CreditStep(ctx, e.L))
		}
		x.pipe(t)
		if x.claimCount(t) == before+n {
			return ws
		}
	}
	t.Fatal("converted", x.claimCount(t)-before, "of", n)
	return nil
}

// deliverAll runs the relayers' DeliverStep until nobody has a claim, within rounds.
func deliverAll(t *testing.T, x *xcluster, ws [][32]byte, rounds int) {
	t.Helper()
	for range rounds {
		x.step(t, time.Minute, 0, 1, 2)
		if x.claimCount(t) == 0 {
			break
		}
	}
	m := x.delivered(t)
	for _, w := range ws {
		if m[w] == 0 {
			t.Fatal("claims left", x.claimCount(t), "queued at 0", len(x.book(t, 0).Depositors))
		}
	}
}

// Test300DepositorsOfOneWaveGetTheirCS and the one of 700: more than 256 are queued at once.
func Test300DepositorsOfOneWaveGetTheirCS(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	ws := wave(t, x.xcluster, 2000, 300)
	deliverAll(t, x.xcluster, ws, 60)
}

func Test700DepositorsOfOneWaveGetTheirCS(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	ws := wave(t, x.xcluster, 2000, 700)
	deliverAll(t, x.xcluster, ws, 120)
}

// TestAFullQueueDoesNotKeepANewDepositorOut: 300 depositors whose credit is not applied are queued already.
func TestAFullQueueDoesNotKeepANewDepositorOut(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	var entries []string
	for i := range 300 {
		entries = append(entries, entry(wallet(5000+i), uint64(1_000_000+i), 0))
	}
	for i := range x.Envs {
		x.queueAt(t, i, entries)
	}
	ws := wave(t, x.xcluster, 2000, 1)
	deliverAll(t, x.xcluster, ws, 10)
}

// TestARefusedDepositorStaysQueued: after three refusals a depositor whose claim Exchange still holds is tried again,
// a day later.
func TestARefusedDepositorStaysQueued(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	w := wallet(2000)
	credit, got := x.convert(t, w)
	if got == 0 {
		t.Fatal("no claim")
	}
	x.jump(t, time.Minute)
	x.Envs[0].refresh(t)
	next := x.Envs[0].L.View.NowMs + time.Hour.Milliseconds()
	x.queue(t, []string{`"` + base58.Encode(w[:]) + `":{"Credit":` + strconv.FormatUint(credit, 10) +
		`,"Refusals":3,"NotBeforeMs":` + strconv.FormatInt(next, 10) + `}`})
	x.deliver(t, 0)
	if len(x.book(t, 0).Depositors) != 1 {
		t.Fatal("dropped")
	}
	x.jump(t, 2*time.Hour)
	x.deliver(t, 0)
	if x.delivered(t)[w] != 1 {
		t.Fatal("not sent")
	}
}

// TestDustDoesNotTakeADepositorOut: anybody can send a new depositor 0.001 CS; only from 0.1 CS up does it pay the fee
// of its claimCs, and only then is it left to collect its own.
func TestDustDoesNotTakeADepositorOut(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		own  units.CS
		sent int
	}{
		"0.001 CS":    {1_000, 1},
		"0.099999 CS": {99_999, 1},
		"0.1 CS":      {100_000, 0},
	} {
		t.Run(name, func(t *testing.T) {
			x := newPressure(t, 3)
			w := wallet(2000)
			ws := wave(t, x.xcluster, 2000, 1)
			x.W.SetBalance(w, c.own)
			for range 5 {
				x.step(t, time.Minute, 0, 1, 2)
			}
			if got := x.delivered(t)[ws[0]]; got != c.sent {
				t.Fatal("sent", got)
			}
			if len(x.book(t, 0).Depositors) != 0 {
				t.Fatal("still queued")
			}
		})
	}
}
