package control_test

import (
	"context"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

type otherBondsGenesis struct{ contracts.Bonds }

func (otherBondsGenesis) Genesis(context.Context) ([32]byte, bool, error) {
	return [32]byte{1}, true, nil
}

// The check of Bonds' genesis is asked again when the plan runs: one that differs by then, and nothing is sent.
func TestLockBondAsksTheGenesisAgain(t *testing.T) {
	t.Parallel()
	g := three(t)
	s, a := g.altered()
	p, err := s.Prepare(ctx, control.Op{Kind: "lock-bond"})
	must(t, err)
	a.change = func(e *loops.Env) { e.Ten.Bonds = otherBondsGenesis{e.Ten.Bonds} }
	r, err := s.Execute(ctx, p.ID, nil)
	if err == nil || !strings.Contains(err.Error(), "do not lock") || len(r.Sent) != 0 {
		t.Fatal(r.Sent, err)
	}
	if _, err := s.Prepare(ctx, control.Op{Kind: "lock-bond"}); err == nil || !strings.Contains(err.Error(), "do not lock") {
		t.Fatal(err)
	}
}
