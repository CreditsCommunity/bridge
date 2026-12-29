//go:build faults

package loops_test

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// 2 of 7 sign a flag no source raised: never a majority, so the relayer stays as it is.
func TestSpuriousFlagFaultMinorityNoEffect(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	for _, e := range c.Envs[:2] {
		e.fault(t, "false-cert=RelayerFlag")
	}
	c.atDepth(t, c.Envs, loops.FlagStep, loops.StatusStep)
	var keys []string
	for _, p := range c.Envs[0].Pipe.Pending() {
		if p.Type == cert.RelayerFlag {
			keys = append(keys, p.Key)
		}
	}
	if len(keys) != 1 {
		t.Fatal(keys)
	}
	if _, ok := c.Envs[1].signedKey(t, cert.RelayerFlag, keys[0]); !ok {
		t.Fatal("the two faulty ones sign the same")
	}
	c.pipe(t)
	c.pipe(t)
	if len(c.W.Relays(cert.RelayerFlag)) != 0 {
		t.Fatal(c.W.Relays(cert.RelayerFlag))
	}
	for i := range 7 {
		if r := c.relayerOf(t, i); r.Status != contracts.RelayerActive || r.InactiveReasons != 0 {
			t.Fatal(i, r.Status, r.InactiveReasons)
		}
	}
}
