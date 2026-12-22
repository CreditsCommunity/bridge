package archive

// A replay's records are taken only once the replay has gone on to a state whose snapshot the contract confirms,
// and only while the blocks they come from stand.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// old is a rig whose burns 0..87 left Token, in an hour before the one of the newest snapshot, and whose relayer
// lost its store.
func old(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, cert.TargetToken)
	burns(r.w, 600)
	r.w.nextHour()
	r.w.deepen(10)
	r.a.depth = depth{r.w}
	return r
}

// The replay stops collecting at the last id asked and goes on: what the executor got wrong shows in the next
// snapshot, long after the record.
func TestRecordsAreTakenOnlyWhenALaterSnapshotConfirmsThem(t *testing.T) {
	r := old(t)
	tampered := false
	r.w.tamperReplay = func(s *fakeState) {
		if !tampered && s.NextBurn == 4 {
			tampered = true
			s.Burns[3].Amount++
			s.Acc++
		}
	}
	got, err := r.a.Rebuild(context.Background(), Burns, 0, 10)
	if !errors.Is(err, ErrRebuildMismatch) || got != nil {
		t.Fatalf("got %d records, %v", len(got), err)
	}
	r.a.flush()
	if !slices.Contains(r.alarms, AlarmRebuildMismatch) {
		t.Errorf("alarms %v", r.alarms)
	}
	if _, _, _, ok, _ := r.st.Record("burns", 3); ok {
		t.Error("stored")
	}
}

// Without a snapshot taken after them, records are not accepted: that is no mismatch, it takes the next hour.
func TestRecordsWithoutALaterSnapshotAreNotVerifiedYet(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	burns(r.w, 600) // all within one hour
	r.w.deepen(10)
	r.a.depth = depth{r.w}
	if _, err := r.try(Burns, 3); !errors.Is(err, ErrUnverified) || errors.Is(err, ErrRebuildMismatch) {
		t.Fatalf("got %v", err)
	}
	if _, _, _, ok, _ := r.st.Record("burns", 3); ok {
		t.Error("stored")
	}
	r.w.nextHour()
	r.open()
	r.a.depth = depth{r.w}
	r.get(Burns, 3)
}

// The replay goes on only as far as the first snapshot that confirms, and a snapshot this relayer stored does.
func TestAStoredSnapshotConfirmsAndEndsTheReplay(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	burns(r.w, 20)
	r.w.nextHour()
	r.a.depth = depth{r.w}
	must(t, r.a.keepSnapshots(context.Background()))
	r.w.deepen(10) // read again at depth: now it is trusted
	must(t, r.a.keepSnapshots(context.Background()))
	for range 5 {
		r.w.hours(1)
		burns(r.w, 10)
	}
	r.w.executed = nil
	got, err := r.a.Rebuild(context.Background(), Burns, 0, 5)
	must(t, err)
	// 20 burns, the call that took the snapshot, and no more
	if len(got) != 6 || len(r.w.executed) != 21 {
		t.Errorf("%d records, %d transactions executed", len(got), len(r.w.executed))
	}
}

func TestBlockReplacedDuringTheReplayDropsItsRecords(t *testing.T) {
	cases := map[string]func(r *rig, seq int64){
		"a state block":      func(r *rig, seq int64) { r.w.forks = map[int64]byte{seq: 1} },
		"an uncertain block": func(r *rig, _ int64) { r.w.uncertain = r.w.head },
	}
	for name, replace := range cases {
		t.Run(name, func(t *testing.T) {
			r := old(t)
			// the state block of burn 3: rows are the deploy and its state, then a call and its state each
			seq := r.w.rows[2+2*3+1].ID.Seq
			calls := 0
			r.w.onCall = func() {
				if calls++; calls == 50 {
					replace(r, seq)
				}
			}
			_, err := r.a.Rebuild(context.Background(), Burns, 0, 10)
			if !errors.Is(err, ErrUnverified) {
				t.Fatalf("got %v", err)
			}
			for id := range uint64(11) {
				if _, _, _, ok, _ := r.st.Record("burns", id); ok {
					t.Fatalf("burn %d stored", id)
				}
			}
		})
	}
}

