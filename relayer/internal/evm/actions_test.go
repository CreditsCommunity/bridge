package evm

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
)

// The events of the Gov-approved actions, decoded from the vault's logs.
func TestActionEventsDecode(t *testing.T) {
	e := submitEnv(t)
	n := func(v ...int64) (out []any) {
		for _, x := range v {
			out = append(out, big.NewInt(x))
		}
		return out
	}
	entry := func(name string, block uint64, topics []common.Hash, args ...any) types.Log {
		data, err := vaultABI.Events[name].Inputs.NonIndexed().Pack(args...)
		if err != nil {
			t.Fatal(err)
		}
		h, err := e.a.HeaderByNumber(ctx, new(big.Int).SetUint64(block))
		if err != nil {
			t.Fatal(err)
		}
		return types.Log{Address: vaultAddr, Topics: append([]common.Hash{vaultABI.Events[name].ID}, topics...),
			Data: data, BlockNumber: block, BlockHash: h.Hash(), Index: uint(block),
			TxHash: common.BigToHash(new(big.Int).SetUint64(block))}
	}
	nonce := []common.Hash{common.BigToHash(big.NewInt(1))}
	logs := []types.Log{
		entry("CapSet", 10, nonce, append(n(500, 100), uint64(9))...),
		entry("MigrationSet", 11, []common.Hash{common.BytesToHash(target.Bytes())}, uint64(9)),
		entry("MinDepositSet", 12, nil, n(5)...),
		entry("GasParamsSet", 13, nonce, n(1, 2, 3, 4, 5)...),
	}
	e.a.logs, e.b.logs = logs, logs
	got, err := NewVaultReader(newMulti(e.a, e.b), vaultAddr).Actions(ctx, 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	want := []eip712.Message{eip712.Cap{Cap: big.NewInt(500), DailyCap: big.NewInt(100)},
		eip712.Migration{Target: target}, eip712.MinDeposit{Amount: big.NewInt(5)},
		eip712.GasParams{GasFee: big.NewInt(1), GasPoolTarget: big.NewInt(2), MaxRefundPerTx: big.NewInt(3),
			MaxRefundGasPrice: big.NewInt(4), MaxRefundPerHour: big.NewInt(5)}}
	kinds := []string{"cap", "migration", "mindeposit", "gasparams"}
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for i, a := range got {
		if a.Kind != kinds[i] || a.Block != uint64(10+i) || eip712.HashStruct(a.Message) != eip712.HashStruct(want[i]) {
			t.Errorf("%d: %+v", i, a)
		}
	}
}
