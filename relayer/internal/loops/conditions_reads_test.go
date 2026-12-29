package loops_test

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// cutRead is the answer of a paid call that the step's deadline cut.
var cutRead = fmt.Errorf("%w: node unreachable: %w", credits.ErrOutcomeUnknown, context.DeadlineExceeded)

// runClock is a clock that every paid read of dayAttest moves.
type runClock struct {
	clock.Clock
	extra time.Duration
}

func (c *runClock) Now() time.Time { return c.Clock.Now().Add(c.extra) }

// dayAttest shows a ConditionsDay of yesterday that lists n relayers, all of them with their four conditions.
type dayAttest struct {
	attestAPI
	n     int
	each  time.Duration
	clk   *runClock
	fail  func(call int, id uint64) error
	bad   map[uint64]bool // a condition of these is false
	calls []uint64
	began []time.Duration // of each call, since the run started
	start time.Time
}

func (a *dayAttest) ConditionsDay(_ context.Context, day uint64) (string, bool, error) {
	ids := make([]string, a.n)
	for i := range ids {
		ids[i] = strconv.Itoa(i)
	}
	return strconv.FormatUint(day, 10) + "|0|" + strings.Join(ids, ","), true, nil
}

func (a *dayAttest) Conditions(_ context.Context, id uint64) (contracts.ConditionsState, error) {
	a.calls = append(a.calls, id)
	a.began = append(a.began, a.clk.Now().Sub(a.start))
	a.clk.extra += a.each
	if a.fail != nil {
		if err := a.fail(len(a.calls), id); err != nil {
			return contracts.ConditionsState{}, err
		}
	}
	all := [4]cert.Tri{cert.True, cert.True, cert.True, cert.True}
	if a.bad[id] {
		all[1] = cert.False
	}
	return contracts.ConditionsState{ID: id, AcceptedDay: uint64(a.clk.Now().UnixMilli() / dayMs), Yesterday: all}, nil
}

type dayRun struct {
	c *cluster
	e *env
	a *dayAttest
}

func newDayRun(t *testing.T, n int) *dayRun {
	t.Helper()
	c := newCluster(t, 3)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	for range 40 { // past the proof depth of the block the long advance left uncertain
		c.W.AdvanceCreditsBlocks(5)
		_, err := e.L.Watch.Update(ctx)
		must(t, err)
	}
	clk := &runClock{Clock: e.L.Clock}
	a := &dayAttest{attestAPI: e.L.Ten.Attest, n: n, clk: clk}
	e.L.Clock, e.L.Ten.Attest = clk, a
	return &dayRun{c, e, a}
}

func (r *dayRun) run(t *testing.T) {
	t.Helper()
	r.e.refresh(t)
	r.a.start = r.a.clk.Now()
	must(t, loops.AdmissionStep(ctx, r.e.L))
}

// signed runs the step once more when what it read is deep, and says whether yesterday's day is signed.
func (r *dayRun) signed(t *testing.T) bool {
	t.Helper()
	r.c.W.AdvanceCreditsBlocks(12)
	r.run(t)
	day := uint64(r.c.W.NowMs()/dayMs) - 1
	_, ok := r.e.signedKey(t, cert.ConditionsDay, strconv.FormatUint(day, 10))
	return ok
}

func (r *dayRun) reads() map[uint64]int {
	m := map[uint64]int{}
	for _, id := range r.a.calls {
		m[id]++
	}
	return m
}

// A read cut at the fourth of seven does not give the day up: a later run reads what is missing and no more.
func TestConditionsDayGoesOnAfterACutRead(t *testing.T) {
	t.Parallel()
	r := newDayRun(t, 7)
	r.a.fail = func(call int, _ uint64) error {
		if call == 4 {
			return cutRead
		}
		return nil
	}
	r.run(t)
	r.run(t)
	if len(r.a.calls) != 4 {
		t.Fatal("asked again at once", r.a.calls)
	}
	r.c.jump(t, 2*time.Minute)
	r.run(t)
	if !r.signed(t) {
		t.Fatal("not signed", r.a.calls, r.e.L.Alarms)
	}
	for id, n := range r.reads() {
		if want := 1; id == 3 && n != 2 || id != 3 && n != want {
			t.Fatal(id, n, r.a.calls)
		}
	}
	if len(r.a.calls) != 8 {
		t.Fatal(r.a.calls)
	}
}

