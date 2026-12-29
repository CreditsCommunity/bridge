package archive

// The leaves of the parked buckets that Token no longer shows, for a relayer that was down at the parkings (spec 7.10
// "Parked lists"). They are read from a replay of Token, at the transactions that made the buckets: one pass for all
// that are wanted, their rows handed over as they are found. The pass needs no snapshot to confirm it: whoever takes
// rows checks them against the root Token holds.
//
// It is the replay that matters least. A replayer runs one at a time, and burns and credits wait for money: the pass
// does not start while another replay runs and stops as soon as one is asked for. Its outcome is its own, not that of
// Token's job.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync/atomic"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// parkedHeld bounds the buckets whose rows are read and not taken yet: a pass that reaches it stops.
const parkedHeld = 256

// parkedRead is the parked side of an Archive; a.mu is held, except for stop and done.
type parkedRead struct {
	want map[uint64]bool // the buckets asked for and not read yet
	rows map[uint64][]contracts.ParkedRow
	// gone are the buckets a whole history did not make, and when that was seen
	gone    map[uint64]time.Time
	running bool
	since   time.Time
	ended   time.Time
	err     error // of the last pass
	stop    atomic.Bool
	done    atomic.Uint64 // transactions of the history processed
	// kept is where the last pass stopped: the next one goes on from it, so that interruptions cannot hold it back
	kept *checkpoint
}

// ParkedRows gives the 256 leaves that the buckets asked for had when they were made, those that are read. buckets are
// all the caller still misses. It never waits: ErrReplaying while others are still to come, ErrNotFound when the
// history makes none of them.
func (a *Archive) ParkedRows(_ context.Context, buckets []uint64) (map[uint64][]contracts.ParkedRow, error) {
	defer a.flush()
	a.mu.Lock()
	defer a.mu.Unlock()
	p := &a.parked
	out, want, held := map[uint64][]contracts.ParkedRow{}, map[uint64]bool{}, map[uint64][]contracts.ParkedRow{}
	absent := false
	for _, b := range buckets {
		if b >= math.MaxInt64 {
			return nil, fmt.Errorf("archive: bucket %d", b)
		}
		switch rows, read := p.rows[b]; {
		case read:
			out[b] = rows
		case !p.gone[b].IsZero() && a.o.Now().Sub(p.gone[b]) < retryWait:
			absent = true
		default:
			want[b] = true
		}
	}
	// what was read and is no longer asked for is dropped: another gave it
	p.rows, p.want = held, want
	switch {
	case len(want) == 0 && len(out) == 0 && absent:
		return out, ErrNotFound
	case len(want) == 0:
		return out, nil
	case p.running:
		return out, ErrReplaying
	case p.err != nil && a.o.Now().Sub(p.ended) < retryWait:
		return out, p.err
	case a.replayer == nil || !a.has(Parked):
		return out, fmt.Errorf("%w: no replayer for %s", ErrArchiveGap, Parked)
	case a.closed:
		return out, ErrClosed
	}
	for _, j := range a.jobs {
		if !j.over {
			return out, ErrReplaying // theirs first
		}
	}
	p.running, p.since, p.err = true, a.o.Now(), nil
	p.stop.Store(false)
	p.done.Store(0)
	lowest := uint64(math.MaxUint64)
	for b := range want {
		lowest = min(lowest, b)
	}
	a.wg.Add(1)
	go a.replayParked(lowest)
	return out, ErrReplaying
}

// preemptParked stops a running parked pass: a replay that money waits for is wanted. a.mu is held.
func (a *Archive) preemptParked() {
	if a.parked.running {
		a.parked.stop.Store(true)
	}
}

func (a *Archive) replayParked(lowest uint64) {
	defer a.wg.Done()
	made, whole, err := a.readParked(a.ctx, lowest)
	a.mu.Lock()
	defer a.mu.Unlock()
	p := &a.parked
	p.running, p.ended, p.err = false, a.o.Now(), err
	if whole {
		// those below were passed before they were asked for: the next pass reads them
		for b := range p.want {
			if b >= made {
				if p.gone == nil {
					p.gone = map[uint64]time.Time{}
				}
				p.gone[b] = p.ended
				delete(p.want, b)
			}
		}
	}
	if err != nil && a.ctx.Err() == nil {
		a.raise(AlarmReplayFailed, false, fmt.Sprintf("parked buckets of token from %d: %v; their lists wait for it "+
			"and it is tried again", lowest, err))
	}
}

// readParked replays Token from before bucket lowest was made and keeps the rows of the wanted buckets as it passes
// their making. whole: it reached the end of the history, having seen made buckets.
func (a *Archive) readParked(ctx context.Context, lowest uint64) (made uint64, whole bool, err error) {
	p := &a.parked
	var failed error
	var seen uint64
	a.mu.Lock()
	kept := p.kept
	a.mu.Unlock()
	// of keeps the rows of the buckets this transaction made and reports that nothing more is wanted
	of := func(s ReplayState) bool {
		if _, _, ok, _ := s.Applied(); !ok {
			return false
		}
		info, err := s.ParkedInfo(ctx)
		if err != nil {
			failed = err
			return true
		}
		if info.Buckets <= seen {
			return false
		}
		seen = info.Buckets
		a.mu.Lock()
		var due []uint64
		for b := range p.want {
			if b < info.Buckets {
				due = append(due, b)
			}
		}
		a.mu.Unlock()
		slices.Sort(due)
		for _, b := range due {
			l, _, err := s.Parked(ctx, b)
			if err != nil {
				failed = err
				return true
			}
			a.mu.Lock()
			if l.Rows != nil && p.want[b] {
				p.rows[b] = l.Rows
				delete(p.want, b)
			}
			a.mu.Unlock()
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		for b := range p.want {
			if b >= info.Buckets && len(p.rows) < parkedHeld {
				return false // still to come
			}
		}
		return true
	}
	s, err := a.replayer.Replay(ctx, a.o.Contracts[targets[Parked]], func(s ReplayState) bool {
		p.done.Store(s.Transactions())
		// the rows of this transaction are taken first: a pass that goes on from here does not see it again
		done := of(s)
		return done || p.stop.Load()
	}, From(func(ctx context.Context, s ReplayState) (bool, error) {
		info, err := s.ParkedInfo(ctx)
		return info.Buckets <= lowest, err
	}), keptAt(kept))
	if err != nil && !errors.Is(err, ErrUnresolved) {
		return 0, false, err
	}
	defer s.Close()
	a.mu.Lock()
	p.kept = nil
	if s.Stopped() {
		p.kept = stoppedAt(s)
	}
	a.mu.Unlock()
	switch {
	case failed != nil:
		return 0, false, failed
	case err != nil || s.Stopped():
		return 0, false, err // unresolved: what is missing may be made by the transaction it stopped before
	}
	info, err := s.ParkedInfo(ctx)
	return info.Buckets, err == nil, err
}
