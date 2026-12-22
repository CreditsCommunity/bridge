package archive

// Rebuild (plan Task 20, C1): the records of a source, read from a replay of its contract's history and
// cross-checked with what the contract, the store and the peers hold.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync/atomic"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// the most records one rebuild reads
const maxRebuild = 100_000

// Rebuild replays the contract of src and returns its records with the ids from..to; of the orders, those that
// exist. A record that differs from the one the contract still keeps, from the archived one or from a peer's
// copy is ErrRebuildMismatch: nothing is taken from that replay. It waits for the replay (an operator's call);
// Step and Get go on meanwhile. The records are stored as not final until a Step finds them deep.
func (a *Archive) Rebuild(ctx context.Context, src Source, from, to uint64) ([]Record, error) {
	defer a.flush()
	a.mu.Lock()
	mark := a.mark()
	a.mu.Unlock()
	found, err := a.rebuild(ctx, src, from, to, true, nil)
	if err != nil {
		return nil, err
	}
	hashes, err := a.hashes(ctx, seqs(found))
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.keepReplayed(found, hashes, mark); err != nil {
		return nil, err
	}
	var out []Record
	for _, p := range found {
		out = append(out, p.r)
	}
	return out, nil
}

// harvest collects the records a replay creates, in the order of the ids.
type harvest struct {
	src      Source
	from, to uint64
	next     uint64 // of a source with sequential ids
	got      map[uint64]Record
	blocks   map[uint64][]byte // the hash of each record's state block
	// lastHour is the newest snapshot the state had when the last record was found. A contract takes its
	// snapshots by its own clock, which no block time gives: only one that was not there yet was surely taken
	// after the record.
	lastHour uint64
	err      error
}

// full reports that every record asked for has been read. Deposit ids get their orders in any order: all of
// them are needed.
func (h *harvest) full() bool {
	if h.src == Orders {
		return uint64(len(h.got)) == h.to-h.from+1
	}
	return h.next > h.to
}

// confirmed reports that the replay has gone past the records to a state the contract confirms.
func (h *harvest) confirmed(s ReplayState) bool {
	hour, ok := s.Verified()
	return ok && hour > h.lastHour
}

// read takes what the last transaction of s created.
func (h *harvest) read(ctx context.Context, s ReplayState) error {
	_, _, ok, seq := s.Applied()
	if !ok {
		return nil
	}
	found := false
	add := func(r Record) {
		r.Source, r.Seq = h.src, seq
		h.got[r.ID], h.blocks[r.ID] = r, s.StateBlock()
		found = true
	}
	// ids are given one by one, so a first id above next is a record that was dropped before it was read
	take := func(id uint64, r Record) error {
		if h.full() {
			return nil // what lies above to is not asked for
		}
		if id != h.next {
			return fmt.Errorf("%w: the replay gives record %d where %d belongs", ErrRebuildMismatch, id, h.next)
		}
		r.ID = id
		add(r)
		h.next++
		return nil
	}
	for more := !h.full(); more; {
		more = false
		var n int
		switch h.src {
		case Burns:
			l, err := s.Burns(ctx, h.next, txPage)
			if err != nil {
				return err
			}
			n = len(l)
			for _, v := range l {
				if err := take(v.ID, Record{Burn: &v}); err != nil {
					return err
				}
			}
		case Credits:
			l, err := s.Credits(ctx, h.next, txPage)
			if err != nil {
				return err
			}
			n = len(l)
			for _, v := range l {
				v.Residual = 0
				if err := take(v.ID, Record{Credit: &v}); err != nil {
					return err
				}
			}
		case Debits:
			l, err := s.Debits(ctx, h.next, txPage)
			if err != nil {
				return err
			}
			n = len(l)
			for _, v := range l {
				if err := take(v.ID, Record{Debit: &v}); err != nil {
					return err
				}
			}
		case FalseClaims:
			v, found, err := s.FalseClaim(ctx, h.next)
			if err != nil {
				return err
			}
			if found {
				n = txPage
				if err := take(v.FalseID, Record{FalseClaim: &v}); err != nil {
					return err
				}
			}
		case Orders:
			// sparse and out of order: look for every id still missing, a window of 100 at a time
			for id := h.from; id <= h.to; id++ {
				if _, ok := h.got[id]; ok {
					continue
				}
				l, err := s.Orders(ctx, id, txPage)
				if err != nil {
					return err
				}
				for _, v := range l {
					if _, ok := h.got[v.DepositID]; !ok && v.DepositID >= h.from && v.DepositID <= h.to {
						add(Record{ID: v.DepositID, Order: &v})
					}
				}
				id += txPage - 1
			}
		}
		more = n == txPage && !h.full()
	}
	if found {
		hour, err := s.NewestSnapshot(ctx)
		if err != nil {
			return err
		}
		h.lastHour = max(h.lastHour, hour)
	}
	return nil
}

// usableFor accepts a checkpoint taken before any record from id on existed.
func usableFor(src Source, from uint64) func(context.Context, ReplayState) (bool, error) {
	return func(ctx context.Context, s ReplayState) (bool, error) {
		switch src {
		case Burns:
			l, err := s.Burns(ctx, from, 1)
			return len(l) == 0, err
		case Credits:
			l, err := s.Credits(ctx, from, 1)
			return len(l) == 0, err
		case Debits:
			l, err := s.Debits(ctx, from, 1)
			return len(l) == 0, err
		case Orders:
			next, err := s.NextOrderID(ctx)
			return next <= from, err
		}
		return from == 0, nil // false claims are few: from the deploy
	}
}