// Sixty-four members take several runs, each paid once, and no read starts without room for it.
func TestConditionsDayOfManyMembersOverSeveralRuns(t *testing.T) {
	t.Parallel()
	for _, each := range []time.Duration{2 * time.Second, 8 * time.Second, 25 * time.Second} {
		r := newDayRun(t, 64)
		r.a.each = each
		runs := 0
		for ; len(r.a.calls) < 64 && runs < 70; runs++ {
			before := len(r.a.calls)
			r.run(t)
			if len(r.a.calls) == before {
				t.Fatal(each, "no progress", before)
			}
			for i, at := range r.a.began[before:] {
				if i > 0 && at+max(each, 5*time.Second) > 15*time.Second {
					t.Fatal(each, "started without room", at)
				}
			}
		}
		if runs < 2 || len(r.reads()) != 64 || len(r.a.calls) != 64 || !r.signed(t) {
			t.Fatal(each, runs, len(r.a.calls), r.e.L.Alarms)
		}
	}
}

// A read that keeps failing is paid for a bounded number of times a day, and not without a wait between.
func TestConditionsDayTriesAreBounded(t *testing.T) {
	t.Parallel()
	r := newDayRun(t, 7)
	r.a.fail = func(int, uint64) error { return cutRead }
	r.run(t)
	r.run(t)
	if len(r.a.calls) != 1 {
		t.Fatal("no wait", len(r.a.calls))
	}
	for range 20 {
		r.c.jump(t, 31*time.Minute)
		r.run(t)
	}
	if len(r.a.calls) != 8 {
		t.Fatal(len(r.a.calls))
	}
}

// An error that is not transient gives the day up at once, as a contradiction does.
func TestConditionsDayNotTransient(t *testing.T) {
	t.Parallel()
	r := newDayRun(t, 7)
	r.a.fail = func(int, uint64) error { return errors.New("credits: refused by the node") }
	r.run(t)
	r.c.jump(t, 31*time.Minute)
	r.run(t)
	if len(r.a.calls) != 1 {
		t.Fatal(len(r.a.calls))
	}

	r = newDayRun(t, 7)
	r.a.bad = map[uint64]bool{2: true}
	r.run(t)
	alarmed := r.e.alarm(loops.AlarmConditionsDiffer)
	r.c.jump(t, 31*time.Minute)
	r.run(t)
	if len(r.a.calls) != 7 || !alarmed || r.signed(t) {
		t.Fatal(len(r.a.calls), r.e.L.Alarms)
	}
}

// What was read is dropped with an uncertain block since, another list of ids or another day.
func TestConditionsDayProgressThatCouldBeStale(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(t *testing.T, r *dayRun){
		"uncertain block": func(t *testing.T, r *dayRun) {
			r.e.refresh(t)
			r.e.L.Health.LastUncertain = r.e.L.Health.Head
			r.a.start = r.a.clk.Now()
			must(t, loops.AdmissionStep(ctx, r.e.L))
		},
		"other ids": func(t *testing.T, r *dayRun) { r.a.n = 8; r.run(t) },
		"next day":  func(t *testing.T, r *dayRun) { r.c.nextDay(t); r.run(t) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newDayRun(t, 7)
			r.a.each = 6 * time.Second
			r.run(t)
			read := len(r.a.calls)
			if read == 0 || read >= 7 {
				t.Fatal(read)
			}
			change(t, r)
			if again := r.a.calls[read:]; len(again) == 0 || again[0] != 0 {
				t.Fatal("kept", r.a.calls)
			}
		})
	}
}

// Nor is what was read before an uncertain block signed once the reading is complete.
func TestConditionsDayReadBeforeAnUncertainBlockIsNotSigned(t *testing.T) {
	t.Parallel()
	r := newDayRun(t, 7)
	r.a.each = 6 * time.Second
	r.run(t)
	r.c.W.AdvanceCreditsBlocks(3)
	r.e.refresh(t)
	uncertain := r.e.L.Health.Head - 1 // after the first run's reads, before the last
	for len(r.a.calls) < 7 {
		r.run(t)
	}
	for range 40 { // past the proof depth of that block: the last reading alone could be signed
		r.c.W.AdvanceCreditsBlocks(5)
		_, err := r.e.L.Watch.Update(ctx)
		must(t, err)
	}
	r.e.refresh(t)
	r.e.L.Health.LastUncertain = uncertain
	before := len(r.a.calls)
	r.a.start = r.a.clk.Now()
	must(t, loops.AdmissionStep(ctx, r.e.L))
	day := uint64(r.c.W.NowMs()/dayMs) - 1
	if _, ok := r.e.signedKey(t, cert.ConditionsDay, strconv.FormatUint(day, 10)); ok {
		t.Fatal("signed", before)
	}
}

