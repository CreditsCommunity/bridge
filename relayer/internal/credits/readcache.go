package credits

import (
	"container/list"
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"time"

	"github.com/apache/thrift/lib/go/thrift"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/meter"
)

// A plain getter is a function of the state of its contract, the caller, the method and the parameters: the bridge's
// contracts read no balance and call no other contract, and the getters of the block time are paid calls (ReadSigned).
// So Read keeps an answer and gives it again while the contract's state is the same. The node tells the state without
// running a getter: it is the objectState of SmartContractGet, the one a getter is run on.
//
// The same state before and after a getter does not say what it ran on (a block removed in between), and an executor
// may answer wrongly once. Checks that wait for depth must not be handed such an answer again by the cache, so one
// getter run is never the answer in two rounds that are ReadCacheBlocks or more apart.

// ReadCacheBlocks is how far apart two rounds (Round) may not be and still be given the same answer: below a
// confirmation depth and what an older pause state has to stand, so that a confirming round has a getter run of its
// own.
const ReadCacheBlocks = 5

const (
	// readCacheAge is how long after its getter ran an answer is given again; hits do not extend it, so that a dead
	// or wrong executor does not stay hidden longer.
	readCacheAge = 5 * time.Second
	// readCacheBackoff is how long the state of a contract is not asked after asking it failed.
	readCacheBackoff = time.Minute
	// readCacheMarker is how long the state is waited for after a getter: its answer is there already.
	readCacheMarker  = 2 * time.Second
	readCacheEntries = 4096
	readCacheBytes   = 16 << 20 // of the keys and answers kept
	readCacheAnswer  = 1 << 20  // a larger answer is not kept
)

type roundKey struct{}

// Round marks ctx as of a round: one run of a step, whose values are of block head (0: none). The mark is the lowest
// block the round may date what it sees by: head, or the highest block Sync has answered if that is lower or head is 0.
// A Read with an unmarked ctx does not use the cache at all, nor does any before the first Sync. Marking a marked ctx
// sets the newer mark.
func (n *Node) Round(ctx context.Context, head int64) context.Context {
	low := n.latest.Load()
	if head > 0 {
		low = min(low, head)
	}
	return context.WithValue(ctx, roundKey{}, low)
}

// NoRound is ctx without the mark of a round.
func NoRound(ctx context.Context) context.Context {
	return context.WithValue(ctx, roundKey{}, int64(0))
}

// RoundOf is the mark of the round of ctx; ok is false for an unmarked ctx.
func RoundOf(ctx context.Context) (low int64, ok bool) {
	low, _ = ctx.Value(roundKey{}).(int64)
	return low, low > 0
}

type stateHash = [sha256.Size]byte

// readCache is the answers kept, at most readCacheEntries of at most readCacheBytes, the oldest evicted first. It is
// safe for concurrent use and never held over a call to the node.
type readCache struct {
	now func() time.Time

	mu        sync.Mutex
	byKey     map[string]*list.Element // of *keptAnswer
	order     *list.List               // oldest first
	bytes     int
	contracts map[[32]byte]*keptContract
	gen       uint64 // of the node's chain: drop begins the next
}

type keptContract struct {
	state         stateHash // that of the answers kept
	keys          map[string]struct{}
	noMarkerUntil time.Time
}

type keptAnswer struct {
	contract [32]byte
	key      string
	value    []byte // the Variant, encoded: every caller gets a decode of its own
	ranAt    time.Time
	low      int64 // the lowest mark of the rounds it was given to
}

func newReadCache() *readCache {
	return &readCache{now: time.Now, byKey: map[string]*list.Element{}, order: list.New(),
		contracts: map[[32]byte]*keptContract{}}
}

// EnableReadCache has Read keep the answers of getters while the state of their contract is the same. It is called
// before the node is used; on a node of DialStranger it does nothing.
func (n *Node) EnableReadCache() {
	if !n.stranger {
		n.cache = newReadCache()
	}
}

