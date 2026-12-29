package credits_test

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

var _ credits.HashStore = (*store.Store)(nil)

const (
	conf  = 10
	depth = 100
	keep  = depth + 2*conf
)

// chain is a fake node: block seq exists for 0 to head, one second apart. A block's hash depends on its
// sequence and on how often it was replaced.
type chain struct {
	credits.Chain // the methods the watch does not use
	head          int64
	ahead         int64 // currRound - lastBlock
	replaced      map[int64]byte
	badPrev       map[int64]bool
	missing       map[int64]bool
	syncErr       error
	blocksErr     error
	asked         int
}

func newChain(head int64) *chain {
	return &chain{head: head, ahead: 1, replaced: map[int64]byte{}, badPrev: map[int64]bool{}, missing: map[int64]bool{}}
}

func (c *chain) hash(seq int64) []byte {
	var b [9]byte
	binary.BigEndian.PutUint64(b[:], uint64(seq))
	b[8] = c.replaced[seq]
	h := sha256.Sum256(b[:])
	return h[:]
}

func (c *chain) timeMs(seq int64) int64 { return 1_700_000_000_000 + seq%1_000_000_000*1000 }

func (c *chain) Sync(context.Context) (credits.SyncInfo, error) {
	return credits.SyncInfo{LastBlock: c.head, CurrRound: c.head + c.ahead}, c.syncErr
}

func (c *chain) Blocks(_ context.Context, from int64, limit int) ([]credits.Block, error) {
	if c.blocksErr != nil {
		return nil, c.blocksErr
	}
	if limit < 1 || limit > 100 || from < 0 {
		return nil, errors.New("bad request")
	}
	var out []credits.Block
	for seq := from; seq >= 0 && len(out) < limit; seq-- {
		if seq > c.head || c.missing[seq] {
			continue
		}
		b := credits.Block{Seq: seq, Hash: c.hash(seq), TimeMs: c.timeMs(seq)}
		if seq > 0 {
			b.PrevHash = c.hash(seq - 1)
		}
		if c.badPrev[seq] {
			b.PrevHash = make([]byte, 32)
		}
		out = append(out, b)
		c.asked++
	}
	return out, nil
}

// mem is an in-memory HashStore.
type mem struct {
	hashes    map[int64][]byte
	uncertain int64
	failRead  bool
	failPut   bool
	failMark  bool
}

var errStore = errors.New("store failed")

func newMem() *mem { return &mem{hashes: map[int64][]byte{}} }

func (m *mem) BlockHash(seq int64) ([]byte, bool, error) {
	if m.failRead || seq < 0 { // the store refuses a negative block
		return nil, false, errStore
	}
	h, ok := m.hashes[seq]
	return h, ok, nil
}

func (m *mem) PutBlockHash(seq int64, hash []byte) error {
	if m.failPut {
		return errStore
	}
	m.hashes[seq] = append([]byte(nil), hash...)
	return nil
}

func (m *mem) PruneBelow(seq int64) error {
	for s := range m.hashes {
		if s < seq {
			delete(m.hashes, s)
		}
	}
	return nil
}

func (m *mem) UncertainSeq() (int64, error) {
	if m.failRead {
		return 0, errStore
	}
	return m.uncertain, nil
}

func (m *mem) SetUncertainSeq(seq int64) error {
	if m.failMark {
		return errStore
	}
	m.uncertain = max(m.uncertain, seq)
	return nil
}

// seed gives the store what a relayer that has been watching up to the chain's head holds.
func seed(t *testing.T, s credits.HashStore, c *chain) {
	t.Helper()
	for seq := max(0, c.head-keep+1); seq <= c.head; seq++ {
		if err := s.PutBlockHash(seq, c.hash(seq)); err != nil {
			t.Fatal(err)
		}
	}
}

// clock is the wall clock: the time of the chain's head block plus skew.
type clock struct {
	c    *chain
	skew time.Duration
}

func (k *clock) now() time.Time { return time.UnixMilli(k.c.timeMs(k.c.head)).Add(k.skew) }

func watch(t *testing.T, head int64) (*chain, *mem, *clock, *credits.Watch) {
	t.Helper()
	c, s := newChain(head), newMem()
	seed(t, s, c)
	k := &clock{c: c}
	return c, s, k, credits.NewWatch(c, s, conf, depth, k.now)
}

