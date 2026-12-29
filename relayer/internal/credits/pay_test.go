package credits

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// payee is a stub node that takes a payment to a contract's payable as a real one does: the transaction is in the
// wallet's history before the node answers, with the outcome it holds in memory, and the answer says nothing.
type payee struct {
	*stub
	mu     sync.Mutex
	row    *api.SealedTransaction
	state  api.SmartOperationState
	landed bool
	// noState: the row names no state transaction
	noState bool
	// other turns the row into another transaction of the wallet with the same inner id
	other func(*api.Transaction)
}

func newPayee(t *testing.T, answerOf func() *api.TransactionFlowResult_) (*payee, *Node) {
	t.Helper()
	p := &payee{stub: newStub(t), landed: true, state: api.SmartOperationState_SOS_Success}
	held := make(chan struct{})
	t.Cleanup(func() { close(held) })
	p.decide = func(tx *api.Transaction) *api.TransactionFlowResult_ {
		if tx.SmartContract != nil {
			return answer(0, "Success: ")
		}
		p.mu.Lock()
		if p.landed {
			p.row = &api.SealedTransaction{ID: &api.TransactionId{PoolSeq: 77, Index: 2}, Trxn: &api.Transaction{
				ID: tx.ID, Source: tx.Source, Target: tx.Target, TimeCreation: tx.TimeCreation,
				Type: api.TransactionType_TT_ContractReplenish, Amount: tx.Amount, Balance: &general.Amount{},
				Fee: &api.AmountCommission{Commission: int16(EncodeMaxFee(0.5))}}}
			if p.other != nil {
				p.other(p.row.Trxn)
			}
			p.setLast(int64(tx.ID))
		}
		p.mu.Unlock()
		if a := answerOf(); a != nil {
			return a
		}
		<-held // no answer at all
		return answer(0, "Success: ")
	}
	p.pages = func(context.Context, int64, int64) *api.TransactionsGetResult_ {
		p.mu.Lock()
		defer p.mu.Unlock()
		r := &api.TransactionsGetResult_{Status: ok()}
		if p.row != nil {
			row, trxn := *p.row, *p.row.Trxn
			trxn.SmartInfo = &api.SmartTransInfo{VSmartExecution: &api.SmartExecutionTransInfo{
				Method: "payable", State: p.state, StateTransaction: &api.TransactionId{PoolSeq: 79}}}
			if p.noState {
				trxn.SmartInfo.VSmartExecution.StateTransaction = nil
			}
			row.Trxn = &trxn
			r.Transactions, r.TotalTrxnsCount = []*api.SealedTransaction{&row}, 1
		}
		return r
	}
	n := dial(p.stub)
	n.retryFor, n.settleEvery = 2*time.Second, time.Millisecond
	return p, n
}

func (p *payee) setState(s api.SmartOperationState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state = s
}

func payBond(id uint64) (*api.Transaction, error) {
	return NewTextTransfer(key, id, contract, 1_000_000, []byte("bond"), EncodeMaxFee(1), time.Now())
}

// The answers of a real node to a payment, 30 s late: no id (-1.0, the wait it gave up on), 0.0, or none.
func payAnswers() map[string]func() *api.TransactionFlowResult_ {
	with := func(seq int64) func() *api.TransactionFlowResult_ {
		return func() *api.TransactionFlowResult_ {
			a := answer(0, "Success: ")
			a.ID = &api.TransactionId{PoolSeq: seq}
			return a
		}
	}
	return map[string]func() *api.TransactionFlowResult_{
		"-1.0": with(-1), "0.0": with(0), "none": func() *api.TransactionFlowResult_ { return nil }}
}

func TestPaymentIsSettledFromTheChain(t *testing.T) {
	for name, a := range payAnswers() {
		t.Run(name, func(t *testing.T) {
			p, n := newPayee(t, a)
			var res SendResult
			var err error
			within(t, func() { res, err = n.Send(ctx, key, payBond) })
			if err != nil {
				t.Fatal(err)
			}
			if res.Code != 0 || res.ID != (TxID{Seq: 77, Index: 2}) || res.StateID != (TxID{Seq: 79}) || res.FeeCS <= 0 {
				t.Fatalf("%+v", res)
			}
			if k := len(p.sent()); k != 1 {
				t.Fatal("handed to the node", k)
			}
		})
	}
}

