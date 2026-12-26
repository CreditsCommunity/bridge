package credits

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// The Credits API has no "uncertain block" signal (spec §7.4), so the watch keeps the hashes of the newest
// blocks and takes any change, or any stretch it did not see, as an uncertain block. The last uncertain block
// is in the store: it survives a restart and never moves back.

// HashStore is what the watch keeps between cycles and restarts; store.Store implements it.
type HashStore interface {
	BlockHash(seq int64) ([]byte, bool, error)
	PutBlockHash(seq int64, hash []byte) error
	PruneBelow(seq int64) error
	// UncertainSeq is 0 when no block was ever uncertain.
	UncertainSeq() (int64, error)
	// SetUncertainSeq never lowers the recorded block.
	SetUncertainSeq(seq int64) error
}

const (
	maxSkewMs = 60_000 // the node is synced when its last block is this close to the wall clock
	maxBehind = 3      // and it is at most this many rounds behind
	// maxDepth bounds confirmations and proofDepth, far above any real setting.
	maxDepth = 1 << 20
)

// Health is the result of one Update. SafeToSign is false for a Health that no Update made, and from the
// moment the next Update of its watch starts.
type Health struct {
	Synced        bool
	Head          int64
	HeadTimeMs    int64
	LastUncertain int64 // 0 when no block was ever uncertain

	watch      *Watch
	generation uint64
}

// SafeToSign reports whether a fact of block seq may be signed now.
func (h Health) SafeToSign(seq int64) bool {
	w := h.watch
	return w != nil && h.generation == w.generation.Load() &&
		h.Synced && w.near(h.HeadTimeMs) &&
		seq >= 0 && seq <= h.Head && h.Head-seq >= w.confirmations &&
		h.Head-h.LastUncertain > w.proofDepth
}

// Under is h vouching for no block above head: a later reading of the node, which says that it is still in sync and
// what was uncertain since, used for the facts an earlier reading reached. HeadTimeMs stays that of the newest block.
func (h Health) Under(head int64) Health {
	h.Head = min(h.Head, head)
	return h
}

// Watch follows the chain of one node.
type Watch struct {
	chain                     Chain
	store                     HashStore
	confirmations, proofDepth int64
	now                       func() time.Time

	generation atomic.Uint64 // of the Update that may be relied on
	mu         sync.Mutex    // one Update at a time
	seen       *followed
}

// followed is what the watches of one store share: a lock around the stored hashes, how often they were written and
// the highest head seen by this process.
type followed struct {
	mu       sync.Mutex
	version  uint64
	lastHead int64
}

// Share makes w follow the chain with o, as two watches of one store must: else one takes the other's half-written
// blocks for a gap, or its older reading for blocks that were removed. Call it before the first Update.
func (w *Watch) Share(o *Watch) { w.seen = o.seen }

// NewWatch returns a watch; the first Update reports an impossible confirmations or proofDepth.
func NewWatch(c Chain, s HashStore, confirmations, proofDepth int64, now func() time.Time) *Watch {
	return &Watch{chain: c, store: s, confirmations: confirmations, proofDepth: proofDepth, now: now,
		seen: &followed{}}
}

func (w *Watch) near(blockMs int64) bool {
	now := w.now().UnixMilli()
	return blockMs >= now-maxSkewMs && blockMs <= now+maxSkewMs
}

// Update reads the node, checks its newest blocks against the stored hashes and records what changed. After an
// error the Health is the zero value, and no earlier one is safe either.
func (w *Watch) Update(ctx context.Context) (Health, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	generation := w.generation.Add(1)
	if w.confirmations < 1 || w.confirmations > maxDepth || w.proofDepth < 1 || w.proofDepth > maxDepth {
		return Health{}, fmt.Errorf("credits: block watch with %d confirmations and proof depth %d",
			w.confirmations, w.proofDepth)
	}
	// A reading during which another watch wrote may be older than what it wrote: it is made again. No lock is held
	// over a call to the node, so that a watch never waits for another one's.
	var head, headTime int64
	var sync SyncInfo
	for tries := 0; ; tries++ {
		w.seen.mu.Lock()
		version := w.seen.version
		w.seen.mu.Unlock()
		var err error
		if sync, err = w.chain.Sync(ctx); err != nil {
			return Health{}, err
		}
		head = sync.LastBlock
		if head < 0 || sync.CurrRound < 0 {
			return Health{}, badResponse("negative sync state")
		}
		var overtaken bool
		headTime, overtaken, err = w.follow(ctx, head, version)
		if err != nil {
			return Health{}, fmt.Errorf("credits: block watch at %d: %w", head, err)
		}
		if !overtaken {
			break
		}
		if err := ctx.Err(); err != nil || tries >= maxOvertaken {
			return Health{}, fmt.Errorf("credits: block watch at %d: overtaken %d times: %w", head, tries+1, err)
		}
	}
	uncertain, err := w.store.UncertainSeq()
	if err != nil {
		return Health{}, err
	}
	behind := sync.CurrRound - head // both are not negative
	return Health{
		Synced: behind >= 0 && behind <= maxBehind && w.near(headTime),
		Head:   head, HeadTimeMs: headTime, LastUncertain: uncertain,
		watch: w, generation: generation,
	}, nil
}

