package contracts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// getPause is a free getter (spec 9.30): one reading at start, then one after a pause or an approveUnpause call has
// succeeded. The adapter and the simulated Token follow Token's call history with the same PauseWatch.
//
// A plain read answers from the state the node holds, which can be older than the history it just gave. So an answer is
// believed only when it is no older than the last one believed and, for every pause call that asked for it, shows that
// call, or the node's last block was already past the call's outcome when it was asked for. An approveUnpause only makes
// the pause less strict, and members can send one in every block: an answer of its episode or a later one is believed,
// and while it may not include the approval it is read again, so that the episode's end is seen.

const (
	pageTransactions = 100
	maxHistoryPages  = 100  // past this a read is made instead of scanning further
	giveUpBlocks     = 1000 // a call without a sure outcome this long is passed (as publish.PostScan's posts)

	scanLimit = 2 * time.Second // of a PauseSource without a Limit
	// lateReadEvery is the pace of the reads made only because the history is not read in time
	lateReadEvery = time.Minute
	// backlogPages bounds what one call reads of the rows a read passed over
	backlogPages = 20

	firstBackoff = time.Minute // after a read that failed, doubling
	maxBackoff   = 15 * time.Minute
)

// ErrPauseNotShown is a reading that is not believed: it may be of a state older than what is known. The pause state is
// not known, and it is read again at the next call.
var ErrPauseNotShown = errors.New("contracts: getPause does not show yet what Token's history does")

// ErrPauseBackoff is Pause while it waits to read again after a failed read; it wraps that failure. The pause
// state is not known.
var ErrPauseBackoff = errors.New("contracts: getPause not read again yet after a failed read")

// History is Token's call history; credits.Chain is one.
type History = credits.History

// PauseSource is what a PauseWatch reads of Token.
// rolledBackBlocks is over how many blocks an answer older than the believed one must come again before it is believed.
// A node behind its own history catches up in less; one that still answers older no longer has the block of the believed
// answer. The blocks count from the first older answer, not from the believed one: a pause can have been read long ago,
// and one late answer must not end it.
// (A node that lacks a contract's state content may answer older for longer: accepted, as the contracts themselves
// refuse what a pause forbids.)
const rolledBackBlocks = 10

// RolledBackBlocks is rolledBackBlocks for those that wait as long (the read cache's two runs).
const RolledBackBlocks = rolledBackBlocks

type PauseSource struct {
	// Log takes the warning of a rolled-back reading; nil: slog.Default.
	Log     *slog.Logger
	Address [32]byte
	History History
	// Limit bounds the reading of the history before a read is made instead; nil: 2 s.
	Limit func(context.Context) (context.Context, context.CancelFunc)
	// Members are the node wallets of Token's copy.
	Members func(context.Context) ([][32]byte, error)
	// Read is getPause.
	Read func(context.Context) (PauseState, error)
	// Head is the sequence of the node's last block.
	Head func(context.Context) (int64, error)
	// Now is the time of the node's last block.
	Now func(context.Context) (int64, error)
}

