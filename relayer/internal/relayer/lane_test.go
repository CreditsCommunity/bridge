// The money lane and its gate (spec 7.5): the cases of the safety argument, one test each.
package relayer_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// switched is an Exchange whose genesis the watchdog finds wrong once bad is set, and that does not answer while
// hang is set.
type switched struct {
	contracts.Exchange
	bad, hang *atomic.Bool
	s         *stuck
	// broken: the genesis cannot be read; slow: run at each reading
	broken *atomic.Bool
	slow   *atomic.Pointer[func()]
}

func (x switched) Genesis(ctx context.Context) ([32]byte, bool, error) {
	if x.slow != nil {
		if f := x.slow.Load(); f != nil {
			(*f)()
		}
	}
	switch {
	case x.broken != nil && x.broken.Load():
		return [32]byte{}, false, errors.New("broken getter")
	case x.hang != nil && x.hang.Load():
		x.s.block()
	case x.bad != nil && x.bad.Load():
		return [32]byte{1}, true, nil
	}
	return x.Exchange.Genesis(ctx)
}

type laneRig struct {
	g         *rig
	x         *node
	bad, hang *atomic.Bool
	s         *stuck
	m         *timers
	broken    *atomic.Bool
	slowly    *atomic.Pointer[func()]
}

// newLane is one relayer, restart checks made, whose watchdog can be made to fail or to hang. It is one of three of
// the set: alone it signs and sends nothing that needs a second signature (newLaneOf).
func newLane(t *testing.T, change func(*relayer.Deps)) laneRig {
	t.Helper()
	return newLaneOf(t, 1, change)
}

// newLaneOf runs n of the three relayers; the lane is the first.
func newLaneOf(t *testing.T, n int, change func(*relayer.Deps)) laneRig {
	t.Helper()
	l := laneRig{g: newRig(t, sim.Options{}, n), bad: &atomic.Bool{}, hang: &atomic.Bool{}, s: newStuck(t), m: &timers{},
		broken: &atomic.Bool{}, slowly: &atomic.Pointer[func()]{}}
	l.x = l.g.Nodes[0]
	l.x.change = func(d *relayer.Deps) {
		d.After = l.m.after
		d.Ten.Exchange = switched{d.Ten.Exchange, l.bad, l.hang, l.s, l.broken, l.slowly}
		if change != nil {
			change(d)
		}
	}
	l.x.restart(t)
	must(t, l.x.r.Recover(ctx))
	return l
}

func (l laneRig) guard(t *testing.T) { t.Helper(); must(t, l.x.r.GuardRun(ctx)) }
func (l laneRig) lane(t *testing.T)  { t.Helper(); must(t, l.x.r.LaneRun(ctx)) }
func (l laneRig) slow(t *testing.T)  { t.Helper(); must(t, l.x.r.SlowRun(ctx)) }

func (l laneRig) deposits(t *testing.T, n int) {
	t.Helper()
	for range n {
		l.g.W.Deposit(user(1), 100_000_000, 0)
	}
	l.g.jump(t, 30*time.Second)
}

// funded has the three relayers of the set mint a deposit of user 1, so that it has csUSDC to burn.
func (l laneRig) funded(t *testing.T) {
	t.Helper()
	d := l.g.W.Deposit(user(1), 100_000_000, 0)
	l.g.jump(t, 30*time.Second)
	l.g.run(t, 8)
	if !l.g.W.Minted(d) {
		t.Fatal("not minted", l.x.r.Alarms())
	}
}

// waiting takes the timer started last, that of the step just entered; the function it returns lets that wait run out.
func (l laneRig) waiting() func() {
	l.m.mu.Lock()
	x := l.m.list[len(l.m.list)-1]
	l.m.mu.Unlock()
	return func() {
		l.g.W.Advance(x.d)
		select {
		case x.c <- l.g.W.Clock.Now():
		default: // fired already
		}
	}
}