func update(t *testing.T, w *credits.Watch) credits.Health {
	t.Helper()
	h, err := w.Update(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestNotSyncedWhenLastBlockOlderThan60s(t *testing.T) {
	_, _, k, w := watch(t, 200)
	for _, tc := range []struct {
		skew time.Duration
		want bool
	}{
		{60 * time.Second, true}, {60*time.Second + time.Millisecond, false},
		{-60 * time.Second, true}, {-60*time.Second - time.Millisecond, false},
	} {
		k.skew = tc.skew
		h := update(t, w)
		if h.Synced != tc.want || h.SafeToSign(100) != tc.want {
			t.Errorf("clock %v from the block: synced %v, safe %v, want %v", tc.skew, h.Synced, h.SafeToSign(100), tc.want)
		}
	}
}

func TestHeldHealthExpiresWithTheClock(t *testing.T) {
	_, _, k, w := watch(t, 200)
	h := update(t, w)
	if !h.SafeToSign(100) {
		t.Fatal("not safe")
	}
	k.skew = 61 * time.Second
	if h.SafeToSign(100) {
		t.Error("still safe 61 s after the head block")
	}
}

func TestNotSyncedWhenRoundAhead(t *testing.T) {
	c, _, _, w := watch(t, 200)
	for ahead, want := range map[int64]bool{-1: false, 0: true, 3: true, 4: false} {
		c.ahead = ahead
		h := update(t, w)
		if h.Synced != want || h.SafeToSign(100) != want {
			t.Errorf("currRound - lastBlock = %d: synced %v, want %v", ahead, h.Synced, want)
		}
	}
}

func TestSafeToSignNeedsDepth(t *testing.T) {
	_, _, _, w := watch(t, 110)
	h := update(t, w)
	if h.Head != 110 || h.HeadTimeMs != 1_700_000_110_000 || h.LastUncertain != 0 {
		t.Fatalf("health %+v", h)
	}
	for seq, want := range map[int64]bool{101: false, 100: true, 0: true, -1: false, 111: false, math.MaxInt64: false, math.MinInt64: false} {
		if got := h.SafeToSign(seq); got != want {
			t.Errorf("SafeToSign(%d) = %v, want %v", seq, got, want)
		}
	}
	if (credits.Health{}).SafeToSign(0) || (credits.Health{Synced: true, Head: 1000}).SafeToSign(0) {
		t.Error("a Health no watch made is safe")
	}
}

func TestNoUncertainBlockStillNeedsProofDepth(t *testing.T) {
	for head, want := range map[int64]bool{100: false, 101: true} {
		_, _, _, w := watch(t, head)
		h := update(t, w)
		if got := h.SafeToSign(0); got != want {
			t.Errorf("head %d: SafeToSign(0) = %v, want %v", head, got, want)
		}
	}
}

func TestReplacedBlockMarksUncertain(t *testing.T) {
	c, s, _, w := watch(t, 200)
	update(t, w)
	c.replaced[195] = 1
	h := update(t, w)
	if h.LastUncertain != 195 || s.uncertain != 195 || h.SafeToSign(100) {
		t.Fatalf("health %+v, stored %d", h, s.uncertain)
	}
	c.head = 295
	if h = update(t, w); h.LastUncertain != 195 || h.SafeToSign(280) {
		t.Errorf("head 295: %+v signs 280", h)
	}
	c.head = 296
	if h = update(t, w); !h.SafeToSign(286) {
		t.Errorf("head 296: %+v refuses 286", h)
	}
}

func TestReorganisationMarksTheHighestChangedBlock(t *testing.T) {
	c, _, _, w := watch(t, 200)
	update(t, w)
	for seq := int64(195); seq <= 203; seq++ {
		c.replaced[seq] = 1
	}
	c.head = 203
	if h := update(t, w); h.LastUncertain != 200 {
		t.Errorf("last uncertain %d, want 200, the highest block that changed", h.LastUncertain)
	}
}

func TestBrokenPrevHashMarksUncertain(t *testing.T) {
	// a new block, a re-checked one and the lowest one fetched
	for _, bad := range []int64{203, 190, 181} {
		c, _, _, w := watch(t, 200)
		update(t, w)
		c.head, c.badPrev[bad] = 205, true
		if h := update(t, w); h.LastUncertain != bad || h.SafeToSign(100) {
			t.Errorf("broken at %d: %+v", bad, h)
		}
	}
}

func TestHeadGoingBackwardsMarksUncertain(t *testing.T) {
	for _, back := range []int64{199, 185} {
		c, s, k, w := watch(t, 200)
		update(t, w)
		c.head = back
		if h := update(t, w); h.LastUncertain != 200 || h.SafeToSign(50) {
			t.Errorf("head back to %d: %+v", back, h)
		}
		// also seen by a relayer restarted on the same store
		s.uncertain = 0
		if h := update(t, credits.NewWatch(c, s, conf, depth, k.now)); h.LastUncertain != 200 {
			t.Errorf("after a restart, head %d: %+v", back, h)
		}
	}
	// further back than the stored hashes reach
	c, _, _, w := watch(t, 500)
	update(t, w)
	c.head = 200
	if h := update(t, w); h.LastUncertain != 500 || h.SafeToSign(50) {
		t.Errorf("head back from 500 to 200: %+v", h)
	}
}

func TestUnwatchedBlocksMarkUncertain(t *testing.T) {
	// an empty store, a stop longer than proofDepth, and one longer than the stored hashes reach
	for _, tc := range []struct {
		name   string
		stored int64
		head   int64
	}{{"first start", -1, 500}, {"long stop", 500, 601}, {"very long stop", 500, 100_000}} {
		c, s := newChain(tc.stored), newMem()
		if tc.stored >= 0 {
			seed(t, s, c)
		}
		c.head = tc.head
		k := &clock{c: c}
		w := credits.NewWatch(c, s, conf, depth, k.now)
		h := update(t, w)
		if h.LastUncertain != tc.head || h.SafeToSign(tc.head-conf) || h.SafeToSign(0) {
			t.Errorf("%s: %+v", tc.name, h)
		}
		if c.asked > keep+1 || len(s.hashes) != keep {
			t.Errorf("%s: %d blocks read, %d hashes kept", tc.name, c.asked, len(s.hashes))
		}
		// the chain goes on, watched block by block
		for c.head = tc.head; c.head < tc.head+depth+1; {
			c.head++
			h = update(t, w)
		}
		if h.LastUncertain != tc.head || !h.SafeToSign(h.Head-conf) {
			t.Errorf("%s, %d blocks later: %+v", tc.name, depth+1, h)
		}
	}
}

func TestShortStopIsVerified(t *testing.T) {
	c, s, _, w := watch(t, 500)
	c.head = 500 + depth
	h := update(t, w)
	if h.LastUncertain != 0 || !h.SafeToSign(590) {
		t.Fatalf("stop of %d blocks: %+v", depth, h)
	}
	if len(s.hashes) != keep || s.hashes[c.head] == nil || s.hashes[c.head-keep+1] == nil {
		t.Errorf("%d hashes kept, want the newest %d", len(s.hashes), keep)
	}
}

func TestGapInStoredHashesMarksUncertain(t *testing.T) {
	for _, gap := range []int64{81, 150, 199} {
		_, s, _, w := watch(t, 200)
		delete(s.hashes, gap)
		if h := update(t, w); h.LastUncertain != 200 || h.SafeToSign(100) {
			t.Errorf("no hash for %d: %+v", gap, h)
		}
	}
}

func TestFailedUpdateLeavesNothingSafe(t *testing.T) {
	fail := errors.New("node gone")
	for name, f := range map[string]func(*chain, *mem){
		"sync":          func(c *chain, _ *mem) { c.syncErr = fail },
		"blocks":        func(c *chain, _ *mem) { c.blocksErr = fail },
		"missing head":  func(c *chain, _ *mem) { c.missing[c.head] = true },
		"missing block": func(c *chain, _ *mem) { c.missing[190] = true },
		"negative head": func(c *chain, _ *mem) { c.head = -1 },
		"read":          func(_ *chain, s *mem) { s.failRead = true },
		"put":           func(_ *chain, s *mem) { s.failPut = true },
		"mark":          func(c *chain, s *mem) { c.replaced[200], s.failMark = 1, true },
	} {
		c, s, _, w := watch(t, 200)
		old := update(t, w)
		if !old.SafeToSign(100) {
			t.Fatal("not safe before the failure")
		}
		c.head = 201
		f(c, s)
		h, err := w.Update(context.Background())
		if err == nil {
			t.Errorf("%s: no error", name)
		}
		if h.Synced || h.SafeToSign(100) || old.SafeToSign(100) {
			t.Errorf("%s: still safe: new %+v, old %v", name, h, old.SafeToSign(100))
		}
	}
}

func TestMarkIsStoredBeforeTheHashes(t *testing.T) {
	c, s, _, w := watch(t, 200)
	c.replaced[195], c.head, s.failPut = 1, 201, true
	if _, err := w.Update(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if s.uncertain != 195 {
		t.Errorf("stored uncertain block %d, want 195", s.uncertain)
	}
}

func TestUncertainMarkSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db", "store.db")
	id := store.Identity{ChainID: 31337, Registry: [32]byte{1}, NodeWallet: [32]byte{2}}
	st, err := store.Open(path, id)
	if err != nil {
		t.Fatal(err)
	}
	c := newChain(200)
	k := &clock{c: c}
	seed(t, st, c)
	w := credits.NewWatch(c, st, conf, depth, k.now)
	update(t, w)
	c.replaced[195] = 1
	update(t, w)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err = store.Open(path, id); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	c.head = 210
	if h := update(t, credits.NewWatch(c, st, conf, depth, k.now)); h.LastUncertain != 195 || h.SafeToSign(100) {
		t.Errorf("after a restart: %+v", h)
	}
}

func TestEdgesOfTheSequence(t *testing.T) {
	for _, head := range []int64{0, 1, math.MaxInt64 - 1, math.MaxInt64} {
		c, s := newChain(head), newMem()
		c.ahead = 0
		k := &clock{c: c}
		w := credits.NewWatch(c, s, conf, depth, k.now)
		update(t, w)
		h := update(t, w) // with stored hashes
		if h.Head != head || h.LastUncertain != head || h.SafeToSign(0) || h.SafeToSign(head) {
			t.Errorf("head %d: %+v", head, h)
		}
	}
}

func TestBadDepthsAreRefused(t *testing.T) {
	for _, d := range [][2]int64{{0, 100}, {10, 0}, {-1, 100}, {math.MaxInt64, 100}, {10, math.MaxInt64}} {
		c := newChain(200)
		k := &clock{c: c}
		h, err := credits.NewWatch(c, newMem(), d[0], d[1], k.now).Update(context.Background())
		if err == nil || h.SafeToSign(0) {
			t.Errorf("confirmations %d, proof depth %d: %+v, %v", d[0], d[1], h, err)
		}
	}
}
