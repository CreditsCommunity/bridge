package relayer

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
)

type untraced struct{ evm.Source }

func (untraced) TransactionByHash(context.Context, common.Hash) (*types.Transaction, bool, error) {
	return types.NewTx(&types.LegacyTx{To: &common.Address{1}, Data: []byte{2}}), false, nil
}

// The claim ledger reads traces, and their alarm is the relayer's.
func TestStepsReadTheTracedCalls(t *testing.T) {
	r := &Relayer{d: Deps{Traces: evm.NewTracer([]evm.Source{untraced{}}, common.Address{}, false, nil)}, recovered: true}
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

// A peer that hangs is waited for once, then left alone for a while: the next subjects do not wait for it.
func TestPeerThatHangsIsLeftAlone(t *testing.T) {
	clk := &clock.Fake{T: time.Unix(1_800_000_000, 0)}
	r := &Relayer{d: Deps{Clock: clk, Signer: &keys.ECKey{}}, away: map[string]time.Time{},
		members: map[common.Address]string{{1}: "https://deaf.example"}}
	asked := new(atomic.Int32) // the reader runs on its own goroutine
	read := func(ctx context.Context, _ files, _ string) (seen, error) {
		asked.Add(1)
		<-ctx.Done()
		return seen{}, ctx.Err()
	}
	start := time.Now()
	r.fromPeers(context.Background(), read)
	if first := time.Since(start); first < peerTimeout || first > 2*peerTimeout {
		t.Fatal(first)
	}
	start = time.Now()
	r.fromPeers(context.Background(), read)
	if time.Since(start) > time.Second || asked.Load() != 1 {
		t.Fatal("asked again", asked.Load())
	}
	clk.Advance(peerAway + time.Second)
	r.fromPeers(context.Background(), read)
	if asked.Load() != 2 {
		t.Fatal("never asked again", asked.Load())
	}
}
