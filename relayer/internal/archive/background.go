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
	"strings"
	"sync/atomic"
	"time"
)

var (
	// ErrReplaying is a record a replay is reading: not a failure. Ask again later.
	ErrReplaying = errors.New("archive: the record is being replayed")
	// ErrUnverified is a replay whose records nothing confirms yet: no snapshot taken after them is known, or a
	// block was replaced while they waited. Not a mismatch: ask again later.
	ErrUnverified = errors.New("archive: the replayed records cannot be verified yet")
	// ErrClosed is a replay asked of a closed Archive.
	ErrClosed = errors.New("archive: closed")
)

// AlarmReplayFailed is a replay that ended with an error: its details name the cause, an executor that does not start
// among them.
const AlarmReplayFailed = "replay-failed"

// AlarmReplayLate is a source that has waited for a replay longer than the relay SLA.
const AlarmReplayLate = "replay-late"

const (
	relaySLA = time.Hour
	// blocksPerStep bounds the block hashes one Step reads; the other due records wait for the next ones.
	blocksPerStep = 32
	// retryWait is how long the outcome of a replay stands before the same records are replayed again.
	retryWait = time.Minute
)

// errNoSnapshot is an unverified replay that only a later snapshot can confirm.
var errNoSnapshot = fmt.Errorf("%w: no snapshot of an hour after theirs is known", ErrUnverified)

// AwaitsSnapshot reports that the last replay of src's records ended unconfirmed for want of a snapshot of a later
// hour: only a call of the contract in a later hour makes one.
func (a *Archive) AwaitsSnapshot(src Source) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	j := a.jobs[targets[src]]
	return j != nil && j.src == src && j.over && (errors.Is(j.err, errNoSnapshot) || errors.Is(j.youngErr, errNoSnapshot))
}

// stands says whether the outcome of j is still the answer. A replay nothing could confirm gives the same until a
// new snapshot exists, and a contract takes one at its first call of an hour.
func (a *Archive) stands(j *job, outcome error) bool {
	now := a.o.Now()
	if errors.Is(outcome, errNoSnapshot) {
		return now.Truncate(time.Hour).Equal(j.ended.Truncate(time.Hour))
	}
	return now.Sub(j.ended) < retryWait
}

// blockReadTimeout bounds each read of a block hash.
var blockReadTimeout = 2 * time.Second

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
	// ids are those of the orders found: of a range of orders, an id without one was never made
	ids map[uint64]bool
	// id is the one that was asked for; young are those of from..to not given yet, and youngErr why
	id       uint64
	young    map[uint64]bool
	youngErr error
	mark     mark // when it was started
}

type recordKey struct {
	src Source
	id  uint64
}

// replayedRecord is a record of a replay waiting for its depth, with the hash its state block had when the
// history was read and the watch's last uncertain block then.
type replayedRecord struct {
	r     Record
	block []byte
	mark  mark
}

// mark is the last uncertain block of the watch at some moment; unknown before the first Step.
type mark struct {
	seq   int64
	known bool
}

// mark is that of now; a.mu is held.
func (a *Archive) mark() mark {
	if a.depth == nil {
		return mark{}
	}
	return mark{a.depth.Uncertain(), true}
}

