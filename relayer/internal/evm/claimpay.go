package evm

// A withdrawal's claim sent by the submitter for the user (spec 7.10).

import (
	"context"
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
)

// ClaimPayer is a Submitter that sends a withdrawal's claim for the user. It does not count on a refund of its gas.
type ClaimPayer interface {
	// SimulateClaim is an eth_call of the claim from the submitter on the latest state: whether the vault would queue
	// it instead of paying it, if any source says so. A call the vault reverts is ErrReverted.
	SimulateClaim(ctx context.Context, u SignedUpdate) (queued bool, err error)
	// SubmitClaimPayment sends the claim, as Submit sends an update: a pause or an update takes its nonce while it is
	// not mined.
	SubmitClaimPayment(ctx context.Context, u SignedUpdate) (common.Hash, error)
}

const (
	// claimPayKind is the kind of a claim payment in the sent log: what an update takes the nonce of. A kind 1 claim
	// sent by Submit is "claim", which is sent once and so keeps its nonce.
	claimPayKind = "claimpay"
	// claimQueueGas is added to the estimate of a claim payment: the estimate may be of a claim paid at once, and the
	// mined one queued, because another claim took the day's room first. A claim queued takes up to about this much
	// more than one paid (TestClaimPaymentGasOnAnvil); gas not used is not paid.
	claimQueueGas uint64 = 100_000
)

// yields says that a pause or an update takes the nonce of a transaction of this kind that is not mined: the step that
// sent it sends again.
func yields(kind string) bool { return kind == queueKind || kind == claimPayKind }

// claimPayment is the call of a claim, and the digest its signatures are over.
func (s *submitter) claimPayment(u SignedUpdate) (request, error) {
	if u.Kind != "claim" {
		return request{}, fmt.Errorf("%w: not a claim", ErrBadUpdate)
	}
	data, id, err := s.calldata(u)
	return request{kind: claimPayKind, id: id, data: data}, err
}

// SimulateClaim implements ClaimPayer.
func (s *submitter) SimulateClaim(ctx context.Context, u SignedUpdate) (bool, error) {
	q, err := s.claimPayment(u)
	if err != nil {
		return false, err
	}
	msg := s.callMsg(q)
	const method = "claim"
	answers := each(ctx, s, func(ctx context.Context, src TxSource) (bool, error) {
		out, err := src.CallContract(ctx, msg, nil)
		if err != nil {
			return false, err
		}
		values, err := unpack(vaultABI.Methods[method].Outputs, out)
		if err == nil && len(values) == 1 {
			if outcome, ok := values[0].(uint8); ok && outcome <= 1 {
				return outcome == 1, nil
			}
		}
		return false, fmt.Errorf("%w: vault %s: result does not decode", ErrBadData, method)
	})
	queued, answered := false, false
	for _, a := range answers {
		switch {
		case errors.Is(a.err, ErrReverted):
			return false, a.err
		case a.err != nil:
		default:
			queued, answered = queued || a.v, true
		}
	}
	if !answered {
		return false, failures("simulation", answers)
	}
	return queued, nil
}

// SubmitClaimPayment implements ClaimPayer.
func (s *submitter) SubmitClaimPayment(ctx context.Context, u SignedUpdate) (common.Hash, error) {
	var none common.Hash
	q, err := s.claimPayment(u)
	if err != nil {
		return none, err
	}
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return none, fmt.Errorf("evm: claim payment not sent: %w", ctx.Err())
	}
	return s.submitOther(ctx, q, s.pauses.Load())
}
