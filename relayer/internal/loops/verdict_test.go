package loops

import "testing"

// A watchdog that did not finish holds what a failed one and an open suspicion hold, in every step's Env.
func TestNoVerdictIsAFailureAndAnOpenSuspicion(t *testing.T) {
	cycle := &Env{WatchdogOK: true}
	cycle.NoVerdict()
	step := &Env{}
	step.Adopt(cycle)
	if step.WatchdogOK || !step.openSuspicion {
		t.Fatal(step.WatchdogOK, step.openSuspicion)
	}
	step.AdoptVerdict(&Env{WatchdogOK: true})
	if !step.WatchdogOK || step.openSuspicion {
		t.Fatal("the verdict of a finished watchdog", step.WatchdogOK, step.openSuspicion)
	}
	step.AdoptVerdict(&Env{openSuspicion: true})
	if !step.openSuspicion {
		t.Fatal("the suspicion is not taken")
	}
}
