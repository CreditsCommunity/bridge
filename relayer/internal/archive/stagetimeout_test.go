package archive

import (
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

// A stage that does not answer does not hold the caller.
func TestStageAnswerHasADeadline(t *testing.T) {
	landlockABI(t)
	old := stageTimeout
	stageTimeout = time.Nanosecond
	defer func() { stageTimeout = old }()
	cmd := exec.Command("/bin/true")
	cmd.Dir, cmd.Env = t.TempDir(), []string{}
	if _, _, err := startConfined(cmd, confinement{}); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
}
