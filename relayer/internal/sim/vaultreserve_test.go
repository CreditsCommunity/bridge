package sim

// The vault's reserved head during a pause (F1-2): the contract's own tests are in Pause.t.sol.

import (
	"math/big"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

func TestPausedClaimIgnoresTheReservedHead(t *testing.T) {
	s := &vaultState{userUsdc: 10_000_000_000, dailyCap: 2_000_000_000,
		queue: []evm.QueuedClaim{{Amount: big.NewInt(2_000_000_000), UnlockTime: 100}}}
	if got := s.claimReserve(200, false); got != 2_000_000_000 {
		t.Fatal("not paused: the head reserves", got)
	}
	if got := s.claimReserve(200, true); got != 0 {
		t.Fatal("paused: the head must reserve nothing", got)
	}
}
