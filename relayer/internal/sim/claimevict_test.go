package sim

// The eviction of a CS claim nobody could deliver (spec 5.7.3, N8, P4, R4): from 768 claims up only, after 180 days
// untouched; its CS go to the dust and with it to a later pot, and nothing gives them back to the wallet. The
// contract's own rule is CsClaims (contracts/credits/src/exchange), tested in ClaimsTest.

import (
	"context"
	"errors"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// fullClaims is a world whose claim table holds n claims of 2 CS: of the stale wallet untouched since t0, of the
// others 1 ms younger.
func fullClaims(t *testing.T, n int) (w *World, m *exchangeModel, stale [32]byte, t0 int64) {
	t.Helper()
	w = NewWorld(Options{})
	m, t0 = w.exchange(), w.headTimeMs()
	stale = word32("claim", 0)
	for i := range n {
		at := t0
		if i > 0 {
			at++
		}
		if !m.creditClaim(word32("claim", i), 2*oneCS, at, true) {
			t.Fatal("not credited", i)
		}
	}
	return w, m, stale, t0
}

func claimable(t *testing.T, w *World, wallet [32]byte) int64 {
	t.Helper()
	v, err := w.Exchange(0).CsClaimable(context.Background(), wallet)
	if err != nil {
		t.Fatal(err)
	}
	return int64(v)
}

func TestClaimStaysUntil180DaysUntouched(t *testing.T) {
	w, m, stale, t0 := fullClaims(t, maxClaims)
	newcomer := word32("newcomer", 0)
	if m.room(newcomer, t0+claimEvictMs-1) || m.creditClaim(newcomer, 3*oneCS, t0+claimEvictMs-1, true) {
		t.Fatal("1 ms before the 180 days a claim gave way")
	}
	if claimable(t, w, stale) != 2*oneCS || m.dust != 0 {
		t.Fatal(claimable(t, w, stale), m.dust)
	}
}

func TestClaimIsNotEvictedWhileTheTableHasRoom(t *testing.T) {
	w, m, stale, t0 := fullClaims(t, maxClaims-reservedSlots-1)
	if !m.creditClaim(word32("newcomer", 0), 3*oneCS, t0+2*claimEvictMs, true) {
		t.Fatal("no room")
	}
	if claimable(t, w, stale) != 2*oneCS || m.dust != 0 {
		t.Fatal(claimable(t, w, stale), m.dust)
	}
}

func TestClaimEvictedAt180DaysIsGoneForItsWallet(t *testing.T) {
	w, m, stale, t0 := fullClaims(t, maxClaims)
	newcomer, at := word32("newcomer", 0), t0+claimEvictMs
	if !m.creditClaim(newcomer, 3*oneCS, at, true) {
		t.Fatal("no room after 180 days")
	}
	if claimable(t, w, stale) != 0 || claimable(t, w, newcomer) != 3*oneCS || m.dust != 2*oneCS {
		t.Fatal(claimable(t, w, stale), claimable(t, w, newcomer), m.dust)
	}
	// nothing to deliver, nor for the wallet to collect
	err := w.Exchange(0).DeliverCs(context.Background(), stale)
	if !errors.Is(err, contracts.ErrRefused) {
		t.Fatal(err)
	}
	m = w.exchange() // a refused call rolls the model back to a copy
	// a later credit opens a new claim, with nothing of the old one; it takes the place of the next oldest
	if !m.creditClaim(stale, 5*oneCS, at+1, true) || claimable(t, w, stale) != 5*oneCS || m.dust != 4*oneCS {
		t.Fatal(claimable(t, w, stale), m.dust)
	}
	// the dust joins the pot of the epoch at the next roll
	epoch := m.epoch(at + epochMs)
	m.begin(&callCtx{w: w, now: at + epochMs})
	p := m.pots[epoch]
	if m.dust != 0 || p == nil || p.pot != 4*oneCS {
		t.Fatal(m.dust, p)
	}
}

// S1-1: at 768 claims a buyer without a claim waits at most 180 days for a claim nobody can deliver.
func TestStaleClaimGivesWayFrom768(t *testing.T) {
	w, m, stale, t0 := fullClaims(t, maxClaims-reservedSlots)
	newcomer := word32("newcomer", 0)
	if m.room(newcomer, t0+claimEvictMs-1) {
		t.Fatal("room 1 ms before the 180 days")
	}
	if !m.room(newcomer, t0+claimEvictMs) || !m.creditClaim(newcomer, 3*oneCS, t0+claimEvictMs, false) {
		t.Fatal("no room after 180 days")
	}
	if claimable(t, w, stale) != 0 || m.dust != 2*oneCS || len(m.claims) != maxClaims-reservedSlots {
		t.Fatal(claimable(t, w, stale), m.dust, len(m.claims))
	}
}
