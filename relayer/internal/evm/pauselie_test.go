package evm

import (
	"testing"

	"github.com/ethereum/go-ethereum/core/types"
)

// One source that lies about the funds gets no small-limit pause signed while another takes the full one.
func TestPauseOneLyingSourceGetsOnlyFullBytes(t *testing.T) {
	e := submitEnv(t)
	var signed []uint64
	note := func(tx *types.Transaction) { signed = append(signed, tx.Gas()) }
	e.a.sendFn = func(tx *types.Transaction) error { return ErrInsufficientFunds }
	s := e.restarted(t, NewMemorySentLog()) // never read the state: it is unknown
	lanes, _, err := s.SubmitPause(ctx, pauseUpdate)
	if err != nil || lanes[1].Err != nil {
		t.Fatal(err, lanes)
	}
	for _, tx := range append(e.a.sent, e.b.sent...) {
		note(tx)
	}
	for _, g := range signed {
		if g != maxPauseGas {
			t.Fatalf("a small-limit transaction was signed: %v", signed)
		}
	}
	if !lanes[0].ShortOfFunds {
		t.Fatal(lanes[0])
	}
}
