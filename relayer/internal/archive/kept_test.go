package archive

import (
	"context"
	"errors"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// A parked pass that is stopped goes on from where it was, also before any checkpoint.
func TestStoppedParkedReplayGoesOn(t *testing.T) {
	w := newWorld(cert.TargetToken)
	for range 20 {
		w.call("park")
	}
	a := New(openStore(t), nil, nil, func() contracts.Ten { return contracts.Ten{Token: liveToken{w: w}} },
		Options{Chain: w, Replayer: w.replayer(), Contracts: map[cert.Target][32]byte{cert.TargetToken: w.contract}})
	t.Cleanup(a.Close)
	calls := 0
	w.onCall = func() {
		if calls++; calls == 5 || calls == 10 {
			a.mu.Lock()
			a.preemptParked()
			a.mu.Unlock()
		}
	}
	all := []uint64{0, 19}
	if _, err := a.ParkedRows(context.Background(), all); !errors.Is(err, ErrReplaying) {
		t.Fatal(err)
	}
	got, err := parkedOf(t, a, all...)
	must(t, err)
	if len(got) != 2 || w.engines != 3 || calls != 20 {
		t.Fatalf("%d buckets, %d passes, %d calls run of 20", len(got), w.engines, calls)
	}
}