// The contract's state is not the node's before its state row: the call returns only then, and a pause of the same
// wallet is not held back meanwhile.
func TestPaymentWaitsForTheContractAndHoldsNoPause(t *testing.T) {
	p, n := newPayee(t, payAnswers()["none"])
	p.setState(api.SmartOperationState_SOS_Pending)
	done := make(chan error, 1)
	go func() { _, err := n.Send(ctx, key, payBond); done <- err }()
	select {
	case err := <-done:
		t.Fatal("returned before the contract ran", err)
	case <-time.After(100 * time.Millisecond):
	}
	within(t, func() {
		if _, err := n.Send(Pause(ctx), key, buildApprove); err != nil {
			t.Error(err)
		}
	})
	p.setState(api.SmartOperationState_SOS_Success)
	within(t, func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

func TestPaymentTheContractRefused(t *testing.T) {
	p, n := newPayee(t, payAnswers()["none"])
	p.setState(api.SmartOperationState_SOS_Failed)
	res, err := n.Send(ctx, key, payBond)
	if err != nil || res.Code == 0 {
		t.Fatalf("%+v %v", res, err)
	}
}

// Without its row on the chain an answer of success is none: the outcome is unknown, and nothing is sent again.
func TestPaymentNotOnTheChainIsUnknown(t *testing.T) {
	for name, a := range payAnswers() {
		p, n := newPayee(t, a)
		p.landed, n.retryFor = false, 100*time.Millisecond
		_, err := n.Send(ctx, key, payBond)
		if !errors.Is(err, ErrOutcomeUnknown) || len(p.sent()) != 1 {
			t.Fatal(name, err, len(p.sent()))
		}
	}
}

func TestPaymentTheNodeDidNotTakeIsSentAgain(t *testing.T) {
	var calls int
	p, n := newPayee(t, func() *api.TransactionFlowResult_ {
		calls++
		return answer(1, "Node is not syncronized or last round duration is too long.")
	})
	p.landed = false
	n.retryFor = 100 * time.Millisecond
	res, err := n.Send(ctx, key, payBond)
	if err != nil || res.Code != 1 || len(p.sent()) < 2 {
		t.Fatalf("%+v %v %d", res, err, len(p.sent()))
	}
}

// A node marks a call Failed that has been pending for 100 blocks, with no state row; a later one turns it to Success
// (review G7 I-5). Such a row is pending.
func TestPaymentFailedWithoutAStateRowIsPending(t *testing.T) {
	p, n := newPayee(t, payAnswers()["none"])
	p.noState, p.state = true, api.SmartOperationState_SOS_Failed
	go func() {
		time.Sleep(200 * time.Millisecond)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.noState, p.state = false, api.SmartOperationState_SOS_Success
	}()
	res, err := n.Send(ctx, key, payBond)
	if err != nil || res.Code != 0 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestPaymentFailedWithoutAStateRowEndsUnknown(t *testing.T) {
	p, n := newPayee(t, payAnswers()["none"])
	p.noState, p.state = true, api.SmartOperationState_SOS_Failed
	n.retryFor = 100 * time.Millisecond
	res, err := n.Send(ctx, key, payBond)
	if !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("%+v %v", res, err)
	}
}

// A payment is its inner id, its target and its amount (review G7 M-1).
func TestPaymentIDTakenByAnotherTransaction(t *testing.T) {
	for name, other := range map[string]func(*api.Transaction){
		"a transfer elsewhere": func(tx *api.Transaction) {
			tx.Type, tx.Target = api.TransactionType_TT_Transfer, make([]byte, 32)
		},
		"another target": func(tx *api.Transaction) { tx.Target = make([]byte, 32) },
		"another amount": func(tx *api.Transaction) { tx.Amount = &general.Amount{Integral: tx.Amount.Integral + 1} },
		"a fraction more": func(tx *api.Transaction) {
			tx.Amount = &general.Amount{Integral: tx.Amount.Integral, Fraction: tx.Amount.Fraction + 1}
		},
	} {
		p, n := newPayee(t, payAnswers()["none"])
		p.other = other
		res, err := n.Send(ctx, key, payBond)
		if !errors.Is(err, ErrOutcomeUnknown) || !strings.Contains(err.Error(), "taken by another transaction") ||
			len(p.sent()) != 1 {
			t.Fatalf("%s: %+v %v", name, res, err)
		}
	}
}
