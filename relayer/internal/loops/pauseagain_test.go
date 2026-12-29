package loops_test

// A vault pause whose reads and signature are cut by their short time is done once more in the same cycle, with a longer
// one (re-review G7 N-1).

import (
	"context"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// slowNonce answers the pause's nonce after d, or fails when its caller's time is up first.
type slowNonce struct {
	evm.VaultReader
	d time.Duration
}

func (v slowNonce) PauseNonce(c context.Context, s common.Address, block uint64) (uint64, error) {
	if err := slow(c, v.d); err != nil {
		return 0, err
	}
	return v.VaultReader.PauseNonce(c, s, block)
}

func TestACutVaultPauseIsSignedInTheSameCycle(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		failures []loops.Failure
		slow     func(evm.VaultReader) evm.VaultReader
	}{
		{"not critical, every read slow", []loops.Failure{{Check: "shortfalls"}},
			func(v evm.VaultReader) evm.VaultReader { return slowVault{v, 3 * time.Second} }},
		{"critical, the nonce slow", criticalFailure,
			func(v evm.VaultReader) evm.VaultReader { return slowNonce{v, 20 * time.Second} }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cluster, e, _ := pausable(t)
			e.L.Limit = nil // the real times
			real := e.L.Vault
			e.L.Vault = c.slow(real)
			if err := loops.PauseFor(ctx, e.L, c.failures); err != nil {
				t.Fatal(err)
			}
			e.L.Vault = real
			if !cluster.vaultPaused(t) {
				t.Fatal("the vault is not paused")
			}
		})
	}
}
