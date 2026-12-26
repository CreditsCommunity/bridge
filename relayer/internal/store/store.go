// Package store is the relayer's database (spec 7.2, 7.9): what it has signed and sent, its cursors and its
// archive, in one bbolt file.
//
// It is what keeps a relayer from signing two facts for one key. Every record is written and synced before the
// method returns nil, so a caller acts only after a nil error. The check and the write of a record are one
// transaction, and a recorded value is never replaced by another one (ErrConflict), but for the vault actions of
// ReplaceVaultSig, for a pause past its deadline and for an archive record that is not final. A missing record reads
// as "not found"; a damaged one is ErrCorrupt, never "not found".
package store

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/common"
	bolt "go.etcd.io/bbolt"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

var (
	ErrLocked           = errors.New("store: locked by another process")
	ErrIdentityMismatch = errors.New("store: recorded for another chain, vault, Registry or node wallet")
	ErrConflict         = errors.New("store: another value is already recorded")
	ErrNotPrivate       = errors.New("store: not private to the relayer user")
	ErrCorrupt          = errors.New("store: damaged database")
	ErrBroken           = errors.New("store: a write failed, restart the relayer")
)

// The flags the store itself and more than one package read.
const (
	// FlagStoreLost marks a store that may lack signatures this relayer made.
	FlagStoreLost = "store-lost"
	// FlagGenesisUnchecked marks a store made new, whichever command made it: a genesis may have been signed into one
	// that was lost. A signed genesis clears it, and so do the restart checks that find no trace of a lost store.
	FlagGenesisUnchecked = "genesis/own-url-unchecked"
)

// Cursor names (spec 7.2). A cursor that was never set reads 0.
const (
	CurNextDeposit             = "nextDepositToRead"
	CurPolygonScanFrom         = "polygonScanFrom"
	CurNextWithdrawalToSign    = "nextWithdrawalToSign"
	CurNextBurnToCertify       = "nextBurnToCertify"
	CurNextCreditToCertify     = "nextCreditToCertify"
	CurNextDebitToCertify      = "nextDebitToCertify"
	CurNextOrderToCertify      = "nextOrderToCertify"
	CurNextFalseClaimToCertify = "nextFalseClaimToCertify"
	CurBandDay                 = "bandDay"
	CurNextSlashToCertify      = "nextSlashToCertify"
	CurProposalScan            = "proposalScan"
	CurRegistryPostScan        = "registryPostScan"
	CurOwnPostScan             = "ownPostScan"
	CurClaimScanFrom           = "claimScanFrom"
	CurDigestPeriod            = "digestPeriod"
)

var (
	bMeta              = []byte("meta")
	bCursors           = []byte("cursors")
	bSignedMints       = []byte("signedMints")
	bSignedWithdrawals = []byte("signedWithdrawals")
	bClaimed           = []byte("claimed")
	bSignedCerts       = []byte("signedCerts")
	bVaultSigs         = []byte("vaultSigs")
	bRelay             = []byte("relay")
	bFees              = []byte("fees")
	bTimedReads        = []byte("timedReads")
	bIntents           = []byte("intents")
	bRecords           = []byte("records")
	bRoots             = []byte("roots")
	bBlocks            = []byte("blocks")
	bWatch             = []byte("watch")
	bFlags             = []byte("flags")
	bReports           = []byte("reports")
	bCheckpoints       = []byte("checkpoints") // not in buckets: added after stores existed, created on open
	bUnpaid            = []byte("unpaid")      // likewise: the signed withdrawals not marked claimed
	bCertSeq           = []byte("certSeq")     // likewise: the certificate keys in the order they were recorded
	bInFlight          = []byte("inflight")    // likewise: the node wallet's transactions by inner id

	// buckets are all created with the identity, so one that is missing later is damage. A bucket added after a
	// release must instead be created when an existing store is opened.
	buckets = [][]byte{bMeta, bCursors, bSignedMints, bSignedWithdrawals, bClaimed, bSignedCerts, bVaultSigs, bRelay,
		bFees, bTimedReads, bIntents, bRecords, bRoots, bBlocks, bWatch, bFlags, bReports}

	identityKey  = []byte("identity")
	uncertainKey = []byte("uncertainSeq")
)

const lockTimeout = 2 * time.Second

// Identity is what a store is recorded for. The vault is zero before the genesis.
type Identity struct {
	ChainID    uint64
	Vault      common.Address
	Registry   [32]byte
	NodeWallet [32]byte
}

// Store is an open database. It is safe for concurrent use.
type Store struct {
	db     *bolt.DB
	update func(func(*bolt.Tx) error) error // db.Update; replaced by tests to fail a commit
	mu     sync.Mutex                       // held over a write and over marking it failed
	broken atomic.Bool
}

// Open opens or creates the store at path for id. The file must be 0600 and its directory 0700, both of the
// process user; missing ones are created so. A zero id.Vault says nothing about the vault; a non-zero one is
// recorded if none was, and must equal the recorded one otherwise.
func Open(path string, id Identity) (*Store, error) {
	if id.ChainID == 0 || id.Registry == ([32]byte{}) || id.NodeWallet == ([32]byte{}) {
		return nil, errors.New("store: incomplete identity")
	}
	dir := filepath.Dir(path)
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	created := errors.Is(err, fs.ErrNotExist)
	switch {
	case created:
	case err != nil:
		return nil, fmt.Errorf("store: %w", err)
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrNotPrivate, path)
	default:
		if err := private(path, info); err != nil {
			return nil, err
		}
		// bbolt would start an empty file afresh, forgetting what was signed.
		if info.Size() == 0 {
			return nil, fmt.Errorf("%w: %s is empty; delete it only if this relayer never signed with it", ErrCorrupt, path)
		}
	}

	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: lockTimeout})
	if errors.Is(err, bolt.ErrTimeout) {
		return nil, ErrLocked
	}
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	s := &Store{db: db, update: db.Update}
	err = s.write(func(tx *bolt.Tx) error { return initOrCheck(tx, id) })
	if err == nil && created {
		err = syncDir(dir) // the new file's directory entry
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func privateDir(dir string) error {
	var missing []string
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); !errors.Is(err, fs.ErrNotExist) || d == filepath.Dir(d) {
			break
		}
		missing = append(missing, d)
	}
	if len(missing) > 0 {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("store: %w", err)
		}
		for _, d := range missing {
			if err := syncDir(filepath.Dir(d)); err != nil {
				return err
			}
		}
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("store: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s is not a directory", ErrNotPrivate, dir)
	}
	return private(dir, info)
}