// within runs f and fails the test when it does not end.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal(what, "does not end")
	}
}

// pauseAt holds the n-th signature asked for from now on, before the gate is asked.
func pauseAt(r *relayer.Relayer, n int32) (entered, release chan struct{}) {
	entered, release = make(chan struct{}), make(chan struct{})
	var asked atomic.Int32
	r.OnSign(func() {
		if asked.Add(1) == n {
			close(entered)
			<-release
		}
	})
	return entered, release
}

// T2: the failure is found while the lane is in the middle of signing 50 certificates: after the revocation the
// number of signatures is fixed, and after the run only Burn moves.
func TestFailingWatchdogStopsTheLaneInTheMiddleOfAStep(t *testing.T) {
	t.Parallel()
	l := newLaneOf(t, 3, nil)
	l.funded(t)
	burn, err := l.g.W.BurnForEvm(user(1), 10_000_000, common.HexToAddress("0x00000000000000000000000000000000000000a1"))
	must(t, err)
	l.deposits(t, 50)
	l.guard(t)
	before := signedRecords(t, l.x)
	entered, release := pauseAt(l.x.r, 10)
	done := make(chan error, 1)
	go func() { done <- l.x.r.LaneRun(ctx) }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal("the lane never signed ten", err, signedRecords(t, l.x)-before)
	}
	l.bad.Store(true)
	within(t, "the guard", func() { l.guard(t) })
	at := signedRecords(t, l.x)
	if at-before != 9 {
		t.Fatal("signed before the failure", at-before)
	}
	close(release)
	must(t, <-done)
	if n := signedRecords(t, l.x); n != at {
		t.Fatal("signed after the revocation:", n-at)
	}
	l.x.r.OnSign(nil)
	l.slow(t) // the archive takes the burn up
	l.g.jump(t, 30*time.Second)
	l.guard(t)
	l.slow(t)
	l.lane(t)
	if _, ok, err := l.x.st.Cert(cert.Burn, strconv.FormatUint(burn, 10)); err != nil || !ok {
		t.Fatal("no Burn under a failing watchdog", err, l.x.r.Alarms())
	}
	if n := signedRecords(t, l.x); n != at+1 {
		t.Fatal("more than the Burn:", n-at)
	}
}

// T4: a getter of the watchdog never returns. T4b: nothing is signed later than 60 s after the reading began, with
// the guard itself stuck.
func TestHungWatchdogStopsTheLane(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"age", "gives up"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			l := newLane(t, nil)
			l.guard(t)
			l.deposits(t, 1) // 30 s
			l.guard(t)
			l.hang.Store(true)
			done := make(chan error, 1)
			go func() { done <- l.x.r.GuardRun(ctx) }()
			<-l.s.entered
			giveUp := l.waiting()
			if how == "gives up" {
				giveUp()
				must(t, <-done)
				before := signedRecords(t, l.x)
				l.lane(t)
				if n := signedRecords(t, l.x); n != before {
					t.Fatal("signed after the guard gave up", n-before)
				}
				return
			}
			before := signedRecords(t, l.x)
			l.lane(t) // the last finished verdict is young: the lane goes on
			if n := signedRecords(t, l.x); n != before+1 {
				t.Fatal("the lane stopped during a guard run", n-before, l.x.r.Alarms())
			}
			l.deposits(t, 1)
			l.g.W.Advance(31 * time.Second) // 61 s since the reading began
			before = signedRecords(t, l.x)
			l.lane(t)
			if n := signedRecords(t, l.x); n != before {
				t.Fatal("signed under an old verdict", n-before)
			}
			giveUp()
			must(t, <-done)
		})
	}
}

// oddChain answers a lane's reading with a head 3 blocks lower (mode 1), with another hash of the head (2), with an
// error (3), or with the reading it gave when it stopped (4).
type oddChain struct {
	credits.Chain
	mode *atomic.Int32
	at   *atomic.Pointer[credits.SyncInfo]
}

