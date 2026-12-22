package sim

import (
	"context"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

var _ contracts.BondDeposits = (*bondsView)(nil)

// BondDeposit is Bonds' getBondDeposit.
func (v *bondsView) BondDeposit(_ context.Context, node [32]byte) (out units.CS, err error) {
	v.read(func(m *bondsModel) { out = units.CS(m.deposits[node].units) })
	return out, nil
}
