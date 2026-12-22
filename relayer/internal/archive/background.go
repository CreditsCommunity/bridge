package archive

// Replays run beside the relayer's cycle (a replay takes up to an hour): Get and Step start one and go on, and
// later calls find its records. A replayed record is stored as not final; the Step that finds its block deep,
// and still the same block, makes it final.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"
)

var (
	// ErrReplaying is a record a replay is reading: not a failure. Ask again later.
	ErrReplaying = errors.New("archive: the record is being replayed")
	// ErrClosed is a replay asked of a closed Archive.
	ErrClosed = errors.New("archive: closed")
)

// AlarmReplayLate is a source that has waited for a replay longer than the relay SLA.
const AlarmReplayLate = "replay-late"

const (
	relaySLA = time.Hour
	// retryWait is how long the outcome of a replay stands before the same records are replayed again.
	retryWait = time.Minute
)

// job is the latest replay of a contract.
type job struct {
	src      Source
	from, to uint64
	since    time.Time
	done     atomic.Uint64 // transactions of the history processed
	over     bool
	ended    time.Time
	err      error
	absent   bool // no record in from..to: a deposit id without an order
}

type recordKey struct {
	src Source
	id  uint64
}

// replayedRecord is a record of a replay waiting for its depth, with the hash of its block.
type replayedRecord struct {
	r     Record
	block []byte
}

type alarm struct {
	name     string
	critical bool
	details  string
}

// ReplayProgress is a running replay, for status.json.
type ReplayProgress struct {
	Contract     string    `json:"contract"`
	Source       Source    `json:"source"`
	Transactions uint64    `json:"transactions"` // of the contract's history
	Since        time.Time `json:"since"`
}

// Progress is the replays that are running.
func (a *Archive) Progress() []ReplayProgress {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []ReplayProgress
	for t, j := range a.jobs {
		if !j.over {
			out = append(out, ReplayProgress{contractNames[t], j.src, j.done.Load(), j.since})
		}
	}
	slices.SortFunc(out, func(x, y ReplayProgress) int { return x.Since.Compare(y.Since) })
	return out
}

// Close stops the running replays and waits for them.
func (a *Archive) Close() {
	a.mu.Lock()
	a.closed = true
	a.stop()
	a.mu.Unlock()
	a.wg.Wait()
}

// raise keeps an alarm for the next flush: replays run on their own, and Options.Alarm is only ever called by
// the goroutine that calls the Archive.
func (a *Archive) raise(name string, critical bool, details string) {
	a.alarmMu.Lock()
	defer a.alarmMu.Unlock()
	a.alarms = append(a.alarms, alarm{name, critical, details})
}

func (a *Archive) flush() {
	a.alarmMu.Lock()
	l := a.alarms
	a.alarms = nil
	a.alarmMu.Unlock()
	for _, x := range l {
		a.o.Alarm(x.name, x.critical, x.details)
	}
}

// request wants the record id of src, and those around it from..to, from a replay; a.mu is held. It never
// waits: it answers ErrReplaying, or what a replay of id found lately.
func (a *Archive) request(src Source, id, from, to uint64) error {
	// without a replayer there is nothing to wait for
	if a.replayer == nil || !a.has(src) {
		return a.unreadable(src, from, to, fmt.Errorf("%w: no replayer for %s", ErrArchiveGap, src))
	}
	if a.closed {
		return ErrClosed
	}
	t := targets[src]
	j := a.jobs[t]
	if j != nil && !j.over {
		return ErrReplaying // one replay of a contract at a time
	}
	if j != nil && j.src == src && j.from <= id && id <= j.to && a.o.Now().Sub(j.ended) < retryWait {
		switch {
		case j.err != nil:
			return j.err
		case j.absent:
			return ErrNotFound
		}
	}
	j = &job{src: src, from: from, to: to, since: a.o.Now()}
	a.jobs[t] = j
	if _, waiting := a.wanted[src]; !waiting {
		a.wanted[src] = j.since
	}
	a.wg.Add(1)
	go a.replay(j)
	return ErrReplaying
}

func (a *Archive) replay(j *job) {
	defer a.wg.Done()
	l, err := a.rebuild(a.ctx, j.src, j.from, j.to, false, &j.done)
	var found []replayedRecord
	if err == nil {
		found, err = a.blocks(a.ctx, l)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err == nil {
		err = a.keepReplayed(found)
	}
	j.over, j.ended, j.err, j.absent = true, a.o.Now(), err, err == nil && len(l) == 0
	if err == nil {
		delete(a.wanted, j.src)
	}
}

// blocks gives each record the hash of its block.
func (a *Archive) blocks(ctx context.Context, l []Record) ([]replayedRecord, error) {
	out := make([]replayedRecord, len(l))
	hashes := map[int64][]byte{}
	for i, r := range l {
		h, ok := hashes[r.Seq]
		if !ok {
			b, err := a.o.Chain.Block(ctx, r.Seq)
			if err != nil {
				return nil, fmt.Errorf("archive: block %d: %w", r.Seq, err)
			}
			h, hashes[r.Seq] = b.Hash, b.Hash
		}
		out[i] = replayedRecord{r, h}
	}
	return out, nil
}

// keepReplayed stores records of a replay as not final, and remembers them until they are deep; a.mu is held.
func (a *Archive) keepReplayed(l []replayedRecord) error {
	for _, p := range l {
		old, ok, err := a.stored(p.r.Source, p.r.ID)
		if err != nil {
			return err
		}
		if ok && old.Final {
			// the replay compared them, but Step may have written since
			was, err1 := old.Leaf(a.o.Bridge)
			now, err2 := p.r.Leaf(a.o.Bridge)
			if err := errors.Join(err1, err2); err != nil {
				return err
			}
			if was != now {
				return a.mismatch(fmt.Sprintf("%s %d: not the archived record", p.r.Source, p.r.ID))
			}
			continue
		}
		if err := a.keep(p.r, false); err != nil {
			return err
		}
		a.pending[recordKey{p.r.Source, p.r.ID}] = p
	}
	return nil
}

// finalize makes the replayed records that are deep final; one whose block was replaced is forgotten, and a
// later Get replays it again. a.mu is held.
func (a *Archive) finalize(ctx context.Context) error {
	hashes := map[int64][]byte{}
	for k, p := range a.pending {
		if !a.depth.SafeToSign(p.r.Seq) {
			continue
		}
		h, ok := hashes[p.r.Seq]
		if !ok {
			b, err := a.o.Chain.Block(ctx, p.r.Seq)
			if err != nil {
				return fmt.Errorf("archive: block %d: %w", p.r.Seq, err)
			}
			h, hashes[p.r.Seq] = b.Hash, b.Hash
		}
		if !bytes.Equal(h, p.block) {
			delete(a.pending, k)
			delete(a.jobs, targets[k.src]) // its outcome no longer stands
			continue
		}
		_, _, final, _, err := a.st.Record(storeName(k.src), k.id)
		if err != nil {
			return err
		}
		if !final { // else Step read it from its contract and made it final
			if err := a.keep(p.r, true); err != nil {
				return err
			}
		}
		delete(a.pending, k)
	}
	return nil
}

// late raises the alarm of the sources that have waited for a replay beyond the relay SLA; a.mu is held.
func (a *Archive) late() {
	for src, since := range a.wanted {
		if waited := a.o.Now().Sub(since); waited > a.o.SLA {
			a.raise(AlarmReplayLate, false, fmt.Sprintf("%s: waiting for a replay of %s for %s", src,
				contractNames[targets[src]], waited.Round(time.Second)))
		}
	}
}
