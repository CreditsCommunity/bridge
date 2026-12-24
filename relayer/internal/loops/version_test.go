package loops_test

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// A build whose hash Registry does not admit is told so, and nothing is paused for it.
func TestUnadmittedBuildAlarms(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	watch(t, e)
	if e.alarm(loops.AlarmVersionUnadmitted) {
		t.Fatalf("admitted build: %v", e.L.Alarms)
	}
	e.L.Version, e.L.Alarms = "9.9.9", nil
	watch(t, e)
	if !e.alarm(loops.AlarmVersionUnadmitted) || c.pauseKind() != 0 || !e.L.WatchdogOK {
		t.Fatalf("pause %d, ok %v: %v", c.pauseKind(), e.L.WatchdogOK, e.L.Alarms)
	}
}
