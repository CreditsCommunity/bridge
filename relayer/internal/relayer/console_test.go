// The web console in the running relayer (plan Task 41).
package relayer_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// withConsole restarts x with a console on listen.
func withConsole(t *testing.T, x *node, listen string) {
	t.Helper()
	file := filepath.Join(x.dir, "console.token")
	must(t, os.WriteFile(file, []byte(strings.Repeat("5a", 32)+"\n"), 0o600))
	x.change = func(d *relayer.Deps) {
		d.Cfg.Control.ConsoleListen, d.Cfg.Control.ConsoleTokenFile = listen, file
	}
	x.restart(t)
}

// running runs x until f says it has seen enough, then stops it.
func running(t *testing.T, x *node, f func() bool) {
	t.Helper()
	run, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- x.r.Run(run) }()
	deadline := time.After(60 * time.Second)
	for !f() {
		select {
		case err := <-done:
			t.Fatal("run ended", err)
		case <-deadline:
			t.Fatal("not seen", x.r.Alarms(), x.logs.String())
		case <-time.After(50 * time.Millisecond):
		}
	}
	cancel()
	must(t, <-done)
}

func TestRunServesTheConsole(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	addr := l.Addr().String()
	l.Close()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	withConsole(t, x, addr)
	client := &http.Client{Timeout: time.Second}
	running(t, x, func() bool {
		resp, err := client.Get("http://" + addr + "/login")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	if _, err := client.Get("http://" + addr + "/login"); err == nil {
		t.Fatal("the console outlived the run")
	}
}

func TestConsoleThatCannotStartIsAnAlarm(t *testing.T) {
	t.Parallel()
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer taken.Close()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	withConsole(t, x, taken.Addr().String())
	x.forget()
	running(t, x, func() bool { return x.alarm(relayer.AlarmConsoleDown) && len(x.steps()) > 0 })
}
