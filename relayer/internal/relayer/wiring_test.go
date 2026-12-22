package relayer

import (
	"context"
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

type untraced struct{ evm.Source }

func (untraced) TransactionByHash(context.Context, common.Hash) (*types.Transaction, bool, error) {
	return types.NewTx(&types.LegacyTx{To: &common.Address{1}, Data: []byte{2}}), false, nil
}

// The claim ledger reads traces, and their alarm is the relayer's.
func TestStepsReadTheTracedCalls(t *testing.T) {
	r := &Relayer{d: Deps{Traces: evm.NewTracer([]evm.Source{untraced{}})}, recovered: true}
	calls, traced, err := r.claimCalls()(context.Background(), common.Hash{})
	if err != nil || traced || len(calls) != 1 || calls[0].Type != "CALL" || calls[0].Contract != (common.Address{1}) {
		t.Fatal(calls, traced, err)
	}
	if got := r.d.Traces.Alarms(); !slices.Equal(got, []string{evm.AlarmTracesUnavailable}) {
		t.Fatal(got)
	}
}

// Prover and BondClear share the claim ledger in the store: one does not run while the other is alive.
func TestStepsThatShareTheClaimLedgerDoNotOverlap(t *testing.T) {
	r := &Relayer{}
	alive := &task{name: "Prover", group: "claims", done: make(chan outcome)}
	r.steps = []*task{alive, {name: "BondClear", group: "claims"}}
	if !r.groupBusy(r.steps[1]) || r.groupBusy(&task{name: "Deposit"}) {
		t.Fatal("overlap")
	}
}
