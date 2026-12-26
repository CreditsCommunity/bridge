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
// exist. A record that differs from the one the contract still keeps or from the archived one is
// ErrRebuildMismatch: nothing is taken from that replay. A peer's differing copy is refused with an alarm. It waits for the replay (an operator's call);
// Step and Get go on meanwhile. The records are stored as not final until a Step finds them deep.
func (a *Archive) Rebuild(ctx context.Context, src Source, from, to uint64) ([]Record, error) {
	defer a.flush()
	a.mu.Lock()
	mark := a.mark()
	a.mu.Unlock()
	found, _, young, err := a.rebuild(ctx, src, from, to, nil)
	if err == nil {
		err = young // an operator gets the whole range or nothing
	}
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
	// hours is, of each record, the newest snapshot the state had when it was found; lastHour is that of the last
	// one. A contract takes its snapshots by its own clock, which no block time gives: only one that was not there
	// yet was surely taken after the record.
	hours    map[uint64]uint64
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

// confirms reports that a snapshot the contract confirms was taken after the record of id.
func (h *harvest) confirms(s ReplayState, id uint64) bool {
	hour, ok := s.Verified()
	return ok && hour > h.hours[id]
}

// read takes what the last transaction of s created.
func (h *harvest) read(ctx context.Context, s ReplayState) error {
	_, _, ok, seq := s.Applied()
	if !ok {
		return nil
	}
	var found []uint64
	add := func(r Record) {
		r.Source, r.Seq = h.src, seq
		h.got[r.ID], h.blocks[r.ID] = r, s.StateBlock()
		found = append(found, r.ID)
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
	if len(found) > 0 {
		hour, err := s.NewestSnapshot(ctx)
		if err != nil {
			return err
		}
		for _, id := range found {
			h.hours[id] = hour
		}
		h.lastHour = max(h.lastHour, hour)
	}
	return nil
}

// usableFor accepts a checkpoint taken before any record from id on existed.
func usableFor(src Source, from uint64) func(context.Context, ReplayState) (bool, error) {
	return func(ctx context.Context, s ReplayState) (bool, error) {
		switch src {
		case Burns, Credits, Debits:
			// not "the state shows no record from id on": that is also true once the contract has dropped them
			next, err := s.NextID(ctx, src)
			return next <= from, err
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

// rebuild reads the records from..to of src from a replay. A peer's differing copy is refused and the replayed record
// stands: the replay is confirmed by snapshots of this relayer's own node, so a peer proves nothing against it
// (spec 7.10, review G3 M-2). A record is returned only when the replay went on to a state the contract confirms
// after it; those that are not, or may still be made after where the replay stopped, are young, and youngErr says
// why: none of them holds back an older one. With no record to return it is the error. It does not need a.mu;
// progress, if not nil, follows the replay.
func (a *Archive) rebuild(ctx context.Context, src Source, from, to uint64,
	progress *atomic.Uint64) (out []replayedRecord, young map[uint64]bool, youngErr, err error) {
	if !replayed(src) {
		return nil, nil, nil, fmt.Errorf("archive: %s are not rebuilt", src)
	}
	if from > to || to > math.MaxInt64-1 || to-from >= maxRebuild {
		return nil, nil, nil, fmt.Errorf("archive: records %d to %d", from, to)
	}
	if a.replayer == nil || !a.has(src) {
		return nil, nil, nil, a.unreadable(src, from, to, fmt.Errorf("%w: no replayer for %s", ErrArchiveGap, src))
	}
	contract := a.o.Contracts[targets[src]]
	// the ids below from are not read, whether the replay starts from the deploy or from a checkpoint
	h := &harvest{src: src, from: from, to: to, next: from, got: map[uint64]Record{}, blocks: map[uint64][]byte{},
		hours: map[uint64]uint64{}}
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
		return nil, nil, nil, a.unreadable(src, from, to, err)
	}
	stopped := err
	defer s.Close()
	if h.err != nil {
		if errors.Is(h.err, ErrRebuildMismatch) {
			a.raise(AlarmRebuildMismatch, true, h.err.Error())
		}
		return nil, nil, nil, h.err
	}
	if err := a.crossCheck(ctx, h); err != nil {
		return nil, nil, nil, err
	}
	young = map[uint64]bool{}
	for id := from; id <= to; id++ {
		r, ok := h.got[id]
		switch {
		case ok && h.confirms(s, id):
			out = append(out, replayedRecord{r: r, block: h.blocks[id]})
		case unresolved: // it may be created by the transaction the replay stopped before
			young[id], youngErr = true, stopped
		case ok:
			young[id], youngErr = true, fmt.Errorf("%w: %s %d to %d", errNoSnapshot, src, id, to)
		case src == Orders: // a deposit id may have no order
		default:
			return nil, nil, nil, fmt.Errorf("%w: %s %d was never made", ErrNotFound, src, id)
		}
	}
	if len(out) == 0 && youngErr != nil {
		return nil, nil, nil, youngErr
	}
	return out, young, youngErr, nil
}

const (
	peerWait = 5 * time.Second
	// peersBudget bounds what a replay waits for the peers: their copies only raise an alarm.
	peersBudget = 15 * time.Second
)

// crossCheck compares what a replay gave with every other copy there is.
func (a *Archive) crossCheck(ctx context.Context, h *harvest) error {
	// the contract has at least as long a history as was replayed: it has made the newest record
	if (h.src == Burns || h.src == Credits || h.src == Debits) && h.next > h.from {
		// by its next id: it may have dropped the record itself since
		end, err := a.next(ctx, h.src)
		if err != nil {
			return err
		}
		if end < h.next {
			return a.mismatch(fmt.Sprintf("%s %d: the contract has not made it", h.src, h.next-1))
		}
	}
	down := map[string]bool{}
	peers, cancel := context.WithTimeout(ctx, peersBudget)
	defer cancel()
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
			a.raise(AlarmPeerRecord, false, fmt.Sprintf("%s %d: the copy of %s is refused", h.src, id, url))
			return false
		})
	}
	return nil
}