func private(path string, info fs.FileInfo) error {
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("%w: %s has mode %04o, group and others must have no access", ErrNotPrivate, path, perm)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("%w: %s is not owned by uid %d", ErrNotPrivate, path, os.Geteuid())
	}
	return nil
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("store: %w", err)
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		return fmt.Errorf("store: sync %s: %w", dir, err)
	}
	return nil
}

func initOrCheck(tx *bolt.Tx, id Identity) error {
	if tx.Bucket(bMeta) == nil {
		if k, _ := tx.Cursor().First(); k != nil {
			return fmt.Errorf("%w: no identity", ErrCorrupt)
		}
		for _, name := range buckets {
			if _, err := tx.CreateBucket(name); err != nil {
				return err
			}
		}
		for _, name := range [][]byte{bCheckpoints, bUnpaid, bCertSeq, bInFlight} {
			if _, err := tx.CreateBucket(name); err != nil {
				return err
			}
		}
		if err := put(tx, bFlags, []byte(FlagGenesisUnchecked), true); err != nil {
			return err
		}
		return put(tx, bMeta, identityKey, id)
	}
	if _, err := tx.CreateBucketIfNotExists(bCheckpoints); err != nil {
		return err
	}
	fill := tx.Bucket(bUnpaid) == nil
	if _, err := tx.CreateBucketIfNotExists(bUnpaid); err != nil {
		return err
	}
	index := tx.Bucket(bCertSeq) == nil
	if _, err := tx.CreateBucketIfNotExists(bCertSeq); err != nil {
		return err
	}
	if _, err := tx.CreateBucketIfNotExists(bInFlight); err != nil {
		return err
	}
	// Every record is checked now: a damaged key would otherwise read as "not signed".
	for _, name := range append(slices.Clone(buckets), bCheckpoints, bUnpaid, bCertSeq, bInFlight) {
		b := tx.Bucket(name)
		if b == nil {
			return fmt.Errorf("%w: bucket %s is missing", ErrCorrupt, name)
		}
		if err := b.ForEach(func(k, v []byte) error { _, err := unseal(name, k, v); return err }); err != nil {
			return err
		}
	}
	if fill {
		if err := fillUnpaid(tx); err != nil {
			return err
		}
	}
	if index {
		if err := fillCertSeq(tx); err != nil {
			return err
		}
	}
	stored, found, err := get[Identity](tx, bMeta, identityKey)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: no identity", ErrCorrupt)
	}
	switch {
	case stored.ChainID != id.ChainID:
		return fmt.Errorf("%w: chain %d, not %d", ErrIdentityMismatch, stored.ChainID, id.ChainID)
	case stored.Registry != id.Registry:
		return fmt.Errorf("%w: Registry", ErrIdentityMismatch)
	case stored.NodeWallet != id.NodeWallet:
		return fmt.Errorf("%w: node wallet", ErrIdentityMismatch)
	case id.Vault == (common.Address{}):
		return nil
	}
	return setVault(tx, stored, id.Vault)
}

func setVault(tx *bolt.Tx, stored Identity, vault common.Address) error {
	switch stored.Vault {
	case vault:
		return nil
	case common.Address{}:
		stored.Vault = vault
		return put(tx, bMeta, identityKey, stored)
	}
	return fmt.Errorf("%w: vault %s, not %s", ErrIdentityMismatch, stored.Vault, vault)
}

// Close closes the database; every later call fails.
func (s *Store) Close() error { return s.db.Close() }

// Vault is the recorded vault, zero before SetVault.
func (s *Store) Vault() (common.Address, error) {
	id, found, err := read[Identity](s, bMeta, identityKey)
	if err == nil && !found {
		err = fmt.Errorf("%w: no identity", ErrCorrupt)
	}
	return id.Vault, err
}

// SetVault records the vault, once: another address afterwards is ErrIdentityMismatch.
func (s *Store) SetVault(vault common.Address) error {
	if vault == (common.Address{}) {
		return errors.New("store: zero vault")
	}
	return s.write(func(tx *bolt.Tx) error {
		stored, found, err := get[Identity](tx, bMeta, identityKey)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("%w: no identity", ErrCorrupt)
		}
		return setVault(tx, stored, vault)
	})
}

// write runs fn in one synced transaction. When the commit fails, what is on disk is unknown, so the store
// refuses everything until it is opened again.
func (s *Store) write(fn func(*bolt.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken.Load() {
		return ErrBroken
	}
	var refused error
	err := s.update(func(tx *bolt.Tx) error {
		refused = fn(tx)
		return refused
	})
	if err != nil && refused == nil {
		s.broken.Store(true)
		return fmt.Errorf("store: write: %w", err)
	}
	return err
}

func (s *Store) view(fn func(*bolt.Tx) error) error {
	if s.broken.Load() {
		return ErrBroken
	}
	return s.db.View(fn)
}

// A value is stored after the SHA-256 of its bucket, key and content, so that a changed or moved record is
// noticed (bbolt has no checksum of its data pages).
func checksum(bucket, key, payload []byte) []byte {
	h := sha256.New()
	for _, part := range [][]byte{bucket, key} {
		h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(part))))
		h.Write(part)
	}
	h.Write(payload)
	return h.Sum(nil)
}

func unseal(bucket, key, value []byte) ([]byte, error) {
	if len(value) < sha256.Size || !bytes.Equal(value[:sha256.Size], checksum(bucket, key, value[sha256.Size:])) {
		return nil, fmt.Errorf("%w: record %x of %s", ErrCorrupt, key, bucket)
	}
	return value[sha256.Size:], nil
}

