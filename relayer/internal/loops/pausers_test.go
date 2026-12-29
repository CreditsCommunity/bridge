package loops

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// The pausers of Token are kept from one look to the next, a restart included. Only what was read again can drop one:
// a replaced block, or a week gone by.
func TestPausersKept(t *testing.T) {
	now := int64(1) << 40
	a, b := [32]byte{1: 1}, [32]byte{2: 2}
	row := func(who [32]byte, seq, ms int64) credits.ContractTx {
		return credits.ContractTx{ID: credits.TxID{Seq: seq}, Kind: credits.KindCall, Method: "pause", Source: who,
			TimeMs: ms, State: credits.StateSuccess, StateTx: credits.TxID{Seq: seq + 1}}
	}
	other := credits.ContractTx{ID: credits.TxID{Seq: 5000}, Kind: credits.KindCall, Source: [32]byte{9}, TimeMs: now}
	old := other
	old.ID.Seq = 10
	chain := &floodedChain{below: []credits.ContractTx{row(a, 4900, now), old}}
	e := pauseEnv(t, chain, &pauseToken{}, 0)
	want := func(step string, at int64, who ...[32]byte) {
		t.Helper()
		restarted := *e
		got := restarted.tokenPausers(context.Background(), at)
		if len(got) != len(who) {
			t.Fatal(step, len(got), "pausers")
		}
		for _, w := range who {
			if !got[w] {
				t.Fatal(step, "lost", w[:3])
			}
		}
	}
	want("first look", now, a)
	chain.below = []credits.ContractTx{row(b, 5001, now), other, row(a, 4900, now), old}
	want("a second pauser", now, a, b)
	chain.below = []credits.ContractTx{other, row(a, 4900, now), old}
	want("its block replaced", now, a)
	chain.below = []credits.ContractTx{old}
	want("that block too", now)
	chain.below = []credits.ContractTx{other, row(a, 4900, now), old}
	want("back", now, a)
	// the strangers' rows are later blocks, more of them than are read
	chain.flood = pauseScanPages*wdPage + 500
	want("a history longer than is read", now, a)
	want("a week on", now+(pauseCooldown+time.Hour).Milliseconds())
}
