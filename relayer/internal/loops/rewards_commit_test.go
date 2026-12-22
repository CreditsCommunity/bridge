package loops_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// The blocks replaced reach below the state kept to go back to: that one is gone from the history too, so the history
// is read again from the start, after restarts too, and the payload is right.
func TestHistoryThatLostTheKeptState(t *testing.T) {
	t.Parallel()
	c, source := mintedEpoch(t)
	e := c.Envs[0]
	e.L.HistoryRows, e.L.HistoryPages = 20, 2
	base := mintRows(t, c)[4] + 100
	var junkRows []credits.ContractTx
	for i := range int64(400) {
		call, outcome := junk(int(i), base+6*i, base+6*i+1, "relay", shortRelay()...)
		junkRows = append(junkRows, call, outcome)
	}
	c.W.AdvanceCreditsBlocks(3000)
	e.L.Chain = junkChain{e.L.Chain, c.W.Address(cert.TargetMint), junkRows}
	gone := false
	payload, _ := c.signMintInSteps(t, e, func(int) {
		if gone {
			e.restart()
			return
		}
		raw, ok, err := e.Store.Report("rewards-inputs/mint/check")
		must(t, err)
		var kept struct {
			State struct{ Last struct{ ID credits.TxID } }
		}
		if ok {
			must(t, json.Unmarshal(raw, &kept))
		}
		// the place reached is well past a state kept among these rows
		if kept.State.Last.ID.Seq < base || e.readTo(t, "rewards-inputs/mint") < kept.State.Last.ID.Seq+200 {
			return
		}
		from := kept.State.Last.ID.Seq
		gone = true
		e.L.Chain = shownChain{e.L.Chain, func(r credits.ContractTx) bool { return r.ID.Seq >= from && r.ID.Seq < base+2400 }}
	})
	if !gone || !strings.HasSuffix(source, "|"+payload) {
		t.Fatalf("gone %v, %q of %q", gone, payload, source)
	}
}

// A step is stored whole or not at all: an outcome learnt is not kept when the place reached is not.
func TestHistoryStepIsStoredWhole(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	for range 2 {
		c.mint(t, 100_000_000)
	}
	c.W.AdvanceCreditsBlocks(20)
	e := c.Envs[0]
	at := mintRows(t, c)[1] + 300                                        // the outcome is not deep yet
	waits, _ := junk(0, mintRows(t, c)[0], at, "relay", shortRelay()...) // never gets an outcome, so the next call stays behind it
	call, outcome := junk(1, mintRows(t, c)[0], at, "relay", shortRelay()...)
	e.L.Chain = junkChain{e.L.Chain, c.W.Address(cert.TargetMint), []credits.ContractTx{waits, call, outcome}}
	e.run(t, loops.ParticipationStep)
	if e.openCalls(t) == 0 || e.readTo(t, "rewards-inputs/mint") >= at {
		t.Fatalf("%d waiting, read to %d", e.openCalls(t), e.readTo(t, "rewards-inputs/mint"))
	}
	c.W.AdvanceCreditsBlocks(300)
	e.L.Store = fullStore{e.Store, "rewards-inputs/mint"}
	e.run(t, loops.ParticipationStep, loops.ParticipationStep, loops.ParticipationStep)
	e.run(t, loops.ParticipationStep)
	last := e.readTo(t, "rewards-inputs/mint")
	head, tail := e.queue(t)
	for n := head; n < tail; n++ {
		raw, ok, err := e.Store.Report("rewards-inputs/mint/open/" + strconv.FormatUint(n, 10))
		must(t, err)
		var o struct{ StateTx credits.TxID }
		if !ok {
			t.Fatalf("call %d gone", n)
		}
		must(t, json.Unmarshal(raw, &o))
		if o.StateTx.Seq > last {
			t.Fatalf("outcome of block %d kept, history stored to %d", o.StateTx.Seq, last)
		}
	}
}

// queue is where the waiting calls of Mint's history start and end.
func (e *env) queue(t *testing.T) (head, tail uint64) {
	t.Helper()
	raw, _, err := e.Store.Report("rewards-inputs/mint")
	must(t, err)
	var s struct {
		Now struct{ Head, Tail uint64 }
	}
	must(t, json.Unmarshal(raw, &s))
	return s.Now.Head, s.Now.Tail
}