// CachesReads reports whether EnableReadCache took effect.
func (n *Node) CachesReads() bool { return n.cache != nil }

func (c *readCache) contract(contract [32]byte) *keptContract {
	k := c.contracts[contract]
	if k == nil {
		k = &keptContract{keys: map[string]struct{}{}}
		c.contracts[contract] = k
	}
	return k
}

func (c *readCache) asks(contract [32]byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.now().Before(c.contract(contract).noMarkerUntil)
}

func (c *readCache) backOff(contract [32]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.contract(contract).noMarkerUntil = c.now().Add(readCacheBackoff)
}

// seen drops every answer of the contract kept under another state; the caller holds mu.
func (c *readCache) seen(contract [32]byte, state stateHash) *keptContract {
	k := c.contract(contract)
	if k.state != state {
		for key := range k.keys {
			c.remove(c.byKey[key])
		}
		k.state = state
	}
	return k
}

func (c *readCache) remove(e *list.Element) {
	a := c.order.Remove(e).(*keptAnswer)
	delete(c.byKey, a.key)
	delete(c.contracts[a.contract].keys, a.key)
	c.bytes -= len(a.key) + len(a.value)
}

// drop forgets every answer, and those of the getters running now are not kept.
func (c *readCache) drop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	for c.order.Len() > 0 {
		c.remove(c.order.Front())
	}
}

func (c *readCache) generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

// get is the answer kept for a round of mark low, latest being the node's highest block now, why "hit"; else why says
// what is missing: "miss new" (no answer under this state), "miss blocks" (ReadCacheBlocks passed since a round it was
// given to, or this one began) or "miss age".
func (c *readCache) get(contract [32]byte, state stateHash, key string, low, latest int64) (value []byte, why string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seen(contract, state)
	e := c.byKey[key]
	if e == nil {
		return nil, "miss new"
	}
	a := e.Value.(*keptAnswer)
	old := c.now().Sub(a.ranAt) >= readCacheAge
	// neither passes: no later round is given it
	if old || latest-a.low >= ReadCacheBlocks {
		c.remove(e)
	}
	switch {
	case latest-min(a.low, low) >= ReadCacheBlocks:
		return nil, "miss blocks"
	case old:
		return nil, "miss age"
	}
	a.low = min(a.low, low)
	return a.value, "hit"
}

// changed drops what was kept of the contract under a state other than state.
func (c *readCache) changed(contract [32]byte, state stateHash) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seen(contract, state)
}

func (c *readCache) put(contract [32]byte, state stateHash, key string, value []byte, ranAt time.Time, low int64,
	gen uint64) {
	size := len(key) + len(value)
	if len(value) > readCacheAnswer || size > readCacheBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen != c.gen {
		return
	}
	k := c.seen(contract, state)
	if e := c.byKey[key]; e != nil {
		c.remove(e)
	}
	for c.order.Len() >= readCacheEntries || c.bytes+size > readCacheBytes {
		c.remove(c.order.Front())
	}
	c.byKey[key] = c.order.PushBack(&keptAnswer{contract: contract, key: key, value: value, ranAt: ranAt, low: low})
	k.keys[key] = struct{}{}
	c.bytes += size
}

func (c *readCache) size() (entries, bytes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len(), c.bytes
}

