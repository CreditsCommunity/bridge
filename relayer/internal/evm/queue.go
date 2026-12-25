package evm

// The vault's queue as a payer of it sees it (spec 6.3, 7.10).

import (
	"context"
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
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

// QueuePayer is a Submitter that pays the vault's queue. The vault does not refund it.
type QueuePayer interface {
	// SimulateQueued is an eth_call of the call from the submitter: how many entries it would pay. A call the vault
	// reverts is ErrReverted.
	SimulateQueued(ctx context.Context, call QueueCall) (paid uint64, err error)
	// SubmitQueued sends the call, as Submit sends an update: a pause or an update goes before it.
	SubmitQueued(ctx context.Context, call QueueCall) (common.Hash, error)
}

var errNotBuilt = errors.New("evm: not built")

func (r *vaultReader) QueueState(context.Context, uint64) (QueueState, error) {
	return QueueState{}, errNotBuilt
}

func (s *submitter) SimulateQueued(context.Context, QueueCall) (uint64, error) { return 0, errNotBuilt }

func (s *submitter) SubmitQueued(context.Context, QueueCall) (common.Hash, error) {
	return common.Hash{}, errNotBuilt
}
