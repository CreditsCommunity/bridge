package loops_test

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

type lagging struct {
	evm.Source
	notAfter uint64
}

func (s lagging) FinalizedHeader(ctx context.Context) (*types.Header, error) {
	h, err := s.Source.FinalizedHeader(ctx)
	for err == nil && h.Time > s.notAfter {
		h, err = s.Source.HeaderByNumber(ctx, new(big.Int).Sub(h.Number, big.NewInt(1)))
	}
	return h, err
}

type hookedMint struct {
	*slowMint
	during *func()
}

func (m hookedMint) Window(ctx context.Context) (contracts.Window, error) {
	if f := *m.during; f != nil && calledBy(".checkMints") {
		*m.during = nil
		f()
	}
	return m.slowMint.Window(ctx)
}

// A genuine mint seen late in a slow run, then a source that lags a little.
func TestReviewGenuineMintLooksBeyondDeposits(t *testing.T) {
	c := funded(t, 3)
	e := c.Envs[0]
	m := newSlowMint(e.L.Ten.Mint, 0)
	e.L.Ten.Mint = m
	var dep uint64
	var depAtMs int64
	// during the run, after the head was read: 30 s pass, a deposit is made, finalized and minted
	during := func() {
		c.W.Advance(30 * time.Second)
		depAtMs = c.W.Clock.Now().UnixMilli()
		dep = c.W.Deposit(user(1), 10*usd, 0)
		c.W.Advance(10 * time.Second)
		m.forged = &dep
	}
	e.L.Ten.Mint = hookedMint{m, &during}
	must(t, e.L.Refresh(ctx))
	found, err := loops.RunWatchdog(ctx, e.L)
	t0 := e.L.Health.HeadTimeMs
	t.Logf("run 1: head %d, deposit %d at +%d ms, found %v err %v", t0, dep, depAtMs-t0, found, err)
	// run 2: a source is behind, by less than the deposit: later than the first sight, older than the deposit
	c.jump(t, 20*time.Second)
	full := e.L.Polygon
	multi, err := evm.NewMulti([]evm.Source{c.W.Source(0), lagging{c.W.Source(1), uint64(t0/1000) + 20}})
	must(t, err)
	e.L.Polygon = multi
	must(t, e.L.Refresh(ctx))
	found, err = loops.RunWatchdog(ctx, e.L)
	e.L.Polygon = full
	t.Logf("run 2: found %+v err %v", found, err)
	for _, f := range found {
		if f.Check == "mint-beyond-deposits" {
			t.Fatal("a genuine mint is a failure")
		}
	}
}
