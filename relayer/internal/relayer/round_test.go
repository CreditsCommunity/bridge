package relayer_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

type rounds struct {
	mu       sync.Mutex
	marks    []time.Time
	unmarked int
}

func (r *rounds) take() (marks []time.Time, unmarked int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	marks, r.marks = r.marks, nil
	unmarked, r.unmarked = r.unmarked, 0
	return marks, unmarked
}

type roundToken struct {
	contracts.Token
	seen *rounds
}

func (t roundToken) Pause(ctx context.Context) (contracts.PauseState, error) {
	mark, ok := credits.RoundOf(ctx)
	t.seen.mu.Lock()
	if ok {
		t.seen.marks = append(t.seen.marks, mark)
	} else {
		t.seen.unmarked++
	}
	t.seen.mu.Unlock()
	return t.Token.Pause(ctx)
}

// Every run of a step reads in a round of its own.
func TestEachRunOfAStepIsARound(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	seen := &rounds{}
	x.change = func(d *relayer.Deps) { d.GuardTen = d.Ten; d.GuardTen.Token = roundToken{d.Ten.Token, seen} }
	x.restart(t)
	x.cycle(t)
	first, unmarked := seen.take()
	time.Sleep(time.Millisecond)
	x.cycle(t)
	second, again := seen.take()
	if len(first) == 0 || len(second) == 0 || unmarked+again != 0 {
		t.Fatal(len(first), len(second), unmarked, again)
	}
	if !slices.MinFunc(second, time.Time.Compare).After(slices.MaxFunc(first, time.Time.Compare)) {
		t.Fatal("a mark is kept from a run to the next", first, second)
	}
}
