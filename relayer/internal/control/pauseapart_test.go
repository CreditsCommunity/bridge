package control_test

// `ctl pause` does not keep the vault's pause behind a hung Credits node, and says both of a vault that reads paused and
// of its own send that failed (re-review G7).

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// toldSubmitter closes sent when the pause is handed to it.
type toldSubmitter struct {
	evm.Submitter
	sent chan struct{}
}

func (s toldSubmitter) SubmitPause(c context.Context, u evm.SignedUpdate) ([]evm.PauseLane, common.Hash, error) {
	close(s.sent)
	h, err := s.Submitter.Submit(c, u)
	return nil, h, err
}

func (s toldSubmitter) RefreshPauseState(context.Context) (bool, error) { return false, nil }

// hangingToken's PauseCall takes until its context ends; before says that the vault's pause was sent by then.
type hangingToken struct {
	contracts.Token
	sent   chan struct{}
	before *bool
}

func (h hangingToken) PauseCall(c context.Context, _ string) error {
	select {
	case <-h.sent:
		*h.before = true
	case <-c.Done():
	}
	<-c.Done()
	return c.Err()
}

func TestPauseVaultDoesNotWaitForAHungNode(t *testing.T) {
	t.Parallel()
	g := three(t)
	s, a := g.altered()
	p, err := s.Prepare(ctx, pauseAll())
	must(t, err)
	before := false
	a.change = func(e *loops.Env) {
		sent := make(chan struct{})
		e.Submitter = toldSubmitter{e.Submitter, sent}
		e.Ten.Token = hangingToken{e.Ten.Token, sent, &before}
	}
	command, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	r, err := s.Execute(command, p.ID, nil)
	must(t, err)
	outcome(t, r, 1, "vault", control.Sent, "a source accepted it")
	if !before || len(r.Sent) != 2 || r.Sent[0].Contract != "Token" || r.Sent[0].Outcome == control.Sent {
		t.Fatalf("the vault's pause before Token's ended: %v; %+v", before, r.Sent)
	}
}

// pausedByAnother reads as paused in the latest block.
type pausedByAnother struct{ evm.VaultReader }

func (pausedByAnother) PausedLatest(context.Context) (bool, bool, error) { return true, false, nil }

func TestPauseSaysAFailedSendBesideAPausedVault(t *testing.T) {
	t.Parallel()
	g := three(t)
	s, a := g.altered()
	p, err := s.Prepare(ctx, pauseAll())
	must(t, err)
	under, release := make(chan struct{}), make(chan struct{})
	sends := &loops.PauseSends{}
	a.change = func(e *loops.Env) {
		e.Sends = sends
		real := e.Submitter
		e.Submitter = heldSubmitter{real, under, release, true}
		// the relayer's own send, under way
		go func() {
			own := *e
			_ = loops.PauseStep(ctx, &own, true)
		}()
		<-under
		e.Submitter = real
		e.Vault = pausedByAnother{e.Vault}
		e.Ten.Token = thenRelease{e.Ten.Token, release}
	}
	r, err := s.Execute(ctx, p.ID, nil)
	must(t, err)
	outcome(t, r, 1, "vault", control.Failed, "not sent by this command")
	for _, part := range []string{"shows a pause", "no source took it"} {
		if !strings.Contains(r.Sent[1].Detail, part) {
			t.Fatalf("%q does not say %q", r.Sent[1].Detail, part)
		}
	}
}