// The day's budget of paid reads keeps what was read.
func TestConditionsDayKeepsProgressAtTheBudget(t *testing.T) {
	t.Parallel()
	r := newDayRun(t, 7)
	r.a.fail = func(call int, _ uint64) error {
		if call == 4 {
			return contracts.ErrTimedBudget
		}
		return nil
	}
	r.run(t)
	r.run(t)
	if !r.signed(t) || len(r.a.calls) != 8 || r.reads()[0] != 1 {
		t.Fatal(r.a.calls)
	}
}

type cutTally struct {
	contracts.Tally
	left, calls *int
}

func (c cutTally) Application(ctx context.Context, id uint64) (contracts.ApplicationVotes, bool, error) {
	*c.calls++
	if *c.left > 0 {
		*c.left--
		return contracts.ApplicationVotes{}, false, cutRead
	}
	return c.Tally.Application(ctx, id)
}

func TestVoteOutcomeReadAgainAfterACutRead(t *testing.T) {
	t.Parallel()
	c, _ := applicant(t)
	f := c.voteYes(t, 3)
	e := c.Envs[0]
	left, calls := 1, 0
	e.L.Ten.Tally = cutTally{e.L.Ten.Tally, &left, &calls}
	c.jump(t, 0)
	e.do(t, loops.AdmissionStep, loops.AdmissionStep)
	if calls != 1 {
		t.Fatal("asked again at once", calls)
	}
	c.jump(t, 2*time.Minute)
	c.atDepth(t, []*env{e}, loops.AdmissionStep)
	if _, ok := e.signedKey(t, cert.VoteOutcome, f.Key()); !ok || calls != 2 {
		t.Fatal(ok, calls, e.L.Alarms)
	}
}

type cutWrites struct {
	contracts.Registry
	calls *int
}

func (c cutWrites) Activate(context.Context, uint64) (string, error) {
	*c.calls++
	return "", cutRead
}

func (c cutWrites) UpdateStatus(context.Context, uint64) (string, error) {
	*c.calls++
	return "", cutRead
}

func (c cutWrites) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	l, err := c.Registry.Relayers(ctx)
	if len(l) > 0 {
		l[0].InactiveReasons = 8
	}
	return l, err
}

// A call of unknown outcome is made again after a wait, a bounded number of times a day: the record says each time
// whether it is still wanted.
func TestCallsOfUnknownOutcomeAreBounded(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	calls := 0
	e.do(t, loops.FlagStep)
	e.L.Ten.Registry = cutWrites{e.L.Ten.Registry, &calls}
	e.do(t, loops.FlagStep, loops.FlagStep)
	if calls != 1 {
		t.Fatal("no wait", calls)
	}
	for range 20 {
		c.jump(t, 31*time.Minute)
		e.do(t, loops.FlagStep)
	}
	if calls != 8 {
		t.Fatal(calls)
	}
}

func TestActivateCutIsMadeAgain(t *testing.T) {
	t.Parallel()
	c, id := applicant(t)
	c.voteYes(t, id)
	c.atDepth(t, c.Envs, loops.AdmissionStep)
	c.pipe(t)
	c.pipe(t)
	calls := make([]int, len(c.Envs))
	for i, e := range c.Envs {
		e.L.Ten.Registry = cutWrites{e.L.Ten.Registry, &calls[i]}
	}
	c.conditionsDay(t)
	c.atDepth(t, c.Envs, loops.AdmissionStep)
	c.pipe(t)
	c.pipe(t)
	e := c.Envs[0]
	e.do(t, loops.AdmissionStep)
	before := calls[0]
	e.do(t, loops.AdmissionStep)
	if before == 0 || calls[0] != before {
		t.Fatal("no wait", before, calls[0])
	}
	c.jump(t, 31*time.Minute)
	e.do(t, loops.AdmissionStep)
	if calls[0] != before+1 {
		t.Fatal(before, calls[0])
	}
}

func TestConditionsFlagReadAgainAfterACutRead(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.atDayTime(t, 10*time.Minute)
	node := c.W.Identities[2].NodeWallet
	reads := 0
	e := c.Envs[0]
	e.L.Ten.Attest = attestFlag{e.L.Ten.Attest, node, c.W.NowMs(), contracts.ConditionsState{}, &reads, cutRead}
	e.do(t, loops.FlagStep, loops.FlagStep)
	if reads != 1 {
		t.Fatal("asked again at once", reads)
	}
	c.jump(t, 2*time.Minute)
	e.do(t, loops.FlagStep)
	if reads != 2 || e.alarm(loops.AlarmFlagUnderived) {
		t.Fatal(reads, e.L.Alarms)
	}
}
