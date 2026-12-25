package evm

// The submitter's queue payments (spec 7.10): simulated by eth_call, sent with the sender of the updates, which puts
// a pause and an update before them.

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/core/types"
)

var headPayment = QueueCall{Count: 16}

func (e pendingEnv) payQueue(t *testing.T) *types.Transaction {
	t.Helper()
	before := len(e.a.sent)
	hash, err := e.s.(QueuePayer).SubmitQueued(ctx, headPayment)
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

func TestSimulateQueuedTakesTheLeastOfTheSources(t *testing.T) {
	e := newPendingEnv(t)
	e.a.set("executeQueued", big.NewInt(3))
	e.b.set("executeQueued", big.NewInt(1))
	e.a.set("executeQueuedFrom", big.NewInt(1))
	e.b.set("executeQueuedFrom", big.NewInt(0))
	p := e.s.(QueuePayer)
	for call, want := range map[QueueCall]uint64{headPayment: 1, {ByIndex: true, From: 5, Count: 1}: 0} {
		if got, err := p.SimulateQueued(ctx, call); err != nil || got != want {
			t.Fatal(call, got, err)
		}
	}
	e.nothingSent(t)
}

func TestSimulateQueuedWithNoAnswer(t *testing.T) {
	e := newPendingEnv(t)
	// no view answers: the call fails at every source
	if _, err := e.s.(QueuePayer).SimulateQueued(ctx, headPayment); err == nil || errors.Is(err, ErrBadUpdate) {
		t.Fatal(err)
	}
}

// An update takes the nonce of a queue payment that is not mined, at a higher price.
func TestUpdateGoesBeforeAPendingQueuePayment(t *testing.T) {
	e := newPendingEnv(t)
	newTxPool(e.a, e.b)
	e.price(gwei(100))
	queued := e.payQueue(t)
	e.inFlight(1)
	raised(t, queued, e.submit(t, capUpdate))
}

func TestQueuePaymentGoesAfterAPendingUpdate(t *testing.T) {
	e := newPendingEnv(t)
	newTxPool(e.a, e.b)
	first := e.submit(t, capUpdate)
	e.inFlight(1)
	if tx := e.payQueue(t); tx.Nonce() != first.Nonce()+1 {
		t.Fatal(tx.Nonce())
	}
}

func TestPauseGoesBeforeAPendingQueuePayment(t *testing.T) {
	e := newPendingEnv(t)
	newTxPool(e.a, e.b)
	e.price(gwei(100))
	queued := e.payQueue(t)
	e.inFlight(1)
	raised(t, queued, e.submit(t, pauseUpdate))
}
