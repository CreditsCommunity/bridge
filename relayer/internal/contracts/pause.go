package contracts

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// The pause of Token is a timed getter, so each reading is a paid call (plan Decision 31): one at start, then one only
// after a pause or an approveUnpause call has succeeded. The adapter and the simulated Token follow Token's call history
// with the same PauseWatch.

const (
	pageTransactions = 100
	maxHistoryPages  = 100  // past this a timed read is made instead of scanning further
	giveUpBlocks     = 1000 // a call without a sure outcome this long is passed (as publish.PostScan's posts)

	scanLimit = 2 * time.Second // of a PauseSource without a Limit
	// lateReadEvery is the pace of the paid reads made only because the history is not read in time
	lateReadEvery = time.Minute
	// backlogPages bounds what one call reads of the rows a paid read passed over
	backlogPages = 20

	firstBackoff = time.Minute // after a paid read that failed, doubling
	maxBackoff   = 15 * time.Minute
)

// ErrPauseBackoff is Pause while it waits to read again after a failed paid read; it wraps that failure. The pause
// state is not known.
var ErrPauseBackoff = errors.New("contracts: getPause not read again yet after a failed read")

// History is Token's call history; credits.Chain is one.
type History = credits.History

// PauseSource is what a PauseWatch reads of Token.
type PauseSource struct {
	Address [32]byte
	History History
	// Limit bounds the reading of the history before a paid read is made instead; nil: 2 s.
	Limit func(context.Context) (context.Context, context.CancelFunc)
	// Members are the node wallets of Token's copy.
	Members func(context.Context) ([][32]byte, error)
	// Read is the paid getPause.
	Read func(context.Context) (PauseState, error)
	// Now is the time of the node's last block.
	Now func(context.Context) (int64, error)
}

// PauseWatch is the state of one reader of Token's pause. Its zero value is one that has read nothing.
type PauseWatch struct {
	mu    sync.Mutex
	state *PauseState
	// pos is how far the history is dealt with; seen are the calls above it that already caused a read; held the calls
	// without a sure outcome at the last reading
	pos     credits.Position
	seen    map[credits.TxID]bool
	held    map[credits.TxID]bool
	members map[[32]byte]bool // of the last reading
	owed    bool              // a read was called for and has not succeeded
	// backlog, if set, is a second range: the pass of a scan cut by its time, from backFrom up to where pos went on
	// from after the paid read. Later calls finish it, so that the paid reads end with the flood.
	backlog  *credits.Scanner
	backFrom credits.Position
	// openBehind are the calls the second range found without an outcome: their state row, when it comes, is a new row
	openBehind map[credits.TxID]bool
	readMs     int64 // the node's time at the last paid read
	// after failed paid reads
	failures  int
	retryAtMs int64
	failedFor map[credits.TxID]bool // the calls those reads were made for
	failure   error
}

// State is the pause as last read, its full level ended by itself when its time has passed. A pause or unpause that
// succeeded is read for at once, on the node's word and at any depth. Each call reads the history from its newest row,
// and acts on what it found there even if an older page fails.
func (w *PauseWatch) State(ctx context.Context, src PauseSource) (PauseState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.look(ctx, src)
}

// Warm reads the pause if none has been read yet, ahead of the first question, which then pays nothing. A failure
// leaves the watch as it was: that question reads as it would have.
func (w *PauseWatch) Warm(ctx context.Context, src PauseSource) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state != nil {
		return nil
	}
	failures, retryAtMs, failedFor, failure, owed := w.failures, w.retryAtMs, maps.Clone(w.failedFor), w.failure, w.owed
	_, err := w.look(ctx, src)
	if err != nil {
		w.failures, w.retryAtMs, w.failedFor, w.failure, w.owed = failures, retryAtMs, failedFor, failure, owed
	}
	return err
}

