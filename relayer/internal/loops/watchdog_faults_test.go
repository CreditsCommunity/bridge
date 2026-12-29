//go:build faults

package loops_test

import "testing"

func TestSpuriousPauseFault(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.faulty(t, 0, "spurious-pause")
	watch(t, e)
	if c.pauseKind() != 1 {
		t.Fatalf("%v", e.L.Alarms)
	}
}
