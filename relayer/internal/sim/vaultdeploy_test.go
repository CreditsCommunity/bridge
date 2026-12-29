package sim_test

import (
	"errors"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// As on a chain: before the block of its deploy (the one finalized at the world's start) the vault's address holds no code, and
// what a read answers does not decode.
func TestNoVaultBeforeItsDeployBlock(t *testing.T) {
	const deployBlock = 50_000_000 - 3 // the head at Start less the default FinalityLag
	w := world(3, 0)
	w.Advance(time.Minute)
	vault := w.VaultReader()
	if _, err := vault.Values(ctx, deployBlock-1); !errors.Is(err, evm.ErrBadData) {
		t.Fatal(err)
	}
	if _, err := vault.Values(ctx, deployBlock); err != nil {
		t.Fatal(err)
	}
}
