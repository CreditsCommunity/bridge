package loops

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
)

// The rules of UsdcVault and GasPoolLib on the actions Gov approves, at their bounds.
func TestVaultRefusal(t *testing.T) {
	t.Parallel()
	const usdc = 1_000_000
	r := vaultRules{vault: common.HexToAddress("0x1"), cap: 100_000 * usdc, daily: 10_000 * usdc, targetHasCode: true}
	founders := r
	founders.founderRule = true
	noCode := r
	noCode.targetHasCode = false
	capOf := func(c, d int64) eip712.Message {
		return eip712.Cap{Cap: big.NewInt(c * usdc), DailyCap: big.NewInt(d * usdc)}
	}
	gas := func(i int, over int64) eip712.Message {
		v := make([]*big.Int, 5)
		for j := range v {
			v[j] = new(big.Int).Set(maxGas[j])
		}
		v[i].Add(v[i], big.NewInt(over))
		return eip712.GasParams{GasFee: v[0], GasPoolTarget: v[1], MaxRefundPerTx: v[2], MaxRefundGasPrice: v[3],
			MaxRefundPerHour: v[4]}
	}
	other := common.HexToAddress("0x2")
	cases := []struct {
		name string
		m    eip712.Message
		r    vaultRules
		ok   bool
	}{
		{"twice", capOf(200_000, 20_000), r, true},
		{"over twice", capOf(200_001, 20_000), r, false},
		{"daily over twice", capOf(200_000, 20_001), r, false},
		{"cut", capOf(10, 2), r, true},
		{"daily over a fifth", capOf(100, 21), r, false},
		{"zero", capOf(0, 0), r, false},
		{"above MAX_CAP", capOf(1_000_001, 1), vaultRules{cap: 1 << 60, daily: 1 << 60}, false},
		{"founders above FOUNDER_CAP", capOf(20_001, 100), founders, false},
		{"founders at FOUNDER_CAP", capOf(20_000, 100), founders, true},
		{"minDeposit floor", eip712.MinDeposit{Amount: big.NewInt(usdc)}, r, true},
		{"minDeposit below", eip712.MinDeposit{Amount: big.NewInt(usdc - 1)}, r, false},
		{"minDeposit ceiling", eip712.MinDeposit{Amount: big.NewInt(1000 * usdc)}, r, true},
		{"minDeposit above", eip712.MinDeposit{Amount: big.NewInt(1000*usdc + 1)}, r, false},
		{"minDeposit missing", eip712.MinDeposit{}, r, false},
		{"migration", eip712.Migration{Target: other}, r, true},
		{"migration without code", eip712.Migration{Target: other}, noCode, false},
		{"migration to itself", eip712.Migration{Target: r.vault}, r, false},
		{"block", eip712.Block{}, r, true},
		{"gas at caps", gas(0, 0), r, true},
	}
	for i := range 5 {
		cases = append(cases, struct {
			name string
			m    eip712.Message
			r    vaultRules
			ok   bool
		}{"gas above cap", gas(i, 1), r, false})
	}
	for _, c := range cases {
		if reason := vaultRefusal(c.m, c.r); (reason == "") != c.ok {
			t.Errorf("%s: %q", c.name, reason)
		}
	}
}
