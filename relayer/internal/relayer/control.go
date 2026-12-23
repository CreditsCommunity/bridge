package relayer

import (
	"context"
	"os"
	"path/filepath"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

// serveControl serves the operator's commands on control.socket; stop ends it and waits for it.
func (r *Relayer) serveControl(ctx context.Context) (stop func(), err error) {
	path := r.d.Cfg.Control.Socket
	if path == "" {
		return func() {}, nil
	}
	server, err := control.NewServer(path, control.NewService(r, control.Options{}), os.Getuid(),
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
