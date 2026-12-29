package loops_test

// Review gate G5, I-4, second round: many rows above the deep block, and a block with more rows than a page.

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// mixedHistory is Mint's history with failed calls added in any block.
type mixedHistory struct {
	credits.Chain
	at   [32]byte
	junk []credits.ContractTx
	hide map[credits.TxID]bool
	next int32
}

func (c *mixedHistory) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if contract != c.at {
		return c.Chain.ContractTxs(ctx, contract, offset, limit)
	}
	all := slices.Clone(c.junk)
	for off := int64(0); ; off += 100 {
		rows, err := c.Chain.ContractTxs(ctx, contract, off, 100)
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
		if len(rows) < 100 {
			break
		}
	}
	all = slices.DeleteFunc(all, func(r credits.ContractTx) bool { return c.hide[r.ID] })
	slices.SortStableFunc(all, func(a, b credits.ContractTx) int {
		return cmp.Or(cmp.Compare(b.ID.Seq, a.ID.Seq), cmp.Compare(b.ID.Index, a.ID.Index))
	})
	from := min(offset, int64(len(all)))
	return all[from:min(from+limit, int64(len(all)))], nil
}

// add puts n failed calls, two rows each, in the block seq.
func (c *mixedHistory) add(n int, seq int64) {
	for range n {
		c.next++
		call := credits.ContractTx{ID: credits.TxID{Seq: seq, Index: 1000 + 2*c.next}, Kind: credits.KindCall,
			Method: "nothing", TimeMs: 1, State: credits.StatePending}
		c.junk = append(c.junk, call, credits.ContractTx{ID: credits.TxID{Seq: seq, Index: 1001 + 2*c.next},
			Kind: credits.KindState, StartTx: call.ID})
	}
}

func (c *cluster) head(t *testing.T) int64 {
	t.Helper()
	s, err := c.W.Chain().Sync(ctx)
	must(t, err)
	return s.LastBlock
}

type readState struct {
	Now struct {
		Last     struct{ ID credits.TxID }
		Complete bool
	}
}

func (e *env) mintRead(t *testing.T) readState {
	t.Helper()
	raw, _, err := e.Store.Report("rewards-inputs/mint")
	must(t, err)
	var s readState
	if len(raw) > 0 {
		must(t, json.Unmarshal(raw, &s))
	}
	return s
}

// 10 failed calls a second above the deep block, with honest mints among them, hold back no participation.
func TestJunkAboveTheDeepBlockHidesNoMint(t *testing.T) {
	t.Parallel()
	c, _ := mintedEpoch(t)
	e := c.Envs[0]
	h := &mixedHistory{Chain: e.L.Chain, at: c.W.Address(cert.TargetMint)}
	e.L.Chain = h
	// the record is seen once before: a participation is signed when it has stood at depth
	e.run(t, loops.ParticipationStep, loops.MintHistoryStep)
	// deposits made before, so that a mint takes no time of its own
	var ids []uint64
	for range 10 {
		ids = append(ids, c.W.Deposit([32]byte{31: 1}, 100_000_000, 0))
	}
	c.W.Advance(10 * time.Second)
	// a cycle every block, 2 s: 20 calls in each
	for i := range 30 {
		c.W.AdvanceCreditsBlocks(1)
		h.add(20, c.head(t))
		if i%3 == 0 {
			signed := c.W.Sign(c.W.MintFact(ids[i/3]), 0, 1, 2)
			must(t, c.W.Mint(0).Mint(ctx, signed.Fact, signed.Sigs))
		}
		e.run(t, loops.MintHistoryStep)
	}
	e.run(t, participate)
	if _, ok := c.signed(t, e.I, cert.Participation, "0:9"); !ok {
		t.Fatalf("not signed at the first tick, alarms %v", e.L.Alarms)
	}
}

