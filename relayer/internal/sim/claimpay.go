package sim

// A withdrawal's claim as a relayer sends it for the user: the eth_call of it and the transaction.

import (
	"context"
	"fmt"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// ClaimUse is a claim identity Relayer simulated or sent; Queued says the vault queued it.
type ClaimUse struct {
	Relayer int
	ID      uint64
	Sigs    int
	Queued  bool
}

// ClaimPays are the claims the relayers asked to send, in order.
func (w *World) ClaimPays() []ClaimUse {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.claimPays)
}

// ClaimSims are the claims simulated, in order.
func (w *World) ClaimSims() []ClaimUse {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.claimSims)
}

var _ evm.ClaimPayer = submitter{}

func claimOf(u evm.SignedUpdate) (eip712.Claim, error) {
	c, ok := u.Message.(eip712.Claim)
	if !ok || u.Kind != "claim" {
		return c, fmt.Errorf("%w: not a claim", evm.ErrBadUpdate)
	}
	return c, nil
}

func (s submitter) SimulateClaim(_ context.Context, u evm.SignedUpdate) (bool, error) {
	c, err := claimOf(u)
	if err != nil {
		return false, err
	}
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	var queued bool
	s.w.dryRun(func() {
		n := len(s.w.vault.state.queue)
		err = s.w.claim(c, u.Sigs)
		queued = err == nil && len(s.w.vault.state.queue) > n
	})
	s.w.claimSims = append(s.w.claimSims, ClaimUse{s.i, c.WithdrawalID, len(u.Sigs), queued})
	return queued, err
}

func (s submitter) SubmitClaimPayment(_ context.Context, u evm.SignedUpdate) (common.Hash, error) {
	c, err := claimOf(u)
	if err != nil {
		return common.Hash{}, err
	}
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if s.w.polBalance(s.Address()).Sign() <= 0 {
		return common.Hash{}, fmt.Errorf("evm: claim not sent: %w: no POL for the gas", evm.ErrRejected)
	}
	n := len(s.w.vault.state.queue)
	err = s.w.claim(c, u.Sigs)
	// one the vault reverts is listed too: a relayer must not send it
	s.w.claimPays = append(s.w.claimPays, ClaimUse{s.i, c.WithdrawalID, len(u.Sigs), len(s.w.vault.state.queue) > n})
	if err != nil {
		return common.Hash{}, fmt.Errorf("evm: claim not sent: %w", err)
	}
	return crypto.Keccak256Hash([]byte(fmt.Sprintf("claim %d", len(s.w.claimPays)))), nil
}