func (a *Archive) unreadable(src Source, from, to uint64, err error) error {
	if errors.Is(err, ErrArchiveGap) {
		a.raise(AlarmArchiveGap, true, fmt.Sprintf("%s %d to %d: %v", src, from, to, err))
	}
	return err
}

// rebuild reads the records from..to of src from a replay. With strict, a peer's differing copy is a mismatch;
// else it is refused and the replayed record stands. Records are returned only when the replay went on to a
// state the contract confirms. It does not need a.mu; progress, if not nil, follows the replay.
func (a *Archive) rebuild(ctx context.Context, src Source, from, to uint64, strict bool,
	progress *atomic.Uint64) ([]replayedRecord, error) {
	if !replayed(src) {
		return nil, fmt.Errorf("archive: %s are not rebuilt", src)
	}
	if from > to || to > math.MaxInt64-1 || to-from >= maxRebuild {
		return nil, fmt.Errorf("archive: records %d to %d", from, to)
	}
	if a.replayer == nil || !a.has(src) {
		return nil, a.unreadable(src, from, to, fmt.Errorf("%w: no replayer for %s", ErrArchiveGap, src))
	}
	contract := a.o.Contracts[targets[src]]
	// the ids below from are not read, whether the replay starts from the deploy or from a checkpoint
	h := &harvest{src: src, from: from, to: to, next: from, got: map[uint64]Record{}, blocks: map[uint64][]byte{}}
	s, err := a.replayer.Replay(ctx, contract, func(s ReplayState) bool {
		if progress != nil {
			progress.Store(s.Transactions())
		}
		h.err = h.read(ctx, s)
		// past the last record wanted nothing is collected: the replay goes on until a snapshot confirms it
		return h.err != nil || h.full() && h.confirmed(s)
	}, From(usableFor(src, from)))
	unresolved := errors.Is(err, ErrUnresolved)
	if err != nil && !unresolved {
		return nil, a.unreadable(src, from, to, err)
	}
	defer s.Close()
	if h.err != nil {
		if errors.Is(h.err, ErrRebuildMismatch) {
			a.raise(AlarmRebuildMismatch, true, h.err.Error())
		}
		return nil, h.err
	}
	if err := a.crossCheck(ctx, h, strict); err != nil {
		return nil, err
	}
	if len(h.got) > 0 && !h.confirmed(s) {
		if unresolved {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s %d to %d: no snapshot of an hour after theirs is known", ErrUnverified, src,
			from, to)
	}
	var out []replayedRecord
	for id := from; id <= to; id++ {
		r, ok := h.got[id]
		if !ok {
			switch {
			case unresolved: // it may be created by the transaction the replay stopped before
				return nil, err
			case src == Orders: // a deposit id may have no order
				continue
			}
			return nil, fmt.Errorf("%w: %s %d was never made", ErrNotFound, src, id)
		}
		out = append(out, replayedRecord{r: r, block: h.blocks[id]})
	}
	return out, nil
}

const (
	peerWait = 5 * time.Second
	// peersBudget bounds what a record taken from the history waits for the peers: their copies only raise an alarm
	// then. Rebuild, where a differing copy is a mismatch, has none, but waits for a silent peer once.
	peersBudget = 15 * time.Second
)

// crossCheck compares what a replay gave with every other copy there is.
func (a *Archive) crossCheck(ctx context.Context, h *harvest, strict bool) error {
	// the contract has at least as long a history as was replayed: it has made the newest record
	if (h.src == Burns || h.src == Credits || h.src == Debits) && h.next > h.from {
		l, err := a.live(ctx, h.src, h.next-1)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return a.mismatch(fmt.Sprintf("%s %d: the contract has not made it", h.src, h.next-1))
		}
	}
	peers, down := ctx, map[string]bool{}
	if !strict {
		var cancel context.CancelFunc
		peers, cancel = context.WithTimeout(ctx, peersBudget)
		defer cancel()
	}
	for id, r := range h.got {
		// before any copy of it is looked at
		if id < h.from || id > h.to {
			continue
		}
		leaf, err := r.Leaf(a.o.Bridge)
		if err != nil {
			return err
		}
		differs := func(other Record) (bool, error) {
			got, err := other.Leaf(a.o.Bridge)
			return got != leaf, err
		}
		live, ok, err := a.one(ctx, h.src, id)
		if err != nil {
			return err
		}
		if ok {
			if d, err := differs(live); err != nil {
				return err
			} else if d {
				return a.mismatch(fmt.Sprintf("%s %d: not the record the contract keeps", h.src, id))
			}
		}
		old, ok, err := a.stored(h.src, id)
		if err != nil {
			return err
		}
		if ok && old.Final {
			if d, err := differs(old); err != nil {
				return err
			} else if d {
				return a.mismatch(fmt.Sprintf("%s %d: not the archived record", h.src, id))
			}
		}
		var found error
		publish.Ask(peers, a.o.PeerURLs(), down, peerWait, func(ctx context.Context, url string) (publish.ArchiveFile, error) {
			return a.peers.Archive(ctx, url, string(h.src), id)
		}, func(url string, f publish.ArchiveFile) bool {
			peer, err := decode(h.src, id, f.Record)
			d := true
			if err == nil {
				d, err = differs(peer)
			}
			if err == nil && !d {
				return false
			}
			if strict {
				found = a.mismatch(fmt.Sprintf("%s %d: a peer serves another record", h.src, id))
				return true
			}
			a.raise(AlarmPeerRecord, false, fmt.Sprintf("%s %d: the copy of %s is refused", h.src, id, url))
			return false
		})
		if found != nil {
			return found
		}
	}
	return nil
}
