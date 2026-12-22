package credits_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

var reg = [32]byte{9}

// ledger is a contract's history, oldest first; a page of it is newest first.
type ledger struct {
	rows []credits.ContractTx
	seq  int64
	err  error
}

func (l *ledger) ContractTxs(_ context.Context, _ [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if l.err != nil {
		return nil, l.err
	}
	n := int64(len(l.rows))
	out := slices.Clone(l.rows[n-min(offset+limit, n) : n-min(offset, n)])
	slices.Reverse(out)
	return out, nil
}

func (l *ledger) add(r credits.ContractTx) credits.TxID {
	l.seq++
	r.ID = credits.TxID{Seq: l.seq}
	l.rows = append(l.rows, r)
	return r.ID
}

// call is a call still without outcome.
func (l *ledger) call(method string) credits.TxID {
	return l.add(credits.ContractTx{Kind: credits.KindCall, Method: method, State: credits.StatePending})
}

func (l *ledger) state(of credits.TxID, ok bool) credits.TxID {
	return l.add(credits.ContractTx{Kind: credits.KindState, Source: reg, Target: reg, StartTx: of, Success: ok})
}

func (l *ledger) done(method string) credits.TxID {
	id := l.call(method)
	l.state(id, true)
	return id
}

// fill is what a stranger fills pages with: none of it is wanted.
func (l *ledger) fill(n int) {
	for i := range n {
		switch i % 4 {
		case 0:
			l.call("other") // pending for ever
		case 1:
			l.add(credits.ContractTx{Kind: credits.KindTransfer, State: credits.StatePending})
		case 2:
			l.add(credits.ContractTx{Kind: credits.KindUnknown, Malformed: true, Method: "want"})
		default:
			l.done("other")
		}
	}
}

func scanner(l *ledger) *credits.Scanner {
	return &credits.Scanner{History: l, Contract: reg, MaxPages: 3,
		Want: func(r credits.ContractTx) bool { return r.Method == "want" }}
}

const deepAll = 1 << 60

// reader collects what a scanner hands over, storing the position with it.
type reader struct {
	s     *credits.Scanner
	pos   credits.Position
	got   []credits.TxID
	known map[credits.TxID]bool
}

func read(l *ledger) *reader { return &reader{s: scanner(l), known: map[credits.TxID]bool{}} }

// scan scans until a pass completes, at most 100 calls.
func (r *reader) scan(t *testing.T, deep int64) credits.Scan {
	t.Helper()
	for range 100 {
		got, err := r.s.Scan(context.Background(), r.pos, deep)
		if err != nil {
			t.Fatal(err)
		}
		if got.Complete {
			r.pos = got.Position
			for _, c := range got.Calls {
				r.got = append(r.got, c.ID)
				r.known[c.ID] = c.Known
			}
			return got
		}
		if len(got.Calls) != 0 || got.Position.Last != r.pos.Last {
			t.Fatal("an incomplete pass hands nothing over and moves nothing", got)
		}
	}
	t.Fatal("the pass never completes")
	return credits.Scan{}
}

func want(t *testing.T, got []credits.TxID, ids ...credits.TxID) {
	t.Helper()
	if !slices.Equal(got, ids) {
		t.Fatal("handed", got, "want", ids)
	}
}

// Two calls with pages of a stranger's rows between them, the state rows pages away: each once, oldest first.
func TestScanStrangerBetweenCalls(t *testing.T) {
	l := &ledger{}
	a := l.call("want")
	l.fill(450)
	b := l.call("want")
	l.fill(250)
	l.state(a, true)
	l.state(b, true)
	l.fill(101)
	r := read(l)
	r.scan(t, deepAll)
	want(t, r.got, a, b)
	r.scan(t, deepAll)
	want(t, r.got, a, b)
	c := l.done("want")
	r.scan(t, deepAll)
	want(t, r.got, a, b, c)
}

// A wanted call pending for ever holds the position only for GiveUp blocks, then is handed over as unknown; rows not
// wanted never hold it.
func TestScanPendingRows(t *testing.T) {
	l := &ledger{}
	first := l.done("want")
	stuck := l.call("want")
	l.fill(20)
	later := l.done("want")
	r := read(l)
	got := r.scan(t, deepAll)
	want(t, r.got, first, later)
	if r.pos.Last.Seq >= stuck.Seq || len(got.Pending) != 1 || got.Pending[0].ID != stuck {
		t.Fatal(r.pos, got.Pending)
	}
	l.seq += credits.GiveUpBlocks
	l.fill(8)
	r.scan(t, deepAll)
	want(t, r.got, first, later, stuck)
	if r.known[stuck] || !r.known[later] || r.pos.Last.Seq <= later.Seq {
		t.Fatal(r.known, r.pos)
	}
	// nothing wanted is left: a stranger's pending rows do not hold it
	l.fill(9)
	got = r.scan(t, deepAll)
	if len(got.Pending) != 0 || r.pos.Last != got.Newest {
		t.Fatal(r.pos, got.Newest, got.Pending)
	}
}

// Both blocks must be deep; until then the call is only a hint, and the position stays below it.
func TestScanDepthOfCallAndState(t *testing.T) {
	l := &ledger{}
	l.fill(8)
	call := l.call("want")
	l.state(call, true)
	r := read(l)
	got := r.scan(t, call.Seq) // the call is deep, its state one block above is not
	want(t, r.got)
	if len(got.Pending) != 1 || r.pos.Last.Seq >= call.Seq {
		t.Fatal(got.Pending, r.pos)
	}
	l.fill(8)
	r.scan(t, call.Seq+1)
	want(t, r.got, call)
}

// A node that restarts forgets outcomes: only the state row settles a call.
func TestScanNodeForgetsOutcomes(t *testing.T) {
	l := &ledger{}
	l.fill(4)
	id := l.call("want")
	l.rows[len(l.rows)-1].State = credits.StateFailed // the node's memory
	r := read(l)
	r.scan(t, deepAll)
	want(t, r.got)
	l.state(id, true)
	r.scan(t, deepAll)
	want(t, r.got, id)
	// and a failed state row hands nothing over
	no := l.call("want")
	l.state(no, false)
	r.scan(t, deepAll)
	want(t, r.got, id)
}

// started is a reader in the middle of a pass over a history of two wanted calls far apart.
func started(t *testing.T) (*ledger, *reader, credits.TxID, credits.TxID) {
	t.Helper()
	l := &ledger{}
	a := l.done("want")
	l.fill(600)
	b := l.done("want")
	r := read(l)
	got, err := r.s.Scan(context.Background(), r.pos, deepAll)
	if err != nil || got.Complete {
		t.Fatal(got, err)
	}
	return l, r, a, b
}

// Rows arriving while a pass goes on push the older ones down: the known row is found again, nothing is missed.
func TestScanResumedAfterMoreRows(t *testing.T) {
	l, r, a, b := started(t)
	l.fill(700)
	r.scan(t, deepAll)
	want(t, r.got, a, b)
}

// A history that shrank or was replaced under a pass restarts it: the stored position does not move, and an empty or
// short page is not its end before the known row was found.
func TestScanResumedOnAShrunkHistory(t *testing.T) {
	l, r, a, b := started(t)
	all := l.rows
	for name, rows := range map[string][]credits.ContractTx{"short": all[:50], "empty": nil,
		"older half": all[:len(all)/2]} {
		l.rows = rows
		got, err := r.s.Scan(context.Background(), r.pos, deepAll)
		if err != nil || got.Complete || len(got.Calls) != 0 {
			t.Fatal(name, got, err)
		}
		l.rows = all
		if got, err = r.s.Scan(context.Background(), r.pos, deepAll); err != nil || got.Complete {
			t.Fatal(name, got, err)
		}
	}
	r.scan(t, deepAll)
	want(t, r.got, a, b)
}

func TestScanResumedOnAReplacedBlock(t *testing.T) {
	l, r, a, b := started(t)
	// every row of the newer half is another one under the same id
	for i := len(l.rows) / 2; i < len(l.rows); i++ {
		l.rows[i] = credits.ContractTx{ID: l.rows[i].ID, Kind: credits.KindTransfer, Source: [32]byte{7}}
	}
	got, err := r.s.Scan(context.Background(), r.pos, deepAll)
	if err != nil || got.Complete || len(got.Calls) != 0 {
		t.Fatal(got, err)
	}
	r.scan(t, deepAll)
	want(t, r.got, a) // b was in the replaced blocks
	_ = b
}

// A history that no longer reaches the stored position is not complete: the position stays.
func TestScanHistoryBelowThePositionLost(t *testing.T) {
	l := &ledger{}
	l.done("want")
	r := read(l)
	r.scan(t, deepAll)
	pos := r.pos
	l.rows = nil
	for range 3 {
		got, err := r.s.Scan(context.Background(), r.pos, deepAll)
		if err != nil || got.Complete || got.Position.Last != pos.Last {
			t.Fatal(got, err)
		}
	}
}

func TestScanError(t *testing.T) {
	l, r, a, b := started(t)
	l.err = errors.New("down")
	if _, err := r.s.Scan(context.Background(), r.pos, deepAll); err == nil {
		t.Fatal("no error")
	}
	l.err = nil
	r.scan(t, deepAll)
	want(t, r.got, a, b)
}

// An incomplete pass hints at the settled calls it read; they come again when it completes.
func TestScanEarly(t *testing.T) {
	l := &ledger{}
	a := l.done("want")
	l.fill(600)
	b := l.done("want")
	r := read(l)
	got, err := r.s.Scan(context.Background(), r.pos, deepAll)
	if err != nil || got.Complete || len(got.Early) != 1 || got.Early[0].ID != b {
		t.Fatal(got, err)
	}
	r.scan(t, deepAll)
	want(t, r.got, a, b)
}

// A position a caller made up (a rewound cursor, a skip) names no row: the start of the history ends such a pass.
func TestScanFromAnApproximatePosition(t *testing.T) {
	l := &ledger{seq: 100}
	a := l.done("want")
	r := read(l)
	r.pos = credits.Position{Last: credits.TxID{Seq: 3}, Approximate: true}
	r.scan(t, deepAll)
	want(t, r.got, a)
	if r.pos.Approximate || r.pos.Last.Seq <= a.Seq-1 {
		t.Fatal(r.pos)
	}
}
