package contracts

import (
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
	"strconv"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// A flood that is not read in time costs paid reads only until its rows are read, a part at each later call; a pause
// call among them that was open is followed until it lands.
func TestAFloodThatEndedStopsThePaidReads(t *testing.T) {
	for _, open := range []bool{false, true} {
		anchor := credits.ContractTx{ID: credits.TxID{Seq: 10}, Kind: credits.KindCall, Source: [32]byte{9}}
		w := &scanned{below: []credits.ContractTx{anchor}, answers: -1}
		w.want(t, 0)
		if open {
			w.below = []credits.ContractTx{pauseRow(999_900, credits.StatePending), anchor}
		}
		// 3,000 rows once, of which a scan gets 20 pages in its limit
		w.flood, w.answers = 3000, 20
		cycle := 0
		run := func(n int) {
			for range n {
				cycle++
				w.now = int64(cycle) * 5_000
				w.want(t, w.state.Kind)
			}
		}
		run(720) // an hour
		if w.reads > 4 {
			t.Fatal("open", open, w.reads, "paid reads in an hour")
		}
		before := w.reads
		run(17280) // a day
		if w.reads != before {
			t.Fatal("open", open, w.reads-before, "paid reads in a later day")
		}
		if !open {
			continue
		}
		call := pauseRow(999_900, credits.StatePending)
		state := credits.ContractTx{ID: credits.TxID{Seq: 1_000_100}, Kind: credits.KindState, StartTx: call.ID,
			Success: true}
		w.above, w.state = []credits.ContractTx{state}, PauseState{Kind: 1}
		// the cycle that first sees it land fails after the history: the pause is not lost with it
		w.noClock = true
		if _, err := w.pause(); err == nil {
			t.Fatal("answered without the node's time")
		}
		w.noClock = false
		cycle++
		w.want(t, 1)
	}
}

type dayStore map[uint64]*memStore

func (m dayStore) day(d uint64) *memStore {
	if m[d] == nil {
		m[d] = &memStore{}
	}
	return m[d]
}
func (m dayStore) TimedReads(d uint64) (int, units.CS, error) { return m.day(d).TimedReads(d) }
func (m dayStore) AddTimedRead(d uint64, fee units.CS) (int, error) {
	return m.day(d).AddTimedRead(d, fee)
}

// Essential reads are counted apart: they take nothing of the other timed reads' budget, and are never refused.
func TestEssentialReadsHaveABudgetOfTheirOwn(t *testing.T) {
	h, n := newStub(t)
	sums := ret(answers(t, "exchange", "getBandDay")[0])
	day, err := strconv.ParseUint(strings.Split(sums, "|")[0], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	h.setFlow(func(tx *api.Transaction) *api.TransactionFlowResult_ {
		r := success(str("1|0|0|0|0|0"))
		if tx.SmartContract.Method == "getBandDay" {
			r = success(str(sums))
		}
		return r
	})
	tr := NewTimedReader(n, signer, maxFee(), dayStore{}, 3, nil)
	for range 10 {
		if _, err := tr.read(ctx, address0, "getPause", true); err != nil {
			t.Fatal(err)
		}
	}
	e := NewExchange(n, signer, address0, maxFee(), WithTimed(tr))
	for i := range 4 {
		if _, err := e.BandDay(ctx, day); (err != nil) != (i == 3) {
			t.Fatal(i, err)
		}
	}
}
