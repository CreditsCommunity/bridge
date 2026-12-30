package sim

// The vault's queue as the relayers use it (spec 6.3): the reads, the eth_call of a payment and the payment itself;
// and the failures of USDC and of the vault that hold it up.

import (
	"context"
	"fmt"
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// QueueUse is a queue payment identity Relayer simulated or sent; Paid is how many entries it paid.
type QueueUse struct {
	Relayer int
	Call    evm.QueueCall
	Paid    uint64
}

// QueuePays are the queue payments the relayers asked to send, in order.
func (w *World) QueuePays() []QueueUse {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.queuePays)
}

// QueueSims are the queue payments simulated, in order.
func (w *World) QueueSims() []QueueUse {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.queueSims)
}

// SetUsdcRefuses makes the token refuse every transfer of the vault (Circle paused it), or accept them again.
func (w *World) SetUsdcRefuses(v bool) { w.queueWorld(func(s *vaultState) { s.usdcRefuses = v }) }

// SetBlacklisted makes the token refuse payouts to a, or accept them again.
func (w *World) SetBlacklisted(a common.Address, v bool) {
	w.queueWorld(func(s *vaultState) { s.blacklisted[a] = v })
}

// SetVaultPaused pauses the vault, past its full level, or unpauses it.
func (w *World) SetVaultPaused(v bool) {
	w.queueWorld(func(s *vaultState) { s.paused, s.fullUntil = v, 0 })
}

func (w *World) queueWorld(fn func(s *vaultState)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.vaultTx(func(s *vaultState, _ int64) { fn(s) })
}

// simulateQueued runs the call on the head state and undoes it.
func (w *World) simulateQueued(call evm.QueueCall) (paid uint64, err error) {
	w.dryRun(func() { paid, err = w.executeQueued(call) })
	return paid, err
}

// dryRun runs a vault call on the head state and undoes it, as an eth_call. The caller holds mu.
func (w *World) dryRun(call func()) {
	v := &w.vault
	saved, history, refusal := clone(&v.state), slices.Clone(v.history), w.lastRefusal
	logs, events := len(w.logs), len(v.events)
	paidBefore := map[uint64]bool{}
	for k := range v.paid {
		paidBefore[k] = true
	}
	call()
	v.state, v.paid, v.history, w.lastRefusal = *saved, paidBefore, history, refusal
	w.logs, v.events = w.logs[:logs], v.events[:events]
}

func (r vaultReader) QueueState(_ context.Context, block uint64) (q evm.QueueState, err error) {
	err = r.read(block, func(s *vaultState) {
		now := int64(r.w.polyTime(block))
		q = evm.QueueState{Head: uint64(s.queueHead), Tail: uint64(len(s.queue)),
			WindowTotal: big.NewInt(s.window.total(now)), DailyCap: big.NewInt(s.dailyCap),
			UserUsdc: big.NewInt(s.userUsdc)}
	})
	return q, err
}

var _ evm.QueuePayer = submitter{}

func (s submitter) SimulateQueued(_ context.Context, call evm.QueueCall) (uint64, error) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	paid, err := s.w.simulateQueued(call)
	s.w.queueSims = append(s.w.queueSims, QueueUse{s.i, call, paid})
	return paid, err
}

func (s submitter) SubmitQueued(_ context.Context, call evm.QueueCall) (common.Hash, error) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if s.w.polBalance(s.Address()).Sign() <= 0 {
		return common.Hash{}, fmt.Errorf("evm: queue payment not sent: %w: no POL for the gas", evm.ErrRejected)
	}
	paid, err := s.w.executeQueued(call)
	// one the vault reverts is listed too, paying nothing: a relayer must not send it
	s.w.queuePays = append(s.w.queuePays, QueueUse{s.i, call, paid})
	if err != nil {
		return common.Hash{}, fmt.Errorf("evm: queue payment not sent: %w", err)
	}
	return crypto.Keccak256Hash([]byte(fmt.Sprintf("queue %d", len(s.w.queuePays)))), nil
}
