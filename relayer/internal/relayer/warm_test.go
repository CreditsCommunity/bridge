package relayer_test

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"

	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

// Once the restart checks have passed, the lane's reader of Token has read the pause, once: the first order asks and
// pays nothing. Before they pass it is not read, and checks made again pay nothing.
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
	if n := reads(); n != 0 {
		t.Fatal("read before the restart checks", n)
	}
	must(t, l.x.r.Recover(ctx))
	l.x.r.WaitWarm()
	if n := reads(); n != 1 {
		t.Fatal("reads after the restart checks", n)
	}
	if _, err := lane.Pause(ctx); err != nil || reads() != 1 {
		t.Fatal("the question before a send:", reads(), err)
	}
	must(t, l.x.r.Recover(ctx))
	l.x.r.WaitWarm()
	if n := reads(); n != 1 {
		t.Fatal("read again", n)
	}
}