func decode[T any](bucket, key, value []byte) (T, error) {
	var v T
	payload, err := unseal(bucket, key, value)
	if err != nil {
		return v, err
	}
	if err := json.Unmarshal(payload, &v); err != nil {
		var zero T
		return zero, fmt.Errorf("%w: record %x of %s: %w", ErrCorrupt, key, bucket, err)
	}
	return v, nil
}

func get[T any](tx *bolt.Tx, bucket, key []byte) (v T, found bool, err error) {
	b := tx.Bucket(bucket)
	if b == nil {
		return v, false, fmt.Errorf("%w: bucket %s is missing", ErrCorrupt, bucket)
	}
	raw := b.Get(key)
	if raw == nil {
		return v, false, nil
	}
	v, err = decode[T](bucket, key, raw)
	return v, err == nil, err
}

func put(tx *bolt.Tx, bucket, key []byte, v any) error {
	b := tx.Bucket(bucket)
	if b == nil {
		return fmt.Errorf("%w: bucket %s is missing", ErrCorrupt, bucket)
	}
	payload, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("store: %w", err)
	}
	return b.Put(key, append(checksum(bucket, key, payload), payload...))
}

func each[T any](tx *bolt.Tx, bucket []byte, fn func(key []byte, v T) error) error {
	b := tx.Bucket(bucket)
	if b == nil {
		return fmt.Errorf("%w: bucket %s is missing", ErrCorrupt, bucket)
	}
	return b.ForEach(func(k, raw []byte) error {
		v, err := decode[T](bucket, k, raw)
		if err != nil {
			return err
		}
		return fn(k, v)
	})
}

func read[T any](s *Store, bucket, key []byte) (v T, found bool, err error) {
	err = s.view(func(tx *bolt.Tx) error {
		v, found, err = get[T](tx, bucket, key)
		return err
	})
	return v, found, err
}

func (s *Store) set(bucket, key []byte, v any) error {
	return s.write(func(tx *bolt.Tx) error { return put(tx, bucket, key, v) })
}

// once records v under key unless a record is there: one that is the same leaves it as it is (the first
// record stands), another is ErrConflict.
func once[T any](s *Store, bucket, key []byte, v T, same func(old T) bool) (fresh bool, err error) {
	err = s.write(func(tx *bolt.Tx) error {
		old, found, err := get[T](tx, bucket, key)
		switch {
		case err != nil:
			return err
		case !found:
			fresh = true
			return put(tx, bucket, key, v)
		case !same(old):
			return fmt.Errorf("%w: record %x of %s", ErrConflict, key, bucket)
		}
		return nil
	})
	return fresh && err == nil, err
}

func u64(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }

// name checks a text used in a key, where a zero byte separates the parts.
func name(s string) error {
	if s == "" || strings.ContainsRune(s, 0) {
		return fmt.Errorf("store: bad name %q", s)
	}
	return nil
}

func named(prefix string, rest []byte) []byte { return append(append([]byte(prefix), 0), rest...) }

// Cursors.

// Cursor reads a cursor, 0 when it was never set.
func (s *Store) Cursor(cursor string) (uint64, error) {
	v, _, err := read[uint64](s, bCursors, []byte(cursor))
	return v, err
}

func (s *Store) SetCursor(cursor string, v uint64) error {
	if err := name(cursor); err != nil {
		return err
	}
	return s.set(bCursors, []byte(cursor), v)
}

// Signed mints.

// RecordMint records the struct hash of the Mint signed for a deposit id.
func (s *Store) RecordMint(id uint64, hash [32]byte) error {
	_, err := once(s, bSignedMints, u64(id), hash, func(old [32]byte) bool { return old == hash })
	return err
}

// SignedMint is the hash recorded for a deposit id.
func (s *Store) SignedMint(id uint64) (hash [32]byte, ok bool, err error) {
	return read[[32]byte](s, bSignedMints, u64(id))
}

// Signed withdrawals.

// Signed is a signed withdrawal claim and the Credits block it was read at.
type Signed struct {
	ID        uint64
	ClaimHash [32]byte
	Seq       int64
	BlockHash []byte
	Sig       [65]byte
	AtMs      int64
}

// RecordWithdrawal records a claim before it is signed or published. The first record of an id stands;
// another claim hash for it is ErrConflict.
func (s *Store) RecordWithdrawal(w Signed) error {
	key := u64(w.ID)
	return s.write(func(tx *bolt.Tx) error {
		old, found, err := get[Signed](tx, bSignedWithdrawals, key)
		switch {
		case err != nil:
			return err
		case found && old.ClaimHash != w.ClaimHash:
			return fmt.Errorf("%w: record %x of %s", ErrConflict, key, bSignedWithdrawals)
		case found:
			return nil
		}
		if err := put(tx, bSignedWithdrawals, key, w); err != nil {
			return err
		}
		if _, claimed, err := get[bool](tx, bClaimed, key); err != nil || claimed {
			return err
		}
		return put(tx, bUnpaid, key, true)
	})
}

// SetWithdrawalBlock sets the Credits block of a withdrawal recorded without one (a claim taken back from a file,
// whose block is not taken on trust). A record that has its block, or another claim, is left as it is.
func (s *Store) SetWithdrawalBlock(id uint64, claimHash [32]byte, seq int64, blockHash []byte) error {
	key := u64(id)
	return s.write(func(tx *bolt.Tx) error {
		w, found, err := get[Signed](tx, bSignedWithdrawals, key)
		if err != nil || !found || w.ClaimHash != claimHash || len(w.BlockHash) != 0 {
			return err
		}
		w.Seq, w.BlockHash = seq, blockHash
		return put(tx, bSignedWithdrawals, key, w)
	})
}

// fillUnpaid lists the unpaid withdrawals of a store made before the list was kept.
func fillUnpaid(tx *bolt.Tx) error {
	return each(tx, bSignedWithdrawals, func(key []byte, _ Signed) error {
		if claimed, _, err := get[bool](tx, bClaimed, key); err != nil || claimed {
			return err
		}
		return put(tx, bUnpaid, key, true)
	})
}

func (s *Store) SignedWithdrawal(id uint64) (Signed, bool, error) {
	return read[Signed](s, bSignedWithdrawals, u64(id))
}

