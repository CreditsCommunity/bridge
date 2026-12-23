package pipeline_test

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

type exitBonds struct {
	contracts.Bonds
	exit *int64
}

func (b exitBonds) Bond(context.Context, [32]byte) (contracts.Bond, bool, error) {
	return contracts.Bond{Locked: true, ExitNonce: *b.exit, ClearedExitNonce: -1, SlashID: -1}, true, nil
}

// A BondClear whose exit is no longer the bond's (its relayer applied and bonded again) is refused for good: it is not
// sent again. One whose exit the copy has not reached yet goes on being tried.
func TestBondClearOfAPastExitIsDropped(t *testing.T) {
	r := newRig(t, 5, 0)
	n := r.nodes[0]
	exit := int64(-1)
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Bonds = exitBonds{ten.Bonds, &exit}
		return ten
	}
	n.build()
	clearOf := func(nonce uint64) cert.Fact {
		f, err := cert.NewBondClear(r.w.Identities[2].NodeWallet, nonce, uint64(r.w.NowMs()))
		must(t, err)
		r.sign(pipeline.Item{Fact: f, Targets: []cert.Target{cert.TargetBonds}}, 0, 1, 2, 3)
		return f
	}
	// the copy is at nonce 0
	past, ahead := clearOf(0), clearOf(1)
	n.collect()
	for range 12 {
		n.run()
		r.w.Advance(25 * time.Hour)
	}
	if got := n.state(cert.BondClear, past.Key(), cert.TargetBonds); got.State != store.RelayFinal || got.Answer != "superseded" {
		t.Fatalf("past: %+v", got)
	}
	if got := n.state(cert.BondClear, ahead.Key(), cert.TargetBonds); got.State == store.RelayFinal || got.Refusals < 3 {
		t.Fatalf("ahead: %+v", got)
	}
	for _, relay := range r.w.Relays(cert.BondClear) {
		if relay.Key == past.Key() {
			t.Fatal("sent", relay)
		}
	}
}
