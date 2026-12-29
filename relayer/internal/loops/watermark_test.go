package loops_test

// Review G3, I-1: a cursor moves past what a contract shows at the head only once that reading is deep.

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

type nextShown struct {
	contracts.Custody
	next *uint64
}

func (n nextShown) NextWithdrawalID(context.Context) (uint64, error) { return *n.next, nil }

func TestBurnCursorWaitsForDepthOfCustodyNext(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 100*usd)
	c.burn(t, 10*usd)
	c.burn(t, 10*usd)
	c.deep(t)
	e := c.Envs[0]
	next := uint64(2) // of a block that is replaced
	e.L.Ten.Custody = nextShown{e.L.Ten.Custody, &next}
	e.refresh(t)
	must(t, loops.BurnStep(ctx, e.L))
	if v := e.cursor(t, store.CurNextBurnToCertify); v != 0 {
		t.Fatal("cursor moved on a head read:", v)
	}
	next = 0
	e.refresh(t)
	must(t, loops.BurnStep(ctx, e.L))
	for id := range uint64(2) {
		if _, ok := e.signed(t, cert.Burn, id); !ok {
			t.Fatal("not signed", id)
		}
	}
}

func TestBurnCursorFollowsCustodyNextOnceDeep(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 100*usd)
	e := c.Envs[0]
	next := uint64(5)
	e.L.Ten.Custody = nextShown{e.L.Ten.Custody, &next}
	e.refresh(t)
	must(t, loops.BurnStep(ctx, e.L))
	c.W.AdvanceCreditsBlocks(10)
	e.refresh(t)
	must(t, loops.BurnStep(ctx, e.L))
	if v := e.cursor(t, store.CurNextBurnToCertify); v != 5 {
		t.Fatal("cursor", v)
	}
}

type appliedShown struct {
	contracts.Token
	below *uint64
}

func (a appliedShown) OrdersApplied(ctx context.Context) (contracts.Window, error) {
	w, err := a.Token.OrdersApplied(ctx)
	w.MintedBelow = *a.below
	return w, err
}

func TestMintOrderCursorWaitsForDepthOfTokenWindow(t *testing.T) {
	t.Parallel()
	c := minted(t)
	c.W.AdvanceCreditsBlocks(20)
	e := c.Envs[0]
	below := uint64(1) // of a block that is replaced
	e.L.Ten.Token = appliedShown{e.L.Ten.Token, &below}
	e.orderStep(t)
	if v := e.cursor(t, store.CurNextOrderToCertify); v != 0 {
		t.Fatal("cursor moved on a head read:", v)
	}
	below = 0
	e.L.WatchdogOK = true
	e.orderStep(t)
	c.run(t, 3)
	if _, ok := e.signed(t, cert.MintOrder, 0); !ok {
		t.Fatal("never signed")
	}
}

type creditShown struct {
	contracts.Exchange
	on *bool
}

func (s creditShown) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	if *s.on && (t == cert.ExchangeCredit && key == "0" || t == cert.BandDay) {
		return contracts.CertDone{State: "applied"}, nil
	}
	return s.Exchange.CertDone(ctx, t, key)
}

func TestCreditCursorWaitsForDepthOfApplied(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.toExchange(t, wallet(1), 5*usd)
	x.settle(t)
	e := x.Envs[0]
	on := true // of a block that is replaced
	e.L.Ten.Exchange = creditShown{e.L.Ten.Exchange, &on}
	e.refresh(t)
	must(t, loops.CreditStep(ctx, e.L))
	if v := e.cursor(t, store.CurNextCreditToCertify); v != 0 {
		t.Fatal("cursor moved on a head read:", v)
	}
	on = false
	e.refresh(t)
	must(t, loops.CreditStep(ctx, e.L))
	if _, ok := e.signed(t, cert.ExchangeCredit, 0); !ok {
		t.Fatal("never signed")
	}
}

func TestBandDayCursorWaitsForDepthOfApplied(t *testing.T) {
	t.Parallel()
	b := newBand(t)
	b.ask(t, 1, 110_000)
	b.buy(t, 0, 111*usd)
	b.to(t, 2, time.Hour)
	e := b.Envs[0]
	on := true // of a block that is replaced
	e.L.Ten.Exchange = creditShown{e.L.Ten.Exchange, &on}
	b.step(t, 0)
	if v := e.cursor(t, store.CurBandDay); v != 0 {
		t.Fatal("day passed on a head read:", v)
	}
	on = false
	b.step(t, 0)
	if _, ok := b.signedBand(t, 0, 1); !ok {
		t.Fatal("never signed")
	}
}
