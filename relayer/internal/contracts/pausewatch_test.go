package contracts

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// watched is a Token history and its getPause, for a PauseWatch.
type watched struct {
	rows     []credits.ContractTx // oldest first
	now      int64
	state    PauseState
	reads    int
	readErr  error
	downFrom int64 // pages from this offset fail; -1 none
	head     int64 // the node's last block; 0: far past every call
}

var member = [32]byte{5}

func (w *watched) ContractTxs(_ context.Context, _ [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if w.downFrom >= 0 && offset >= w.downFrom {
		return nil, errors.New("page lost")
	}
	n := int64(len(w.rows))
	out := slices.Clone(w.rows[n-min(offset+limit, n) : n-min(offset, n)])
	slices.Reverse(out)
	return out, nil
}

func (w *watched) add(kind credits.TxKind, method string) {
	r := credits.ContractTx{ID: credits.TxID{Seq: int64(len(w.rows) + 1)}, Kind: kind, Method: method, Source: member}
	if kind == credits.KindCall {
		r.State, r.StateTx = credits.StateSuccess, r.ID
	}
	w.rows = append(w.rows, r)
}

func (w *watched) transfers(n int) {
	for range n {
		w.add(credits.KindTransfer, "")
	}
}

func (w *watched) source() PauseSource {
	return PauseSource{History: w,
		Members: func(context.Context) ([][32]byte, error) { return [][32]byte{member}, nil },
		Read: func(context.Context) (PauseState, error) {
			w.reads++
			return w.state, w.readErr
		},
		Head: func(context.Context) (int64, error) {
			if w.head == 0 {
				return 1 << 62, nil
			}
			return w.head, nil
		},
		Now: func(context.Context) (int64, error) { return w.now, nil }}
}

// A later page that fails does not hide a pause that lands meanwhile: the newest rows are read first, every time.
func TestPauseSeenThroughAFailingPage(t *testing.T) {
	for _, recovered := range []bool{false, true} {
		w := &watched{downFrom: -1}
		var watch PauseWatch
		w.transfers(3)
		if p, err := watch.State(ctx, w.source()); err != nil || p.Kind != 0 {
			t.Fatal(p, err)
		}
		w.transfers(150)
		w.downFrom = 1
		if _, err := watch.State(ctx, w.source()); err == nil {
			t.Fatal("a failed page taken as the history")
		}
		w.add(credits.KindCall, mPauseCall)
		w.state.Kind = 1
		if recovered {
			w.downFrom = -1
		}
		p, err := watch.State(ctx, w.source())
		if err != nil || p.Kind != 1 || w.reads != 2 {
			t.Fatal(recovered, p, err, w.reads)
		}
		// read once
		w.downFrom = -1
		if p, err = watch.State(ctx, w.source()); err != nil || p.Kind != 1 || w.reads != 2 {
			t.Fatal(p, err, w.reads)
		}
	}
}

// A read that was owed and failed is still owed when the history no longer answers.
func TestPauseReadStillOwed(t *testing.T) {
	w := &watched{downFrom: -1}
	var watch PauseWatch
	w.transfers(3)
	if _, err := watch.State(ctx, w.source()); err != nil {
		t.Fatal(err)
	}
	w.add(credits.KindCall, mPauseCall)
	w.state.Kind, w.readErr = 1, ErrRefused
	if _, err := watch.State(ctx, w.source()); err == nil {
		t.Fatal("a failed read taken as a state")
	}
	w.downFrom, w.readErr = 0, nil
	w.now += maxBackoff.Milliseconds()
	p, err := watch.State(ctx, w.source())
	if err != nil || p.Kind != 1 || w.reads != 3 {
		t.Fatal(p, err, w.reads)
	}
}
