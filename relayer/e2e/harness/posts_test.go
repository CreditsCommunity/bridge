package harness

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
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

// A relay is told by the type it carries: its first argument.
func TestTakenRelaysOfAType(t *testing.T) {
	wallet := [32]byte{1}
	relay := func(seq int64, params ...*general.Variant) credits.ContractTx {
		return credits.ContractTx{ID: credits.TxID{Seq: seq}, Kind: credits.KindCall, Source: wallet, Method: "relay",
			Params: params, State: credits.StateSuccess, StateTx: credits.TxID{Seq: seq + 1}}
	}
	str := func(s string) *general.Variant { return &general.Variant{VString: &s} }
	number := int64(1)
	taken := map[credits.TxID]bool{}
	takenBy([]credits.ContractTx{relay(1, str("BootstrapConditions"), str("1")), relay(3, str("SignerSet")), relay(5),
		relay(7, &general.Variant{VLong: &number})}, "relay:BootstrapConditions", wallet, taken)
	if len(taken) != 1 || !taken[credits.TxID{Seq: 1}] {
		t.Fatal(taken)
	}
}
