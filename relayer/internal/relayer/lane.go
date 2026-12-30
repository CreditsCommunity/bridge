// The three loops (spec 7.5, "The money lane and its gate"):
//
//   - the guard reads, runs the watchdog, publishes the verdict and pauses. It waits for no other loop;
//   - the money lane carries deposits, mint orders, burns, debits, credits, the vault's claims and the pipeline;
//   - the slow loop does everything else.
//
// The lane and the slow loop sign only through the gate (gate.go), each with a block watch of its own.
//
// What two loops write, and who owns it:
//
//   - the cursor of the next withdrawal to sign: the lane moves it on, the watchdog moves it back (loops.Rewind);
//   - the noted pauses of Token (the guard's refresh and the slow loop's flags): a lock of package loops;
//   - the stored block hashes and the uncertain block: the watches share one lock (credits.Watch.Share);
//   - the pipeline's queue and relay states: the pipeline's lock, which the guard never takes;
//   - the archive: its own lock. Certificates, signed mints and claims, records: a transaction of the store each,
//     which refuses a second fact for a key;
//   - the steps of one group are all of the slow loop.
package relayer

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/meter"
)

// moneyLane are the steps of the money lane; every step not named here is the slow loop's.
var moneyLane = []string{"Deposit", "MintOrder", "ReportMint", "Burns", "Debits", "Credits", "Withdrawal",
	"Pipe.Collect", "Pipe.Post", "Pipe.Submit", "Deliver", "QueuePay",
	"ClaimPay"}

const (
	// guardInterval is the pause between two runs of the guard while something is open.
	guardInterval = time.Second
	// hotInterval is that of the lane and the slow loop while a certificate signed lately is still on its way: the
	// cycle interval is the idle rhythm, and a deposit or a withdrawal in progress should not wait it out at each of
	// its hops (signed, collected, sent, seen at depth, the next certificate signed).
	hotInterval = 300 * time.Millisecond
)

// errNotRead: a first wave that cannot read Bonds' genesis does nothing.
var errNotRead = errors.New("relayer: first wave: Bonds' genesis could not be read")

// loop is one of the three loops, or the order of the steps of a Cycle.
type loop struct {
	// run keeps the loop to one run at a time.
	run sync.Mutex
	// mu is held while a step of the loop is run and waited for (Locked).
	mu    sync.Mutex
	steps []*task
	// head reads the node's head for the steps of the loop; read is its last reading in this run, cycleHead the head
	// it vouches for no block above.
	head      *task
	read      *loops.Env
	cycleHead int64
	// own: the loop reads the head with its own watch at the start of each run. budget: it leaves off after
	// cycleBudget and goes on there.
	own, budget bool
	// deaf: the reading of this run failed; the loop signs nothing more in it.
	deaf   bool
	resume int
}

// split gives each step to the lane or to the slow loop.
func (r *Relayer) split() {
	for _, t := range r.steps {
		if slices.Contains(moneyLane, t.name) {
			t.loop = r.lane
			r.lane.steps = append(r.lane.steps, t)
		} else {
			t.loop = r.slow
			r.slow.steps = append(r.slow.steps, t)
		}
	}
	r.whole.steps = r.steps
}

// headTask reads the node's head again for l.
func (r *Relayer) headTask(l *loop) *task {
	t := r.guardStep("Head", func(ctx context.Context, e *loops.Env) error {
		return e.Rehead(ctx, l.cycleHead)
	})
	t.loop = l
	return t
}

// basis is the Env the next step of l takes its values from, and the verdict it signs under: the published one, else 0
// with the values of the last run of the guard. head is the H of those values.
func (r *Relayer) basis(l *loop) (e *loops.Env, id uint64, head int64) {
	src := r.latest.Load().env
	if v, ok := r.gate.last(); ok {
		src, id = v.env, v.id
	}
	e = &loops.Env{Self: src.Self, Clock: r.d.Clock}
	e.Adopt(src)
	if l.read != nil {
		e.AdoptReading(l.read)
	}
	return e, id, src.Health.Head
}

// signing says that the steps that sign may run now. A verdict too old to sign under does not stop them here: the gate
// refuses each of its signatures, and a newer one may come while the step runs.
func (r *Relayer) signing() bool {
	_, live := r.gate.last()
	return live && r.recovered.Load() && !r.watchOnly.Load()
}

// freshHead reads the node's head for l: a loop with a watch of its own at the start of its run, and every loop again
// when the reading is older than headAge (stress S3-4): the steps of a slow run would else all find it too old to sign
// with, without a word. A reading that fails leaves a loop of its own nothing to sign with and raises
// AlarmHeadStale; a reading that does not end leaves a Cycle the old head, and step-hung.
func (r *Relayer) freshHead(ctx context.Context, l *loop) {
	e, _, head := r.basis(l)
	if head == 0 || l.deaf || (!l.own || l.read != nil) && e.HeadAge() < headAge {
		return
	}
	t := l.head
	if r.alive(t) || !l.own && r.alive(r.refresh) {
		l.fail()
		return
	}
	l.cycleHead = head
	r.adopt(t.env, e, 0)
	before, _ := r.gate.last()
	if !r.do(ctx, t) {
		l.fail()
		return
	}
	read := &loops.Env{}
	read.AdoptHead(t.env)
	l.read = read
	r.revokeIfBack(before, t.env.Seen)
	r.mu.Lock()
	r.depth = read.Health
	r.mu.Unlock()
}