// The same between the replay and the depth: the record is not made final.
func TestUncertainBlockAfterTheReplayDropsTheRecord(t *testing.T) {
	r := old(t)
	_, err := r.try(Burns, 3)
	if !errors.Is(err, ErrNotFinal) {
		t.Fatalf("got %v", err)
	}
	r.w.uncertain = r.w.head
	r.w.gate = make(chan struct{}) // the replay that Step starts again is held
	must(t, r.a.Step(context.Background(), depth{r.w}))
	if _, _, final, _, _ := r.st.Record("burns", 3); final {
		t.Error("final after an uncertain block")
	}
	r.a.Close()
}

// The hashes are read from the node without the archive lock: a node that does not answer stalls nothing else.
func TestBlockReadsDoNotHoldTheArchive(t *testing.T) {
	r, open := evicted(t)
	open()
	ctx := context.Background()
	stored, err := json.Marshal(r.w.state.Burns[len(r.w.state.Burns)-1])
	must(t, err)
	must(t, r.st.PutRecord("burns", 599, stored, 1, true))
	hang := func() (release func()) {
		ch := make(chan struct{})
		r.w.hang, r.w.hung = ch, make(chan struct{}, 1)
		release = sync.OnceFunc(func() { close(ch) })
		t.Cleanup(release) // before the archive is closed, which waits for the replay
		return release
	}
	others := func(when string) {
		within(t, "a stored record "+when, func() {
			if rec, err := r.a.Get(ctx, Burns, 599); err != nil || rec.ID != 599 {
				t.Errorf("got %+v, %v", rec, err)
			}
		})
		within(t, "progress "+when, func() { r.a.Progress() })
	}
	// after the replay, before its records are stored
	r.w.engineClosed.Store(false)
	release := hang()
	if _, err := r.a.Get(ctx, Burns, 3); !errors.Is(err, ErrReplaying) {
		t.Fatalf("got %v", err)
	}
	<-r.w.hung
	others("after the replay")
	release()
	r.a.wg.Wait()
	// in the Step that makes them final
	release = hang()
	done := make(chan error)
	go func() { done <- r.a.Step(ctx, depth{r.w}) }()
	<-r.w.hung
	others("during a Step")
	release()
	must(t, <-done)
	r.w.hang = nil
	r.get(Burns, 3)
}

// The contract's snapshots go by its own clock, which does not follow a block time that steps back: a snapshot
// of a later hour than the record's block time may still have been taken before it.
func TestASnapshotTakenBeforeTheRecordDoesNotConfirmIt(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	r.w.nextHour() // the snapshot of this hour has no burn in it
	r.w.stepBack = hourMs
	burns(r.w, 3)
	r.a.depth = depth{r.w}
	got, err := r.a.Rebuild(context.Background(), Burns, 0, 2)
	if !errors.Is(err, ErrUnverified) || got != nil {
		t.Fatalf("got %d records, %v", len(got), err)
	}
	r.w.hours(2)
	r.w.call("tick")
	got, err = r.a.Rebuild(context.Background(), Burns, 0, 2)
	must(t, err)
	if len(got) != 3 {
		t.Errorf("%d records", len(got))
	}
}

// A block the node does not answer for holds back its own records only, and one Step reads a bounded number.
func TestAStuckBlockReadDoesNotStopTheOthersBecomingFinal(t *testing.T) {
	old := blockReadTimeout
	blockReadTimeout = 50 * time.Millisecond
	defer func() { blockReadTimeout = old }()
	r, open := evicted(t)
	open()
	ctx := context.Background()
	if _, err := r.try(Burns, 0); !errors.Is(err, ErrNotFinal) {
		t.Fatalf("got %v", err)
	}
	_, seq, _, _, err := r.st.Record("burns", 3)
	must(t, err)
	r.w.stuck = map[int64]bool{seq: true}
	finals := func() (n int) {
		for id := range uint64(88) { // the evicted ones
			_, _, final, _, err := r.st.Record("burns", id)
			must(t, err)
			if final {
				n++
			}
		}
		return n
	}
	_ = r.a.Step(ctx, depth{r.w})
	if n := finals(); n == 0 || n > blocksPerStep {
		t.Fatalf("%d final after one Step, want 1 to %d", n, blocksPerStep)
	}
	for range 20 {
		_ = r.a.Step(ctx, depth{r.w})
	}
	if n := finals(); n != 87 {
		t.Errorf("%d final, want all but the one of the stuck block", n)
	}
	r.w.stuck = nil
	must(t, r.a.Step(ctx, depth{r.w}))
	if n := finals(); n != 88 {
		t.Errorf("%d final once the node answers", n)
	}
}
