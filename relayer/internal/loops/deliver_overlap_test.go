package loops_test

// Review of the night's fixes, I-1: Deliver runs on past its cycle, beside the Credits step of the next one, and both
// write the report of the deliveries. Neither may undo what the other wrote.

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

type hookedExchange struct {
	contracts.Exchange
	before func()
}

func (h *hookedExchange) CsClaimable(ctx context.Context, w [32]byte) (units.CS, error) {
	if f := h.before; f != nil {
		h.before = nil
		f()
	}
	return h.Exchange.CsClaimable(ctx, w)
}

type hookedToken struct {
	contracts.Token
	before func()
}

func (h *hookedToken) Credit(ctx context.Context, id uint64) (contracts.CreditRecord, bool, error) {
	if f := h.before; f != nil {
		h.before = nil
		f()
	}
	return h.Token.Credit(ctx, id)
}

// CreditsFrom is the read Credits makes now, by pages.
func (h *hookedToken) CreditsFrom(ctx context.Context, id uint64, n int) ([]contracts.CreditRecord, error) {
	if f := h.before; f != nil {
		h.before = nil
		f()
	}
	return h.Token.CreditsFrom(ctx, id, n)
}

// twoDepositors is a relayer with the first depositor queued, its delay drawn and past, and the second depositor's
// conversion ready for the next CreditStep.
func twoDepositors(t *testing.T) (*xcluster, *env) {
	t.Helper()
	x := newExchange(t, 3)
	x.sell(t, wallet(1), 10000*cs, 100_000)
	x.W.Deposit(user(1), 100*usd, 0)
	x.finalize()
	x.run(t, 3)
	x.settle(t)
	for _, e := range x.Envs {
		must(t, loops.CreditStep(ctx, e.L))
	}
	x.pipe(t)
	x.deliver(t, 0) // the delay is drawn
	x.W.Deposit(user(2), 100*usd, 0)
	x.finalize()
	x.run(t, 3)
	x.settle(t)
	x.W.Advance(61 * time.Second)
	e := x.Envs[0]
	e.refresh(t)
	return x, e
}

func depositors(t *testing.T, e *env) loops.Deliveries {
	t.Helper()
	raw, _, err := e.Store.Report("deliveries")
	must(t, err)
	var book struct{ Depositors loops.Deliveries }
	must(t, json.Unmarshal(raw, &book))
	return book.Depositors
}

// The second depositor is queued while Deliver reads the first one's claim: it stays queued.
func TestCreditsQueueWhileDeliverReads(t *testing.T) {
	t.Parallel()
	_, e := twoDepositors(t)
	aside := *e.L // the step's own Env
	h := &hookedExchange{Exchange: e.L.Ten.Exchange}
	aside.Ten.Exchange = h
	ran := false
	h.before = func() { ran = true; must(t, loops.CreditStep(ctx, e.L)) }
	must(t, loops.DeliverStep(ctx, &aside))
	u := user(2)
	if _, ok := depositors(t, e)[base58.Encode(u[:])]; !ran || !ok {
		t.Fatalf("Credits ran during Deliver: %v; second depositor queued: %v (%v)", ran, ok, depositors(t, e))
	}
}

// Deliver sends and stores its wait while Credits reads: the wait is not undone.
func TestDeliverSendsWhileCreditsReads(t *testing.T) {
	t.Parallel()
	_, e := twoDepositors(t)
	aside := *e.L
	credits := *e.L
	h := &hookedToken{Token: e.L.Ten.Token}
	credits.Ten.Token = h
	ran := false
	h.before = func() { ran = true; must(t, loops.DeliverStep(ctx, &aside)) }
	must(t, loops.CreditStep(ctx, &credits))
	book := depositors(t, e)
	u1, u2 := user(1), user(2)
	first, ok := book[base58.Encode(u1[:])]
	if !ran || !ok || first.NotBeforeMs <= e.L.View.NowMs {
		t.Fatalf("Deliver ran during Credits: %v; the first depositor's wait after the send: %+v, now %d", ran, first,
			e.L.View.NowMs)
	}
	if _, ok := book[base58.Encode(u2[:])]; !ok {
		t.Fatalf("second depositor not queued: %v", book)
	}
}
