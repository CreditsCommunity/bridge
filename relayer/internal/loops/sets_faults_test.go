//go:build faults

package loops_test

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

func TestDropCopyFaultLagMeasured(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	for _, e := range c.Envs {
		e.fault(t, "drop-copy=Attest")
	}
	c.rotate(t, 1, newKey(t))
	r, _, err := c.W.Registry(0).SignerSetRecord(ctx, 1)
	must(t, err)
	c.deepSets(t, c.Envs...)
	c.pipe(t)
	c.pipe(t)
	e := c.Envs[0]
	e.sets(t)
	lags := loops.CopyLags(e.L)
	if len(lags) != 1 || lags[cert.TargetAttest] != (loops.Lag{Behind: 1, SinceMs: r.RecordedAtMs}) {
		t.Fatalf("%+v", lags)
	}
}
