package relayer_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// genesisURL is an own URL that answers answer for the genesis file.
type genesisURL struct {
	publish.PeerFetcher
	answer error
}

func (g genesisURL) Cert(ctx context.Context, base string, t cert.Type, key string) (publish.CertFile, error) {
	if t == cert.Genesis {
		return publish.CertFile{}, g.answer
	}
	return g.PeerFetcher.Cert(ctx, base, t, key)
}

// Review g5-rereview N-1: only an answered "not there" clears the mark of a new store.
func TestNewStoreMarkStaysWithoutANotThere(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		answer      error
		unreachable bool
		marked      bool
	}{
		"not there":        {answer: publish.ErrPeerNotFound},
		"serves a genesis": {answer: nil, marked: true},
		"does not answer":  {answer: errors.New("timeout"), marked: true},
		"unreachable":      {answer: errors.New("timeout"), unreachable: true},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t, sim.Options{Relayers: 3, Founders: 3}, 1)
			x := g.Nodes[0]
			x.change = func(d *relayer.Deps) {
				d.Own = genesisURL{d.Own, c.answer}
				d.Cfg.Relayer.OwnURLUnreachable = c.unreachable
			}
			x.r.Close()
			x.start(t)
			must(t, x.r.Recover(ctx))
			got, err := x.st.Flag("genesis/own-url-unchecked")
			must(t, err)
			if got != c.marked {
				t.Fatal("marked:", got)
			}
		})
	}
}

// Review G5 M-4: the loops that run long read the verdict of the present cycle.
func TestVerdictIsThatOfThePresentCycle(t *testing.T) {
	t.Parallel()
	g := three(t)
	x := g.Nodes[0]
	g.run(t, 2)
	if !x.r.Verdict() {
		t.Fatal("no verdict after good cycles")
	}
	d := g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	g.run(t, 8)
	if !g.W.Minted(d) {
		t.Fatal("not minted")
	}
	_, err := g.W.ToExchange(user(1), 10_000_000, 0)
	must(t, err)
	g.W.ForceShortfall()
	g.run(t, 3)
	if x.r.Verdict() {
		t.Fatal("the verdict is still ok")
	}
}
