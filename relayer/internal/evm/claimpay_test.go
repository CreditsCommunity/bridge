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
	return e.payClaimOf(t, claimPayment)
}

func (e pendingEnv) payClaimOf(t *testing.T, u SignedUpdate) *types.Transaction {
	t.Helper()
	before := len(e.a.sent)
	hash, err := e.s.(ClaimPayer).SubmitClaimPayment(ctx, u)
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

// Another relayer's claim left ours pending at a low price: its nonce is nobody's, and the next claim takes it.
func TestAStuckClaimPaymentGivesItsNonceToTheNext(t *testing.T) {
	other := signed("claim", eip712.Claim{WithdrawalID: 8, To: common.Address{19: 8}, Amount: big.NewInt(1_000_000)},
		signerKeys(2))
	for name, next := range map[string]func(e pendingEnv) *types.Transaction{
		"a claim": func(e pendingEnv) *types.Transaction { return e.payClaimOf(t, other) },
		"a queue payment": func(e pendingEnv) *types.Transaction {
			return e.payQueue(t)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newPendingEnv(t)
			newTxPool(e.a, e.b)
			e.price(gwei(36))
			stuck := e.payClaim(t)
			e.inFlight(1)
			e.price(gwei(240))
			*e.now = e.now.Add(replaceAfter)
			raised(t, stuck, next(e))
		})
	}
}

// The price of the chain has not moved: the nonce is still taken with a tenth more, as a pool asks.
func TestATakenOverNonceIsPaidMore(t *testing.T) {
	e := newPendingEnv(t)
	newTxPool(e.a, e.b)
	e.price(gwei(36))
	stuck := e.payClaim(t)
	e.inFlight(1)
	*e.now = e.now.Add(replaceAfter)
	raised(t, stuck, e.payQueue(t))
}

// One sent after the stuck one, before that one was old enough, moves down to its nonce when it is sent again.
func TestAClaimBehindAStuckOneTakesItsNonce(t *testing.T) {
	other := signed("claim", eip712.Claim{WithdrawalID: 8, To: common.Address{19: 8}, Amount: big.NewInt(1_000_000)},
		signerKeys(2))
	e := newPendingEnv(t)
	newTxPool(e.a, e.b)
	e.price(gwei(36))
	stuck := e.payClaim(t)
	e.inFlight(1)
	e.price(gwei(240))
	if behind := e.payClaimOf(t, other); behind.Nonce() != stuck.Nonce()+1 {
		t.Fatal(behind.Nonce())
	}
	e.inFlight(2)
	*e.now = e.now.Add(replaceAfter)
	raised(t, stuck, e.payClaimOf(t, other))
}
