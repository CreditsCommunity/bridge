package loops_test

import (
	"context"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// evictingMint no longer lists any order.
type mintGetters = contracts.Mint // contracts.Mint has a method Mint

type evictingMint struct{ mintGetters }

func (evictingMint) OrdersFrom(context.Context, uint64, int) ([]contracts.OrderRecord, error) {
	return nil, nil
}

type orderArchive struct {
	loops.Records
	rec archive.Record
	err error
}

func (a orderArchive) Get(_ context.Context, src archive.Source, id uint64) (archive.Record, error) {
	if src != archive.Orders || id != a.rec.ID {
		return archive.Record{}, archive.ErrNotFound
	}
	return a.rec, a.err
}

// An order Mint evicted before this relayer saw it is signed from the archive (plan Decision 26, review M-3).
func TestEvictedOrderIsFetchedFromTheArchive(t *testing.T) {
	t.Parallel()
	c := minted(t)
	o, ok, err := c.W.Mint(0).Order(ctx, 0)
	must(t, err)
	if !ok {
		t.Fatal("no order")
	}
	head, err := c.W.Chain().Sync(ctx)
	must(t, err)
	c.W.AdvanceCreditsBlocks(20)
	rec := archive.Record{Source: archive.Orders, ID: 0, Seq: head.LastBlock, Final: true, Order: &o}
	e := c.Envs[0]
	e.L.Ten.Mint = evictingMint{e.L.Ten.Mint}
	for _, wait := range []error{archive.ErrReplaying, archive.ErrUnverified} {
		e.L.Records = orderArchive{rec: rec, err: wait}
		e.orderStep(t)
		if _, ok := e.signed(t, cert.MintOrder, 0); ok || e.alarm(loops.AlarmOrderMissing) {
			t.Fatal("while the archive looks:", ok, e.L.Alarms)
		}
	}
	e.L.Records = orderArchive{rec: rec}
	e.orderStep(t)
	f, ok := e.signed(t, cert.MintOrder, 0)
	if !ok || f.FieldsText() != o.Fact().FieldsText() || e.alarm(loops.AlarmOrderMissing) {
		t.Fatal(ok, e.L.Alarms)
	}
}
