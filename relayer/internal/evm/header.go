package evm

import (
	"context"

	"github.com/ethereum/go-ethereum/core/types"
)

// Header is the header of block n, once the sources agree on it: the time of an event is that of its block.
func (m *Multi) Header(ctx context.Context, n uint64) (*types.Header, error) {
	return m.header(ctx, n)
}
