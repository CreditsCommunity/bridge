package harness

import (
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// sudo suspends itself when its command is stopped, and only a SIGCONT of its own brings it back: a program run as
// another user that was stopped across a jump must still end on SIGTERM.
func TestStopAfterStopAndContinue(t *testing.T) {
	const user = "nobody"
	if err := exec.Command("sudo", "-n", "-u", user, "true").Run(); err != nil {
		t.Skip("needs sudo without a password")
	}
	p, err := start(user, nil, filepath.Join(t.TempDir(), "sleep.log"), "", "sleep", "613.7")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Kill()
	time.Sleep(time.Second)
	p.signal(syscall.SIGSTOP)
	time.Sleep(time.Second)
	p.signal(syscall.SIGCONT)
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
}
