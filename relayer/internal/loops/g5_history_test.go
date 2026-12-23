package loops_test

// Review gate G5, I-4: a relayer that has to find the start of a long Mint history, 60,000 rows, while calls are added
// to it.

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// grownHistory is Mint's history with many failed calls newer than its real ones.
type grownHistory struct {
	credits.Chain
	at   [32]byte
	real []credits.ContractTx  // newest first
	junk *[]credits.ContractTx // oldest first
}

func (c grownHistory) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if contract != c.at {
		return c.Chain.ContractTxs(ctx, contract, offset, limit)
	}
	junk := *c.junk
	n := int64(len(junk))
	var out []credits.ContractTx
	for i := offset; i < offset+limit && i < n+int64(len(c.real)); i++ {
		if i < n {
			out = append(out, junk[n-1-i])
		} else {
			out = append(out, c.real[i-n])
		}
	}
	return out, nil
}

func TestLongMintHistoryIsFoundWhileItGrows(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	for range 5 {
		c.mint(t, 100_000_000)
	}
	advanceTo(t, c.W, 1, 20*time.Minute)
	e := c.Envs[0]
	var real []credits.ContractTx
	for off := int64(0); ; off += 100 {
		rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetMint), off, 100)
		must(t, err)
		real = append(real, rows...)
		if len(rows) < 100 {
			break
		}
	}
	var junk []credits.ContractTx
	next := 0
	// add puts n failed calls, two rows each, five to a block, in the blocks up to seq
	add := func(n int, seq int64) {
		for i := range n {
			at := seq - int64((n-1-i)/5)
			call := credits.ContractTx{ID: credits.TxID{Seq: at - 1, Index: int32(1000 + next)},
				Kind: credits.KindCall, Method: "nothing", TimeMs: 1, State: credits.StatePending}
			junk = append(junk, call, credits.ContractTx{ID: credits.TxID{Seq: at, Index: int32(100_000 + next)},
				Kind: credits.KindState, StartTx: call.ID})
			next++
		}
	}
	sync, err := c.W.Chain().Sync(ctx)
	must(t, err)
	add(30_000, sync.LastBlock-1)
	e.L.Chain = grownHistory{e.L.Chain, c.W.Address(cert.TargetMint), real, &junk}
	step := func() {
		// a minute of blocks, with 125 calls in them
		c.W.AdvanceCreditsBlocks(30)
		sync, err := c.W.Chain().Sync(ctx)
		must(t, err)
		add(125, sync.LastBlock-1)
		e.L.ResetMintPace()
		e.run(t, loops.MintHistoryStep)
	}
	for range 3 {
		step()
	}
	if at := e.readTo(t, "rewards-inputs/mint"); at == 0 {
		t.Fatalf("the start of %d rows is not found", len(junk))
	}
}

// countedReads counts the reads of one contract's history.
type countedReads struct {
	credits.Chain
	at [32]byte
	n  *int
}

func (c countedReads) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if contract == c.at {
		*c.n++
	}
	return c.Chain.ContractTxs(ctx, contract, offset, limit)
}

// Once Rewards has closed the epoch, an unsigned participation keeps the history read at the 10-minute pace only.
func TestMintHistoryPacedOnceRewardsClosedTheEpoch(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	for range 3 {
		c.mint(t, 100_000_000)
	}
	advanceTo(t, c.W, 1, 49*time.Hour)
	deepen(c.W)
	e, reads := c.Envs[0], 0
	e.L.Ten.Rewards = closedRewards{e.L.Ten.Rewards}
	e.L.Chain = countedReads{e.L.Chain, c.W.Address(cert.TargetMint), &reads}
	e.run(t, loops.MintHistoryStep)
	if reads == 0 {
		t.Fatal("not read")
	}
	reads = 0
	e.run(t, loops.MintHistoryStep)
	if reads != 0 {
		t.Fatal("read again", reads)
	}
}

// closedRewards shows every epoch's accounting closed.
type closedRewards struct{ contracts.Rewards }

func (r closedRewards) Accounting(ctx context.Context, ep uint64) (contracts.Accounting, error) {
	a, err := r.Rewards.Accounting(ctx, ep)
	a.Closed = true
	return a, err
}