// fail leaves a loop with a watch of its own nothing to sign with for the rest of its run; the steps of a Cycle keep
// the reading of the guard.
func (l *loop) fail() {
	if l.own {
		l.read, l.deaf = &loops.Env{}, true
	}
}

// runSteps runs the steps of l, from the one its last budget left out.
func (r *Relayer) runSteps(ctx context.Context, l *loop) {
	start, from := r.d.Clock.Now(), l.resume
	l.resume = 0
	for n := range len(l.steps) {
		i := (from + n) % len(l.steps)
		t := l.steps[i]
		if ctx.Err() != nil || r.closed.Load() {
			return
		}
		archiving := t.name == "Archive"
		switch {
		case !archiving && (r.watchOnly.Load() || !r.latest.Load().found.refreshed):
			continue
		case t.signs && !r.signing() || t.vault && r.d.Vault == nil || t.queue && !r.recovered.Load():
			continue
		}
		if l.budget && n > 0 && r.d.Clock.Now().Sub(start) > cycleBudget {
			l.resume = i
			r.log.Warn("the cycle's budget is spent; the next one starts here", "step", t.name)
			return
		}
		if l == r.whole && (t.signs || t.name == "QueuePay" || t.name == "ClaimPay") {
			r.renew(ctx)
		}
		r.freshHead(ctx, l)
		e, id, _ := r.basis(l)
		r.run(ctx, t, e, id)
	}
}

// renew runs the guard again between the steps of a Cycle when its verdict has run out: the guard of a running relayer
// runs beside the steps, and a Cycle whose steps take long would else sign none of what comes after them (stress S3-4).
func (r *Relayer) renew(ctx context.Context) {
	if _, live := r.gate.current(); live {
		return
	}
	if _, standing := r.gate.last(); standing {
		r.guard(ctx)
	}
}

// noteHot keeps what the pipeline says of its work, unless one of its steps is still running: it holds the lock.
func (r *Relayer) noteHot() {
	if !slices.ContainsFunc(r.steps, func(t *task) bool { return t.queue && r.alive(t) }) {
		r.hot.Store(r.pipe.Hot())
	}
}

// GuardRun is one run of the guard.
func (r *Relayer) GuardRun(ctx context.Context) error {
	r.guardLoop.run.Lock()
	defer r.guardLoop.run.Unlock()
	defer meter.Since("(guard)", time.Now())
	if err := r.ready(ctx); err != nil {
		return err
	}
	found := r.guard(ctx)
	if ctx.Err() == nil {
		r.publishStatus(found, false)
	}
	return ctx.Err()
}

// LaneRun is one run of the money lane.
func (r *Relayer) LaneRun(ctx context.Context) error {
	r.lane.run.Lock()
	defer r.lane.run.Unlock()
	defer meter.Since("(lane)", time.Now())
	if err := r.ready(ctx); err != nil {
		return err
	}
	r.lane.read, r.lane.deaf = nil, false
	r.runSteps(ctx, r.lane)
	r.noteHot()
	return ctx.Err()
}

// SlowRun is one run of the slow loop.
func (r *Relayer) SlowRun(ctx context.Context) error {
	r.slow.run.Lock()
	defer r.slow.run.Unlock()
	defer meter.Since("(slow)", time.Now())
	if err := r.ready(ctx); err != nil {
		return err
	}
	r.restartChecks(ctx)
	r.slow.read, r.slow.deaf = nil, false
	r.runSteps(ctx, r.slow)
	r.gather()
	return ctx.Err()
}

// runLoops runs the three loops until ctx ends or the store no longer answers.
func (r *Relayer) runLoops(ctx context.Context) error {
	interval := r.d.Cfg.Relayer.CycleInterval.Duration
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var (
		wg    sync.WaitGroup
		once  sync.Once
		fatal error
	)
	// first is closed after the guard's first run: before it the others would find nothing to do and wait an interval
	first := make(chan struct{})
	var began sync.Once
	loop := func(run func(context.Context) error, open time.Duration, guard bool) {
		defer wg.Done()
		if guard {
			defer began.Do(func() { close(first) })
		} else {
			<-first
		}
		for {
			if err := run(ctx); err != nil && ctx.Err() == nil && !errors.Is(err, errNotRead) {
				once.Do(func() { fatal = err })
				stop()
				return
			}
			if guard {
				began.Do(func() { close(first) })
			}
			pause := interval
			if r.hot.Load() {
				pause = min(interval, open)
			}
			select {
			case <-ctx.Done():
				return
			case <-r.d.After(pause):
			}
		}
	}
	wg.Add(3)
	go loop(r.LaneRun, hotInterval, false)
	go loop(r.SlowRun, hotInterval, false)
	loop(r.GuardRun, guardInterval, true)
	wg.Wait()
	return fatal
}
