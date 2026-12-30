package evm

// The submitter's claim payments (spec 7.10): simulated by eth_call, sent with the sender of the updates, which puts
// a pause and an update before them.

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
)

var claimPayment = signed("claim", eip712.Claim{WithdrawalID: 7, To: common.Address{19: 7},
	Amount: big.NewInt(1_000_000)}, signerKeys(2))

func (e pendingEnv) payClaim(t *testing.T) *types.Transaction {
	t.Helper()
	before := len(e.a.sent)
	hash, err := e.s.(ClaimPayer).SubmitClaimPayment(ctx, claimPayment)
	if err != nil {
		t.Fatal(err)
	}
	for _, tx := range e.a.sent[before:] {
		if tx.Hash() == hash {
			return tx
		}
	}
	t.Fatal("not sent", hash)
	return nil
}

func TestSimulateClaimSaysWhetherItWouldBeQueued(t *testing.T) {
	e := newPendingEnv(t)
	p := e.s.(ClaimPayer)
	for outcome, want := range map[uint8]bool{0: false, 1: true} {
		both(e.a, e.b, "claim", outcome)
		if got, err := p.SimulateClaim(ctx, claimPayment); err != nil || got != want {
			t.Fatal(outcome, got, err)
		}
	}
	e.nothingSent(t)
}

func TestUpdateGoesBeforeAPendingClaimPayment(t *testing.T) {
	e := newPendingEnv(t)
	newTxPool(e.a, e.b)
	e.price(gwei(100))
	paid := e.payClaim(t)
	e.inFlight(1)
	raised(t, paid, e.submit(t, capUpdate))
}

func TestPauseGoesBeforeAPendingClaimPayment(t *testing.T) {
	e := newPendingEnv(t)
	newTxPool(e.a, e.b)
	e.price(gwei(100))
	paid := e.payClaim(t)
	e.inFlight(1)
	raised(t, paid, e.submit(t, pauseUpdate))
}

func TestClaimPaymentGoesAfterAPendingUpdate(t *testing.T) {
	e := newPendingEnv(t)
	newTxPool(e.a, e.b)
	first := e.submit(t, capUpdate)
	e.inFlight(1)
	if tx := e.payClaim(t); tx.Nonce() != first.Nonce()+1 {
		t.Fatal(tx.Nonce())
	}
}

// Claim and queue payments replace neither each other.
func TestClaimPaymentLeavesAPendingQueuePayment(t *testing.T) {
	e := newPendingEnv(t)
	newTxPool(e.a, e.b)
	queued := e.payQueue(t)
	e.inFlight(1)
	if tx := e.payClaim(t); tx.Nonce() != queued.Nonce()+1 {
		t.Fatal(tx.Nonce())
	}
}

// The estimate may be of a claim paid at once while the mined one is queued, which takes more gas.
func TestClaimPaymentHasGasForTheQueue(t *testing.T) {
	e := newPendingEnv(t)
	plain := e.submit(t, claimPayment)
	f := newPendingEnv(t)
	if tx := f.payClaim(t); tx.Gas() != plain.Gas()+claimQueueGas {
		t.Fatal(tx.Gas(), plain.Gas())
	}
}