// A block with 3,000 rows is read through, although rows are added between the readings.
func TestABlockOfManyPagesIsReadThrough(t *testing.T) {
	t.Parallel()
	c, _ := mintedEpoch(t)
	e := c.Envs[0]
	h := &mixedHistory{Chain: e.L.Chain, at: c.W.Address(cert.TargetMint)}
	e.run(t, loops.ParticipationStep)
	h.add(1500, c.head(t))
	c.W.AdvanceCreditsBlocks(20)
	e.L.Chain = h
	var at credits.TxID
	for step := range 8 {
		// a minute of blocks, five calls to each of 25
		for range 30 {
			c.W.AdvanceCreditsBlocks(1)
			if len(h.junk) < 3000+250*(step+1) {
				h.add(5, c.head(t))
			}
			e.refresh(t)
		}
		e.L.ResetMintPace()
		e.run(t, loops.MintHistoryStep)
		now := e.mintRead(t).Now.Last.ID
		if now.Seq < at.Seq || now.Seq == at.Seq && now.Index < at.Index {
			t.Fatalf("step %d: the reading went back from %v to %v", step, at, now)
		}
		at = now
	}
	if !e.mintRead(t).Now.Complete {
		t.Fatal("not read through", at)
	}
	e.run(t, loops.ParticipationStep)
	if _, ok := c.signed(t, e.I, cert.Participation, "0:9"); !ok {
		t.Fatalf("not signed, alarms %v", e.L.Alarms)
	}
}

// The row reached is gone from a block of many pages: the block is read from one side to the other, and then the
// history is read again.
func TestARowGoneFromABlockOfManyPagesIsLost(t *testing.T) {
	t.Parallel()
	c, _ := mintedEpoch(t)
	e := c.Envs[0]
	h := &mixedHistory{Chain: e.L.Chain, at: c.W.Address(cert.TargetMint), hide: map[credits.TxID]bool{}}
	h.add(30, c.head(t))
	c.W.AdvanceCreditsBlocks(20)
	e.L.Chain = h
	e.L.HistoryRows, e.L.HistoryPages = 4, 6
	step := func() credits.TxID {
		e.L.ResetMintPace()
		e.run(t, loops.MintHistoryStep)
		return e.mintRead(t).Now.Last.ID
	}
	block := h.junk[0].ID.Seq
	var at credits.TxID
	for i := 0; at.Seq != block; i++ {
		if at = step(); i > 100 {
			t.Fatal("the block is not reached", at)
		}
	}
	h.hide[at] = true
	for i := 0; ; i++ {
		if now := step(); now.Seq < block {
			break
		} else if i > 100 {
			t.Fatal("still at", now)
		}
	}
	for i := 0; !e.mintRead(t).Now.Complete; i++ {
		if step(); i > 200 {
			t.Fatal("not read again")
		}
	}
}

// More rows above the deep block than a step reads: the history is not read through, nothing is counted as if it were.
func TestRowsAboveTheDeepBlockBeyondAStepAreNotComplete(t *testing.T) {
	t.Parallel()
	c, _ := mintedEpoch(t)
	e := c.Envs[0]
	h := &mixedHistory{Chain: e.L.Chain, at: c.W.Address(cert.TargetMint)}
	e.L.Chain = h
	e.L.HistoryRows, e.L.HistoryPages = 10, 20
	step := func() bool {
		e.L.ResetMintPace()
		e.run(t, loops.MintHistoryStep)
		return e.mintRead(t).Now.Complete
	}
	for i := 0; !step(); i++ {
		if i > 100 {
			t.Fatal("not read")
		}
	}
	h.add(150, c.head(t))
	for range 5 {
		if step() {
			t.Fatal("complete with 300 rows above the deep block and 20 pages of 10")
		}
	}
	// deep now: read through
	c.W.AdvanceCreditsBlocks(20)
	for i := 0; !step(); i++ {
		if i > 100 {
			t.Fatal("not read again")
		}
	}
}
