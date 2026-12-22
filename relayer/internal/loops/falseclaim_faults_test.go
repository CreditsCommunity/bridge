//go:build faults

package loops_test

import (
	"slices"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// Four of seven relayers withhold FalseClaim: it is never applied, and the three honest ones say so.
func TestFalseClaimWithheldByMajorityAlarms(t *testing.T) {
	t.Parallel()
	c := newProver(t, 7)
	for i := range 4 {
		e := c.Envs[i]
		e.fault(t, "withhold=FalseClaim")
		c.wire(e)
		token := c.W.Address(cert.TargetToken)
		e.L.Cfg.Contracts.Token = base58Of(token)
	}
	c.falsify(t, 4, c.W.Identities[1].Signer, 100)
	c.signFalse(t, c.Envs...)
	for range 3 {
		c.pipe(t)
	}
	c.jump(t, time.Hour+time.Minute)
	for i, e := range c.Envs {
		e.falseClaims(t)
		if got := slices.Contains(e.L.Alarms, "slash-withheld"); got != (i >= 4) {
			t.Fatal(i, e.L.Alarms)
		}
	}
	if len(c.W.Relays(cert.FalseClaim)) != 0 || c.slashID(t, 1) >= 0 {
		t.Fatal("applied", c.W.Relays(cert.FalseClaim))
	}
}
