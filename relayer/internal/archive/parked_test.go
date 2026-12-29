package archive

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// The rows of a bucket Token no longer shows are read from a replay of its history, at the moment it was made.
func TestParkedRowsFromTheReplay(t *testing.T) {
	w := newWorld(cert.TargetToken)
	for range 7 {
		w.call("park")
	}
	a := New(openStore(t), nil, nil, func() contracts.Ten { return contracts.Ten{Token: liveToken{w: w}} },
		Options{Chain: w, Replayer: w.replayer(), Contracts: map[cert.Target][32]byte{cert.TargetToken: w.contract}})
	t.Cleanup(a.Close)
	get := func(bucket uint64) ([]contracts.ParkedRow, error) {
		got, err := parkedOf(t, a, bucket)
		return got[bucket], err
	}
	for _, bucket := range []uint64{1, 0} {
		rows, err := get(bucket)
		must(t, err)
		if len(rows) != 256 || rows[255].Wallet != ([32]byte{0: byte(bucket), 31: 255}) || rows[0].Amount != 20_000 {
			t.Fatalf("bucket %d: %d rows", bucket, len(rows))
		}
	}
	if _, err := get(7); !errors.Is(err, ErrNotFound) {
		t.Fatal("a bucket that was never made", err)
	}
}

// parkedOf asks for buckets until no replay is running for them, and gives what was handed over.
func parkedOf(t *testing.T, a *Archive, buckets ...uint64) (map[uint64][]contracts.ParkedRow, error) {
	t.Helper()
	all := map[uint64][]contracts.ParkedRow{}
	for range 1000 {
		var missing []uint64
		for _, b := range buckets {
			if all[b] == nil {
				missing = append(missing, b)
			}
		}
		if len(missing) == 0 {
			return all, nil
		}
		got, err := a.ParkedRows(context.Background(), missing)
		maps.Copy(all, got)
		if err != nil && !errors.Is(err, ErrReplaying) {
			return all, err
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the replay does not end")
	return nil, nil
}

// parkedRig is an archive of Token after parks parkings, its executor held until the gate is closed.
func parkedRig(t *testing.T, parks int) (*world, *Archive) {
	t.Helper()
	w := newWorld(cert.TargetToken)
	for range parks {
		w.call("park")
	}
	a := New(openStore(t), nil, nil, func() contracts.Ten { return contracts.Ten{Token: liveToken{w: w}} },
		Options{Chain: w, Replayer: w.replayer(), Contracts: map[cert.Target][32]byte{cert.TargetToken: w.contract}})
	t.Cleanup(a.Close)
	return w, a
}

func (a *Archive) wantBurns() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.request(Burns, 0, 0, 0)
}

func (a *Archive) jobOver(t *testing.T) error {
	t.Helper()
	for range 1000 {
		a.mu.Lock()
		j := a.jobs[cert.TargetToken]
		over := j != nil && j.over
		var err error
		if over {
			err = j.err
		}
		a.mu.Unlock()
		if over {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the replay does not end")
	return nil
}

// A relayer that joins late misses many buckets: one replay reads them all.
func TestParkedRowsOfManyBucketsInOneReplay(t *testing.T) {
	w, a := parkedRig(t, 24)
	var buckets []uint64
	for b := range uint64(20) {
		buckets = append(buckets, b)
	}
	got, err := parkedOf(t, a, buckets...)
	must(t, err)
	for _, b := range buckets {
		if len(got[b]) != 256 || got[b][3].Wallet != ([32]byte{0: byte(b), 31: 3}) {
			t.Fatal(b, len(got[b]))
		}
	}
	if w.engines != 1 {
		t.Fatal(w.engines, "replays")
	}
}

// Burns wanted while a parked pass runs go first: the pass stops, and goes on later.
func TestBurnsGoBeforeAParkedReplay(t *testing.T) {
	w, a := parkedRig(t, 20)
	w.gate = make(chan struct{})
	all := []uint64{0, 5, 10, 19}
	if _, err := a.ParkedRows(context.Background(), all); !errors.Is(err, ErrReplaying) {
		t.Fatal(err)
	}
	for len(a.Progress()) == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // the pass holds the executor's slot
	if err := a.wantBurns(); !errors.Is(err, ErrReplaying) {
		t.Fatal(err)
	}
	close(w.gate)
	_ = a.jobOver(t) // nothing confirms it: all the same it has run
	got, err := parkedOf(t, a, all...)
	must(t, err)
	if len(got) != len(all) || w.engines != 3 {
		t.Fatalf("%d buckets, %d replays: want the pass stopped, the burns, the pass again", len(got), w.engines)
	}
}

// A parked pass waits for the replays of others.
func TestParkedReplayWaitsForOthers(t *testing.T) {
	w, a := parkedRig(t, 3)
	w.gate = make(chan struct{})
	if err := a.wantBurns(); !errors.Is(err, ErrReplaying) {
		t.Fatal(err)
	}
	if _, err := a.ParkedRows(context.Background(), []uint64{0}); !errors.Is(err, ErrReplaying) {
		t.Fatal(err)
	}
	if p := a.Progress(); len(p) != 1 || p[0].Source != Burns {
		t.Fatal(p)
	}
	close(w.gate)
	_ = a.jobOver(t)
	got, err := parkedOf(t, a, 0)
	must(t, err)
	if len(got[0]) != 256 || w.engines != 2 {
		t.Fatal(len(got[0]), w.engines)
	}
}

// The outcome of a parked pass is its own: a failed one is not what a burn is told, nor forgets what a burn was told.
func TestParkedReplayOutcomeIsItsOwn(t *testing.T) {
	w, a := parkedRig(t, 3)
	w.call("burnForEvm", credits.VString("x"))
	if err := a.wantBurns(); !errors.Is(err, ErrReplaying) {
		t.Fatal(err)
	}
	first := a.jobOver(t)
	if !errors.Is(first, errNoSnapshot) {
		t.Fatal(first)
	}
	w.replayOnlyFails = "park"
	if _, err := parkedOf(t, a, 0); err == nil {
		t.Fatal("the replay of the buckets did not fail")
	}
	if !a.AwaitsSnapshot(Burns) {
		t.Fatal("what the burns' replay ended with is forgotten")
	}
	if err := a.wantBurns(); !errors.Is(err, errNoSnapshot) {
		t.Fatal("the burns are told", err)
	}
}
