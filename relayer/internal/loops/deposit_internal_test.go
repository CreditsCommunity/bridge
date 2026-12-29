package loops

import (
	"math/big"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// Every amount is checked before it is converted to units: an out-of-range one is an error, never a panic.
func TestMintFactRefusesAmountsOutOfRange(t *testing.T) {
	t.Parallel()
	huge := new(big.Int).Lsh(big.NewInt(1), 200)
	for _, amount := range []*big.Int{big.NewInt(-1), big.NewInt(0), big.NewInt(maxDeposit + 1), huge, new(big.Int).Neg(huge)} {
		for _, wrong := range []bool{false, true} {
			if _, err := mintFact(evm.Deposit{CreditsTo: [32]byte{1}, Amount: amount, MaxCsPrice: big.NewInt(0)}, wrong); err == nil {
				t.Fatalf("amount %s taken", amount)
			}
		}
	}
	if _, err := mintFact(evm.Deposit{CreditsTo: [32]byte{1}, Amount: big.NewInt(maxDeposit), MaxCsPrice: huge}, false); err == nil {
		t.Fatal("price taken")
	}
}
