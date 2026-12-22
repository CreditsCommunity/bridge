//go:build faults

package loops_test

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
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
	honest := c.Envs[4:]
	c.judged(t, honest...)
	c.jump(t, time.Hour+time.Minute)
	watch(t, honest...)
	for i, e := range honest {
		if !e.alarm(loops.AlarmSlashWithheld) || e.alarm(loops.AlarmWatchdogFailure) {
			t.Fatal(i+4, e.L.Alarms)
		}
	}
	if p := c.W.PauseState(); p.Kind != 0 {
		t.Fatalf("paused: %+v", p)
	}
	if len(c.W.Relays(cert.FalseClaim)) != 0 || c.slashID(t, 1) >= 0 {
		t.Fatal("applied", c.W.Relays(cert.FalseClaim))
	}
}
