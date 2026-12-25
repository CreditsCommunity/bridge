package sim

import (
	"fmt"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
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

// Proposals are the open and the passed proposals of Gov by id, read by nobody's node: it costs no relayer a timed read.
func (w *World) Proposals() map[uint64]string {
	w.mu.Lock()
	defer w.mu.Unlock()
	m, now, out := w.gov(), w.headTimeMs(), map[uint64]string{}
	for id, p := range m.props {
		switch p.status(now) {
		case 0:
			out[id] = "open"
		case 1:
			out[id] = "passed"
		}
	}
	return out
}

// Call is a kind of transaction the relayers paid for: a call, or a paid read of a timed getter.
type Call struct {
	Contract, Method string // of a relay, with the type of the certificate
	Refused          bool
}

// Calls counts the transactions of the node wallets on the ten contracts between two times (ms, the end not included),
// by identity.
func (w *World) Calls(from, to int64) []map[Call]int {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]map[Call]int, len(w.Identities))
	for i := range out {
		out[i] = map[Call]int{}
	}
	for t, addr := range w.addrs {
		for _, row := range w.txs[addr] {
			i, relayer := w.byWallet[row.Source]
			if !relayer || row.Kind == credits.KindState || row.TimeMs < from || row.TimeMs >= to {
				continue
			}
			c := Call{Contract: t.String(), Method: row.Method, Refused: row.State != credits.StateSuccess}
			if (row.Method == "relay" || row.Method == "relayMany") && len(row.Params) > 0 && row.Params[0].VString != nil {
				c.Method += " " + *row.Params[0].VString
			}
			out[i][c]++
		}
	}
	return out
}

// CheckI5 is invariant I5 of Token: the balances (EXCHANGE included), the dust, the buyback fund and the parked
// balances are the supply.
func (w *World) CheckI5() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	t := w.token()
	sum := t.dust + t.fund + t.parked
	for _, u := range t.balances {
		sum += u
	}
	if sum != t.supply {
		return fmt.Errorf("sim: I5: balances, dust, fund and parked %d are not the supply %d (parked %d)", sum,
			t.supply, t.parked)
	}
	return nil
}

// VaultSigners are the signing keys of the vault's present set.
func (w *World) VaultSigners() map[common.Address]bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := map[common.Address]bool{}
	for _, m := range w.vault.state.signers {
		out[m.Signer] = true
	}
	return out
}

// T0 is the time of the genesis, from which the epochs count, ms.
func (w *World) T0() int64 { return int64(w.genesisValues().T0) }
