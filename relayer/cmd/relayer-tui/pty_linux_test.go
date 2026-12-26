package main

// The real program in a pseudo-terminal of 80x24, against a fake relayer behind a real socket.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sys/unix"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

// openPTY gives the two ends of a new terminal of w by h.
func openPTY(t *testing.T, w, h int) (master, slave *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skip("no pseudo-terminal here:", err)
	}
	t.Cleanup(func() { master.Close() })
	fd := int(master.Fd())
	must(t, unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0))
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	must(t, err)
	slave, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	must(t, err)
	must(t, unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: uint16(w), Row: uint16(h)}))
	return master, slave
}

type output struct {
	mu  sync.Mutex
	all bytes.Buffer
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.all.String()
}

func (o *output) read(f *os.File) {
	buf := make([]byte, 4096)
	for {
		n, err := f.Read(buf)
		o.mu.Lock()
		o.all.Write(buf[:n])
		o.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// wait gives the program time to draw text.
func (o *output) wait(t *testing.T, text string) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if strings.Contains(ansi.Strip(o.String()), text) {
			return
		}
	}
	t.Fatalf("%q was not drawn:\n%q", text, o.String())
}

// config is the example configuration with the test's socket and keys.
func testConfigFile(t *testing.T, dir, socket, keys string) string {
	t.Helper()
	example, err := os.ReadFile("../../config.example.toml")
	must(t, err)
	text := string(example)
	for key, value := range map[string]string{"socket": socket, "dir": keys, "node_key_file": keys + "/node.key",
		"signer_key_file": keys + "/signer.key", "submitter_key_file": keys + "/submitter.key",
		"node_data_dir": dir + "/node", "registry": "11111111111111111111111111111112",
		"bonds": "11111111111111111111111111111113", "polygon_wallet": "0x" + strings.Repeat("11", 20)} {
		at := regexp.MustCompile(`(?m)^#? ?`+key+` = .*$`).FindAllStringIndex(text, -1)
		if len(at) == 0 {
			t.Fatal("the example has no", key)
		}
		// publish has a dir of its own
		text = text[:at[0][0]] + fmt.Sprintf("%s = %q", key, value) + text[at[0][1]:]
	}
	path := filepath.Join(dir, "config.toml")
	must(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

func TestTheProgramInATerminal(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the program")
	}
	dir, err := os.MkdirTemp("", "p")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	bin := filepath.Join(dir, "relayer-tui")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	keys := filepath.Join(dir, "keys")
	must(t, os.MkdirAll(keys, 0o700))
	socket, secret := filepath.Join(dir, "control", "ctl.sock"), filepath.Join(keys, control.SecretFile)
	f := newFake()
	f.Result = control.Result{Sent: []control.SentCall{{Contract: "Token", Method: "pause", Outcome: control.Sent}}}
	server, err := control.NewServer(socket, f, os.Getuid(), secret)
	must(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		must(t, <-done)
	})

	master, slave := openPTY(t, 80, 24)
	cmd := exec.Command(bin, "-config", testConfigFile(t, dir, socket, keys))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.Env = []string{"TERM=xterm-256color", "NO_COLOR=1", "HOME=" + dir}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	must(t, cmd.Start())
	slave.Close()
	t.Cleanup(func() { cmd.Process.Kill() }) //nolint:errcheck // already gone
	out := &output{}
	go out.read(master)
	send := func(keys string) {
		t.Helper()
		_, err := master.WriteString(keys)
		must(t, err)
	}
	out.wait(t, "relayer 3: Active")
	send("\x10") // ctrl+p
	out.wait(t, "proceed? [y/N]")
	time.Sleep(1500 * time.Millisecond) // the question is read
	send("y")
	out.wait(t, "Token.pause: sent")
	send("\r")
	out.wait(t, "Relayer: Home")
	send("q")
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		must(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("it does not quit:", out.String())
	}
	if f.executedCount() != 1 {
		t.Fatal("executed", f.executedCount())
	}
	all := out.String()
	real, err := os.ReadFile(secret)
	must(t, err)
	if strings.Contains(all, strings.TrimSpace(string(real))) {
		t.Fatal("the secret is on the terminal")
	}
	// no title is set, and with NO_COLOR no colour
	if m := regexp.MustCompile("\x1b\\][012];|\x1b\\[[0-9;]*(3[0-7]|38;|4[0-7]|48;|9[0-7])[0-9;]*m").FindString(all); m != "" {
		t.Fatalf("%q written", m)
	}
}
