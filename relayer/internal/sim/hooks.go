package sim

import (
	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Hooks of tests that need a world no honest call reaches.

// SetCode says whether the Polygon account a holds a contract; every account does until it says otherwise.
func (w *World) SetCode(a common.Address, has bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.noCode == nil {
		w.noCode = map[common.Address]bool{}
	}
	w.noCode[a] = !has
}

// SkipSlashIDs makes Bonds number its next slash n ids higher, as if the skipped ones had been evicted.
func (w *World) SkipSlashIDs(n uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.bonds().nextSlash += n
}

// SetVaultCap sets the caps of the vault without a signed message, as of the next Polygon block.
func (w *World) SetVaultCap(cap, daily units.CsUSDC) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.vault.state.cap, w.vault.state.dailyCap = int64(cap), int64(daily)
	w.snapVault()
}
