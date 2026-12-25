package control_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/control/controltest"
)

// Serve must not return while a request is under way: run.go closes the relayer and its store right after it, and an
// execute that goes on then would send with a relayer that is closing.
func TestServeWaitsForTheRequestUnderWay(t *testing.T) {
	dir := short(t)
	socket, secret := filepath.Join(dir, "control", "ctl.sock"), filepath.Join(dir, "ctl.secret")
	inside, release := make(chan struct{}), make(chan struct{})
	f := &controltest.Fake{Plan: func(op control.Op) (control.Plan, error) {
		close(inside)
		<-release
		return control.Plan{ID: "p1", Op: op}, nil
	}}
	s, err := control.NewServer(socket, f, os.Getuid(), secret)
	must(t, err)
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- s.Serve(c) }()
	client, err := control.Dial(socket, secret)
	must(t, err)
	answered := make(chan error, 1)
	go func() {
		_, err := client.Prepare(context.Background(), control.Op{Kind: "lock-bond"})
		answered <- err
	}()
	<-inside
	cancel()
	select {
	case err := <-served:
		t.Fatal("Serve returned with a request under way: ", err)
	case <-time.After(7 * time.Second): // longer than the wait of the shutdown itself
	}
	close(release)
	select {
	case err := <-served:
		must(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the server does not stop")
	}
	<-answered
}