// look is State, with the watch held.
func (w *PauseWatch) look(ctx context.Context, src PauseSource) (PauseState, error) {
	wallets, err := src.Members(ctx)
	if err != nil {
		return PauseState{}, err
	}
	members := make(map[[32]byte]bool, len(wallets))
	for _, m := range wallets {
		members[m] = true
	}
	// a fresh scanner each time: never a pass left over from a call that failed, the newest rows come first
	history := &stateRows{History: src.History, of: w.openBehind}
	scanner := credits.Scanner{History: history, Contract: src.Address, MaxPages: maxHistoryPages,
		GiveUp: giveUpBlocks, Recent: true}
	// only a member of the copy at the time of the call can succeed, whatever it is now
	scanner.Want = func(r credits.ContractTx) bool {
		return r.Kind == credits.KindCall && (r.Method == mPauseCall || r.Method == mApproveUnpause) &&
			(r.Succeeded() || members[r.Source] || w.members[r.Source] || w.held[r.ID])
	}
	// The history is read before the state: a call landing in between is found at the next cycle.
	bound := src.Limit
	if bound == nil {
		bound = func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, scanLimit)
		}
	}
	scanCtx, cancel := bound(ctx)
	found, scanErr := scanner.Scan(scanCtx, w.pos, math.MaxInt64)
	// cut off by its time with the newest rows in: what they call for is acted on, and the position stays. Without
	// them it is a failed read.
	late := scanErr != nil && scanCtx.Err() != nil && ctx.Err() == nil && found.Newest != (credits.TxID{})
	if late {
		scanErr = nil
	}
	cancel()
	var triggers []credits.TxID
	held := map[credits.TxID]bool{}
	trigger := func(r credits.ContractTx) {
		if r.Succeeded() && !w.seen[r.ID] {
			triggers = append(triggers, r.ID)
		}
	}
	for _, c := range append(found.Early, found.Calls...) {
		trigger(c.ContractTx)
	}
	for _, r := range found.Pending {
		trigger(r)
		held[r.ID] = true
	}
	behind, back := w.goBack(ctx, bound)
	for _, c := range append(behind.Early, behind.Calls...) {
		trigger(c.ContractTx)
	}
	for _, r := range behind.Pending {
		trigger(r)
	}
	for _, id := range history.landed {
		if !w.seen[id] {
			triggers = append(triggers, id)
		}
		delete(w.openBehind, id)
	}
	// its rows are not read again: the read is owed, whatever fails before it
	w.owed = w.owed || len(history.landed) > 0
	if scanErr != nil && len(triggers) == 0 && !w.owed {
		return PauseState{}, scanErr
	}
	now, err := src.Now(ctx)
	if err != nil {
		return PauseState{}, err
	}
	// a history too long to read through in one go is answered by a read
	overrun := !late && scanErr == nil && !found.Complete
	// A new pause or unpause is among the newest rows and is read for at once; the rest of a flood can wait. So the
	// state may be up to lateReadEvery old under a flood, by choice: refusing it then would let a cheap flood stop the
	// bridge, and the contracts themselves refuse what a pause forbids.
	slow := late && now-w.readMs >= lateReadEvery.Milliseconds()
	if w.state == nil || len(triggers) > 0 || overrun || slow || w.owed {
		w.owed = true
		if err := w.read(ctx, src, triggers, now); err != nil {
			return PauseState{}, err
		}
		w.owed = false
		// the read covers what the cut scan did not reach: the next one goes on from the newest row, and the rows
		// passed over are read on the side
		if late && w.backlog == nil {
			scanner.History, scanner.MaxPages, scanner.TrustNode, scanner.Resync = src.History, backlogPages, true, true
			w.backlog, w.backFrom = &scanner, w.pos
			w.pos = credits.Position{Last: found.Newest, Approximate: true}
		}
	}
	if back {
		// a call first found open here has the range read once more: its state row may be above what was read
		again := false
		for _, r := range behind.Pending {
			if !w.openBehind[r.ID] {
				if w.openBehind == nil {
					w.openBehind = map[credits.TxID]bool{}
				}
				w.openBehind[r.ID], again = true, true
			}
		}
		next := *w.backlog
		next.Reset()
		w.backlog = nil
		if again {
			w.backlog, w.backFrom = &next, below(behind.Pending[0].ID)
		}
	}
	if w.seen == nil {
		w.seen = map[credits.TxID]bool{}
	}
	for _, id := range triggers {
		w.seen[id] = true
	}
	if scanErr != nil || late {
		// the position stays; what was found open is still to be followed
		if w.held == nil {
			w.held = map[credits.TxID]bool{}
		}
		maps.Copy(w.held, held)
		for _, id := range triggers {
			w.seen[id] = true
		}
		return w.state.at(now), nil
	}
	w.members, w.held = members, held
	switch {
	case found.Complete:
		w.pos = found.Position
	case found.Newest == (credits.TxID{}): // nothing was read: the position stays
	default:
		// the read covers the rest
		if len(found.Pending) > 0 {
			w.pos = below(found.Pending[0].ID)
		} else {
			w.pos = credits.Position{Last: found.Newest, Approximate: true}
		}
	}
	for id := range w.seen {
		// while a second range is open its calls stay known
		if w.backlog == nil && (id.Seq < w.pos.Last.Seq || id.Seq == w.pos.Last.Seq && id.Index <= w.pos.Last.Index) {
			delete(w.seen, id)
		}
	}
	return w.state.at(now), nil
}

