package contracts

import (
	"context"
	"errors"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

var pauser = [32]byte{5}

// scanned is Token as a PauseWatch sees it: a history under flood strangers' rows, of which a scan gets answers pages
// before its time is up (no clock: the history says when).
type scanned struct {
	above, below []credits.ContractTx // newer and older than the flood, newest first
	flood        int
	answers      int // -1: all
	served       int // to the scan running
	up           context.CancelFunc
	now          int64
	state        PauseState
	reads        int
	watch        PauseWatch
	noClock      bool // the node does not say its time
}

func (w *scanned) ContractTxs(ctx context.Context, _ [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if w.served == w.answers {
		w.up()
	}
	w.served++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var out []credits.ContractTx
	a, f := int64(len(w.above)), int64(w.flood)
	for i := offset; i < offset+limit && i < a+f+int64(len(w.below)); i++ {
		switch {
		case i < a:
			out = append(out, w.above[i])
		case i < a+f:
			out = append(out, credits.ContractTx{ID: credits.TxID{Seq: 1_000_000, Index: int32(a + f - i)},
				Kind: credits.KindCall, Source: [32]byte{9}})
		default:
			out = append(out, w.below[i-a-f])
		}
	}
	return out, nil
}

func (w *scanned) pause() (PauseState, error) {
	return w.watch.State(context.Background(), PauseSource{History: w,
		Limit: func(ctx context.Context) (context.Context, context.CancelFunc) {
			ctx, w.up = context.WithCancel(ctx)
			w.served = 0
			return ctx, w.up
		},
		Members: func(context.Context) ([][32]byte, error) { return [][32]byte{pauser}, nil },
		Read:    func(context.Context) (PauseState, error) { w.reads++; return w.state, nil },
		Head:    func(context.Context) (int64, error) { return 1 << 62, nil },
		Now: func(context.Context) (int64, error) {
			if w.noClock {
				return 0, errors.New("no time")
			}
			return w.now, nil
		}})
}

func pauseRow(seq int64, state credits.TxState) credits.ContractTx {
	r := credits.ContractTx{ID: credits.TxID{Seq: seq}, Kind: credits.KindCall, Method: mPauseCall, Source: pauser,
		State: state}
	if state == credits.StateSuccess {
		r.StateTx = credits.TxID{Seq: seq + 1}
	}
	return r
}

func (w *scanned) want(t *testing.T, kind uint8) {
	t.Helper()
	if p, err := w.pause(); err != nil || p.Kind != kind {
		t.Fatal("kind", p.Kind, err)
	}
}

func TestAFloodCostsAReadAMinute(t *testing.T) {
	w := &scanned{flood: 1 << 30, answers: 2}
	for cycle := range 121 { // ten minutes, a cycle each 5 s
		w.now = int64(cycle) * 5_000
		w.flood += 1000 // it goes on: more new rows a cycle than a scan reads
		if cycle == 67 {
			w.above, w.state = []credits.ContractTx{pauseRow(1_000_001, credits.StateSuccess)}, PauseState{Kind: 1}
			before := w.reads
			w.want(t, 1)
			if w.reads != before+1 {
				t.Fatal("not read at once:", w.reads)
			}
			continue
		}
		w.want(t, w.state.Kind)
	}
	if w.reads > 12 || w.reads < 10 { // one a minute, and one for the pause
		t.Fatal(w.reads, "paid reads")
	}
}

func TestAPauseOpenAtACutScanIsSeen(t *testing.T) {
	anchor := credits.ContractTx{ID: credits.TxID{Seq: 10}, Kind: credits.KindCall, Source: [32]byte{9}}
	w := &scanned{below: []credits.ContractTx{anchor}, answers: -1}
	w.want(t, 0)
	// a pause without outcome yet, then a flood that the scan does not get through
	w.below = []credits.ContractTx{pauseRow(20, credits.StatePending), anchor}
	w.flood, w.answers, w.now = 100_000, 2, 5_000
	w.want(t, 0)
	// it landed: its state is at the head, the flood below it has been read through
	call := pauseRow(20, credits.StatePending)
	state := credits.ContractTx{ID: credits.TxID{Seq: 2_000_000}, Kind: credits.KindState, StartTx: call.ID,
		Success: true}
	w.above, w.flood, w.answers, w.now = []credits.ContractTx{state}, 300, -1, 10_000
	w.state = PauseState{Kind: 1}
	w.want(t, 1)
}

func TestNoPaidReadWithoutTheNewestPage(t *testing.T) {
	w := &scanned{} // nothing comes in time
	if _, err := w.pause(); err == nil || w.reads != 0 {
		t.Fatal("never read:", w.reads, err)
	}
	w.answers = -1
	w.want(t, 0)
	w.answers, w.now = 0, 3_600_000
	if _, err := w.pause(); err == nil || w.reads != 1 {
		t.Fatal(w.reads, err)
	}
}
