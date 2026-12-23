package contracts

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

var pauser = [32]byte{5}

// scanned is Token as a PauseWatch sees it: a history that takes delay a page, under flood strangers' rows.
type scanned struct {
	above, below []credits.ContractTx // newer and older than the flood, newest first
	flood        int
	delay        time.Duration
	now          int64
	state        PauseState
	reads        int
	watch        PauseWatch
}

func (w *scanned) ContractTxs(ctx context.Context, _ [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	select {
	case <-time.After(w.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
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
	return w.watch.State(context.Background(), PauseSource{History: w, ScanLimit: 50 * time.Millisecond,
		Members: func(context.Context) ([][32]byte, error) { return [][32]byte{pauser}, nil },
		Read:    func(context.Context) (PauseState, error) { w.reads++; return w.state, nil },
		Now:     func(context.Context) (int64, error) { return w.now, nil }})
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
	w := &scanned{flood: 1 << 30, delay: 20 * time.Millisecond}
	for cycle := range 121 { // ten minutes, a cycle each 5 s
		w.now = int64(cycle) * 5_000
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
	w := &scanned{below: []credits.ContractTx{anchor}}
	w.want(t, 0)
	// a pause without outcome yet, then a flood that the scan does not get through
	w.below = []credits.ContractTx{pauseRow(20, credits.StatePending), anchor}
	w.flood, w.delay, w.now = 100_000, 20*time.Millisecond, 5_000
	w.want(t, 0)
	// it landed: its state is at the head, the flood below it has been read through
	call := pauseRow(20, credits.StatePending)
	state := credits.ContractTx{ID: credits.TxID{Seq: 2_000_000}, Kind: credits.KindState, StartTx: call.ID,
		Success: true}
	w.above, w.flood, w.delay, w.now = []credits.ContractTx{state}, 300, 0, 10_000
	w.state = PauseState{Kind: 1}
	w.want(t, 1)
}

func TestNoPaidReadWithoutTheNewestPage(t *testing.T) {
	w := &scanned{delay: 200 * time.Millisecond}
	if _, err := w.pause(); err == nil || w.reads != 0 {
		t.Fatal("never read:", w.reads, err)
	}
	w.delay = 0
	w.want(t, 0)
	w.delay, w.now = 200*time.Millisecond, 3_600_000
	if _, err := w.pause(); err == nil || w.reads != 1 {
		t.Fatal(w.reads, err)
	}
}
