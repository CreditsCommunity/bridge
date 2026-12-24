package store

import (
	"crypto/ecdsa"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	bolt "go.etcd.io/bbolt"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

func h(b byte) [32]byte  { return [32]byte{0: b, 31: 1} }
func sg(b byte) [65]byte { return [65]byte{0: b, 64: 27} }

var (
	vaultA = common.HexToAddress("0x1111111111111111111111111111111111111111")
	vaultB = common.HexToAddress("0x2222222222222222222222222222222222222222")
)

func ident() Identity {
	return Identity{ChainID: 31337, Vault: vaultA, Registry: h(1), NodeWallet: h(2)}
}

func newPath(t *testing.T) string {
	return filepath.Join(t.TempDir(), "db", "store.db")
}

func open(t *testing.T, path string, id Identity) *Store {
	t.Helper()
	s, err := Open(path, id)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func reopen(t *testing.T, s *Store, path string) *Store {
	t.Helper()
	ok(t, s.Close())
	return open(t, path, ident())
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("error = %v, want %v", err, target)
	}
}

func fails(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
}

func TestOpenTwiceFailsLocked(t *testing.T) {
	p := newPath(t)
	open(t, p, ident())
	_, err := Open(p, ident())
	want(t, err, ErrLocked)
}

func TestOpenRefusesOtherIdentity(t *testing.T) {
	p := newPath(t)
	id := ident()
	id.Vault = common.Address{}
	s := open(t, p, id)
	v, err := s.Vault()
	ok(t, err)
	if v != (common.Address{}) {
		t.Fatal("vault set")
	}
	fails(t, s.SetVault(common.Address{}))
	ok(t, s.SetVault(vaultA))
	ok(t, s.SetVault(vaultA))
	want(t, s.SetVault(vaultB), ErrIdentityMismatch)
	ok(t, s.Close())

	for name, mut := range map[string]func(*Identity){
		"vault":      func(i *Identity) { i.Vault = vaultB },
		"registry":   func(i *Identity) { i.Registry = h(9) },
		"nodeWallet": func(i *Identity) { i.NodeWallet = h(9) },
		"chain":      func(i *Identity) { i.ChainID = 137 },
	} {
		other := ident()
		mut(&other)
		_, err := Open(p, other)
		if !errors.Is(err, ErrIdentityMismatch) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// a config that does not name the vault yet claims nothing about it
	s = open(t, p, id)
	v, err = s.Vault()
	ok(t, err)
	if v != vaultA {
		t.Fatalf("vault = %s", v)
	}
}

func TestOpenAdoptsVaultOnce(t *testing.T) {
	p := newPath(t)
	id := ident()
	id.Vault = common.Address{}
	ok(t, open(t, p, id).Close())
	ok(t, open(t, p, ident()).Close()) // the config now names the vault
	other := ident()
	other.Vault = vaultB
	_, err := Open(p, other)
	want(t, err, ErrIdentityMismatch)
}

func TestOpenRefusesIncompleteIdentity(t *testing.T) {
	for _, mut := range []func(*Identity){
		func(i *Identity) { i.ChainID = 0 },
		func(i *Identity) { i.Registry = [32]byte{} },
		func(i *Identity) { i.NodeWallet = [32]byte{} },
	} {
		id := ident()
		mut(&id)
		_, err := Open(newPath(t), id)
		fails(t, err)
	}
}

func TestOpenPrivateFiles(t *testing.T) {
	p := newPath(t)
	s := open(t, p, ident())
	ok(t, s.Close())
	for path, mode := range map[string]os.FileMode{p: 0o600, filepath.Dir(p): 0o700} {
		info, err := os.Stat(path)
		ok(t, err)
		if info.Mode().Perm() != mode {
			t.Fatalf("%s: mode %o", path, info.Mode().Perm())
		}
	}
	for _, c := range []struct {
		path        string
		loose, good os.FileMode
	}{{p, 0o640, 0o600}, {p, 0o604, 0o600}, {filepath.Dir(p), 0o750, 0o700}, {filepath.Dir(p), 0o755, 0o700}} {
		ok(t, os.Chmod(c.path, c.loose))
		_, err := Open(p, ident())
		want(t, err, ErrNotPrivate)
		ok(t, os.Chmod(c.path, c.good))
	}
	link := filepath.Join(filepath.Dir(p), "link.db")
	ok(t, os.Symlink(p, link))
	_, err := Open(link, ident())
	want(t, err, ErrNotPrivate)
}

func TestOpenRefusesDamagedFile(t *testing.T) {
	// an existing empty file is not a new store: it may have held signed records
	p := newPath(t)
	ok(t, os.Mkdir(filepath.Dir(p), 0o700))
	ok(t, os.WriteFile(p, nil, 0o600))
	_, err := Open(p, ident())
	want(t, err, ErrCorrupt)

	ok(t, os.WriteFile(p, []byte("not a database, not a database, not a database"), 0o600))
	_, err = Open(p, ident())
	fails(t, err)

	for name, damage := range map[string]func(*bolt.Tx) error{
		"missing bucket": func(tx *bolt.Tx) error { return tx.DeleteBucket(bSignedCerts) },
		"missing meta":   func(tx *bolt.Tx) error { return tx.DeleteBucket(bMeta) },
		"bad record": func(tx *bolt.Tx) error {
			return tx.Bucket(bSignedMints).Put(u64(1), []byte("garbage"))
		},
		"record under another key": func(tx *bolt.Tx) error {
			b := tx.Bucket(bSignedMints)
			v := slices.Clone(b.Get(u64(0)))
			if err := b.Delete(u64(0)); err != nil {
				return err
			}
			return b.Put(u64(5), v)
		},
	} {
		p := newPath(t)
		s := open(t, p, ident())
		ok(t, s.RecordMint(0, h(3)))
		ok(t, s.db.Update(damage))
		ok(t, s.Close())
		if _, err := Open(p, ident()); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// A record damaged while the store is open is an error on read and on write, never "not signed".
func TestCorruptRecordIsAnError(t *testing.T) {
	s := open(t, newPath(t), ident())
	w := Signed{ID: 1, ClaimHash: h(3)}
	rec := RelayRec{State: RelayFinal, Answer: "done"}
	ok(t, s.RecordMint(1, h(3)))
	ok(t, s.RecordWithdrawal(w))
	ok(t, s.RecordCert(cert.Burn, "1", h(3), sg(1), 5))
	ok(t, s.RecordVaultSig("signerset", 1, h(3), sg(1)))
	ok(t, s.RecordPauseSig(common.Address{1}, 1, 10, h(3), sg(1), 1))
	ok(t, s.SetRelayState(cert.Burn, "1", cert.TargetCustody, rec))
	_, err := s.Intent("a", h(3), 1)
	ok(t, err)
	ok(t, s.SetCursor(CurNextDeposit, 4))
	ok(t, s.SetUncertainSeq(9))
	ok(t, s.db.Update(func(tx *bolt.Tx) error {
		for _, name := range buckets {
			b := tx.Bucket(name)
			var keys [][]byte
			if err := b.ForEach(func(k, _ []byte) error { keys = append(keys, slices.Clone(k)); return nil }); err != nil {
				return err
			}
			for _, k := range keys {
				v := slices.Clone(b.Get(k))
				v[len(v)-1] ^= 1
				if err := b.Put(k, v); err != nil {
					return err
				}
			}
		}
		return nil
	}))

	errs := map[string]error{}
	errs["mint write"] = s.RecordMint(1, h(3))
	_, _, errs["mint read"] = s.SignedMint(1)
	errs["withdrawal write"] = s.RecordWithdrawal(w)
	_, _, errs["withdrawal read"] = s.SignedWithdrawal(1)
	_, errs["since"] = s.SignedSince(0)
	_, errs["unpaid"] = s.Unpaid()
	errs["cert write"] = s.RecordCert(cert.Burn, "1", h(4), sg(1), 5)
	_, _, _, errs["cert read"] = s.CertSig(cert.Burn, "1")
	_, errs["certs since"] = s.CertsSince(0)
	errs["vault"] = s.RecordVaultSig("signerset", 1, h(4), sg(1))
	errs["pause write"] = s.RecordPauseSig(common.Address{1}, 1, 20, h(4), sg(1), 11)
	_, _, _, _, errs["pause read"] = s.PauseSig(common.Address{1}, 1)
	errs["relay write"] = s.SetRelayState(cert.Burn, "1", cert.TargetCustody, RelayRec{State: RelayPending})
	_, _, errs["relay read"] = s.RelayState(cert.Burn, "1", cert.TargetCustody)
	_, errs["intent"] = s.Intent("a", h(3), 1)
	_, errs["cursor"] = s.Cursor(CurNextDeposit)
	_, errs["uncertain"] = s.UncertainSeq()
	errs["set uncertain"] = s.SetUncertainSeq(10)
	for name, err := range errs {
		if !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFailedWriteNeverSuccess(t *testing.T) {
	s := open(t, newPath(t), ident())
	ok(t, s.RecordMint(1, h(3)))
	ok(t, s.Close())
	fails(t, s.RecordMint(1, h(3))) // even the same value
	fails(t, s.RecordMint(2, h(3)))
	fails(t, s.RecordWithdrawal(Signed{ID: 1}))
	fails(t, s.RecordCert(cert.Burn, "1", h(3), sg(1), 1))
	fails(t, s.RecordVaultSig("signerset", 1, h(3), sg(1)))
	fails(t, s.SetRelayState(cert.Burn, "1", cert.TargetCustody, RelayRec{}))
	fresh, err := s.Intent("a", h(3), 1)
	fails(t, err)
	if fresh {
		t.Fatal("fresh")
	}
}

// After a commit that failed, what is on disk is unknown: nothing more succeeds until a reopen.
func TestFailedCommitStopsTheStore(t *testing.T) {
	p := newPath(t)
	s := open(t, p, ident())
	commit := s.update
	disk := errors.New("fdatasync: input/output error")
	s.update = func(fn func(*bolt.Tx) error) error {
		if err := commit(fn); err != nil {
			return err
		}
		return disk
	}
	want(t, s.RecordMint(1, h(3)), disk)
	s.update = commit
	want(t, s.RecordMint(1, h(3)), ErrBroken)
	_, _, err := s.SignedMint(1)
	want(t, err, ErrBroken)

	// a refusal is not a failed commit
	s = reopen(t, s, p)
	want(t, s.RecordMint(1, h(4)), ErrConflict)
	ok(t, s.RecordMint(2, h(4)))
}

func TestMintConflict(t *testing.T) {
	s := open(t, newPath(t), ident())
	_, found, err := s.SignedMint(0)
	ok(t, err)
	if found {
		t.Fatal("found")
	}
	ok(t, s.RecordMint(0, h(3)))
	ok(t, s.RecordMint(0, h(3)))
	want(t, s.RecordMint(0, h(4)), ErrConflict)
	got, found, err := s.SignedMint(0)
	ok(t, err)
	if !found || got != h(3) {
		t.Fatal("first hash not kept")
	}
	ok(t, s.RecordMint(1, h(4)))
}

func TestWithdrawalConflictAndSince(t *testing.T) {
	s := open(t, newPath(t), ident())
	first := Signed{ID: 7, ClaimHash: h(3), Seq: 100, BlockHash: []byte{1, 2}, Sig: sg(1), AtMs: 1000}
	ok(t, s.RecordWithdrawal(first))
	again := first
	again.Seq, again.AtMs = 200, 5000
	ok(t, s.RecordWithdrawal(again))
	other := first
	other.ClaimHash = h(4)
	want(t, s.RecordWithdrawal(other), ErrConflict)
	got, found, err := s.SignedWithdrawal(7)
	ok(t, err)
	if !found || got.Seq != 100 || got.AtMs != 1000 || got.ClaimHash != h(3) || got.Sig != sg(1) ||
		!slices.Equal(got.BlockHash, []byte{1, 2}) {
		t.Fatalf("first record not kept: %+v", got)
	}
	_, found, err = s.SignedWithdrawal(8)
	ok(t, err)
	if found {
		t.Fatal("found")
	}
	ok(t, s.RecordWithdrawal(Signed{ID: 2, ClaimHash: h(5), AtMs: 2000}))
	ok(t, s.RecordWithdrawal(Signed{ID: 300, ClaimHash: h(6), AtMs: 3000}))
	since, err := s.SignedSince(2000)
	ok(t, err)
	if len(since) != 2 || since[0].ID != 2 || since[1].ID != 300 {
		t.Fatalf("since = %+v", since)
	}
	unpaid, err := s.Unpaid()
	ok(t, err)
	if !slices.Equal(unpaid, []uint64{2, 7, 300}) {
		t.Fatalf("unpaid = %v", unpaid)
	}
	ok(t, s.SetClaimed(7))
	ok(t, s.SetClaimed(7))
	unpaid, err = s.Unpaid()
	ok(t, err)
	if !slices.Equal(unpaid, []uint64{2, 300}) {
		t.Fatalf("unpaid = %v", unpaid)
	}
}

func TestCertConflictPerTypeAndKey(t *testing.T) {
	s := open(t, newPath(t), ident())
	ok(t, s.RecordCert(cert.Burn, "5", h(3), sg(1), 1000))
	want(t, s.RecordCert(cert.Burn, "5", h(4), sg(2), 2000), ErrConflict)
	ok(t, s.RecordCert(cert.Burn, "5", h(3), sg(2), 3000))
	ok(t, s.RecordCert(cert.Burn, "6", h(4), sg(2), 2000))
	ok(t, s.RecordCert(cert.Mint, "5", h(4), sg(2), 500))
	hash, sig, found, err := s.CertSig(cert.Burn, "5")
	ok(t, err)
	if !found || hash != h(3) || sig != sg(1) {
		t.Fatal("first signature not kept")
	}
	_, _, found, err = s.CertSig(cert.Burn, "7")
	ok(t, err)
	if found {
		t.Fatal("found")
	}
	recs, err := s.CertsSince(1000)
	ok(t, err)
	wantRecs := []CertRecord{
		{Type: cert.Burn, Key: "5", Hash: h(3), Sig: sg(1), AtMs: 1000},
		{Type: cert.Burn, Key: "6", Hash: h(4), Sig: sg(2), AtMs: 2000},
	}
	if !slices.Equal(recs, wantRecs) {
		t.Fatalf("certs = %+v", recs)
	}
	fails(t, s.RecordCert(cert.Type(21), "5", h(3), sg(1), 1))
	fails(t, s.RecordCert(cert.Type(-1), "5", h(3), sg(1), 1))
	fails(t, s.RecordCert(cert.Burn, "", h(3), sg(1), 1))
}

func TestConcurrentSignersOneWins(t *testing.T) {
	s := open(t, newPath(t), ident())
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch err := s.RecordCert(cert.Burn, "1", h(byte(i+1)), sg(1), 1); {
			case err == nil:
				wins.Add(1)
			case !errors.Is(err, ErrConflict):
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d callers passed the check", wins.Load())
	}
}

func TestVaultSigConflict(t *testing.T) {
	s := open(t, newPath(t), ident())
	ok(t, s.RecordVaultSig("signerset", 1, h(3), sg(1)))
	ok(t, s.RecordVaultSig("signerset", 1, h(3), sg(2)))
	want(t, s.RecordVaultSig("signerset", 1, h(4), sg(1)), ErrConflict)
	ok(t, s.RecordVaultSig("signerset", 2, h(4), sg(1)))
	ok(t, s.RecordVaultSig("unpause", 1, h(4), sg(1)))
	hash, sig, found, err := s.VaultSig("signerset", 1)
	ok(t, err)
	if !found || hash != h(3) || sig != sg(1) {
		t.Fatal("first signature not kept")
	}
	fails(t, s.RecordVaultSig("", 1, h(3), sg(1)))
}

func TestFinalAnswerSurvivesReopen(t *testing.T) {
	p := newPath(t)
	s := open(t, p, ident())
	rec := RelayRec{State: RelayFinal, Answer: "done: decision seq not newer", TxID: "1.2", FeeCS: 20000, AtMs: 100}
	ok(t, s.SetRelayState(cert.Decision, "4", cert.TargetToken, rec))
	s = reopen(t, s, p)
	got, found, err := s.RelayState(cert.Decision, "4", cert.TargetToken)
	ok(t, err)
	if !found || got != rec {
		t.Fatalf("got %+v", got)
	}
	ok(t, s.SetRelayState(cert.Decision, "4", cert.TargetToken, rec))
	for _, state := range []int{RelayPending, RelaySent, RelayDone} {
		other := rec
		other.State = state
		want(t, s.SetRelayState(cert.Decision, "4", cert.TargetToken, other), ErrConflict)
	}
	other := rec
	other.Answer = "stale"
	want(t, s.SetRelayState(cert.Decision, "4", cert.TargetToken, other), ErrConflict)
	got, _, err = s.RelayState(cert.Decision, "4", cert.TargetToken)
	ok(t, err)
	if got != rec {
		t.Fatalf("got %+v", got)
	}
}

func TestRelayStateAndFees(t *testing.T) {
	s := open(t, newPath(t), ident())
	_, found, err := s.RelayState(cert.Burn, "1", cert.TargetCustody)
	ok(t, err)
	if found {
		t.Fatal("found")
	}
	for i, key := range []string{"1", "2", "3"} {
		rec := RelayRec{State: RelaySent, TxID: "9." + key, FeeCS: 20000, AtMs: int64(1000 * (i + 1))}
		ok(t, s.SetRelayState(cert.Burn, key, cert.TargetCustody, rec))
		rec.State, rec.AtMs = RelayDone, rec.AtMs+10 // the same transaction is paid once
		ok(t, s.SetRelayState(cert.Burn, key, cert.TargetCustody, rec))
	}
	fees := func(since int64, wantFee units.CS) {
		t.Helper()
		got, err := s.FeesSince(since)
		ok(t, err)
		if got != wantFee {
			t.Fatalf("FeesSince(%d) = %d, want %d", since, got, wantFee)
		}
	}
	fees(0, 60000)
	fees(2000, 40000)
	// a second send of the same relay is a second fee; the first is not forgotten
	ok(t, s.SetRelayState(cert.Burn, "1", cert.TargetCustody, RelayRec{State: RelaySent, TxID: "10.1", FeeCS: 30000, AtMs: 4000}))
	// a later record of that send without the fee keeps it
	ok(t, s.SetRelayState(cert.Burn, "1", cert.TargetCustody, RelayRec{State: RelayDone, TxID: "10.1", AtMs: 4100}))
	fees(0, 90000)
	fails(t, s.SetRelayState(cert.Burn, "1", cert.TargetCustody, RelayRec{State: RelayFinal + 1}))
	fails(t, s.SetRelayState(cert.Burn, "1", cert.TargetCustody, RelayRec{FeeCS: -1}))
	fails(t, s.SetRelayState(cert.Burn, "1", cert.Target(0), RelayRec{}))
	fails(t, s.SetRelayState(cert.Burn, "1", cert.TargetRewards+1, RelayRec{}))
	fails(t, s.SetRelayState(cert.Type(21), "1", cert.TargetToken, RelayRec{}))
}

func TestTimedReadsCountedPerDay(t *testing.T) {
	p := newPath(t)
	s := open(t, p, ident())
	for i := 1; i <= 3; i++ {
		n, err := s.AddTimedRead(20000, 20000)
		ok(t, err)
		if n != i {
			t.Fatalf("count = %d, want %d", n, i)
		}
	}
	n, err := s.AddTimedRead(20001, 5)
	ok(t, err)
	if n != 1 {
		t.Fatalf("other day: %d", n)
	}
	s = reopen(t, s, p)
	n, fee, err := s.TimedReads(20000)
	ok(t, err)
	if n != 3 || fee != 60000 {
		t.Fatalf("day = %d, %d", n, fee)
	}
	_, err = s.AddTimedRead(20000, -1)
	fails(t, err)
}

// G1 I-3: a Pause that was not used must not take the emergency stop away.
func TestPauseRecordReplacedAfterDeadline(t *testing.T) {
	p := newPath(t)
	s := open(t, p, ident())
	signer := common.Address{1}
	ok(t, s.RecordPauseSig(signer, 5, 1000, h(3), sg(1), 100))
	ok(t, s.RecordPauseSig(signer, 5, 1000, h(3), sg(2), 100))
	// the vault still takes the recorded one at its deadline
	for _, now := range []uint64{101, 999, 1000} {
		want(t, s.RecordPauseSig(signer, 5, 2000, h(4), sg(1), now), ErrConflict)
	}
	ok(t, s.RecordPauseSig(signer, 5, 2000, h(4), sg(3), 1001))
	s = reopen(t, s, p)
	hash, deadline, sig, found, err := s.PauseSig(signer, 5)
	ok(t, err)
	if !found || hash != h(4) || deadline != 2000 || sig != sg(3) {
		t.Fatal(hash, deadline, found)
	}
	// the new record stands until its own deadline
	want(t, s.RecordPauseSig(signer, 5, 3000, h(5), sg(1), 2000), ErrConflict)
	ok(t, s.RecordPauseSig(signer, 6, 3000, h(6), sg(1), 1500))
	want(t, s.RecordPauseSig(signer, 5, 5000, h(7), sg(1), 4000), ErrConflict)
	want(t, s.RecordPauseSig(signer, 4, 5000, h(7), sg(1), 4000), ErrConflict)
	// the vault counts nonces per signer key: a new key starts again at 1
	ok(t, s.RecordPauseSig(common.Address{2}, 1, 5000, h(8), sg(1), 4000))
	_, _, _, found, err = s.PauseSig(signer, 7)
	ok(t, err)
	if found {
		t.Fatal("found")
	}
	// no way around the deadline rule
	fails(t, s.RecordVaultSig("pause", 9, h(3), sg(1)))
	_, _, _, err = s.VaultSig("pause", 6)
	fails(t, err)
}

// G1 I-4: a record archived before it was deep can be corrected.
func TestArchiveFinality(t *testing.T) {
	p := newPath(t)
	s := open(t, p, ident())
	check := func(rec string, seq int64, final bool) {
		t.Helper()
		r, gotSeq, gotFinal, found, err := s.Record("burns", 40)
		ok(t, err)
		if !found || string(r) != rec || gotSeq != seq || gotFinal != final {
			t.Fatal(string(r), gotSeq, gotFinal, found)
		}
	}
	ok(t, s.PutRecord("burns", 40, []byte("replaced"), 100, false))
	ok(t, s.PutRecord("burns", 40, []byte("right"), 101, false))
	check("right", 101, false)
	ok(t, s.PutRecord("burns", 40, []byte("right"), 102, false))
	check("right", 102, false)
	ok(t, s.PutRecord("burns", 40, []byte("right"), 102, true))
	check("right", 102, true)
	s = reopen(t, s, p)
	want(t, s.PutRecord("burns", 40, []byte("other"), 102, true), ErrConflict)
	want(t, s.PutRecord("burns", 40, []byte("other"), 200, false), ErrConflict)
	ok(t, s.PutRecord("burns", 40, []byte("right"), 300, false))
	check("right", 102, true)
}

func TestArchiveRecordConflict(t *testing.T) {
	s := open(t, newPath(t), ident())
	ok(t, s.PutRecord("burns", 1, []byte("a"), 10, true))
	ok(t, s.PutRecord("burns", 1, []byte("a"), 11, true))
	want(t, s.PutRecord("burns", 1, []byte("b"), 10, true), ErrConflict)
	ok(t, s.PutRecord("credits", 1, []byte("b"), 10, true))
	rec, seq, _, found, err := s.Record("burns", 1)
	ok(t, err)
	if !found || string(rec) != "a" || seq != 10 {
		t.Fatalf("record = %q %d %v", rec, seq, found)
	}
	_, _, _, found, err = s.Record("burns", 2)
	ok(t, err)
	if found {
		t.Fatal("found")
	}
	for i, src := range []string{"burns", "credits", "debits", "mints", "orders", "falseclaims", "attestations", "digests", "sets"} {
		ok(t, s.PutRecord(src, uint64(100+i), []byte(src), 1, true))
	}
	fails(t, s.PutRecord("other", 1, []byte("a"), 1, true))
	fails(t, s.PutRecord("burns", 9, nil, 1, true))
	_, _, _, _, err = s.Record("other", 1)
	fails(t, err)

	ok(t, s.PutRoot("withdrawals", 0, h(3)))
	ok(t, s.PutRoot("withdrawals", 0, h(3)))
	want(t, s.PutRoot("withdrawals", 0, h(4)), ErrConflict)
	root, found, err := s.Root("withdrawals", 0)
	ok(t, err)
	if !found || root != h(3) {
		t.Fatal("root")
	}
	_, found, err = s.Root("withdrawals", 1)
	ok(t, err)
	if found {
		t.Fatal("found")
	}
}

func TestIntentFreshThenNot(t *testing.T) {
	s := open(t, newPath(t), ident())
	_, found, err := s.IntentState("bind/x")
	ok(t, err)
	if found {
		t.Fatal("found")
	}
	fails(t, s.SetIntentState("bind/x", IntentSent))
	fresh, err := s.Intent("bind/x", h(3), 1)
	ok(t, err)
	if !fresh {
		t.Fatal("not fresh")
	}
	fresh, err = s.Intent("bind/x", h(3), 2)
	ok(t, err)
	if fresh {
		t.Fatal("fresh twice")
	}
	fresh, err = s.Intent("bind/x", h(4), 2)
	want(t, err, ErrConflict)
	if fresh {
		t.Fatal("fresh")
	}
	for _, st := range []IntentStatus{IntentPending, IntentSent, IntentDone} {
		ok(t, s.SetIntentState("bind/x", st))
		got, found, err := s.IntentState("bind/x")
		ok(t, err)
		if !found || got != st {
			t.Fatalf("state = %d, want %d", got, st)
		}
	}
	fails(t, s.SetIntentState("bind/x", IntentDone+1))
}

func TestHashStore(t *testing.T) {
	p := newPath(t)
	s := open(t, p, ident())
	u, err := s.UncertainSeq()
	ok(t, err)
	if u != 0 {
		t.Fatal(u)
	}
	for _, seq := range []int64{5, 6, 300} {
		ok(t, s.PutBlockHash(seq, []byte{byte(seq)}))
	}
	ok(t, s.PutBlockHash(6, []byte{9})) // the watch replaces a block's hash
	ok(t, s.PruneBelow(6))
	_, found, err := s.BlockHash(5)
	ok(t, err)
	if found {
		t.Fatal("not pruned")
	}
	for seq, wantHash := range map[int64]byte{6: 9, 300: 44} {
		got, found, err := s.BlockHash(seq)
		ok(t, err)
		if !found || !slices.Equal(got, []byte{wantHash}) {
			t.Fatalf("block %d = %v", seq, got)
		}
	}
	ok(t, s.SetUncertainSeq(195))
	ok(t, s.SetUncertainSeq(150)) // never moves back
	s = reopen(t, s, p)
	u, err = s.UncertainSeq()
	ok(t, err)
	if u != 195 {
		t.Fatal(u)
	}
	fails(t, s.PutBlockHash(-1, []byte{1}))
	fails(t, s.PutBlockHash(1, nil))
	fails(t, s.SetUncertainSeq(-1))
	fails(t, s.PruneBelow(-1))
}

func TestDurableAcrossReopen(t *testing.T) {
	p := newPath(t)
	s := open(t, p, ident())
	if s.db.NoSync {
		t.Fatal("writes not synced")
	}
	c, err := s.Cursor(CurNextDeposit)
	ok(t, err)
	if c != 0 {
		t.Fatal(c)
	}
	names := []string{CurNextDeposit, CurPolygonScanFrom, CurNextWithdrawalToSign, CurNextBurnToCertify,
		CurNextCreditToCertify, CurNextDebitToCertify, CurNextOrderToCertify, CurNextFalseClaimToCertify, CurBandDay,
		CurNextSlashToCertify, CurProposalScan, CurRegistryPostScan, CurOwnPostScan, CurClaimScanFrom, CurDigestPeriod}
	for i, n := range names {
		ok(t, s.SetCursor(n, uint64(i+1)))
	}
	ok(t, s.RecordMint(1, h(3)))
	ok(t, s.RecordWithdrawal(Signed{ID: 1, ClaimHash: h(3)}))
	ok(t, s.RecordCert(cert.Burn, "1", h(3), sg(1), 1))
	ok(t, s.RecordVaultSig("signerset", 1, h(3), sg(1)))
	_, err = s.Intent("a", h(3), 1)
	ok(t, err)
	ok(t, s.PutRecord("burns", 1, []byte("a"), 1, true))
	ok(t, s.SetFlag("paused", true))
	ok(t, s.PutReport("p/1", []byte("r")))

	s = reopen(t, s, p)
	for i, n := range names {
		got, err := s.Cursor(n)
		ok(t, err)
		if got != uint64(i+1) {
			t.Fatalf("%s = %d", n, got)
		}
	}
	want(t, s.RecordMint(1, h(4)), ErrConflict)
	want(t, s.RecordWithdrawal(Signed{ID: 1, ClaimHash: h(4)}), ErrConflict)
	want(t, s.RecordCert(cert.Burn, "1", h(4), sg(1), 1), ErrConflict)
	want(t, s.RecordVaultSig("signerset", 1, h(4), sg(1)), ErrConflict)
	_, err = s.Intent("a", h(4), 1)
	want(t, err, ErrConflict)
	want(t, s.PutRecord("burns", 1, []byte("b"), 1, true), ErrConflict)
	flag, err := s.Flag("paused")
	ok(t, err)
	if !flag {
		t.Fatal("flag")
	}
	ok(t, s.SetFlag("paused", false))
	flag, err = s.Flag("paused")
	ok(t, err)
	if flag {
		t.Fatal("flag")
	}
	r, found, err := s.Report("p/1")
	ok(t, err)
	if !found || string(r) != "r" {
		t.Fatal("report")
	}
	_, found, err = s.Report("p/2")
	ok(t, err)
	if found {
		t.Fatal("found")
	}
}

// A second Final write of the same answer (a peer or a second pass) keeps the first record and the first fee.
func TestFinalTwiceSameAnswerKeepsFirst(t *testing.T) {
	s := open(t, newPath(t), ident())
	first := RelayRec{State: RelayFinal, Answer: "done", TxID: "1.1", FeeCS: 5, AtMs: 10}
	ok(t, s.SetRelayState(cert.Burn, "1", cert.TargetCustody, first))
	ok(t, s.SetRelayState(cert.Burn, "1", cert.TargetCustody,
		RelayRec{State: RelayFinal, Answer: "done", TxID: "2.2", FeeCS: 7, AtMs: 20}))
	got, found, err := s.RelayState(cert.Burn, "1", cert.TargetCustody)
	ok(t, err)
	if !found || got != first {
		t.Fatalf("record %+v", got)
	}
	// the second transaction was paid
	sum, err := s.FeesSince(0)
	ok(t, err)
	if sum != 12 {
		t.Fatalf("fees %d", sum)
	}
	want(t, s.SetRelayState(cert.Burn, "1", cert.TargetCustody,
		RelayRec{State: RelayFinal, Answer: "stale", AtMs: 30}), ErrConflict)
	want(t, s.SetRelayState(cert.Burn, "1", cert.TargetCustody,
		RelayRec{State: RelayPending, Answer: "done", AtMs: 30}), ErrConflict)
}

// The fact of a certificate is stored before its signature, which is filled in once.
func TestRecordFactThenSig(t *testing.T) {
	p := newPath(t)
	s := open(t, p, ident())
	rec := CertRecord{Type: cert.Burn, Key: "4", Hash: h(9), AtMs: 1, Fields: "f", Payload: "p", Seq: 3, Strict: true,
		NotBefore: 2, Targets: 1 << cert.TargetCustody}
	ok(t, s.RecordFact(rec))
	_, sig, found, err := s.CertSig(cert.Burn, "4")
	ok(t, err)
	if !found || sig != ([65]byte{}) {
		t.Fatalf("sig before signing %x", sig)
	}
	other := rec
	other.Hash = h(8)
	want(t, s.RecordFact(other), ErrConflict)
	want(t, s.SetCertSig(cert.Burn, "4", h(8), sg(1)), ErrConflict)
	ok(t, s.SetCertSig(cert.Burn, "4", h(9), sg(1)))
	ok(t, s.SetCertSig(cert.Burn, "4", h(9), sg(2))) // the first stands
	s = reopen(t, s, p)
	got, found, err := s.Cert(cert.Burn, "4")
	ok(t, err)
	rec.Sig = sg(1)
	if !found || got.Sig != rec.Sig || got.Fields != "f" || got.Payload != "p" || got.Seq != 3 || !got.Strict ||
		got.NotBefore != 2 || got != rec {
		t.Fatalf("record %+v", got)
	}
}

// Only the messages the vault takes one of per nonce, and that no contract can prove false, may be signed anew.
func TestReplaceVaultSigKinds(t *testing.T) {
	s := open(t, newPath(t), ident())
	for i, kind := range []string{"cap", "block", "migration", "gasparams", "mindeposit", "unpause", "whitelist",
		"founderremoval", "founderremovalcancel"} {
		n := uint64(i + 1)
		ok(t, s.RecordVaultSig(kind, n, h(3), sg(1)))
		ok(t, s.ReplaceVaultSig(kind, n, h(4), sg(2)))
		got, _, found, err := s.VaultSig(kind, n)
		ok(t, err)
		if !found || got != h(4) {
			t.Fatal(kind, got)
		}
	}
	for _, kind := range []string{"signerset", "pause", "claim"} {
		want(t, s.ReplaceVaultSig(kind, 1, h(4), sg(2)), ErrConflict)
	}
	ok(t, s.RecordVaultSig("signerset", 1, h(3), sg(1)))
	want(t, s.ReplaceVaultSig("signerset", 1, h(4), sg(2)), ErrConflict)
}

// The signature of a recorded fact gives way to one of another signer over the same digest, and to nothing else.
func TestReplaceSignerNeedsTheSameFactAndAnotherSigner(t *testing.T) {
	s := open(t, newPath(t), ident())
	digest := h(9)
	sign := func(k *ecdsa.PrivateKey, d [32]byte) (out [65]byte) {
		sig, err := crypto.Sign(d[:], k)
		ok(t, err)
		copy(out[:], sig)
		out[64] += 27
		return out
	}
	old, err := crypto.GenerateKey()
	ok(t, err)
	next, err := crypto.GenerateKey()
	ok(t, err)
	want(t, s.ReplaceCertSigner(cert.Burn, "5", h(3), digest, sign(next, digest)), ErrConflict)
	ok(t, s.RecordFact(CertRecord{Type: cert.Burn, Key: "5", Hash: h(3), Fields: "f", AtMs: 7}))
	want(t, s.ReplaceCertSigner(cert.Burn, "5", h(3), digest, sign(next, digest)), ErrConflict) // not signed yet
	ok(t, s.SetCertSig(cert.Burn, "5", h(3), sign(old, digest)))
	want(t, s.ReplaceCertSigner(cert.Burn, "5", h(4), digest, sign(next, digest)), ErrConflict)
	fails(t, s.ReplaceCertSigner(cert.Burn, "5", h(3), digest, [65]byte{1}))
	// another signature of the same signer changes nothing
	same := sign(old, digest)
	ok(t, s.ReplaceCertSigner(cert.Burn, "5", h(3), digest, same))
	ok(t, s.ReplaceCertSigner(cert.Burn, "5", h(3), digest, sign(next, digest)))
	rec, _, err := s.Cert(cert.Burn, "5")
	ok(t, err)
	if rec != (CertRecord{Type: cert.Burn, Key: "5", Hash: h(3), Fields: "f", AtMs: 7, Sig: sign(next, digest)}) {
		t.Fatalf("%+v", rec)
	}

	want(t, s.ReplaceVaultSigner("signerset", 1, h(3), digest, sign(next, digest)), ErrConflict)
	ok(t, s.RecordVaultSig("signerset", 1, h(3), sign(old, digest)))
	want(t, s.ReplaceVaultSigner("signerset", 1, h(4), digest, sign(next, digest)), ErrConflict)
	ok(t, s.ReplaceVaultSigner("signerset", 1, h(3), digest, sign(next, digest)))
	if hash, sig, _, err := s.VaultSig("signerset", 1); err != nil || hash != h(3) || sig != sign(next, digest) {
		t.Fatal("not replaced", err)
	}
	fails(t, s.ReplaceVaultSigner("pause", 1, h(3), digest, sign(next, digest)))
}

// A claim is what the bond answers for: no call puts another in its place.
func TestAClaimIsNeverReplaced(t *testing.T) {
	s := open(t, newPath(t), ident())
	ok(t, s.RecordWithdrawal(Signed{ID: 7, ClaimHash: h(3), Seq: 100, Sig: sg(1), AtMs: 1000}))
	for _, kind := range []string{"claim", "Claim", "withdrawal"} {
		want(t, s.ReplaceVaultSig(kind, 7, h(4), sg(2)), ErrConflict)
		if _, _, found, err := s.VaultSig(kind, 7); err != nil || found {
			t.Fatal(kind, found, err)
		}
	}
	want(t, s.RecordWithdrawal(Signed{ID: 7, ClaimHash: h(4), Seq: 100, Sig: sg(2), AtMs: 1000}), ErrConflict)
	got, _, err := s.SignedWithdrawal(7)
	ok(t, err)
	if got.ClaimHash != h(3) || got.Sig != sg(1) {
		t.Fatalf("%+v", got)
	}
}

// ReplaceVaultSig keeps to the guard of every other write: a failed commit marks the store broken, and a broken store
// takes nothing.
func TestReplaceVaultSigKeepsTheGuard(t *testing.T) {
	disk := errors.New("fdatasync: input/output error")
	for _, first := range []func(*Store) error{
		func(s *Store) error { return s.RecordMint(1, h(3)) },
		func(s *Store) error { return s.ReplaceVaultSig("cap", 1, h(4), sg(2)) },
	} {
		p := newPath(t)
		s := open(t, p, ident())
		ok(t, s.RecordVaultSig("cap", 1, h(3), sg(1)))
		commit := s.update
		s.update = func(fn func(*bolt.Tx) error) error {
			if err := commit(fn); err != nil {
				return err
			}
			return disk
		}
		want(t, first(s), disk)
		s.update = commit
		want(t, s.ReplaceVaultSig("cap", 1, h(5), sg(3)), ErrBroken)
		s = reopen(t, s, p)
		got, _, _, err := s.VaultSig("cap", 1)
		ok(t, err)
		if got == h(5) {
			t.Fatal("written past the guard")
		}
	}
}
