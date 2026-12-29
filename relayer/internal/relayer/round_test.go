package relayer_test

import (
	"context"
	"sync"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

type roundTest struct{}

// rounding is a chain that marks rounds as a node does, and keeps the heads it was given.
type rounding struct {
	credits.Chain
	mu    sync.Mutex
	heads []int64 // of the rounds, by their number
	seen  []int   // the numbers of the rounds Token's pause was read in
}

func (r *rounding) Round(ctx context.Context, head int64) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.heads = append(r.heads, head)
	return context.WithValue(ctx, roundTest{}, len(r.heads)-1)
}

type roundToken struct {
	contracts.Token
	of *rounding
}

func (t roundToken) Pause(ctx context.Context) (contracts.PauseState, error) {
	// what is read outside a step (the restart checks) has no mark, and is not taken from the cache
	if n, ok := ctx.Value(roundTest{}).(int); ok {
		t.of.mu.Lock()
		t.of.seen = append(t.of.seen, n)
		t.of.mu.Unlock()
	}
	return t.Token.Pause(ctx)
}

func (r *rounding) take() (seen []int, heads []int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen, r.seen = r.seen, nil
	return seen, append([]int64(nil), r.heads...)
}

// Every run of a step reads in a round of its own, marked with the head of the step's values.
func TestEachRunOfAStepIsARound(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	rounds := &rounding{Chain: g.W.Chain()}
	x.change = func(d *relayer.Deps) {
		d.Chain, d.GuardTen = rounds, d.Ten
		d.GuardTen.Token = roundToken{d.Ten.Token, rounds}
	}
	x.restart(t)
	x.cycle(t)
	first, _ := rounds.take()
	g.W.AdvanceCreditsBlocks(3)
	x.cycle(t)
	second, heads := rounds.take()
	if len(first) == 0 || len(second) == 0 {
		t.Fatal(len(first), len(second))
	}
	for _, n := range second {
		if heads[n] <= 0 {
			t.Fatal("no head", heads[n])
		}
		for _, m := range first {
			if n == m {
				t.Fatal("a round is kept from a run to the next", first, second)
			}
		}
	}
}
