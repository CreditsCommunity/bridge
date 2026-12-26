package sim

import (
	"bytes"
	"math/bits"
	"slices"

	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// chanEnd is one end of a channel (spec 7.11, lib/Chan.java): a count and the order-independent accumulator
// acc = (acc + keccak(keccak(name) || keccak(key) || recordHash)) mod 2^256. A source adds each record it emits,
// a target each record on first receipt. It is an alarm only.
type chanEnd struct {
	name   string
	source bool
	count  uint64
	acc    [32]byte
	// last is the latest term, kept for CorruptChannel; skip is a record to lose (CorruptChannel on an empty end).
	last [32]byte
	skip bool
}

func addWord(a, b [32]byte) (out [32]byte) {
	carry := 0
	for i := 31; i >= 0; i-- {
		carry += int(a[i]) + int(b[i])
		out[i] = byte(carry)
		carry >>= 8
	}
	return out
}

func subWord(a, b [32]byte) (out [32]byte) {
	borrow := 0
	for i := 31; i >= 0; i-- {
		v := int(a[i]) - int(b[i]) - borrow
		borrow = 0
		if v < 0 {
			v, borrow = v+256, 1
		}
		out[i] = byte(v)
	}
	return out
}

func (c *chanEnd) add(key string, recordHash [32]byte) {
	if c.skip {
		c.skip = false
		return
	}
	term := crypto.Keccak256Hash(crypto.Keccak256([]byte(c.name)), crypto.Keccak256([]byte(key)), recordHash[:])
	c.acc = addWord(c.acc, term)
	c.last = term
	c.count++
}

// corrupt forges one term and loses one record, so that the counters stay equal and the accumulators differ.
func (c *chanEnd) corrupt() {
	forged := crypto.Keccak256Hash([]byte("forged"), c.acc[:])
	if c.count > 0 {
		c.acc = addWord(subWord(c.acc, c.last), forged)
		c.last = forged
		return
	}
	c.acc = addWord(c.acc, forged)
	c.count, c.skip = 1, true
}

func (c *chanEnd) end() contracts.ChannelEnd {
	role := "target"
	if c.source {
		role = "source"
	}
	return contracts.ChannelEnd{Channel: c.name, Role: role, Counter: c.count, Acc: c.acc}
}

// ends builds the channel ends of a contract in its table order; a name starting with '>' is a source.
func ends(names ...string) []*chanEnd {
	out := make([]*chanEnd, len(names))
	for i, n := range names {
		source := n[0] == '>'
		if source {
			n = n[1:]
		}
		out[i] = &chanEnd{name: n, source: source}
	}
	return out
}

// seqWin is lib/Chan.java SeqWin: the received-seq window of 256 of a superseding target; it governs counting only.
type seqWin struct {
	below uint64
	mask  [4]uint64
}

const winSize = 256

func (w *seqWin) first(seq uint64) bool {
	if seq < w.below {
		return false
	}
	if seq-w.below >= winSize {
		w.shift(seq - winSize + 1 - w.below)
	}
	o := seq - w.below
	if w.mask[o>>6]&(1<<(o&63)) != 0 {
		return false
	}
	w.mask[o>>6] |= 1 << (o & 63)
	return true
}

func (w *seqWin) shift(d uint64) {
	w.below += d
	words, b := 4, int(d&63)
	if d < winSize {
		words = int(d >> 6)
	}
	for j := 0; j < 4; j++ {
		var lo, hi uint64
		if k := j + words; k < 4 {
			lo = w.mask[k]
		}
		if k := j + words + 1; k < 4 {
			hi = w.mask[k]
		}
		if b == 0 {
			w.mask[j] = lo
		} else {
			w.mask[j] = lo>>b | hi<<(64-b)
		}
	}
}

func (w *seqWin) receipt(seq uint64, appliedNow, appliable bool) string {
	if seq < w.below {
		switch {
		case appliedNow:
			return "late"
		case appliable:
			return "none"
		}
		return "stale"
	}
	o := seq - w.below
	if o >= winSize || w.mask[o>>6]&(1<<(o&63)) == 0 {
		return "none"
	}
	if appliedNow {
		return "applied"
	}
	return "received"
}

// doneSet is lib/Cert.java Done: a watermark below which every id is done and a window of 256 above it.
// appliedRing is the record hashes of the last winSize applied records (getApplied of Token and Exchange): one slot an
// id mod winSize; which id a slot holds is read from the applied window.
type appliedRing [winSize][32]byte

func (a *appliedRing) keep(id uint64, h [32]byte) { a[id%winSize] = h }

func (a *appliedRing) read(d *doneSet, id uint64, n int) ([]contracts.AppliedHash, error) {
	if n < 1 || n > winSize {
		return nil, errListSize
	}
	out := make([]contracts.AppliedHash, n)
	for i := range out {
		if k := id + uint64(i); d.has(k) && !d.has(k+winSize) {
			out[i] = contracts.AppliedHash{Hash: a[k%winSize], Held: true}
		}
	}
	return out, nil
}

type doneSet struct {
	below uint64
	w     [4]uint64
}

func (d *doneSet) has(id uint64) bool {
	if id < d.below {
		return true
	}
	o := id - d.below
	return o < winSize && d.w[o>>6]&(1<<(o&63)) != 0
}

func (d *doneSet) add(id uint64) {
	if id < d.below {
		return
	}
	o := id - d.below
	if o >= winSize {
		throw("limit", "id beyond the window")
	}
	d.w[o>>6] |= 1 << (o & 63)
	k := 0
	for _, w := range d.w {
		n := bits.TrailingZeros64(^w)
		k += n
		if n < 64 {
			break
		}
	}
	for ; k >= 64; k -= 64 {
		d.w = [4]uint64{d.w[1], d.w[2], d.w[3], 0}
		d.below += 64
	}
	if k > 0 {
		for j := 0; j < 4; j++ {
			d.w[j] >>= k
			if j < 3 {
				d.w[j] |= d.w[j+1] << (64 - k)
			}
		}
		d.below += uint64(k)
	}
}

// flagTable is shared/Flags.java: the RelayerFlags a source contract raises.
type flagTable struct {
	source  cert.Target
	seq     uint64
	entries map[flagKey]*flagEntry
}

type flagKey struct {
	node   [32]byte
	reason uint8
}

type flagEntry struct {
	seq uint64
	on  bool
	at  int64
}

const (
	maxFlags  = 128
	flagOffMs = 30 * dayMs
)

func compareFlagKeys(a, b flagKey) int {
	if c := bytes.Compare(a.node[:], b.node[:]); c != 0 {
		return c
	}
	return int(a.reason) - int(b.reason)
}

func (f *flagTable) victim(now int64) (flagKey, bool) {
	var (
		v      flagKey
		found  bool
		oldest int64
	)
	keys := make([]flagKey, 0, len(f.entries))
	for k := range f.entries {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, compareFlagKeys)
	for _, k := range keys {
		e := f.entries[k]
		if !e.on && now-e.at > flagOffMs && (!found || e.at < oldest) {
			v, found, oldest = k, true, e.at
		}
	}
	return v, found
}

func (f *flagTable) room(node [32]byte, reason uint8, now int64) bool {
	if _, ok := f.entries[flagKey{node, reason}]; ok || len(f.entries) < maxFlags {
		return true
	}
	_, ok := f.victim(now)
	return ok
}

// set changes the flag and adds the record of the change to c; nothing when it already was so.
func (f *flagTable) set(c *chanEnd, bridge [32]byte, node [32]byte, reason uint8, on bool, now int64) {
	k := flagKey{node, reason}
	e := f.entries[k]
	if (e != nil && e.on) == on {
		return
	}
	if e == nil {
		if len(f.entries) >= maxFlags {
			v, ok := f.victim(now)
			if !ok {
				throw("limit", "flags full")
			}
			delete(f.entries, v)
		}
		if f.entries == nil {
			f.entries = map[flagKey]*flagEntry{}
		}
		e = &flagEntry{}
		f.entries[k] = e
	}
	f.seq++
	*e = flagEntry{seq: f.seq, on: on, at: now}
	fact := mustFact(cert.NewRelayerFlag(f.source, e.seq, node, reason, on, uint64(now)))
	c.add(fact.Key(), fact.StructHash(bridge))
}

func (f *flagTable) get(node [32]byte, reason uint8) contracts.Flag {
	e := f.entries[flagKey{node, reason}]
	if e == nil {
		return contracts.Flag{}
	}
	return contracts.Flag{Seq: e.seq, On: e.on, AtMs: e.at}
}
