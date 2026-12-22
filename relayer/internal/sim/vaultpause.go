package sim

import (
	"context"
	"fmt"
	"slices"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The vault's getters of who may pause.

func (r vaultReader) PauseBannedUntil(_ context.Context, node [32]byte, block uint64) (v uint64, err error) {
	err = r.read(block, func(s *vaultState) { v = uint64(s.bannedUntil[node]) })
	return v, err
}

func (r vaultReader) EpisodePausers(_ context.Context, block uint64) (out [][32]byte, err error) {
	err = r.read(block, func(s *vaultState) { out = slices.Clone(s.episodeNodeWallets) })
	return out, err
}

func (r vaultReader) Actions(_ context.Context, from, to uint64) (out []evm.ActionEvent, err error) {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	if to > r.w.polyFinalized() {
		return nil, fmt.Errorf("sim: block %d is not finalized", to)
	}
	for _, a := range r.w.vault.actions {
		if a.Block >= from && a.Block <= to {
			out = append(out, a)
		}
	}
	return out, nil
}

func (r vaultReader) Founders(_ context.Context, block uint64) (out []common.Address, err error) {
	err = r.read(block, func(s *vaultState) { out = slices.Clone(s.founders) })
	return out, err
}

func (r vaultReader) PendingCaps(_ context.Context, block uint64) (p evm.PendingCaps, err error) {
	err = r.read(block, func(s *vaultState) {
		p = evm.PendingCaps{Cap: units.CsUSDC(s.pendingCap), CapAt: uint64(s.pendingCapAt),
			DailyCap: units.CsUSDC(s.pendingDaily), DailyCapAt: uint64(s.pendingDayAt)}
	})
	return p, err
}

func (r vaultReader) HasCode(_ context.Context, a common.Address, block uint64) (has bool, err error) {
	err = r.read(block, func(*vaultState) { has = !r.w.noCode[a] })
	return has, err
}

// applied records the event of an applied action.
func (w *World) applied(kind string, now int64, m eip712.Message) {
	w.vault.actions = append(w.vault.actions,
		evm.ActionEvent{Kind: kind, Block: w.polyHead(), Time: uint64(now), Message: m})
}