// thriftBytes is what write writes, in Thrift's binary protocol.
func thriftBytes(write func(context.Context, thrift.TProtocol) error) ([]byte, error) {
	buf := thrift.NewTMemoryBuffer()
	if err := write(context.Background(), thrift.NewTBinaryProtocolConf(buf, nil)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// readKey names a getter and what it is asked: every part is written with its type and length.
func readKey(source, contract [32]byte, method string, params []*general.Variant) (string, error) {
	b, err := thriftBytes(func(ctx context.Context, p thrift.TProtocol) error {
		if err := errors.Join(p.WriteBinary(ctx, contract[:]), p.WriteBinary(ctx, source[:]),
			p.WriteString(ctx, method), p.WriteI32(ctx, int32(len(params)))); err != nil {
			return err
		}
		for _, v := range params {
			if err := v.Write(ctx, p); err != nil {
				return err
			}
		}
		return nil
	})
	return string(b), err
}

func decodeVariant(b []byte) (*general.Variant, error) {
	buf := thrift.NewTMemoryBuffer()
	buf.Write(b)
	v := general.NewVariant()
	if err := v.Read(context.Background(), thrift.NewTBinaryProtocolConf(buf, nil)); err != nil {
		return nil, err
	}
	return v, nil
}

// marker is the hash of the contract's state, asked now; kept is false for an empty state, which marks nothing.
func (n *Node) marker(ctx context.Context, contract [32]byte) (state stateHash, kept bool, err error) {
	defer meter.Cache(contract, "marker", time.Now())
	var r *api.SmartContractGetResult_
	err = n.query(ctx, func(c *api.APIClient) (err error) {
		r, err = c.SmartContractGet(context.Background(), contract[:])
		return err
	})
	if err == nil {
		err = checkStatus(r.Status)
	}
	if err == nil && r.SmartContract == nil {
		err = badResponse("no contract")
	}
	if err != nil || len(r.SmartContract.ObjectState) == 0 {
		return stateHash{}, false, err
	}
	return sha256.Sum256(r.SmartContract.ObjectState), true, nil
}

// cachedRead is Read through the cache, for a round of mark low. The state is asked for every read, after it
// began, so that who saw a block reads a state at least as new: an answer is kept only when the state was the same
// before and after its getter. A marker that fails, or takes longer than readCacheMarker, leaves the contract's alone
// for readCacheBackoff, and the getter runs without it. A round a confirmation depth behind the node asks no state:
// it could be given nothing kept, and what it reads is not kept in place of what others can be given.
func (n *Node) cachedRead(ctx context.Context, low int64, tx *api.Transaction, source, contract [32]byte,
	method string, params []*general.Variant) (*general.Variant, error) {
	began := time.Now()
	run := func() (*general.Variant, error) { return n.runGetter(ctx, tx, contract, method) }
	// the failure of a caller that gave up says nothing of the node
	failed := func() {
		if ctx.Err() == nil {
			n.cache.backOff(contract)
		}
	}
	if n.latest.Load()-low >= ReadCacheBlocks {
		v, err := run()
		meter.Cache(contract, "miss behind", began)
		return v, err
	}
	gen := n.cache.generation()
	key, err := readKey(source, contract, method, params)
	if err != nil || !n.cache.asks(contract) {
		return run()
	}
	first, stopFirst := context.WithTimeout(ctx, readCacheMarker)
	defer stopFirst()
	before, kept, err := n.marker(first, contract)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err // the caller gave up
		}
		failed()
		return run()
	}
	if !kept {
		return run()
	}
	b, why := n.cache.get(contract, before, key, low, n.latest.Load())
	if why == "hit" {
		if v, err := decodeVariant(b); err == nil {
			meter.Cache(contract, why, began)
			return v, nil
		}
	}
	ranAt := n.cache.now()
	v, err := run()
	meter.Cache(contract, why, began)
	if err != nil {
		return nil, err
	}
	// the answer just read is given whatever the second marker says
	second, stop := context.WithTimeout(ctx, readCacheMarker)
	defer stop()
	after, kept, err := n.marker(second, contract)
	switch {
	case err != nil:
		failed()
	case !kept || after != before:
		meter.Cache(contract, "changed", began)
		n.cache.changed(contract, after)
	default:
		if b, err := thriftBytes(v.Write); err == nil {
			n.cache.put(contract, after, key, b, ranAt, low, gen)
		}
	}
	return v, nil
}
