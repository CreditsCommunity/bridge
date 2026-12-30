package evm

// The vault's queue as a payer of it sees it (spec 6.3, 7.10).

import (
	"context"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// QueueState is what decides which queued claims the vault would pay at one block.
type QueueState struct {
	Head, Tail uint64
	// WindowTotal and DailyCap are the rolling 24 h of payouts and their limit, UserUsdc the users' funds.
	WindowTotal, DailyCap, UserUsdc *big.Int
}

// QueueCall is executeQueued(Count), or executeQueuedFrom(From, Count) with ByIndex.
type QueueCall struct {
	ByIndex     bool
	From, Count uint64
}

// QueuePayer is a Submitter that pays the vault's queue. The vault refunds it within limits.
type QueuePayer interface {
	// SimulateQueued is an eth_call of the call from the submitter on the latest state: how many entries it would pay,
	// the least any source says. A call the vault reverts is ErrReverted.
	SimulateQueued(ctx context.Context, call QueueCall) (paid uint64, err error)
	// SubmitQueued sends the call, as Submit sends an update: a pause or an update goes before it.
	SubmitQueued(ctx context.Context, call QueueCall) (common.Hash, error)
}

// queueKind is the kind of a queue payment in the sent log: what an update takes the nonce of (yields).
const queueKind = "queue"

func (r *vaultReader) QueueState(ctx context.Context, block uint64) (QueueState, error) {
	s := &reads{ctx: ctx, r: r, block: block}
	head, tail := read[*big.Int](s, "queueHead"), read[*big.Int](s, "queueTail")
	q := QueueState{WindowTotal: read[*big.Int](s, "windowTotal")}
	q.DailyCap, q.UserUsdc = read[*big.Int](s, "dailyCap"), read[*big.Int](s, "userUsdc")
	if s.err != nil {
		return QueueState{}, s.err
	}
	if !head.IsUint64() || !tail.IsUint64() || head.Uint64() > tail.Uint64() {
		return QueueState{}, fmt.Errorf("%w: vault queue from %v to %v", ErrBadData, head, tail)
	}
	q.Head, q.Tail = head.Uint64(), tail.Uint64()
	return q, nil
}

// queueData is the calldata of a queue call, and its method.
func queueData(call QueueCall) (string, []byte, error) {
	method, args := "executeQueued", []any{new(big.Int).SetUint64(call.Count)}
	if call.ByIndex {
		method, args = "executeQueuedFrom", []any{new(big.Int).SetUint64(call.From), args[0]}
	}
	data, err := vaultABI.Pack(method, args...)
	if err != nil {
		return method, nil, fmt.Errorf("evm: vault %s: %w", method, err)
	}
	return method, data, nil
}

// SimulateQueued implements QueuePayer.
func (s *submitter) SimulateQueued(ctx context.Context, call QueueCall) (uint64, error) {
	method, data, err := queueData(call)
	if err != nil {
		return 0, err
	}
	msg := s.callMsg(request{data: data})
	answers := each(ctx, s, func(ctx context.Context, src TxSource) (uint64, error) {
		out, err := src.CallContract(ctx, msg, nil)
		if err != nil {
			return 0, err
		}
		values, err := unpack(vaultABI.Methods[method].Outputs, out)
		if err != nil || len(values) != 1 {
			return 0, fmt.Errorf("%w: vault %s: result does not decode", ErrBadData, method)
		}
		paid, ok := values[0].(*big.Int)
		if !ok || !paid.IsUint64() {
			return 0, fmt.Errorf("%w: vault %s: result of another type", ErrBadData, method)
		}
		return paid.Uint64(), nil
	})
	var least uint64
	answered := false
	for _, a := range answers {
		switch {
		case errors.Is(a.err, ErrReverted):
			return 0, a.err
		case a.err != nil:
		case !answered || a.v < least:
			least, answered = a.v, true
		}
	}
	if !answered {
		return 0, failures("simulation", answers)
	}
	return least, nil
}

// SubmitQueued implements QueuePayer.
func (s *submitter) SubmitQueued(ctx context.Context, call QueueCall) (common.Hash, error) {
	var none common.Hash
	_, data, err := queueData(call)
	if err != nil {
		return none, err
	}
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return none, fmt.Errorf("evm: queue payment not sent: %w", ctx.Err())
	}
	return s.submitOther(ctx, request{kind: queueKind, id: crypto.Keccak256Hash(data), data: data}, s.pauses.Load())
}