// PauseWatch is the state of one reader of Token's pause. Its zero value is one that has read nothing.
type PauseWatch struct {
	mu    sync.Mutex
	state *PauseState
	// olderFrom is the node's last block at the first of the answers older than state that came since it was believed
	olderFrom *int64
	// pos is how far the history is dealt with; seen are the calls above it that already caused a read; held the calls
	// without a sure outcome at the last reading
	pos     credits.Position
	seen    map[credits.TxID]bool
	held    map[credits.TxID]bool
	members map[[32]byte]bool // of the last reading
	owed    bool              // a read was called for and has not succeeded
	// backlog, if set, is a second range: the pass of a scan cut by its time, from backFrom up to where pos went on
	// from after the read. Later calls finish it, so that the reads end with the flood.
	backlog  *credits.Scanner
	backFrom credits.Position
	// openBehind are the calls the second range found without an outcome: their state row, when it comes, is a new row
	openBehind map[credits.TxID]credits.ContractTx
	readMs     int64 // the node's time at the last read
	// after failed reads
	failures  int
	retryAtMs int64
	failedFor map[credits.TxID]bool // the calls those reads were made for
	failure   error
	// awaited are the pause calls that no believed reading is known to hold yet
	awaited map[credits.TxID]credits.ContractTx
	// approvals are, of each episode with an approveUnpause no reading is known to hold, the block of the last outcome
	approvals map[uint64]int64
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
			w.await(r)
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
	for _, r := range history.landed {
		if !w.seen[r.ID] {
			triggers = append(triggers, r.ID)
			w.await(r)
		}
		delete(w.openBehind, r.ID)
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
	if w.state == nil || len(triggers) > 0 || overrun || slow || w.owed || len(w.approvals) > 0 {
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
			if _, ok := w.openBehind[r.ID]; !ok {
				if w.openBehind == nil {
					w.openBehind = map[credits.TxID]credits.ContractTx{}
				}
				w.openBehind[r.ID], again = r, true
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
	of map[credits.TxID]credits.ContractTx
	// landed are those calls, with the place of their state row
	landed []credits.ContractTx
}

func (h *stateRows) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx,
	error) {
	rows, err := h.History.ContractTxs(ctx, contract, offset, limit)
	for _, r := range rows {
		c, open := h.of[r.StartTx]
		if r.Kind == credits.KindState && r.Success && open &&
			!slices.ContainsFunc(h.landed, func(x credits.ContractTx) bool { return x.ID == r.StartTx }) {
			c.StateTx = r.ID
			h.landed = append(h.landed, c)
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

func (w *PauseWatch) await(c credits.ContractTx) {
	if c.Method == mApproveUnpause {
		if w.approvals == nil {
			w.approvals = map[uint64]int64{}
		}
		n := episodeOf(c)
		w.approvals[n] = max(w.approvals[n], c.StateTx.Seq)
		return
	}
	if w.awaited == nil {
		w.awaited = map[credits.TxID]credits.ContractTx{}
	}
	w.awaited[c.ID] = c
}

// holds reports whether p, asked for when the node's last block was head, is of a state no older than what is known.
func (w *PauseWatch) holds(p PauseState, head int64) bool {
	if w.state != nil && older(p, *w.state) {
		if w.olderFrom == nil {
			w.olderFrom = &head
		}
		if head <= *w.olderFrom+rolledBackBlocks {
			return false
		}
	}
	for _, c := range w.awaited {
		if head <= c.StateTx.Seq && !shows(p, c) {
			return false
		}
	}
	for n, seq := range w.approvals {
		if head <= seq && p.Nonce < n {
			return false
		}
	}
	return true
}

// settle drops what the believed answer p, asked for at head, is known to hold: every pause call, and the approvals of
// the episodes that are over or whose last outcome is below head.
func (w *PauseWatch) settle(p PauseState, head int64) {
	w.awaited = nil
	for n, seq := range w.approvals {
		if head > seq || p.Nonce > n || p.Nonce == n && p.Kind == 0 {
			delete(w.approvals, n)
		}
	}
}

// episodeOf is the nonce an approveUnpause names, 0 if it cannot be read.
func episodeOf(c credits.ContractTx) uint64 {
	if len(c.Params) == 0 || c.Params[0] == nil || c.Params[0].VLong == nil {
		return 0
	}
	return uint64(*c.Params[0].VLong)
}

// older reports that a is of a state before that of b: episodes are numbered, an open one ends once, and its full level
// is only ever renewed to a later time.
func older(a, b PauseState) bool {
	switch {
	case a.Nonce != b.Nonce:
		return a.Nonce < b.Nonce
	case a.Kind == 0:
		return false
	case b.Kind == 0:
		return b.Nonce > 0
	}
	return a.FullUntilMs < b.FullUntilMs
}

// shows reports that p can only be of a state with the pause call c in it: a pauser is shown as the first or the second
// of an open episode. Nothing shows a further pauser, who succeeds without changing whom the answer names or its nonce.
func shows(p PauseState, c credits.ContractTx) bool {
	return c.Method == mPauseCall && p.Kind != 0 && (p.HasBy && p.By == c.Source || p.HasSecond && p.Second == c.Source)
}

// read makes the read, unless a failed one is being waited out: a call that no failed read was made for is news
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
	// before the read: the state read is then at least that of this block
	head, err := src.Head(ctx)
	if err != nil {
		return err
	}
	p, err := src.Read(ctx)
	if err == nil {
		w.failures, w.failedFor, w.failure = 0, nil, nil
		if !w.holds(p, head) {
			return ErrPauseNotShown
		}
		if w.state != nil && older(p, *w.state) {
			log := src.Log
			if log == nil {
				log = slog.Default()
			}
			log.Warn("pause: the node no longer has the state read before, a block was rolled back",
				"nonce", p.Nonce, "was", w.state.Nonce, "block", head, "olderFrom", *w.olderFrom)
		}
		w.state, w.olderFrom = &p, nil
		w.settle(p, head)
		return nil
	}
	if ctx.Err() != nil {
		return err // the caller gave up: that says nothing about the next read
	}
	// only a read the node answered, or may have, is waited for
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
