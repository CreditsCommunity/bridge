package sim

import (
	"context"
	"slices"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// getApplied of Token and Exchange: the record hashes of the last 256 applied records.

func heldOf(w *World, f cert.Fact) contracts.AppliedHash {
	return contracts.AppliedHash{Hash: f.StructHash(w.bridge), Held: true}
}

// appliedTarget is what Token and Exchange share here.
type appliedTarget interface {
	Relay(context.Context, cert.Signed) (contracts.RelayResult, error)
	RelayMany(context.Context, cert.Type, []cert.Signed) ([]contracts.EntryAnswer, error)
	Applied(context.Context, uint64, int) ([]contracts.AppliedHash, error)
}

// appliedRingOf checks one target: relay and relayMany write, a skipped entry does not, a later id takes the slot.
func appliedRingOf(t *testing.T, w *World, target appliedTarget, typ cert.Type, fact func(id uint64) cert.Fact) {
	t.Helper()
	none := contracts.AppliedHash{}
	read := func(id uint64, n int) []contracts.AppliedHash {
		t.Helper()
		return ok[[]contracts.AppliedHash](t)(target.Applied(bctx, id, n))
	}
	expect := func(id uint64, want ...contracts.AppliedHash) {
		t.Helper()
		if got := read(id, len(want)); !slices.Equal(got, want) {
			t.Fatalf("from %d: %v, want %v", id, got, want)
		}
	}
	expect(0, none, none)
	if _, err := target.Relay(bctx, w.Sign(fact(255), both...)); err != nil {
		t.Fatal(err)
	}
	list := signed(w, both, fact(1), fact(255), fact(256), fact(2))
	list[3] = w.Sign(fact(2), 0)
	if got := answers(t, w)(target.RelayMany(bctx, typ, list)); got != "applied,done,limit,signature" {
		t.Fatal(got)
	}
	expect(0, none, heldOf(w, fact(1)), none)
	expect(254, none, heldOf(w, fact(255)), none)
	if _, err := target.Relay(bctx, w.Sign(fact(0), both...)); err != nil {
		t.Fatal(err)
	}
	expect(0, heldOf(w, fact(0)))
	if _, err := target.Relay(bctx, w.Sign(fact(256), both...)); err != nil {
		t.Fatal(err)
	}
	expect(0, none)
	expect(256, heldOf(w, fact(256)))
	expect(512, none)
	if got := read(0, 256); len(got) != 256 {
		t.Fatal(len(got))
	}
	for _, n := range []int{0, 257} {
		if _, err := target.Applied(bctx, 0, n); err == nil {
			t.Fatal("taken", n)
		}
	}
}

func TestTokenAppliedHashes(t *testing.T) {
	w := NewWorld(Options{})
	appliedRingOf(t, w, w.Token(0), cert.MintOrder,
		func(id uint64) cert.Fact { return orderFact(id, wallet(1), usdc) })
	// blocked: the hash is of the certificate, not of what was paid
	w.token().blocked = true
	f := mustFact(cert.NewMintOrder(3, wallet(1), usdc, 0, usdc, 0))
	if _, err := w.Token(0).Relay(bctx, w.Sign(f, both...)); err != nil {
		t.Fatal(err)
	}
	if got := ok[[]contracts.AppliedHash](t)(w.Token(0).Applied(bctx, 3, 1)); got[0] != heldOf(w, f) {
		t.Fatal(got)
	}
}

func TestExchangeAppliedHashes(t *testing.T) {
	w := NewWorld(Options{})
	e := w.Exchange(0)
	appliedRingOf(t, w, e, cert.ExchangeCredit,
		func(id uint64) cert.Fact { return creditFact(id, 1, wallet(1), usdc) })
	// a skipped credit (above the cap of its kind) is applied, and kept
	f := creditFact(3, 1, wallet(1), 101*usdc)
	if _, err := e.Relay(bctx, w.Sign(f, both...)); err != nil {
		t.Fatal(err)
	}
	if got := ok[[]contracts.AppliedHash](t)(e.Applied(bctx, 3, 1)); got[0] != heldOf(w, f) {
		t.Fatal(got)
	}
}
