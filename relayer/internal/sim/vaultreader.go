package sim

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The vault as the relayer's reader and submitter see it.

// ---- reader --------------------------------------------------------------------------------

type vaultReader struct{ w *World }

var _ evm.VaultReader = vaultReader{}

// VaultReader reads the vault at a finalized block.
func (w *World) VaultReader() evm.VaultReader { return vaultReader{w} }

// read locks the world and gives the state at block, which must be finalized.
func (r vaultReader) read(block uint64, fn func(s *vaultState)) error {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	if block > r.w.polyFinalized() {
		return fmt.Errorf("sim: block %d is not finalized", block)
	}
	// deployed before the world's start: in the block that is finalized then
	if block < polygonBase-r.w.opts.FinalityLag {
		// no code yet at the vault's address: the answer is empty, as on a chain
		return fmt.Errorf("%w: sim: the vault is not deployed at block %d", evm.ErrBadData, block)
	}
	s, err := r.w.vault.at(block)
	if err != nil {
		return err
	}
	// pending cap and whitelist values apply lazily, at the next call: the getters show the stored ones
	fn(s)
	return nil
}

func (r vaultReader) Values(_ context.Context, block uint64) (v cert.VaultValues, err error) {
	err = r.read(block, func(s *vaultState) {
		v = cert.VaultValues{UserUsdc: units.CsUSDC(s.userUsdc), Cap: units.CsUSDC(s.cap),
			DailyCap: units.CsUSDC(s.dailyCap), NextDepositID: s.nextDepositID, SignerNonce: s.signerNonce,
			BlockedDepositID: s.blockedDepositID, WithdrawOnly: s.withdrawOnly}
	})
	return v, err
}

func (r vaultReader) Signers(_ context.Context, block uint64) (nonce uint64, set []common.Address, err error) {
	err = r.read(block, func(s *vaultState) {
		nonce = s.signerNonce
		for _, m := range s.signers {
			set = append(set, m.Signer)
		}
	})
	return nonce, set, err
}

func (r vaultReader) Whitelist(_ context.Context, block uint64) (list []common.Address, err error) {
	err = r.read(block, func(s *vaultState) { list = slices.Clone(s.whitelist) })
	return list, err
}

func (r vaultReader) Claimed(_ context.Context, id, block uint64) (v bool, err error) {
	err = r.read(block, func(s *vaultState) { v = s.claimed[id] })
	return v, err
}

func (r vaultReader) ClaimEvents(_ context.Context, from, to uint64) ([]evm.ClaimEvent, error) {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	if from > to || to > r.w.polyFinalized() {
		return nil, errors.New("sim: claim events need a finalized range")
	}
	var out []evm.ClaimEvent
	for _, e := range r.w.vault.events {
		if e.block >= from && e.block <= to {
			out = append(out, *clone(&e.ev))
		}
	}
	return out, nil
}

func (r vaultReader) Queue(_ context.Context, block uint64) (out []evm.QueuedClaim, err error) {
	err = r.read(block, func(s *vaultState) {
		for _, q := range s.queue[s.queueHead:] {
			if !q.Paid {
				out = append(out, *clone(&q))
			}
		}
	})
	return out, err
}

func (r vaultReader) QueueRange(_ context.Context, from uint64, n int, block uint64) (out []evm.QueuedClaim,
	tail uint64, err error) {
	err = r.read(block, func(s *vaultState) {
		tail = uint64(len(s.queue))
		for i := max(from, uint64(s.queueHead)); i < tail && len(out) < n; i++ {
			out = append(out, *clone(&s.queue[i]))
		}
	})
	return out, tail, err
}

func (r vaultReader) Nonce(_ context.Context, kind uint8, block uint64) (v uint64, err error) {
	if int(kind) >= len(vaultState{}.nonces) {
		return 0, fmt.Errorf("sim: message kind %d", kind)
	}
	err = r.read(block, func(s *vaultState) { v = s.nonces[kind] })
	return v, err
}

func (r vaultReader) PauseNonce(_ context.Context, signer common.Address, block uint64) (v uint64, err error) {
	err = r.read(block, func(s *vaultState) { v = s.pauseNonces[signer] })
	return v, err
}

func (r vaultReader) LastPauseByNodeWallet(_ context.Context, node [32]byte, block uint64) (v uint64, err error) {
	err = r.read(block, func(s *vaultState) { v = uint64(s.lastPauseBy[node]) })
	return v, err
}

func (r vaultReader) Thresholds(_ context.Context, block uint64) (t, u int, err error) {
	err = r.read(block, func(s *vaultState) { t, u = s.threshold(), s.unpauseThreshold() })
	return t, u, err
}

func (r vaultReader) Paused(_ context.Context, block uint64) (paused, full bool, err error) {
	err = r.read(block, func(s *vaultState) {
		paused = s.paused
		full = s.paused && int64(r.w.polyTime(block)) < s.fullUntil
	})
	return paused, full, err
}

// PauseNonceLatest is PauseNonce in the latest block, not yet final.
func (r vaultReader) PauseNonceLatest(_ context.Context, signer common.Address) (uint64, error) {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	return r.w.vault.state.pauseNonces[signer], nil
}

// PausedLatest reads the pause in the latest block, not yet final.
func (r vaultReader) PausedLatest(context.Context) (paused, full bool, err error) {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	s := &r.w.vault.state
	return s.paused, s.paused && int64(r.w.polyTime(r.w.polyHead())) < s.fullUntil, nil
}

func (r vaultReader) MigrationTime(_ context.Context, block uint64) (v uint64, err error) {
	err = r.read(block, func(s *vaultState) { v = uint64(s.migrationTime) })
	return v, err
}

// ---- submitter -----------------------------------------------------------------------------

type submitter struct {
	w *World
	i int
}

var _ evm.Submitter = submitter{}

// Submitter sends updates to the vault from identity i's submitter account. An update the vault reverts is not sent
// (ErrReverted), as the real submitter finds by simulation.
func (w *World) Submitter(i int) evm.Submitter { return submitter{w, i} }

func (s submitter) Submit(ctx context.Context, u evm.SignedUpdate) (common.Hash, error) {
	if err := ctx.Err(); err != nil {
		return common.Hash{}, err
	}
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if s.w.polBalance(s.Address()).Sign() <= 0 {
		return common.Hash{}, fmt.Errorf("evm: %s not sent: %w: no POL for the gas", u.Kind, evm.ErrRejected)
	}
	if err := s.w.update(u); err != nil {
		return common.Hash{}, fmt.Errorf("evm: %s not sent: %w", u.Kind, err)
	}
	if u.Kind != "claim" {
		s.w.refund(s.Address())
	}
	s.w.submits++
	return crypto.Keccak256Hash([]byte(fmt.Sprintf("submit %d", s.w.submits))), nil
}

func (s submitter) Address() common.Address { return s.w.Identities[s.i].Submitter.Address() }

func (s submitter) Balance(context.Context) (*big.Int, error) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	return s.w.polBalance(s.Address()), nil
}
