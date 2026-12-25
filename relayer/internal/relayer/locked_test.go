package relayer_test

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// An operation of the operator that arrives while the relayer closes must not run on it: Close has stopped the
// steps and the store is closed next.
func TestNothingRunsUnderTheLockOfAClosedRelayer(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	must(t, x.r.Locked(func() error { return nil }))
	x.r.Close()
	ran := false
	if err := x.r.Locked(func() error { ran = true; return nil }); err == nil || ran {
		t.Fatalf("ran %v under the lock of a closed relayer: %v", ran, err)
	}
}
