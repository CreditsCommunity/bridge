package sim

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// Token's pause is in tokenpause.go and the vault's (per node wallet, deadline at most 1 hour) in vaultupdates.go.
// Here: what a test reads of them and of the other contracts.

// PauseState is Token's pause at the time of the head block.
func (w *World) PauseState() contracts.PauseState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.token().pauseState(w.headTimeMs())
}

// Status is Registry's status of identity i ("Active", ...), "" without a record.
func (w *World) Status(i int) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	s, ok := w.registry().status(w.Identities[i].NodeWallet)
	if !ok {
		return ""
	}
	return []string{"Applied", "Active", "Inactive", "Exiting", "Exited", "Slashed", "Rejected", "Cancelled"}[s.Status]
}

// Flags are the reason bits Registry holds for a node wallet.
func (w *World) Flags(node [32]byte) uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.registry()
	if x := r.byNode(node); x != nil {
		return x.reasons
	}
	if x := r.floors[node]; x != nil {
		return x.reasons
	}
	return 0
}

// Attested reports what Attest has accepted of a period: for "conditions" a decided element of that day, for
// "participation" an accepted report of that day.
func (w *World) Attested(kind string, period uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	m := w.attest()
	switch kind {
	case "conditions":
		if e := m.elems[period]; e != nil {
			for _, s := range e.decided {
				for _, d := range s {
					if d != 0 {
						return true
					}
				}
			}
		}
	case "participation":
		b := m.trust.baseDay
		return period < b && period+trustWindow >= b && m.trust.reportDays>>(b-1-period)&1 != 0
	}
	return false
}

// ---- the vault's gas pool -------------------------------------------------------------------

// The pool and its parameters are in gwei; a refunded call costs a fixed 200,000 gas at 30 gwei.
const (
	gweiPerEther   = int64(1_000_000_000)
	refundPerCall  = 200_000 * 30
	initialGasFee  = gweiPerEther / 10 // 0.1 POL, the top a vote can only lower (D13)
	initialTarget  = 50 * gweiPerEther
	initialPerTx   = gweiPerEther / 2
	initialPerHour = 5 * gweiPerEther / 2
)

// refundEligible is the Polygon wallet of a node wallet in the set, or the submitter such a wallet registered.
func (s *vaultState) refundEligible(a common.Address) bool {
	inSet := func(x common.Address) bool {
		for _, m := range s.signers {
			if m.EvmWallet == x {
				return true
			}
		}
		return false
	}
	owner, ok := s.submitterOf[a]
	return inSet(a) || ok && inSet(owner)
}

// refund pays the eligible sender of a signed message from the gas pool, within the caps.
func (w *World) refund(to common.Address) {
	s := &w.vault.state
	if !s.refundEligible(to) {
		return
	}
	hour := int64(w.polyTime(w.polyHead())) / 3600
	window := int64(0)
	if s.refundHour == hour {
		window = s.refunded
	}
	amount := min(int64(refundPerCall), s.maxPerTx, s.pool, max(0, s.maxPerHour-window))
	if amount <= 0 {
		return
	}
	s.pool -= amount
	s.refundHour, s.refunded = hour, window+amount
	wei := new(big.Int).Mul(big.NewInt(amount), big.NewInt(1_000_000_000))
	if w.refunds[to] == nil {
		w.refunds[to] = new(big.Int)
	}
	w.refunds[to].Add(w.refunds[to], wei)
	w.pol[to] = new(big.Int).Add(w.polBalance(to), wei)
	w.snapVault()
}

// SetSubmitter is identity i's Polygon wallet registering its submitter account (the vault's setSubmitter).
func (w *World) SetSubmitter(i int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	id := w.Identities[i]
	wallet, account := id.Wallet.Address(), id.Submitter.Address()
	return w.vaultTx(func(s *vaultState, _ int64) {
		if !s.refundEligible(wallet) {
			vthrow("NotEvmWallet")
		}
		if owner, ok := s.submitterOf[account]; ok && owner != wallet {
			vthrow("SubmitterTaken")
		}
		for a, owner := range s.submitterOf {
			if owner == wallet {
				delete(s.submitterOf, a)
			}
		}
		s.submitterOf[account] = wallet
	})
}

// Refunds is the POL (in wei) the vault has refunded to an account.
func (w *World) Refunds(account common.Address) *big.Int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if v := w.refunds[account]; v != nil {
		return new(big.Int).Set(v)
	}
	return new(big.Int)
}