// maxOvertaken bounds how often a reading is made again because another watch wrote during it.
const maxOvertaken = 100

// follow brings the stored hashes up to head, records an uncertain block and returns head's block time. overtaken: the
// hashes were written since version, so nothing was written now.
func (w *Watch) follow(ctx context.Context, head int64, version uint64) (at int64, overtaken bool, err error) {
	w.seen.mu.Lock()
	locked := true
	defer func() {
		if locked {
			w.seen.mu.Unlock()
		}
	}()
	if w.seen.version != version {
		return 0, true, nil
	}
	keep := w.proofDepth + 2*w.confirmations
	newest, found, err := w.newestStored(head, keep)
	if err != nil {
		return 0, false, err
	}
	mark := int64(-1)
	if head < w.seen.lastHead {
		mark = w.seen.lastHead // blocks were removed
	}
	var low int64
	if !found || head-newest > w.proofDepth {
		// Nothing to compare with, or more blocks than proofDepth that nobody watched.
		mark = max(mark, head)
		low = max(0, head-keep+1)
	} else {
		if newest > head {
			mark = max(mark, newest)
		}
		low = max(0, min(newest, head)-2*w.confirmations+1)
		for seq, bottom := newest, max(0, newest-keep+1); seq >= bottom; seq-- {
			if _, ok, err := w.store.BlockHash(seq); err != nil {
				return 0, false, err
			} else if !ok {
				mark = max(mark, head) // a gap in what was stored
				break
			}
		}
	}

	w.seen.mu.Unlock()
	locked = false
	blocks, err := w.blocks(ctx, head, low)
	if err != nil {
		return 0, false, err
	}
	w.seen.mu.Lock()
	locked = true
	if w.seen.version != version {
		return 0, true, nil
	}
	// from here on the store may change, also when a write fails part of the way
	w.seen.version++
	var changed []Block // oldest first, so that an interrupted write leaves no gap
	for i := len(blocks) - 1; i >= 0; i-- {
		b := blocks[i]
		old, ok, err := w.store.BlockHash(b.Seq)
		if err != nil {
			return 0, false, err
		}
		if ok && !bytes.Equal(old, b.Hash) {
			mark = max(mark, b.Seq)
		}
		if !ok || !bytes.Equal(old, b.Hash) {
			changed = append(changed, b)
		}
		var previous []byte
		if i+1 < len(blocks) {
			previous = blocks[i+1].Hash
		} else if b.Seq > 0 {
			if previous, _, err = w.store.BlockHash(b.Seq - 1); err != nil {
				return 0, false, err
			}
		}
		if previous != nil && !bytes.Equal(previous, b.PrevHash) {
			mark = max(mark, b.Seq)
		}
	}

	// The mark goes first: once the new hashes are stored, the change cannot be seen again.
	if mark >= 0 {
		if err := w.store.SetUncertainSeq(mark); err != nil {
			return 0, false, err
		}
	}
	for _, b := range changed {
		if err := w.store.PutBlockHash(b.Seq, b.Hash); err != nil {
			return 0, false, err
		}
	}
	if len(changed) > 0 && head >= keep {
		if err := w.store.PruneBelow(head - keep + 1); err != nil {
			return 0, false, err
		}
	}
	w.seen.lastHead = max(w.seen.lastHead, head)
	return blocks[0].TimeMs, false, nil
}

// newestStored is the highest block within keep of head that has a stored hash.
func (w *Watch) newestStored(head, keep int64) (int64, bool, error) {
	top := int64(math.MaxInt64)
	if head <= top-keep {
		top = head + keep
	}
	bottom := max(0, head-keep)
	for seq := top; ; seq-- {
		_, ok, err := w.store.BlockHash(seq)
		if err != nil {
			return 0, false, err
		}
		if ok {
			return seq, true, nil
		}
		if seq == bottom {
			return 0, false, nil
		}
	}
}

// blocks reads the blocks from head down to low, every one of them, newest first.
func (w *Watch) blocks(ctx context.Context, head, low int64) ([]Block, error) {
	var out []Block
	for next := head; next >= low; {
		n := int(min(next-low, maxPage-1)) + 1
		page, err := w.chain.Blocks(ctx, next, n)
		if err != nil {
			return nil, err
		}
		if len(page) != n {
			return nil, badResponse("%d blocks from %d, %d asked", len(page), next, n)
		}
		for _, b := range page {
			if b.Seq != next {
				return nil, badResponse("block %d in place of %d", b.Seq, next)
			}
			out = append(out, b)
			next--
		}
	}
	return out, nil
}

// Uncertain is the last uncertain block seen, 0 when none was.
func (h Health) Uncertain() int64 { return h.LastUncertain }
