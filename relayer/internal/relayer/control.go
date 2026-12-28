package relayer

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/console"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/links"
)

// linksTimeout is that of one request of the reading of links.
const linksTimeout = 30 * time.Second

// options are of the operator's API. The links of an application are read on connections of their own, apart from
// those of the loops, and one reading at a time for the control socket and the console together.
func (r *Relayer) options() control.Options {
	r.linksOnce.Do(func() {
		if api := r.d.Cfg.Credits.NodeAPI; api != "" {
			r.links = links.NewCache(credits.Dial(api, linksTimeout), links.DefaultLimits)
		}
	})
	return control.Options{Links: r.links}
}

// serveControl serves the operator's commands on control.socket; stop ends it and waits for it.
func (r *Relayer) serveControl(ctx context.Context) (stop func(), err error) {
	path := r.d.Cfg.Control.Socket
	if path == "" {
		return func() {}, nil
	}
	server, err := control.NewServer(path, byOperator{control.NewService(r, r.options())}, os.Getuid(),
		filepath.Join(r.d.Cfg.Keys.Dir, control.SecretFile))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := server.Serve(ctx); err != nil {
			r.log.Error("the control socket stopped: the operator's commands do not answer", "error", err)
		}
	}()
	return func() { cancel(); <-done }, nil
}

// serveConsole serves the operator's web console on control.console_listen; stop ends it and waits for it. A console
// that cannot start or stops by itself is an alarm, never the end of the relayer.
func (r *Relayer) serveConsole(ctx context.Context) (stop func()) {
	cfg := r.d.Cfg.Control
	if cfg.ConsoleListen == "" {
		return func() {}
	}
	down := func(err error) {
		r.consoleDown.Store(true)
		r.log.Error("alarm "+AlarmConsoleDown, "critical", false, "details", err)
	}
	server, err := console.New(byOperator{control.NewService(r, r.options())}, cfg.ConsoleListen, cfg.ConsoleTokenFile,
		r.d.Clock)
	if err != nil {
		down(err)
		return func() {}
	}
	server.Log = r.log
	server.OnPanic = func(what string) { r.raise(AlarmConsolePanic, false, what) }
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := server.Serve(ctx); err != nil {
			down(err)
		}
	}()
	return func() { cancel(); <-done }
}
