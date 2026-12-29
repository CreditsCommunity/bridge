package scenarios

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// How many calls were in flight at once: 1 says the burst was sent one after the other.
func TestPeakInFlight(t *testing.T) {
	at := func(s int) time.Time { return time.Unix(int64(s), 0) }
	serial := []walletCall{{sent: at(0), done: at(3)}, {sent: at(3), done: at(6)}}
	together := []walletCall{{sent: at(0), done: at(5)}, {sent: at(1), done: at(6)}, {sent: at(2), done: at(3)}}
	if got := peak(serial); got != 1 {
		t.Fatal("serial:", got)
	}
	if got := peak(together); got != 3 {
		t.Fatal("together:", got)
	}
}

// Of the calls of one block, the pairs that sit, and that changed the state, in the order of their inner ids.
func TestOrderOfOneBlocksCalls(t *testing.T) {
	call := func(inner uint64, index, state int32) walletCall {
		return walletCall{Inner: inner, Call: credits.TxID{Seq: 7, Index: index}, State: credits.TxID{Seq: 8, Index: state}}
	}
	got := order([]walletCall{call(16, 0, 1), call(32, 1, 0), call(48, 2, 2),
		{Inner: 64, Call: credits.TxID{Seq: 9}, State: credits.TxID{Seq: 10}}})
	want := blockOrder{SameBlockPairs: 3, CallsByInner: 3, StatesByInner: 2}
	if got != want {
		t.Fatalf("%+v, want %+v", got, want)
	}
}
