package contracts

import (
	"context"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const mBondDeposit = "getBondDeposit"

// BondDeposits reads what a node wallet has paid to Bonds and not yet bound; the adapter of NewBonds is one.
type BondDeposits interface {
	// BondDeposit is 0 when there is none.
	BondDeposit(ctx context.Context, nodeWallet [32]byte) (units.CS, error)
}

var _ BondDeposits = (*bonds)(nil)

// BondDeposit implements BondDeposits: getBondDeposit answers amount|at, "" for none.
func (b *bonds) BondDeposit(ctx context.Context, nodeWallet [32]byte) (units.CS, error) {
	s, err := b.text(ctx, mBondDeposit, credits.VString(b58(nodeWallet)))
	if err != nil || s == "" {
		return 0, err
	}
	return parseOne(s, 2, func(r *record, v *units.CS) {
		*v = r.cs()
		r.u64()
	})
}
