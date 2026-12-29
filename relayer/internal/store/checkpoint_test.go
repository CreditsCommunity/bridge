package store

import (
	"bytes"
	"math"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestCheckpointsNewestAtOrBelowAndLastEightKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db", "store.db")
	s := open(t, path, ident())
	token, mint := [32]byte{1}, [32]byte{2}
	if _, _, found, err := s.Checkpoint(token, math.MaxUint64); err != nil || found {
		t.Fatalf("empty: %v %v", found, err)
	}
	for i := uint64(1); i <= 10; i++ {
		ok(t, s.PutCheckpoint(token, i*1000, []byte{byte(i)}))
	}
	ok(t, s.PutCheckpoint(mint, 5, []byte("m")))
	s = reopen(t, s, path)
	check := func(atMost, want uint64, state byte) {
		t.Helper()
		i, got, found, err := s.Checkpoint(token, atMost)
		ok(t, err)
		if want == 0 {
			if found {
				t.Errorf("at most %d: found %d", atMost, i)
			}
			return
		}
		if !found || i != want || !bytes.Equal(got, []byte{state}) {
			t.Errorf("at most %d: %d %v %v", atMost, i, got, found)
		}
	}
	check(math.MaxUint64, 10000, 10)
	check(9999, 9000, 9)
	check(3000, 3000, 3)
	check(2999, 0, 0) // 1000 and 2000 were dropped
	if i, _, found, err := s.Checkpoint(mint, math.MaxUint64); err != nil || !found || i != 5 {
		t.Errorf("mint: %d %v %v", i, found, err)
	}
	if err := s.PutCheckpoint(token, 1, nil); err == nil {
		t.Error("empty state accepted")
	}
}

func TestCheckpointBucketCreatedInAnExistingStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db", "store.db")
	s := open(t, path, ident())
	ok(t, s.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket(bCheckpoints) }))
	s = reopen(t, s, path) // a store of an earlier release opens
	ok(t, s.PutCheckpoint([32]byte{1}, 1000, []byte("x")))
}
