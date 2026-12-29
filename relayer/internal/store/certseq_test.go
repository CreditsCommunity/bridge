package store

import (
	"path/filepath"
	"slices"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// The certificates are read a part at a time, in the order they were recorded; a store of an earlier build is indexed
// in the order they were signed.
func TestCertsByPosition(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db", "store.db")
	s := open(t, path, ident())
	for i, key := range []string{"b", "c", "a"} {
		ok(t, s.RecordCert(cert.Burn, key, [32]byte{1}, [65]byte{1}, int64(i+1)))
	}
	ok(t, s.RecordCert(cert.Burn, "c", [32]byte{1}, [65]byte{1}, 9)) // recorded again: it keeps its place
	keys := func(c []SeqCert, err error) (out []string) {
		ok(t, err)
		for _, x := range c {
			out = append(out, x.Key)
		}
		return out
	}
	check := func() {
		t.Helper()
		first, err := s.CertsAfter(0, 2)
		if got := keys(first, err); !slices.Equal(got, []string{"b", "c"}) {
			t.Fatal(got)
		}
		if got := keys(s.CertsAfter(first[1].Seq, 2)); !slices.Equal(got, []string{"a"}) {
			t.Fatal(got)
		}
		newest, err := s.CertsBefore(0, 2)
		if got := keys(newest, err); !slices.Equal(got, []string{"a", "c"}) {
			t.Fatal(got)
		}
		if got := keys(s.CertsBefore(newest[1].Seq, 2)); !slices.Equal(got, []string{"b"}) {
			t.Fatal(got)
		}
	}
	check()
	ok(t, s.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket(bCertSeq) }))
	s = reopen(t, s, path)
	check()
}

func TestSignedBeforeID(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "db", "store.db"), ident())
	for id := range uint64(4) {
		ok(t, s.RecordWithdrawal(Signed{ID: id, ClaimHash: [32]byte{1}}))
	}
	for below, want := range map[uint64][]uint64{100: {3, 2}, 2: {1, 0}, 0: nil} {
		got, err := s.SignedBefore(below, 2)
		ok(t, err)
		var ids []uint64
		for _, w := range got {
			ids = append(ids, w.ID)
		}
		if !slices.Equal(ids, want) {
			t.Errorf("below %d: %v", below, ids)
		}
	}
}
