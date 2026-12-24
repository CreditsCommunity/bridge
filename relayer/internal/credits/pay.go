package credits

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// A transfer with a text is how CS reach a contract's payable, and the node's answer to it tells nothing reliable
// (community release 20.5.2): after the contract has run it waits 30 s for a signal it sends only for a transaction
// with an invocation (api/src/apihandler.cpp:1376, api/src/dumbcv.cpp:27-44), then answers success with the id of no
// transaction, -1.0 (csdb/src/transaction.cpp:23-24), and no fee. So the outcome is read from the chain.

func isPayment(tx *api.Transaction) bool {
	return tx.SmartContract == nil && bytes.HasPrefix(tx.UserFields, userField(UFText, ufTypeString, nil))
}

// errIDTaken is a payment whose inner id another transaction of the wallet has in the chain. It did not land; what
// guards against a second one is kept all the same, for the outcome is reported as unknown.
var errIDTaken = errors.New("credits: the payment did not land: its inner id is taken by another transaction of the " +
	"wallet")

// sendPayment hands the payment tx, recorded as rec, to the node and looks for it in the wallet's history until it
// is there with the contract's outcome. A status other than "no problem" in the node's answer is taken as a refusal:
// the node gives it before the transaction reaches the network, when the contract threw, and for a transaction it has
// sent that expired or was rejected by consensus. From the packet's lifetime, none of these can land later.
func (n *Node) sendPayment(ctx context.Context, rec store.InFlight, tx *api.Transaction, reused bool) (SendResult, error) {
	// the end of this context closes the connection the node still holds
	wait, stop := context.WithCancel(ctx)
	defer stop()
	type reply struct {
		r   *api.TransactionFlowResult_
		err error
	}
	var (
		answer chan reply
		again  <-chan time.Time // when the node has not taken it
		busy   bool             // it has answered "not syncronized": the copy in flight gets its answer first
	)
	start := time.Now()
	unknown := func(err error) (SendResult, error) {
		n.settle(rec, store.InFlightUnknown)
		return SendResult{}, &OutcomeUnknownError{InnerID: rec.ID, Err: err}
	}
	notSent := func(err error) (SendResult, error) {
		if reused {
			return unknown(err)
		}
		n.drop(rec.Source, rec.ID)
		return SendResult{}, err
	}
	send := func() error {
		c, err := n.dial(wait) // a connection of its own: it may never be answered
		if err != nil {
			return err
		}
		to := make(chan reply, 1)
		answer = to
		go func() {
			var r *api.TransactionFlowResult_
			err := n.call(wait, c, flow(tx, &r))
			if err == nil {
				c.raw.Close()
			}
			to <- reply{r, err}
		}()
		return nil
	}
	if err := send(); err != nil {
		return notSent(err)
	}
	look := time.NewTicker(n.settleEvery)
	defer look.Stop()
	for {
		select {
		case <-ctx.Done():
			return unknown(ctx.Err())
		case a := <-answer:
			answer = nil
			if a.err != nil || a.r.Status == nil {
				continue // the chain tells
			}
			code, message := a.r.Status.Code, a.r.Status.Message
			switch {
			case code == 0, code == statusInProgress, strings.Contains(message, "Transaction in progress"),
				strings.Contains(message, "seen before"), strings.Contains(message, "wrong Node behaviour"):
			case strings.Contains(message, "not syncronized"): // refused before reaching the network
				busy = true
				if time.Since(start)+n.retryDelay < n.retryFor {
					again = time.After(n.retryDelay)
					continue
				}
				fallthrough
			default:
				if reused {
					return unknown(fmt.Errorf("refused: status %d: %s", code, message))
				}
				n.settle(rec, store.InFlightDone)
				return refusal(a.r), nil
			}
		case <-again:
			again = nil
			if err := send(); err != nil {
				return notSent(err)
			}
		case <-look.C:
			res, done, err := n.paid(ctx, rec, tx)
			if errors.Is(err, errIDTaken) {
				return unknown(err)
			}
			if done {
				n.settle(rec, store.InFlightDone)
				return res, nil
			}
			if again == nil && !(busy && answer != nil) && time.Since(start) >= n.retryFor {
				if err == nil {
					err = errors.New("the chain does not show the payment's outcome")
				}
				return unknown(err)
			}
		}
	}
}

// paid looks for the payment tx, recorded as rec, in the wallet's history: done when it is there and so is its
// outcome. It is known by its inner id, its target and its amount.
func (n *Node) paid(ctx context.Context, rec store.InFlight, tx *api.Transaction) (SendResult, bool, error) {
	// nothing to read before the chain's last inner id has reached it
	if last, err := n.lastID(ctx, rec.Source); err != nil || last < rec.ID {
		return SendResult{}, false, err
	}
	oldest := rec.AtMs - historySlack.Milliseconds()
	for page := range int64(historyPages) {
		var r *api.TransactionsGetResult_
		err := n.query(ctx, func(c *api.APIClient) (err error) {
			r, err = c.TransactionsGet(context.Background(), rec.Source[:], page*historyPage, historyPage)
			return err
		})
		if err == nil {
			err = checkStatus(r.Status)
		}
		if err != nil {
			return SendResult{}, false, err
		}
		for _, row := range r.Transactions {
			if row == nil || row.Trxn == nil {
				return SendResult{}, false, badResponse("nil transaction")
			}
			if string(row.Trxn.Source) != string(rec.Source[:]) {
				continue
			}
			if uint64(row.Trxn.ID) != rec.ID {
				if int64(row.Trxn.TimeCreation) < oldest {
					return SendResult{}, false, nil
				}
				continue
			}
			if !bytes.Equal(row.Trxn.Target, tx.Target) || row.Trxn.Amount == nil || *row.Trxn.Amount != *tx.Amount {
				return SendResult{}, false, errIDTaken
			}
			t, err := toContractTx(row)
			if err != nil {
				return SendResult{}, false, err
			}
			res := SendResult{ID: t.ID, StateID: t.StateTx, FeeCS: t.FeeCS}
			// a text to a wallet that is no payable contract has no outcome beyond its row
			if row.Trxn.Type != api.TransactionType_TT_ContractReplenish {
				return res, true, nil
			}
			// A node calls a contract operation failed once it has been pending for 100 blocks, and a later state row
			// turns it to success (api/src/apihandler.cpp): without a state row it is pending.
			if t.State == StateFailed && t.StateTx == (TxID{}) {
				return res, false, nil
			}
			if t.State == StateFailed {
				res.Code, res.Message = int32(statusFailed), "call to contract failed"
			}
			return res, t.State != StatePending, nil
		}
		if len(r.Transactions) < historyPage {
			break
		}
	}
	return SendResult{}, false, nil
}