// SignedSince is every withdrawal signed at or after ms, by id.
func (s *Store) SignedSince(ms int64) (out []Signed, err error) {
	err = s.view(func(tx *bolt.Tx) error {
		return each(tx, bSignedWithdrawals, func(_ []byte, w Signed) error {
			if w.AtMs >= ms {
				out = append(out, w)
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SetClaimed marks a withdrawal as paid on Polygon.
func (s *Store) SetClaimed(id uint64) error {
	return s.write(func(tx *bolt.Tx) error {
		if err := put(tx, bClaimed, u64(id), true); err != nil {
			return err
		}
		return tx.Bucket(bUnpaid).Delete(u64(id))
	})
}

// Unpaid is the signed withdrawals not marked claimed, by id. The paid ones are not read.
func (s *Store) Unpaid() (ids []uint64, err error) {
	err = s.view(func(tx *bolt.Tx) error {
		return each(tx, bUnpaid, func(key []byte, _ bool) error {
			// a damaged record must not read as a withdrawal never signed
			_, found, err := get[Signed](tx, bSignedWithdrawals, key)
			if err != nil {
				return err
			}
			if !found {
				return fmt.Errorf("%w: unpaid %x is not signed", ErrCorrupt, key)
			}
			ids = append(ids, binary.BigEndian.Uint64(key))
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// Signed certificates.

// CertRecord is a signed certificate.
type CertRecord struct {
	Type cert.Type
	Key  string
	Hash [32]byte
	Sig  [65]byte // zero until SetCertSig
	AtMs int64
	// The fact and how it is relayed, so that the pipeline can queue it again after a restart.
	Fields, Payload string
	Seq, NotBefore  int64
	Targets         uint16 // bit t for cert.Target t
	Strict          bool
}

func certKey(t cert.Type, key string) ([]byte, error) {
	if t < 0 || int(t) >= len(cert.TypeStrings) {
		return nil, fmt.Errorf("store: unknown certificate type %d", int(t))
	}
	if err := name(key); err != nil {
		return nil, err
	}
	return append([]byte{byte(t)}, key...), nil
}

// RecordCert records the fact signed for a certificate key. The same hash again is nil and keeps the first
// record; another hash is ErrConflict.
func (s *Store) RecordCert(t cert.Type, key string, structHash [32]byte, sig [65]byte, atMs int64) error {
	k, err := certKey(t, key)
	if err != nil {
		return err
	}
	return s.recordCert(k, CertRecord{Type: t, Key: key, Hash: structHash, Sig: sig, AtMs: atMs})
}

// RecordFact is RecordCert with the whole record and no signature: it is made before anything is signed. The same
// hash again is nil and keeps the first record.
func (s *Store) RecordFact(rec CertRecord) error {
	k, err := certKey(rec.Type, rec.Key)
	if err != nil {
		return err
	}
	rec.Sig = [65]byte{}
	return s.recordCert(k, rec)
}

// recordCert stores a certificate record the first time, with its place in the order of records.
func (s *Store) recordCert(k []byte, rec CertRecord) error {
	return s.write(func(tx *bolt.Tx) error {
		old, found, err := get[CertRecord](tx, bSignedCerts, k)
		switch {
		case err != nil:
			return err
		case found && old.Hash != rec.Hash:
			return fmt.Errorf("%w: record %x of %s", ErrConflict, k, bSignedCerts)
		case found:
			return nil
		}
		if err := put(tx, bSignedCerts, k, rec); err != nil {
			return err
		}
		return indexCert(tx, k)
	})
}

func indexCert(tx *bolt.Tx, k []byte) error {
	b := tx.Bucket(bCertSeq)
	if b == nil {
		return fmt.Errorf("%w: bucket %s is missing", ErrCorrupt, bCertSeq)
	}
	seq, err := b.NextSequence()
	if err != nil {
		return err
	}
	return put(tx, bCertSeq, u64(seq), k)
}

// fillCertSeq indexes the certificates of a store made before the index was kept, the oldest first.
func fillCertSeq(tx *bolt.Tx) error {
	type old struct {
		key []byte
		at  int64
	}
	var all []old
	err := each(tx, bSignedCerts, func(k []byte, rec CertRecord) error {
		all = append(all, old{slices.Clone(k), rec.AtMs})
		return nil
	})
	if err != nil {
		return err
	}
	slices.SortStableFunc(all, func(a, b old) int { return cmp.Compare(a.at, b.at) })
	for _, o := range all {
		if err := indexCert(tx, o.key); err != nil {
			return err
		}
	}
	return nil
}

// SeqCert is a certificate record and its place in the order of records.
type SeqCert struct {
	Seq uint64
	CertRecord
}

// certs reads at most n records from the index: after seq going forwards, or before it going back (0: from the newest).
func (s *Store) certs(seq uint64, n int, back bool) (out []SeqCert, err error) {
	err = s.view(func(tx *bolt.Tx) error {
		b := tx.Bucket(bCertSeq)
		if b == nil {
			return fmt.Errorf("%w: bucket %s is missing", ErrCorrupt, bCertSeq)
		}
		c := b.Cursor()
		var k, raw []byte
		switch {
		case !back:
			k, raw = c.Seek(u64(seq + 1))
		case seq == 0:
			k, raw = c.Last()
		default:
			if k, _ = c.Seek(u64(seq)); k == nil {
				k, raw = c.Last()
			} else {
				k, raw = c.Prev()
			}
		}
		for k != nil && len(out) < n {
			key, err := decode[[]byte](bCertSeq, k, raw)
			if err != nil {
				return err
			}
			rec, found, err := get[CertRecord](tx, bSignedCerts, key)
			if err != nil {
				return err
			}
			if !found || len(k) != 8 {
				return fmt.Errorf("%w: record %x of %s", ErrCorrupt, k, bCertSeq)
			}
			out = append(out, SeqCert{binary.BigEndian.Uint64(k), rec})
			if back {
				k, raw = c.Prev()
			} else {
				k, raw = c.Next()
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CertsAfter is the next n certificates recorded after seq (0: from the first).
func (s *Store) CertsAfter(seq uint64, n int) ([]SeqCert, error) { return s.certs(seq, n, false) }

// CertsBefore is the n certificates recorded before seq, the newest first (0: from the newest).
func (s *Store) CertsBefore(seq uint64, n int) ([]SeqCert, error) { return s.certs(seq, n, true) }

// SignedBefore is the n signed withdrawals of the highest ids below id.
func (s *Store) SignedBefore(id uint64, n int) (out []Signed, err error) {
	err = s.view(func(tx *bolt.Tx) error {
		b := tx.Bucket(bSignedWithdrawals)
		if b == nil {
			return fmt.Errorf("%w: bucket %s is missing", ErrCorrupt, bSignedWithdrawals)
		}
		c := b.Cursor()
		k, raw := c.Seek(u64(id))
		if k == nil {
			k, raw = c.Last()
		} else {
			k, raw = c.Prev()
		}
		for ; k != nil && len(out) < n; k, raw = c.Prev() {
			w, err := decode[Signed](bSignedWithdrawals, k, raw)
			if err != nil {
				return err
			}
			out = append(out, w)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SetCertSig fills in the signature of the recorded fact of hash; one already there stands. Another hash, or no
// record, is ErrConflict.
func (s *Store) SetCertSig(t cert.Type, key string, structHash [32]byte, sig [65]byte) error {
	k, err := certKey(t, key)
	if err != nil {
		return err
	}
	return s.write(func(tx *bolt.Tx) error {
		rec, found, err := get[CertRecord](tx, bSignedCerts, k)
		switch {
		case err != nil:
			return err
		case !found || rec.Hash != structHash:
			return fmt.Errorf("%w: record %x of %s", ErrConflict, k, bSignedCerts)
		case rec.Sig != [65]byte{}:
			return nil
		}
		rec.Sig = sig
		return put(tx, bSignedCerts, k, rec)
	})
}

// resigned is the signature to keep of old and sig, which is over digest: old, when the two are of one signer.
func resigned(old, sig [65]byte, digest [32]byte) ([65]byte, error) {
	signer, err := eip712.Recover(digest, sig)
	if err != nil {
		return old, fmt.Errorf("store: signature: %w", err)
	}
	if was, err := eip712.Recover(digest, old); err == nil && was == signer {
		return old, nil
	}
	return sig, nil
}

// ReplaceCertSigner replaces the signature of a signed certificate by one of another signer over the same fact, whose
// digest is digest: the relayer changed its key. Another hash, or a fact not signed yet, is ErrConflict.
func (s *Store) ReplaceCertSigner(t cert.Type, key string, structHash, digest [32]byte, sig [65]byte) error {
	k, err := certKey(t, key)
	if err != nil {
		return err
	}
	return s.write(func(tx *bolt.Tx) error {
		rec, found, err := get[CertRecord](tx, bSignedCerts, k)
		switch {
		case err != nil:
			return err
		case !found || rec.Hash != structHash || rec.Sig == [65]byte{}:
			return fmt.Errorf("%w: record %x of %s", ErrConflict, k, bSignedCerts)
		}
		if rec.Sig, err = resigned(rec.Sig, sig, digest); err != nil {
			return err
		}
		return put(tx, bSignedCerts, k, rec)
	})
}

// Cert is the record of a certificate key.
func (s *Store) Cert(t cert.Type, key string) (CertRecord, bool, error) {
	k, err := certKey(t, key)
	if err != nil {
		return CertRecord{}, false, err
	}
	return read[CertRecord](s, bSignedCerts, k)
}

func (s *Store) CertSig(t cert.Type, key string) (hash [32]byte, sig [65]byte, ok bool, err error) {
	k, err := certKey(t, key)
	if err != nil {
		return hash, sig, false, err
	}
	rec, ok, err := read[CertRecord](s, bSignedCerts, k)
	return rec.Hash, rec.Sig, ok, err
}

// CertsSince is every certificate signed at or after ms, by type and key.
func (s *Store) CertsSince(ms int64) (out []CertRecord, err error) {
	err = s.view(func(tx *bolt.Tx) error {
		return each(tx, bSignedCerts, func(_ []byte, rec CertRecord) error {
			if rec.AtMs >= ms {
				out = append(out, rec)
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Vault signatures.

type vaultSig struct {
	Hash [32]byte
	Sig  [65]byte
}

func vaultKind(kind string) error {
	if kind == pauseKind {
		return errors.New("store: a pause is recorded with RecordPauseSig")
	}
	return name(kind)
}

// RecordVaultSig records the message signed for a vault update (kind, nonce). A pause has its own rule.
func (s *Store) RecordVaultSig(kind string, nonce uint64, msgHash [32]byte, sig [65]byte) error {
	if err := vaultKind(kind); err != nil {
		return err
	}
	_, err := once(s, bVaultSigs, named(kind, u64(nonce)), vaultSig{msgHash, sig},
		func(old vaultSig) bool { return old.Hash == msgHash })
	return err
}

// replaceableSigs are the messages that may give way to another at their nonce: the vault takes one per nonce, and no
// contract can prove one false. The loops replace the actions Gov approves; the others, which an operator chooses, are
// replaced only when the operator says so (ctl --replace), so that members who signed different ones can agree. A
// claim is never here: the bond answers for it.
var replaceableSigs = map[string]bool{"cap": true, "block": true, "migration": true, "gasparams": true,
	"mindeposit": true, "unpause": true, "whitelist": true, "founderremoval": true, "founderremovalcancel": true}

// ReplaceVaultSig records another message for (kind, nonce), for the kinds of replaceableSigs alone; any other is
// ErrConflict.
func (s *Store) ReplaceVaultSig(kind string, nonce uint64, msgHash [32]byte, sig [65]byte) error {
	if !replaceableSigs[kind] {
		return fmt.Errorf("%w: a signed %s is final", ErrConflict, kind)
	}
	return s.write(func(tx *bolt.Tx) error {
		return put(tx, bVaultSigs, named(kind, u64(nonce)), vaultSig{msgHash, sig})
	})
}

// ReplaceVaultSigner is ReplaceCertSigner for the vault message msgHash of (kind, nonce), of any kind but a pause.
func (s *Store) ReplaceVaultSigner(kind string, nonce uint64, msgHash, digest [32]byte, sig [65]byte) error {
	if err := vaultKind(kind); err != nil {
		return err
	}
	k := named(kind, u64(nonce))
	return s.write(func(tx *bolt.Tx) error {
		rec, found, err := get[vaultSig](tx, bVaultSigs, k)
		switch {
		case err != nil:
			return err
		case !found || rec.Hash != msgHash:
			return fmt.Errorf("%w: record %x of %s", ErrConflict, k, bVaultSigs)
		}
		if rec.Sig, err = resigned(rec.Sig, sig, digest); err != nil {
			return err
		}
		return put(tx, bVaultSigs, k, rec)
	})
}

func (s *Store) VaultSig(kind string, nonce uint64) (hash [32]byte, sig [65]byte, ok bool, err error) {
	if err := vaultKind(kind); err != nil {
		return hash, sig, false, err
	}
	rec, ok, err := read[vaultSig](s, bVaultSigs, named(kind, u64(nonce)))
	return rec.Hash, rec.Sig, ok, err
}

// Pauses. The vault counts their nonces per signer key, and a nonce moves only when a pause is applied.

const pauseKind = "pause"

type pauseSig struct {
	Hash     [32]byte
	Deadline uint64
	Sig      [65]byte
}

func pauseKey(signer common.Address, nonce uint64) []byte {
	return named(pauseKind, append(signer.Bytes(), u64(nonce)...))
}

// RecordPauseSig records a Pause before signer signs or sends it; deadline and nowS are Polygon times in
// seconds. The same hash again is nil. Another hash for the nonce replaces the record only once the recorded
// deadline has passed, as the vault refuses that pause from then on; before it, and for a nonce below one
// recorded for signer, it is ErrConflict.
func (s *Store) RecordPauseSig(signer common.Address, nonce, deadline uint64, msgHash [32]byte, sig [65]byte, nowS uint64) error {
	key := pauseKey(signer, nonce)
	prefix := key[:len(key)-8]
	return s.write(func(tx *bolt.Tx) error {
		old, found, err := get[pauseSig](tx, bVaultSigs, key)
		if err != nil {
			return err
		}
		// get has checked that the bucket is there
		c := tx.Bucket(bVaultSigs).Cursor()
		higher, _ := c.Seek(key)
		if found {
			higher, _ = c.Next()
		}
		switch {
		case bytes.HasPrefix(higher, prefix):
			return fmt.Errorf("%w: a pause with a nonce above %d is recorded", ErrConflict, nonce)
		case found && old.Hash == msgHash:
			return nil
		case found && nowS <= old.Deadline:
			return fmt.Errorf("%w: pause %d is valid until %d", ErrConflict, nonce, old.Deadline)
		}
		return put(tx, bVaultSigs, key, pauseSig{msgHash, deadline, sig})
	})
}

// PauseSig is the Pause recorded for a signer and nonce.
func (s *Store) PauseSig(signer common.Address, nonce uint64) (hash [32]byte, deadline uint64, sig [65]byte, ok bool, err error) {
	rec, ok, err := read[pauseSig](s, bVaultSigs, pauseKey(signer, nonce))
	return rec.Hash, rec.Deadline, rec.Sig, ok, err
}

// Relay log.

// The states of a relay. RelayFinal (the target answered done or stale, Decision 32) is never left.
const (
	RelayPending = iota
	RelaySent
	RelayDone
	RelayFinal
)

// RelayRec is the last state of one certificate at one target.
type RelayRec struct {
	State  int
	Answer string // the last answer of relay
	TxID   string
	FeeCS  units.CS
	AtMs   int64
	// The back-off of a refused or unfinished relay (plan Decisions 33 and 36), kept so that a restart does not send
	// again at once: the refusals so far, when it may be sent again, and the signatures and copy it was last sent with.
	Refusals  int
	RetryAtMs int64
	Signers   uint64 // bit per member of the copy, in signer order
	CopyNonce uint64
	// A RelayDone is what a read at the head showed: provisional until it is read again at depth. Seq is the head
	// after that reading (0: not dated), Unread one that the relayer's own relay answered and no getter has shown,
	// and Deep one that was confirmed.
	Seq    int64
	Unread bool
	Deep   bool
	// Moves counts the relays read as done and then found lost: each moves the start of the turns on.
	Moves int `json:",omitempty"`
	// Alone: the target refused it when it was sent by itself, so it goes in no batch, whose others it would fail.
	Alone bool `json:",omitempty"`
}

type fee struct {
	FeeCS units.CS
	AtMs  int64
}

func relayKey(t cert.Type, key string, target cert.Target) ([]byte, error) {
	k, err := certKey(t, key)
	if err != nil {
		return nil, err
	}
	if target < cert.TargetToken || target > cert.TargetRewards {
		return nil, fmt.Errorf("store: unknown target %d", int(target))
	}
	return append([]byte{byte(target)}, k...), nil
}

func (s *Store) RelayState(t cert.Type, key string, target cert.Target) (RelayRec, bool, error) {
	k, err := relayKey(t, key, target)
	if err != nil {
		return RelayRec{}, false, err
	}
	return read[RelayRec](s, bRelay, k)
}

// SetRelayState records the state of a relay and, apart, the fee of each transaction (by TxID), which a later
// state does not erase. A RelayFinal record takes no other value (ErrConflict), but the same answer again, with
// another time or TxID, keeps the first record (and counts that transaction's fee).
func (s *Store) SetRelayState(t cert.Type, key string, target cert.Target, rec RelayRec) error {
	k, err := relayKey(t, key, target)
	if err != nil {
		return err
	}
	if rec.State < RelayPending || rec.State > RelayFinal || rec.FeeCS < 0 {
		return fmt.Errorf("store: bad relay state %d, fee %d", rec.State, int64(rec.FeeCS))
	}
	tx := rec.TxID
	if tx == "" {
		tx = fmt.Sprintf("@%d", rec.AtMs)
	}
	feeKey := append(append(slices.Clone(k), 0), tx...)
	return s.write(func(btx *bolt.Tx) error {
		old, found, err := get[RelayRec](btx, bRelay, k)
		if err != nil {
			return err
		}
		keep := rec
		if found && old.State == RelayFinal {
			if rec.State != RelayFinal || rec.Answer != old.Answer {
				return fmt.Errorf("%w: final answer %q of %s %s", ErrConflict, old.Answer, t.Name(), key)
			}
			keep = old
		}
		paid, found, err := get[fee](btx, bFees, feeKey)
		if err != nil {
			return err
		}
		if !found {
			paid.AtMs = rec.AtMs
		}
		if rec.FeeCS > paid.FeeCS {
			paid.FeeCS = rec.FeeCS
			if err := put(btx, bFees, feeKey, paid); err != nil {
				return err
			}
		}
		return put(btx, bRelay, k, keep)
	})
}

// FeesSince is the fees of the relay transactions first recorded at or after ms.
func (s *Store) FeesSince(ms int64) (sum units.CS, err error) {
	err = s.view(func(tx *bolt.Tx) error {
		return each(tx, bFees, func(_ []byte, f fee) error {
			if f.AtMs >= ms {
				sum += f.FeeCS
			}
			return nil
		})
	})
	if err != nil {
		return 0, err
	}
	return sum, nil
}

// Timed reads (Decision 31).

type timedReads struct {
	Count int
	FeeCS units.CS
}

// AddTimedRead counts one timed read of a day and returns that day's count, this one included.
func (s *Store) AddTimedRead(day uint64, feeCS units.CS) (count int, err error) {
	if feeCS < 0 {
		return 0, errors.New("store: negative fee")
	}
	err = s.write(func(tx *bolt.Tx) error {
		r, _, err := get[timedReads](tx, bTimedReads, u64(day))
		if err != nil {
			return err
		}
		r.Count++
		r.FeeCS += feeCS
		count = r.Count
		return put(tx, bTimedReads, u64(day), r)
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

// TimedReads is the count and the fees of a day's timed reads; for a day as such, the count is of the reads the budget
// is for and the fees are of all of them, the essential ones included.
func (s *Store) TimedReads(day uint64) (count int, feeCS units.CS, err error) {
	r, _, err := read[timedReads](s, bTimedReads, u64(day))
	if err != nil || day&units.EssentialReads != 0 {
		return r.Count, r.FeeCS, err
	}
	essential, _, err := read[timedReads](s, bTimedReads, u64(day|units.EssentialReads))
	return r.Count, r.FeeCS + essential.FeeCS, err
}

// Intents: an action recorded before it is sent.

// IntentStatus is how far an intent got.
type IntentStatus int

const (
	IntentPending IntentStatus = iota
	IntentSent
	IntentDone
)

type intent struct {
	Hash  [32]byte
	State IntentStatus
	AtMs  int64
}

// Intent records the intent to do key with the data of hash. fresh is true for the one call that recorded it;
// other data for the same key is ErrConflict.
func (s *Store) Intent(key string, hash [32]byte, atMs int64) (fresh bool, err error) {
	if err := name(key); err != nil {
		return false, err
	}
	return once(s, bIntents, []byte(key), intent{Hash: hash, State: IntentPending, AtMs: atMs},
		func(old intent) bool { return old.Hash == hash })
}

func (s *Store) IntentState(key string) (IntentStatus, bool, error) {
	i, ok, err := read[intent](s, bIntents, []byte(key))
	return i.State, ok, err
}

// SetIntentState moves a recorded intent on; its data stays.
func (s *Store) SetIntentState(key string, state IntentStatus) error {
	if state < IntentPending || state > IntentDone {
		return fmt.Errorf("store: bad intent state %d", int(state))
	}
	return s.write(func(tx *bolt.Tx) error {
		i, found, err := get[intent](tx, bIntents, []byte(key))
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("store: no intent %q", key)
		}
		i.State = state
		return put(tx, bIntents, []byte(key), i)
	})
}

// Archive.

var sources = []string{"burns", "credits", "debits", "mints", "orders", "falseclaims", "attestations", "digests", "sets"}

type record struct {
	Rec   []byte
	Seq   int64
	Final bool
}

func recordKey(src string, id uint64) ([]byte, error) {
	if !slices.Contains(sources, src) {
		return nil, fmt.Errorf("store: unknown archive source %q", src)
	}
	return named(src, u64(id)), nil
}

// PutRecord archives a source record; final says that its block is at least creditsConfirmations deep. Until
// then the block may be replaced, so another record takes its place. A final record never changes and stays
// final: the same bytes again keep the first record, other bytes are ErrConflict. Nothing is to be signed from,
// or served to peers from, a record that is not final.
func (s *Store) PutRecord(src string, id uint64, rec []byte, seq int64, final bool) error {
	k, err := recordKey(src, id)
	if err != nil {
		return err
	}
	if len(rec) == 0 {
		return errors.New("store: empty record")
	}
	return s.write(func(tx *bolt.Tx) error {
		old, found, err := get[record](tx, bRecords, k)
		switch {
		case err != nil:
			return err
		case !found || !old.Final:
			return put(tx, bRecords, k, record{rec, seq, final})
		case !bytes.Equal(old.Rec, rec):
			return fmt.Errorf("%w: record %x of %s", ErrConflict, k, bRecords)
		}
		return nil
	})
}

// Record is an archived record, with whether it is final.
func (s *Store) Record(src string, id uint64) (rec []byte, seq int64, final, ok bool, err error) {
	k, err := recordKey(src, id)
	if err != nil {
		return nil, 0, false, false, err
	}
	r, ok, err := read[record](s, bRecords, k)
	return r.Rec, r.Seq, r.Final, ok, err
}

// PutRoot archives a bucket root of Custody's withdrawals, which never changes once the contract has it.
func (s *Store) PutRoot(src string, bucket uint64, root [32]byte) error {
	if err := name(src); err != nil {
		return err
	}
	_, err := once(s, bRoots, named(src, u64(bucket)), root, func(old [32]byte) bool { return old == root })
	return err
}

func (s *Store) Root(src string, bucket uint64) (root [32]byte, ok bool, err error) {
	return read[[32]byte](s, bRoots, named(src, u64(bucket)))
}

// Block watch (the HashStore of internal/credits).

// BlockHash is the hash stored for a Credits block.
func (s *Store) BlockHash(seq int64) ([]byte, bool, error) {
	if seq < 0 {
		return nil, false, fmt.Errorf("store: bad block %d", seq)
	}
	return read[[]byte](s, bBlocks, u64(uint64(seq)))
}

// PutBlockHash stores a block's hash, replacing the one stored for it.
func (s *Store) PutBlockHash(seq int64, hash []byte) error {
	if seq < 0 || len(hash) == 0 {
		return fmt.Errorf("store: bad block %d", seq)
	}
	return s.set(bBlocks, u64(uint64(seq)), hash)
}

// PruneBelow forgets the hashes of the blocks before seq.
func (s *Store) PruneBelow(seq int64) error {
	if seq < 0 {
		return fmt.Errorf("store: bad block %d", seq)
	}
	return s.write(func(tx *bolt.Tx) error {
		b := tx.Bucket(bBlocks)
		if b == nil {
			return fmt.Errorf("%w: bucket %s is missing", ErrCorrupt, bBlocks)
		}
		var old [][]byte
		c := b.Cursor()
		for k, _ := c.First(); k != nil && bytes.Compare(k, u64(uint64(seq))) < 0; k, _ = c.Next() {
			old = append(old, slices.Clone(k))
		}
		for _, k := range old {
			if err := b.Delete(k); err != nil {
				return err
			}
		}
		return nil
	})
}

// UncertainSeq is the last block seen uncertain, 0 when none was.
func (s *Store) UncertainSeq() (int64, error) {
	v, _, err := read[int64](s, bWatch, uncertainKey)
	return v, err
}

// SetUncertainSeq records an uncertain block. The recorded one never moves back, so an older block cannot
// shorten the time without signing.
func (s *Store) SetUncertainSeq(seq int64) error {
	if seq < 0 {
		return fmt.Errorf("store: bad block %d", seq)
	}
	return s.write(func(tx *bolt.Tx) error {
		old, _, err := get[int64](tx, bWatch, uncertainKey)
		if err != nil {
			return err
		}
		return put(tx, bWatch, uncertainKey, max(old, seq))
	})
}

// Flags and reports.

func (s *Store) SetFlag(flag string, v bool) error {
	if err := name(flag); err != nil {
		return err
	}
	return s.set(bFlags, []byte(flag), v)
}

// Flag reads a flag, false when it was never set.
func (s *Store) Flag(flag string) (bool, error) {
	v, _, err := read[bool](s, bFlags, []byte(flag))
	return v, err
}

// PutReport stores a report, replacing the one of the same key.
func (s *Store) PutReport(key string, data []byte) error {
	if err := name(key); err != nil {
		return err
	}
	return s.set(bReports, []byte(key), data)
}

// DeleteReport forgets a report; one that is not there is none the worse.
func (s *Store) DeleteReport(key string) error {
	if err := name(key); err != nil {
		return err
	}
	return s.write(func(tx *bolt.Tx) error {
		b := tx.Bucket(bReports)
		if b == nil {
			return fmt.Errorf("%w: bucket %s is missing", ErrCorrupt, bReports)
		}
		return b.Delete([]byte(key))
	})
}

// SetReports writes the reports of set and forgets those of drop in one transaction: all of it or nothing.
func (s *Store) SetReports(set map[string][]byte, drop []string) error {
	for key := range set {
		if err := name(key); err != nil {
			return err
		}
	}
	for _, key := range drop {
		if err := name(key); err != nil {
			return err
		}
	}
	return s.write(func(tx *bolt.Tx) error {
		b := tx.Bucket(bReports)
		if b == nil {
			return fmt.Errorf("%w: bucket %s is missing", ErrCorrupt, bReports)
		}
		for key, data := range set {
			if err := put(tx, bReports, []byte(key), data); err != nil {
				return err
			}
		}
		for _, key := range drop {
			if err := b.Delete([]byte(key)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) Report(key string) ([]byte, bool, error) {
	return read[[]byte](s, bReports, []byte(key))
}

// Checkpoints of the replayed state of a contract (plan Task 20): the last 8 of each are kept.

const checkpointsKept = 8

func checkpointKey(contract [32]byte, txIndex uint64) []byte {
	return append(contract[:], u64(txIndex)...)
}

// PutCheckpoint stores the replayed state of contract after its first txIndex transactions.
func (s *Store) PutCheckpoint(contract [32]byte, txIndex uint64, state []byte) error {
	if len(state) == 0 {
		return errors.New("store: empty checkpoint")
	}
	return s.write(func(tx *bolt.Tx) error {
		if err := put(tx, bCheckpoints, checkpointKey(contract, txIndex), state); err != nil {
			return err
		}
		b := tx.Bucket(bCheckpoints)
		var keys [][]byte
		c := b.Cursor()
		for k, _ := c.Seek(contract[:]); k != nil && bytes.HasPrefix(k, contract[:]); k, _ = c.Next() {
			keys = append(keys, slices.Clone(k))
		}
		for len(keys) > checkpointsKept {
			if err := b.Delete(keys[0]); err != nil {
				return err
			}
			keys = keys[1:]
		}
		return nil
	})
}

// Checkpoint is the newest checkpoint of contract with a txIndex of at most atMost.
func (s *Store) Checkpoint(contract [32]byte, atMost uint64) (txIndex uint64, state []byte, ok bool, err error) {
	err = s.view(func(tx *bolt.Tx) error {
		b := tx.Bucket(bCheckpoints)
		if b == nil {
			return fmt.Errorf("%w: bucket %s is missing", ErrCorrupt, bCheckpoints)
		}
		c := b.Cursor()
		want := checkpointKey(contract, atMost)
		k, raw := c.Seek(want)
		if k == nil {
			k, raw = c.Last()
		} else if !bytes.Equal(k, want) {
			k, raw = c.Prev()
		}
		if k == nil || !bytes.HasPrefix(k, contract[:]) {
			return nil
		}
		v, err := decode[[]byte](bCheckpoints, k, raw)
		if err != nil {
			return err
		}
		txIndex, state, ok = binary.BigEndian.Uint64(k[len(contract):]), v, true
		return nil
	})
	if err != nil {
		return 0, nil, false, err
	}
	return txIndex, state, ok, nil
}
