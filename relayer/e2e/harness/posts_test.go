package harness

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// A call's outcome is its State; Success is a state row's.
func TestTakenCalls(t *testing.T) {
	wallet, other := [32]byte{1}, [32]byte{2}
	call := func(seq int64, from [32]byte, method string, state credits.TxState) credits.ContractTx {
		return credits.ContractTx{ID: credits.TxID{Seq: seq}, Kind: credits.KindCall, Source: from, Method: method,
			State: state, StateTx: credits.TxID{Seq: seq + 1}}
	}
	taken := map[credits.TxID]bool{}
	rows := []credits.ContractTx{call(1, wallet, "post", credits.StateSuccess), call(3, wallet, "post", credits.StateFailed),
		call(5, wallet, "relay", credits.StateSuccess), call(7, other, "post", credits.StateSuccess),
		call(9, wallet, "post", credits.StatePending)}
	takenBy(rows, "post", wallet, taken)
	takenBy(rows[:1], "post", wallet, taken) // a page that overlaps
	if len(taken) != 1 || !taken[credits.TxID{Seq: 1}] {
		t.Fatal(taken)
	}
}
