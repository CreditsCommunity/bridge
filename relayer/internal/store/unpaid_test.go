package store

import (
	"path/filepath"
	"slices"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestUnpaidIsKeptApartAndRebuiltInAnExistingStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db", "store.db")
	s := open(t, path, ident())
	for id := range uint64(3) {
		ok(t, s.RecordWithdrawal(Signed{ID: id, ClaimHash: [32]byte{1}}))
	}
	ok(t, s.SetClaimed(1))
	ok(t, s.RecordWithdrawal(Signed{ID: 1, ClaimHash: [32]byte{1}})) // recorded again: it stays paid
	check := func() {
		t.Helper()
		ids, err := s.Unpaid()
		ok(t, err)
		if !slices.Equal(ids, []uint64{0, 2}) {
			t.Errorf("unpaid %v", ids)
		}
	}
	check()
	ok(t, s.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket(bUnpaid) }))
	s = reopen(t, s, path) // a store of an earlier build
	check()
	// a paid one is not among what Unpaid reads
	ok(t, s.db.View(func(tx *bolt.Tx) error {
		if n := tx.Bucket(bUnpaid).Stats().KeyN; n != 2 {
			t.Errorf("%d entries", n)
		}
		return nil
	}))
	// the record of the signature stays: it keeps a second claim from being signed
	if _, found, err := s.SignedWithdrawal(1); err != nil || !found {
		t.Errorf("signed 1: %v %v", found, err)
	}
}

func TestDeleteReport(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "db", "store.db"), ident())
	ok(t, s.PutReport("a", []byte("x")))
	ok(t, s.DeleteReport("a"))
	ok(t, s.DeleteReport("absent"))
	if _, found, err := s.Report("a"); err != nil || found {
		t.Errorf("%v %v", found, err)
	}
}

// Several reports are written and dropped in one transaction: a call that is refused leaves all of them as they were.
func TestSetReports(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "db", "store.db"), ident())
	ok(t, s.PutReport("a", []byte("x")))
	if err := s.SetReports(map[string][]byte{"b": []byte("y")}, []string{""}); err == nil {
		t.Fatal("a bad name was taken")
	}
	if _, found, err := s.Report("b"); err != nil || found {
		t.Fatal(found, err)
	}
	ok(t, s.SetReports(map[string][]byte{"b": []byte("y"), "c": []byte("z")}, []string{"a", "absent"}))
	for key, want := range map[string]string{"a": "", "b": "y", "c": "z"} {
		got, found, err := s.Report(key)
		if err != nil || found != (want != "") || string(got) != want {
			t.Fatalf("%s: %q %v %v", key, got, found, err)
		}
	}
}
