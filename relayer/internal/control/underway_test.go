package control_test

// `ctl pause` while the relayer's own send of the vault's pause is under way says what that send and the chain show,
// and never that it sent one.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// heldSubmitter's send takes until release; it then lands, or fails.
type heldSubmitter struct {
	evm.Submitter
	under, release chan struct{}
	fail           bool
}

func (s heldSubmitter) SubmitPause(c context.Context, u evm.SignedUpdate) ([]evm.PauseLane, common.Hash, error) {
	close(s.under)
	<-s.release
	if s.fail {
		return nil, common.Hash{}, errors.New("no source took it")
	}
	h, err := s.Submitter.Submit(c, u)
	return nil, h, err
}

func (s heldSubmitter) RefreshPauseState(context.Context) (bool, error) { return false, nil }

// thenRelease lets the send under way end a while after Token's leg, the one before the vault's.
type thenRelease struct {
	contracts.Token
	release chan struct{}
}

func (r thenRelease) PauseCall(c context.Context, reason string) error {
	err := r.Token.PauseCall(c, reason)
	time.AfterFunc(2*time.Second, func() { close(r.release) })
	return err
}

func TestPauseWhileASendIsUnderWay(t *testing.T) {
	for _, c := range []struct {
		name string
		fail bool
		says string
	}{{"it lands", false, "not sent by this command"}, {"it fails", true, "no source took it"}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			g := three(t)
			s, a := g.altered()
			p, err := s.Prepare(ctx, pauseAll())
			must(t, err)
			held := heldSubmitter{under: make(chan struct{}), release: make(chan struct{}), fail: c.fail}
			var own *loops.Env
			must(t, g.Nodes[0].r.Locked(func() error {
				own = g.Nodes[0].r.ControlEnv()
				b, err := own.Polygon.CommonFinalized(ctx)
				own.Finalized = b
				return err
			}))
			held.Submitter = own.Submitter
			own.Submitter = held
			done := make(chan error, 1)
			go func() { done <- loops.PauseStep(ctx, own, true) }()
			<-held.under
			a.change = func(e *loops.Env) { e.Ten.Token = thenRelease{e.Ten.Token, held.release} }
			r, err := s.Execute(ctx, p.ID, nil)
			must(t, err)
			<-done
			outcome(t, r, 1, "vault", control.Failed, c.says)
		})
	}
}