func (c oddChain) Sync(ctx context.Context) (credits.SyncInfo, error) {
	s, err := c.Chain.Sync(ctx)
	switch c.mode.Load() {
	case 3:
		return s, errors.New("no answer")
	case 4:
		if at := c.at.Load(); at != nil {
			return *at, nil
		}
		c.at.Store(&s)
	}
	if c.mode.Load() == 1 {
		s.LastBlock -= 3
		s.CurrRound -= 3
	}
	return s, err
}

func (c oddChain) Blocks(ctx context.Context, from int64, n int) ([]credits.Block, error) {
	out, err := c.Chain.Blocks(ctx, from, n)
	if c.mode.Load() == 2 && len(out) > 0 {
		out[0].Hash = slices.Clone(out[0].Hash)
		out[0].Hash[0] ^= 1
	}
	return out, err
}

// T7, T7b: the lane reads a lower head, or another hash at the same height: nothing is signed until a new verdict
// and proofDepth blocks.
func TestHeadThatGoesBackStopsTheLane(t *testing.T) {
	t.Parallel()
	for name, mode := range map[string]int32{"lower": 1, "other hash": 2} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var odd atomic.Int32
			l := newLane(t, func(d *relayer.Deps) { d.Chain = oddChain{d.Chain, &odd, nil} })
			l.deposits(t, 1)
			l.guard(t)
			before := signedRecords(t, l.x)
			odd.Store(mode)
			l.lane(t)
			odd.Store(0)
			nothing := func(when string) {
				t.Helper()
				if n := signedRecords(t, l.x); n != before {
					t.Fatal("signed", when, n-before)
				}
			}
			nothing("in the run that saw it")
			if l.x.r.Verdict() {
				t.Fatal("the verdict stands after the lane saw blocks gone")
			}
			l.lane(t)
			nothing("before a new verdict")
			l.guard(t)
			l.lane(t)
			nothing("within proofDepth")
			// nor does the gate itself sign then, whoever asks: an operator's command has no step's checks before it
			must(t, l.x.r.Locked(func() error {
				if _, err := l.x.r.ControlEnv().Signer.SignDigest([32]byte{1}); err == nil {
					t.Error("the gate signed within proofDepth of an uncertain block")
				}
				return nil
			}))
			l.g.jump(t, time.Hour)
			l.guard(t)
			l.lane(t)
			if n := signedRecords(t, l.x); n == before {
				t.Fatal("still nothing after proofDepth", l.x.r.Alarms())
			}
		})
	}
}

// T16: the lane is stuck in Submit, which holds the pipeline's lock: a failing watchdog still sends its pause.
func TestStuckSubmitDoesNotHoldThePause(t *testing.T) {
	t.Parallel()
	s := newStuck(t)
	l := newLaneOf(t, 3, func(d *relayer.Deps) { d.Ten.Mint = hungRelay{d.Ten.Mint, s} })
	l.deposits(t, 1)
	for _, x := range l.g.Nodes[1:] { // they sign and publish, and send nothing
		x.change = holdWallet
		x.restart(t)
		x.cycle(t)
	}
	var done chan error
	for n := 0; done == nil; n++ {
		if n == 10 {
			t.Fatal("the lane never sent", l.x.r.Alarms())
		}
		l.g.jump(t, 20*time.Second)
		l.guard(t)
		ran := make(chan error, 1)
		go func() { ran <- l.x.r.LaneRun(ctx) }()
		select {
		case <-s.entered:
			done = ran
		case err := <-ran:
			must(t, err)
		}
	}
	giveUp := l.waiting()
	l.bad.Store(true)
	within(t, "the guard", func() { l.guard(t) })
	if l.g.W.PauseState().Kind == 0 {
		t.Fatal("no pause while the pipeline is held", l.x.r.Alarms())
	}
	giveUp()
	must(t, <-done)
}