// uncertainSince reports an uncertain block seen after m was taken.
func (a *Archive) uncertainSince(m mark) bool {
	return m.known && a.depth != nil && a.depth.Uncertain() > m.seq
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
	if p := &a.parked; p.running {
		out = append(out, ReplayProgress{contractNames[targets[Parked]], Parked, p.done.Load(), p.since})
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
	if err := a.answered(j, src, id); err != nil {
		return err
	}
	j = &job{src: src, id: id, from: from, to: to, since: a.o.Now(), mark: a.mark()}
	a.jobs[t] = j
	if _, waiting := a.wanted[src]; !waiting {
		a.wanted[src] = j.since
	}
	a.preemptParked()
	a.wg.Add(1)
	go a.replay(j)
	return ErrReplaying
}

// answered is what a replay that is over says of id while that stands, nil when a new replay is wanted; a.mu is held.
func (a *Archive) answered(j *job, src Source, id uint64) error {
	if j == nil || !j.over || j.src != src || id < j.from || id > j.to {
		return nil
	}
	switch {
	case j.err != nil:
		if a.stands(j, j.err) {
			return j.err
		}
	case j.young[id]:
		if a.stands(j, j.youngErr) {
			return j.youngErr
		}
	case a.stands(j, nil) && (j.absent || src == Orders && !j.ids[id]):
		return ErrNotFound
	}
	return nil
}

func (a *Archive) replay(j *job) {
	defer a.wg.Done()
	found, young, youngErr, err := a.rebuild(a.ctx, j.src, j.from, j.to, &j.done)
	var hashes map[int64][]byte
	if err == nil {
		hashes, err = a.hashes(a.ctx, seqs(found))
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err == nil {
		err = a.keepReplayed(found, hashes, j.mark)
	}
	j.over, j.ended, j.err, j.absent = true, a.o.Now(), err, err == nil && len(found) == 0
	j.ids, j.young, j.youngErr = map[uint64]bool{}, young, youngErr
	for _, p := range found {
		j.ids[p.r.ID] = true
	}
	// a replay that fails says why in an alarm of its own: without one the records it was to give are only "not
	// there" for the steps that wait for them, and nothing names the cause (stress S3, limit L3: an executor that
	// did not start stopped every withdrawal behind 512, with "step failed" in the log)
	if err != nil && a.ctx.Err() == nil && !errors.Is(err, ErrUnverified) && !errors.Is(err, ErrReplaying) {
		what := "the replay failed"
		if errors.Is(err, ErrExecutor) || strings.Contains(err.Error(), "executor") {
			what = "the replay executor does not start or does not answer"
		}
		a.raise(AlarmReplayFailed, false, fmt.Sprintf("%s of %s, ids %d to %d: %s: %v; the records wait for it and it is "+
			"tried again", j.src, contractNames[targets[j.src]], j.from, j.to, what, err))
	}
	if err == nil && !young[j.id] {
		delete(a.wanted, j.src)
	}
}

func seqs(l []replayedRecord) []int64 {
	out := make([]int64, len(l))
	for i, p := range l {
		out[i] = p.r.Seq
	}
	return out
}

// hashes reads the hashes of the blocks now, each read bounded. A block that cannot be read is missing from the
// result and named in the error; the others are there all the same. The node is never asked with a.mu held.
func (a *Archive) hashes(ctx context.Context, blocks []int64) (map[int64][]byte, error) {
	out := map[int64][]byte{}
	var errs []error
	for _, seq := range blocks {
		if _, ok := out[seq]; ok {
			continue
		}
		if ctx.Err() != nil {
			return out, errors.Join(append(errs, ctx.Err())...)
		}
		read, cancel := context.WithTimeout(ctx, blockReadTimeout)
		b, err := a.o.Chain.Block(read, seq)
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("archive: block %d: %w", seq, err))
			continue
		}
		out[seq] = b.Hash
	}
	return out, errors.Join(errs...)
}

// due is state blocks of replayed records that e finds deep, at most blocksPerStep. They come in the map's
// random order, so blocks that cannot be read do not keep the others from their turn.
func (a *Archive) due(e Depth) (out []int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	taken := map[int64]bool{}
	for _, p := range a.pending {
		if len(out) == blocksPerStep {
			break
		}
		if !taken[p.r.Seq] && e.SafeToSign(p.r.Seq) {
			taken[p.r.Seq] = true
			out = append(out, p.r.Seq)
		}
	}
	return out
}

// keepReplayed stores records of a replay as not final, and remembers them until they are deep. None is kept
// when a block of one was replaced (hashes are those of now), or an uncertain block seen, since the replay
// began; a.mu is held.
func (a *Archive) keepReplayed(l []replayedRecord, hashes map[int64][]byte, m mark) error {
	for _, p := range l {
		if !bytes.Equal(hashes[p.r.Seq], p.block) || a.uncertainSince(m) {
			return fmt.Errorf("%w: %s %d: a block was replaced while it was replayed", ErrUnverified, p.r.Source, p.r.ID)
		}
	}
	if !m.known {
		m = a.mark()
	}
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
		p.mark = m
		a.pending[recordKey{p.r.Source, p.r.ID}] = p
	}
	return nil
}

// finalize makes the replayed records that are deep final. One whose block was replaced, or that has seen an
// uncertain block, is forgotten: a later Get replays it again. hashes are those read for this Step; a record
// whose block is not among them waits for the next. a.mu is held.
func (a *Archive) finalize(hashes map[int64][]byte) error {
	drop := func(k recordKey) {
		delete(a.pending, k)
		delete(a.jobs, targets[k.src]) // its outcome no longer stands
	}
	for k, p := range a.pending {
		if a.uncertainSince(p.mark) {
			drop(k)
			continue
		}
		if !p.mark.known {
			p.mark = a.mark()
			a.pending[k] = p
		}
		if !a.depth.SafeToSign(p.r.Seq) {
			continue
		}
		now, read := hashes[p.r.Seq]
		if !read {
			continue
		}
		if !bytes.Equal(now, p.block) {
			drop(k)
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
			details := fmt.Sprintf("%s: waiting for a replay of %s for %s", src, contractNames[targets[src]],
				waited.Round(time.Second))
			// the cause: which records, and what the last replay of them ended with
			if j := a.jobs[targets[src]]; j != nil && j.src == src {
				details += fmt.Sprintf("; records %d to %d have left the contract and are not archived", j.from, j.to)
				switch {
				case !j.over:
					details += "; a replay is running"
				case j.err != nil:
					details += "; the last replay ended with: " + j.err.Error()
				}
			}
			a.raise(AlarmReplayLate, false, details)
		}
	}
}
