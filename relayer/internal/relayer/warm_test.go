package relayer_test

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"

	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

// In the running relayer, once the restart checks have passed, the lane's reader of Token reads the pause, once: the
// first order asks and pays nothing. Restart checks made by anything else, as an operator's command makes them, pay
// nothing.
func TestTheLanesPauseIsReadAfterTheRestartChecks(t *testing.T) {
	t.Parallel()
	var reads func() int
	var lane contracts.Token
	l := newLaneOf(t, 3, nil)
	l.x.change = func(d *relayer.Deps) {
		d.GuardTen = d.Ten
		d.Ten.Token, reads = l.g.W.OwnToken(l.x.i)
		lane = d.Ten.Token
	}
	l.x.restart(t)
	must(t, l.x.r.Recover(ctx))
	l.x.r.WaitWarm()
	if n := reads(); n != 0 {
		t.Fatal("read by restart checks of no running relayer", n)
	}
	l.x.restart(t)
	running, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- l.x.r.Run(running) }()
	defer func() {
		stop()
		<-done
	}()
	for end := time.Now().Add(time.Minute); reads() == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not read", l.x.r.Alarms())
		}
	}
	for range 3 {
		if _, err := lane.Pause(ctx); err != nil || reads() != 1 {
			t.Fatal("the question before a send:", reads(), err)
		}
	}
}
