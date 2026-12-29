package harness

import (
	"os/exec"
	"testing"
)

// The hook of a network that stays up ends its own run.sh, by its process id, and no other.
func TestHookEndsItsOwnRun(t *testing.T) {
	out, err := exec.Command("python3", "-B", "../test_credits_hook.py").CombinedOutput()
	if err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
}
