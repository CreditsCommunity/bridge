package contracts

import (
	"context"
	"errors"
	"fmt"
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

	firstBackoff = time.Minute // after a paid read that failed, doubling
	maxBackoff   = 15 * time.Minute
)

// ErrPauseBackoff is Pause while it waits to read again after a failed paid read; it wraps that failure. The pause
// state is not known.
var ErrPauseBackoff = errors.New("contracts: getPause not read again yet after a failed read")

// History is Token's call history; credits.Chain is one.
type History interface {
	ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error)
}

// PauseSource is what a PauseWatch reads of Token.
type PauseSource struct {
	Address [32]byte
	History History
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
	// mark: every row at or before it is dealt with; seen: the calls above it that already caused a read; held: the
	// calls without a sure outcome that keep the mark back
	mark    credits.TxID
	marked  bool
	seen    map[credits.TxID]bool
	held    map[credits.TxID]bool
	members map[[32]byte]bool // of the last reading
	// after failed paid reads
	failures  int
	retryAtMs int64
	failedFor map[credits.TxID]bool // the calls those reads were made for
	failure   error
}

// atOrBefore orders transaction ids.
func atOrBefore(a, b credits.TxID) bool { return a.Seq < b.Seq || a.Seq == b.Seq && a.Index <= b.Index }

// pauseScan is what one reading of the history found.
type pauseScan struct {
	triggers []credits.TxID        // successful pause and approveUnpause calls that have caused no read yet
	held     map[credits.TxID]bool // calls without a sure outcome
	oldest   *credits.TxID         // the oldest of them
	newest   credits.TxID
	any      bool
	overrun  bool
}

// scan reads the history from its newest row down to the mark.
func (w *PauseWatch) scan(ctx context.Context, src PauseSource, members map[[32]byte]bool) (pauseScan, error) {
	out := pauseScan{held: map[credits.TxID]bool{}, overrun: true}
	states := map[credits.TxID]bool{} // success of the calls whose state row was read
	for page := 0; page < maxHistoryPages; page++ {
		rows, err := src.History.ContractTxs(ctx, src.Address, int64(page)*pageTransactions, pageTransactions)
		if err != nil {
			return pauseScan{}, err
		}
		reached := false
		for _, row := range rows {
			if w.marked && atOrBefore(row.ID, w.mark) {
				reached = true
				break
			}
			if !out.any {
				out.newest, out.any = row.ID, true
			}
			if row.Kind == credits.KindState {
				states[row.StartTx] = row.Success
				continue
			}
			if row.Kind != credits.KindCall || row.Method != mPauseCall && row.Method != mApproveUnpause {
				continue
			}
			// the state row, newer than its call, is on the chain and wins over what the node holds in memory
			success, onChain := states[row.ID]
			if onChain {
				row.State, row.StateTx = credits.StateFailed, row.ID
				if success {
					row.State = credits.StateSuccess
				}
			}
			switch {
			case row.Succeeded():
				// only a member of the copy at the time of the call can succeed, whatever it is now
				if !w.seen[row.ID] {
					out.triggers = append(out.triggers, row.ID)
				}
			case !onChain && out.newest.Seq-row.ID.Seq <= giveUpBlocks &&
				(members[row.Source] || w.members[row.Source] || w.held[row.ID]):
				// pending, or failed in the node's memory only, which the state row may overturn
				id := row.ID
				out.held[id], out.oldest = true, &id
			}
		}
		// at start the state is read anyway: the rows recent enough to be still undecided are enough
		if reached || len(rows) < pageTransactions ||
			!w.marked && out.newest.Seq-rows[len(rows)-1].ID.Seq > giveUpBlocks {
			out.overrun = false
			break
		}
	}
	return out, nil
}

// State is the pause as last read, its full level ended by itself when its time has passed.
func (w *PauseWatch) State(ctx context.Context, src PauseSource) (PauseState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	wallets, err := src.Members(ctx)
	if err != nil {
		return PauseState{}, err
	}
	members := make(map[[32]byte]bool, len(wallets))
	for _, m := range wallets {
		members[m] = true
	}
	// The history is read before the state: a call landing in between is found at the next cycle.
	found, err := w.scan(ctx, src, members)
	if err != nil {
		return PauseState{}, err
	}
	now, err := src.Now(ctx)
	if err != nil {
		return PauseState{}, err
	}

	if w.state == nil || len(found.triggers) > 0 || found.overrun {
		if err := w.read(ctx, src, found.triggers, now); err != nil {
			return PauseState{}, err
		}
	}

	w.members, w.held = members, found.held
	if w.seen == nil {
		w.seen = map[credits.TxID]bool{}
	}
	for _, id := range found.triggers {
		w.seen[id] = true
	}
	switch {
	case found.oldest != nil:
		w.mark, w.marked = credits.TxID{Seq: found.oldest.Seq, Index: found.oldest.Index - 1}, true
	case found.any:
		w.mark, w.marked = found.newest, true
	}
	for id := range w.seen {
		if w.marked && atOrBefore(id, w.mark) {
			delete(w.seen, id)
		}
	}
	return w.state.at(now), nil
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
	p, err := src.Read(ctx)
	if err == nil {
		w.state, w.failures, w.failedFor, w.failure = &p, 0, nil, nil
		return nil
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
