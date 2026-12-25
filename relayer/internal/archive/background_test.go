package archive

// A replay takes up to an hour: it runs beside the relayer's cycle, never inside it.

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// evicted is a rig whose burns 0..87 left Token and whose relayer lost its store, with replays held back.
func evicted(t *testing.T) (*rig, func()) {
	t.Helper()
	r := newRig(t, cert.TargetToken)
	archived(r, 6, func(int) { burns(r.w, 100) })
	r.wipe()
	r.w.engines = 0
	gate := make(chan struct{})
	r.w.gate = gate
	var once bool
	open := func() {
		if !once {
			once = true
			close(gate)
		}
	}
	t.Cleanup(func() { open(); r.a.Close() })
	return r, open
}

// within fails a call that does not come back while a replay is held.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s waits for the replay", what)
	}
}

func TestGetStartsAReplayAndDoesNotWaitForIt(t *testing.T) {
	r, open := evicted(t)
	ctx := context.Background()
	within(t, "Get", func() {
		if _, err := r.a.Get(ctx, Burns, 3); !errors.Is(err, ErrReplaying) {
			t.Errorf("got %v", err)
		}
	})
	within(t, "Step", func() {
		if err := r.a.Step(ctx, depth{r.w}); err != nil {
			t.Error(err)
		}
		r.w.deepen(10)
		if err := r.a.Step(ctx, depth{r.w}); err != nil {
			t.Error(err)
		}
	})
	within(t, "a stored record", func() {
		if rec, err := r.a.Get(ctx, Burns, 599); err != nil || rec.ID != 599 {
			t.Errorf("got %+v, %v", rec, err)
		}
	})
	within(t, "another id of the contract", func() {
		if _, err := r.a.Get(ctx, Burns, 50); !errors.Is(err, ErrReplaying) {
			t.Errorf("got %v", err)
		}
	})
	progress := r.a.Progress()
	if len(progress) != 1 || progress[0].Contract != "token" || progress[0].Source != Burns || progress[0].Since.IsZero() {
		t.Fatalf("progress %+v", progress)
	}
	if slices.Contains(r.alarms, AlarmReplayLate) || slices.Contains(r.alarms, AlarmArchiveGap) {
		t.Errorf("alarms %v", r.alarms)
	}
	open()
	r.a.wg.Wait()
	// one replay gave every evicted record
	r.drain()
	for _, id := range []uint64{0, 3, 50, 87} {
		if rec, err := r.a.Get(ctx, Burns, id); err != nil || rec.ID != id || !rec.Final {
			t.Errorf("burn %d: %+v, %v", id, rec, err)
		}
	}
	if r.w.engines != 1 || len(r.a.Progress()) != 0 {
		t.Errorf("%d executors, progress %v", r.w.engines, r.a.Progress())
	}
}

func TestCloseStopsAReplay(t *testing.T) {
	r, _ := evicted(t)
	ctx := context.Background()
	if _, err := r.a.Get(ctx, Burns, 3); !errors.Is(err, ErrReplaying) {
		t.Fatalf("got %v", err)
	}
	within(t, "Close", r.a.Close)
	if len(r.a.Progress()) != 0 {
		t.Error("a replay is still running")
	}
	if _, err := r.a.Get(ctx, Burns, 3); !errors.Is(err, ErrClosed) {
		t.Errorf("after Close: %v", err)
	}
}

func TestReplayLateAlarmOnlyAfterTheSLA(t *testing.T) {
	r, _ := evicted(t)
	now := time.Unix(1000, 0)
	r.a.o.Now = func() time.Time { return now }
	r.a.o.SLA = time.Hour
	ctx := context.Background()
	if _, err := r.a.Get(ctx, Burns, 3); !errors.Is(err, ErrReplaying) {
		t.Fatalf("got %v", err)
	}
	for _, step := range []struct {
		after time.Duration
		alarm bool
	}{{59 * time.Minute, false}, {2 * time.Minute, true}} {
		now = now.Add(step.after)
		r.alarms = nil
		must(t, r.a.Step(ctx, depth{r.w}))
		if slices.Contains(r.alarms, AlarmReplayLate) != step.alarm {
			t.Errorf("after %s: %v", step.after, r.alarms)
		}
	}
}

func TestAFailedReplayIsNotRepeatedAtOnce(t *testing.T) {
	r, open := evicted(t)
	open()
	now := time.Unix(1000, 0)
	r.a.o.Now = func() time.Time { return now }
	r.w.codeErr = errors.New("down")
	if _, err := r.try(Burns, 3); !errors.Is(err, ErrArchiveGap) {
		t.Fatalf("got %v", err)
	}
	r.w.codeErr = nil
	if _, err := r.a.Get(context.Background(), Burns, 3); !errors.Is(err, ErrArchiveGap) {
		t.Fatalf("at once: %v", err)
	}
	now = now.Add(retryWait)
	r.a.depth = depth{r.w}
	r.get(Burns, 3)
}

// A replayed record whose block is replaced before it is deep is not made final: it is replayed again.
func TestReplayedRecordOfAReplacedBlockIsReplayedAgain(t *testing.T) {
	r, open := evicted(t)
	open()
	ctx := context.Background()
	r.w.engines = 0
	if _, err := r.try(Burns, 3); !errors.Is(err, ErrNotFinal) {
		t.Fatalf("got %v", err)
	}
	_, seq, final, ok, err := r.st.Record("burns", 3)
	must(t, err)
	if !ok || final {
		t.Fatalf("stored %v final %v", ok, final)
	}
	r.w.forks = map[int64]byte{seq: 1}
	must(t, r.a.Step(ctx, depth{r.w}))
	if _, _, final, _, _ := r.st.Record("burns", 3); final {
		t.Fatal("final in a replaced block")
	}
	r.get(Burns, 3)
	if r.w.engines != 2 {
		t.Errorf("%d replays", r.w.engines)
	}
}

// Limit L3 of the stress tests: a replay that fails (there, an executor that did not start) left no alarm that named
// the cause.
func TestAFailedReplayRaisesAnAlarmOfItsOwn(t *testing.T) {
	r, open := evicted(t)
	open()
	r.w.codeErr = errors.New("down")
	if _, err := r.try(Burns, 3); err == nil {
		t.Fatal("the replay did not fail")
	}
	_ = r.a.Step(context.Background(), depth{r.w}) // the alarms kept by the replay are given at the next call
	if !slices.Contains(r.alarms, AlarmReplayFailed) {
		t.Fatalf("alarms %v", r.alarms)
	}
}
