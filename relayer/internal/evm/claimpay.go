package evm

// A withdrawal's claim sent by the submitter for the user (spec 7.10).

import (
	"context"
	"errors"

	"github.com/ethereum/go-ethereum/common"
)

// ClaimPayer is a Submitter that sends a withdrawal's claim for the user. The vault does not refund it.
type ClaimPayer interface {
	// SimulateClaim is an eth_call of the claim from the submitter on the latest state: whether the vault would queue
	// it instead of paying it. A call the vault reverts is ErrReverted.
	SimulateClaim(ctx context.Context, u SignedUpdate) (queued bool, err error)
	// SubmitClaimPayment sends the claim, as Submit sends an update: a pause or an update takes its nonce while it is
	// not mined.
	SubmitClaimPayment(ctx context.Context, u SignedUpdate) (common.Hash, error)
}

// SimulateClaim implements ClaimPayer.
func (s *submitter) SimulateClaim(context.Context, SignedUpdate) (bool, error) {
	return false, errors.New("evm: not implemented")
}

// SubmitClaimPayment implements ClaimPayer.
func (s *submitter) SubmitClaimPayment(context.Context, SignedUpdate) (common.Hash, error) {
	return common.Hash{}, errors.New("evm: not implemented")
}
const claimQueueGas uint64 = 0
