package relayer_test

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

// walletRows is Bonds as only the check bonds-wallets, which only alarms, reads it.
type walletRows struct {
	contracts.Bonds
	f    *atomic.Pointer[func() error]
	hang *atomic.Pointer[func()]
}

func (b walletRows) WalletRows(ctx context.Context) (used, bound uint64, err error) {
	if f := b.f.Load(); f != nil {
		if err := (*f)(); err != nil {
			return 0, 0, err
		}
		return 99, 100, nil // nearly full: the check has something to say
	}
	return b.Bonds.WalletRows(ctx)
}

// Health is read by the check bonds, which pauses.
func (b walletRows) Health(ctx context.Context) (contracts.BondsHealth, error) {
	if f := b.hang.Load(); f != nil {
		(*f)()
	}
	return b.Bonds.Health(ctx)
}

type mintContract = contracts.Mint

// mismatched is Mint with a mismatch open, once told: a check that pauses.
type mismatched struct {
	mintContract
	on *atomic.Bool
}

func (m mismatched) Mismatch(ctx context.Context) (contracts.Mismatch, bool, error) {
	if m.on.Load() {
		return contracts.Mismatch{DepositID: 1, HashA: [32]byte{1}, HashB: [32]byte{2}}, true, nil
	}
	return m.mintContract.Mismatch(ctx)
}

type judgedRig struct {
	laneRig
	rows     *atomic.Pointer[func() error]
	mismatch *atomic.Bool
	hang     *atomic.Pointer[func()]
}

func newJudged(t *testing.T) judgedRig {
	t.Helper()
	j := judgedRig{rows: &atomic.Pointer[func() error]{}, mismatch: &atomic.Bool{},
		hang: &atomic.Pointer[func()]{}}
	j.laneRig = newLaneOf(t, 3, func(d *relayer.Deps) {
		d.GuardTen = d.Ten
		d.GuardTen.Bonds = walletRows{d.GuardTen.Bonds, j.rows, j.hang}
		d.GuardTen.Mint = mismatched{d.GuardTen.Mint, j.mismatch}
	})
	j.guard(t)
	if !j.x.r.Verdict() {
		t.Fatal("setup: no verdict", j.x.r.Alarms())
	}
	j.g.jump(t, 5*time.Second)
	return j
}

// held starts a run of the guard whose alarm-only check does not end until release; it returns once the check is in.
func (j judgedRig) held(t *testing.T) (release func(), done chan struct{}) {
	t.Helper()
	in, out := make(chan struct{}), make(chan struct{})
	var once atomic.Bool
	f := func() error {
		if once.CompareAndSwap(false, true) {
			close(in)
		}
		<-out
		return nil
	}
	j.rows.Store(&f)
	done = make(chan struct{})
	go func() {
		defer close(done)
		if err := j.x.r.GuardRun(ctx); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-in:
	case <-time.After(time.Minute):
		t.Fatal("the check was not reached")
	}
	var released atomic.Bool
	release = func() {
		if released.CompareAndSwap(false, true) {
			close(out)
		}
	}
	t.Cleanup(release)
	return release, done
}

// The verdict is there while a check that only alarms is still being read, and what that finds is among the alarms of
// the same run.
func TestASlowAlarmOnlyCheckDoesNotDelayTheVerdict(t *testing.T) {
	t.Parallel()
	j := newJudged(t)
	old := j.x.r.VerdictBegan()
	release, done := j.held(t)
	if j.x.r.VerdictBegan() <= old || !j.x.r.Verdict() {
		t.Fatal("no new verdict while the check is read")
	}
	release()
	<-done
	if !slices.Contains(j.x.r.Alarms(), loops.AlarmBondsWallets) {
		t.Error("alarms of the run", j.x.r.Alarms())
	}
}

// The pause of a failure is sent, and the failed verdict published, before the checks that only alarm.
func TestASlowAlarmOnlyCheckDoesNotDelayThePause(t *testing.T) {
	t.Parallel()
	j := newJudged(t)
	old := j.x.r.VerdictBegan()
	j.mismatch.Store(true)
	release, done := j.held(t)
	if j.g.W.PauseState().Kind == 0 {
		t.Error("not paused")
	}
	if j.x.r.Verdict() || j.x.r.VerdictBegan() == old {
		t.Error("verdict", j.x.r.Verdict(), j.x.r.VerdictBegan()-old)
	}
	release()
	<-done
}

// A check that only alarms and hangs is left as a hung step is; the verdict of that run stays, also through the next
// run of the guard, which cannot start a watchdog; once it ends the guard goes on.
func TestAHungAlarmOnlyCheckTakesNoVerdictBack(t *testing.T) {
	t.Parallel()
	j := newJudged(t)
	old := j.x.r.VerdictBegan()
	release, done := j.held(t)
	j.waiting()()
	<-done
	began := j.x.r.VerdictBegan()
	if began <= old || !j.x.r.Verdict() || !slices.Contains(j.x.r.Alarms(), relayer.AlarmStepHung) {
		t.Fatal("after the wait:", j.x.r.Verdict(), began-old, j.x.r.Alarms())
	}
	j.guard(t)
	if j.x.r.VerdictBegan() != began || !j.x.r.Verdict() {
		t.Fatal("taken back by the next run")
	}
	release()
	j.rows.Store(nil)
	for range 100 {
		j.g.jump(t, time.Second)
		j.guard(t)
		if j.x.r.VerdictBegan() > began {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no verdict again", j.x.r.Alarms())
}

// A check that pauses and hangs still ends the verdict.
func TestAHungJudgedCheckStillRevokes(t *testing.T) {
	t.Parallel()
	j := newJudged(t)
	in, out := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(out) })
	var once atomic.Bool
	f := func() {
		if once.CompareAndSwap(false, true) {
			close(in)
			<-out
		}
	}
	j.hang.Store(&f)
	done := make(chan struct{})
	go func() { defer close(done); _ = j.x.r.GuardRun(ctx) }()
	<-in
	j.waiting()()
	<-done
	if j.x.r.Verdict() || j.x.r.VerdictBegan() != 0 {
		t.Fatal("a verdict stands")
	}
}

// A check that only alarms and fails, or panics, changes nothing of the verdict.
func TestAFailingAlarmOnlyCheckChangesNothing(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]func() error{
		"fails":  func() error { return errors.New("down") },
		"panics": func() error { panic("boom") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			j := newJudged(t)
			old := j.x.r.VerdictBegan()
			j.rows.Store(&f)
			j.guard(t)
			if j.x.r.VerdictBegan() <= old || !j.x.r.Verdict() ||
				!slices.Contains(j.x.r.Alarms(), loops.AlarmWatchdogUnreadable) {
				t.Fatal(j.x.r.Verdict(), j.x.r.Alarms())
			}
		})
	}
}