// stateRows notes, as a history is read, the calls of `of` whose state row says they succeeded.
type stateRows struct {
	History
	of     map[credits.TxID]bool
	landed []credits.TxID
}

func (h *stateRows) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx,
	error) {
	rows, err := h.History.ContractTxs(ctx, contract, offset, limit)
	for _, r := range rows {
		if r.Kind == credits.KindState && r.Success && h.of[r.StartTx] && !slices.Contains(h.landed, r.StartTx) {
			h.landed = append(h.landed, r.StartTx)
		}
	}
	return rows, err
}

// below is the position from which the call id is read again.
func below(id credits.TxID) credits.Position {
	return credits.Position{Last: credits.TxID{Seq: id.Seq - 1}, Approximate: true}
}

// goBack reads a further part of the second range; done when it is read through. A failure leaves it for later: it
// holds nothing back.
func (w *PauseWatch) goBack(ctx context.Context, bound func(context.Context) (context.Context,
	context.CancelFunc)) (found credits.Scan, done bool) {
	if w.backlog == nil {
		return credits.Scan{}, false
	}
	ctx, cancel := bound(ctx)
	defer cancel()
	found, _ = w.backlog.Scan(ctx, w.backFrom, math.MaxInt64)
	return found, found.Complete
}

// read makes the paid read, unless a failed one is being waited out: a call that no failed read was made for is news
// and is read for at once.
func (w *PauseWatch) read(ctx context.Context, src PauseSource, triggers []credits.TxID, now int64) error {
	news := false
	for _, id := range triggers {
		news = news || !w.failedFor[id]
	}
	if w.failures > 0 && !news && now < w.retryAtMs {
		return fmt.Errorf("%w (next at %d ms): %w", ErrPauseBackoff, w.retryAtMs, w.failure)
	}
	w.readMs = now
	p, err := src.Read(ctx)
	if err == nil {
		w.state, w.failures, w.failedFor, w.failure = &p, 0, nil, nil
		return nil
	}
	if ctx.Err() != nil {
		return err // the caller gave up: that says nothing about the next read
	}
	// only what may have cost a fee is waited for
	for _, paid := range []error{ErrRefused, ErrAnswer, credits.ErrGetterFailed, credits.ErrBadResponse,
		credits.ErrOutcomeUnknown} {
		if !errors.Is(err, paid) {
			continue
		}
		wait := maxBackoff
		if w.failures < 4 { // 1, 2, 4, 8 minutes, then 15
			wait = firstBackoff << w.failures
		}
		w.failures++
		w.retryAtMs, w.failure = now+wait.Milliseconds(), err
		if w.failedFor == nil {
			w.failedFor = map[credits.TxID]bool{}
		}
		for _, id := range triggers {
			w.failedFor[id] = true
		}
		break
	}
	return err
}
