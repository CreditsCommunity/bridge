package loops_test

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// lying is a source whose Deposit log of one block carries another amount.
type lying struct {
	evm.Source
	block  uint64
	amount *big.Int
}

func (l lying) FilterLogs(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	logs, err := l.Source.FilterLogs(ctx, q)
	for i := range logs {
		if logs[i].BlockNumber == l.block {
			l.amount.FillBytes(logs[i].Data[:32])
		}
	}
	return logs, err
}

// badVault makes every source of e report another amount for deposit id (made one a block at the start), which no
// real vault does.
func badVault(t *testing.T, e *env, id int, amount string) *big.Int {
	t.Helper()
	v, ok := new(big.Int).SetString(amount, 10)
	if !ok {
		t.Fatal(amount)
	}
	m, err := evm.NewMulti([]evm.Source{lying{e.W.Source(0), polygonBlock(id), v},
		lying{e.W.Source(1), polygonBlock(id), v}})
	must(t, err)
	e.L.Polygon = m
	return v
}
