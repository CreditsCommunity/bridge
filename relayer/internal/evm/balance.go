package evm

import (
	"context"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

// BalanceAt is the POL (in wei) of a at block, which every source must answer alike.
func (m *Multi) BalanceAt(ctx context.Context, a common.Address, block *big.Int) (*big.Int, error) {
	if block == nil || block.Sign() < 0 || !block.IsUint64() {
		return nil, fmt.Errorf("evm: balance needs a block number")
	}
	all, err := ask(ctx, m, "balance", func(ctx context.Context, s Source) (*big.Int, error) {
		return s.BalanceAt(ctx, a, new(big.Int).Set(block))
	})
	if err != nil {
		return nil, err
	}
	for i, b := range all {
		if b == nil || b.Sign() < 0 {
			return nil, fmt.Errorf("%w: balance (source %d)", ErrBadData, i+1)
		}
		if b.Cmp(all[0]) != 0 {
			return nil, fmt.Errorf("%w: balance at block %v, sources 1 and %d", ErrDisagree, block, i+1)
		}
	}
	return new(big.Int).Set(all[0]), nil
}
