// The scan of Bonds' history is spread over SetsStep calls (review gate G3, C-1).
package loops_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// stepPages is the most pages of history one SetsStep may read.
const stepPages = 20

// bigHistory is Bonds' history with filler rows nobody asked about, all in block cut: the real rows up to cut are
// older than them, those after cut and the added ones newer.
type bigHistory struct {
	credits.Chain
	of     [32]byte
	cut    int64
	filler int64
	added  []credits.ContractTx // newest first
	reads  int
}

func (b *bigHistory) ContractTxs(ctx context.Context, c [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if c != b.of {
		return b.Chain.ContractTxs(ctx, c, offset, limit)
	}
	b.reads++
	var real []credits.ContractTx
	for {
		page, err := b.Chain.ContractTxs(ctx, c, int64(len(real)), 100)
		if err != nil {
			return nil, err
		}
		real = append(real, page...)
		if len(page) < 100 {
			break
		}
	}
	old := slices.IndexFunc(real, func(r credits.ContractTx) bool { return r.ID.Seq <= b.cut })
	if old < 0 {
		old = len(real)
	}
	newer := append(slices.Clone(b.added), real[:old]...)
	total := int64(len(newer)) + b.filler + int64(len(real)-old)
	var out []credits.ContractTx
	for i := offset; i < min(offset+limit, total); i++ {
		switch n := int64(len(newer)); {
		case i < n:
			out = append(out, newer[i])
		case i < n+b.filler:
			out = append(out, credits.ContractTx{ID: credits.TxID{Seq: b.cut, Index: int32(1<<30 - (i - n))},
				Kind: credits.KindTransfer})
		default:
			out = append(out, real[int64(old)+i-n-b.filler])
		}
	}
	return out, nil
}

// lengthen relays the Binds, lets them get old and puts pages of filler over relayer e's view of Bonds' history.
func (c *cluster) lengthen(t *testing.T, e *env, pages int64) *bigHistory {
	t.Helper()
	e.refresh(t)
	must(t, loops.BindRelayStep(ctx, e.L))
	c.W.AdvanceCreditsBlocks(30)
	e.refresh(t)
	h := &bigHistory{Chain: e.L.Chain, of: c.W.Address(cert.TargetBonds), cut: e.L.Health.Head - 20,
		filler: pages * 100}
	e.L.Chain = h
	e.sets(t) // dates the sets
	c.W.AdvanceCreditsBlocks(10)
	return h
}

// scanStep is one SetsStep, which must read no more than its share, without error.
func scanStep(t *testing.T, e *env, h *bigHistory) {
	t.Helper()
	before := h.reads
	e.sets(t)
	if got := h.reads - before; got > stepPages {
		t.Fatalf("%d pages in one step", got)
	}
}

func TestLongHistoryIsReadOverSteps(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.leave(t, 3)             // set 1: every key is in Bonds' copy, no history is needed
	c.rotate(t, 2, newKey(t)) // set 2: the new key is accounted by the history
	e := c.Envs[0]
	h := c.lengthen(t, e, 2000)
	scanStep(t, e, h)
	if !e.setSigned(t, 1) || e.setSigned(t, 2) {
		t.Fatal("set 1 does not wait for set 2's scan", e.L.Alarms)
	}
	steps := 0
	for ; !e.setSigned(t, 2); steps++ {
		if steps > 200 {
			t.Fatal("no result", h.reads)
		}
		if e.alarm(loops.AlarmSetUnboundKey) || e.alarm(loops.AlarmSetGraceKey) {
			t.Fatal("alarm while the scan runs", e.L.Alarms)
		}
		scanStep(t, e, h)
	}
	if steps < 90 {
		t.Fatal("read too fast", steps)
	}
}

func TestTwoLongHistoriesBothFinish(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.rotate(t, 1, newKey(t))
	c.rotate(t, 2, newKey(t))
	e := c.Envs[0]
	h := c.lengthen(t, e, 1000)
	var done [2]int
	for step := 1; done[0] == 0 || done[1] == 0; step++ {
		if step > 200 {
			t.Fatal("no result", done)
		}
		scanStep(t, e, h)
		for i := range done {
			if done[i] == 0 && e.setSigned(t, uint64(i+1)) {
				done[i] = step
			}
		}
	}
	// by turns: the second does not start only when the first ends
	if done[1]-done[0] > 10 {
		t.Fatal(done)
	}
}

func TestPaymentDuringTheScanIsSeen(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.rotate(t, 2, newKey(t))
	e := c.Envs[0]
	h := c.lengthen(t, e, 200)
	scanStep(t, e, h)
	// the wallet pays a new bond life while the older rows are still being read
	h.added = []credits.ContractTx{payment(h.of, c.W.Identities[2].NodeWallet, credits.TxID{Seq: h.cut + 5}, 100_000)}
	for range 30 {
		scanStep(t, e, h)
		if e.setSigned(t, 1) {
			t.Fatal("bound despite the payment")
		}
	}
	if !e.alarm(loops.AlarmSetUnboundKey) {
		t.Fatal(e.L.Alarms)
	}
}

// With more keys to read than a step has pages, the oldest unsigned sets come first: none is left waiting on keys
// that only later sets hold.
func TestOldestSetsReadFirst(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	for i := range 28 {
		c.rotate(t, i%4, newKey(t))
	}
	e := c.Envs[0]
	h := c.lengthen(t, e, 0)
	scanStep(t, e, h)
	for n := uint64(1); n <= 16; n++ {
		if !e.setSigned(t, n) {
			t.Fatal("set", n, "not signed", e.L.Alarms)
		}
	}
}

// failing fails the reads of the history while fail is set.
type failing struct {
	*bigHistory
	fail *bool
}

func (f failing) ContractTxs(ctx context.Context, c [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if c == f.of && *f.fail {
		return nil, errors.New("connection refused")
	}
	return f.bigHistory.ContractTxs(ctx, c, offset, limit)
}

// A pass over the newer rows that a failed read interrupted is begun again: it may be taken up much later.
func TestInterruptedCatchUpSeesLaterPayments(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.rotate(t, 2, newKey(t))
	e := c.Envs[0]
	h := c.lengthen(t, e, 0)
	// rows newer than the position, two pages that every pass reads again: they are not deep
	filler := make([]credits.ContractTx, 150)
	for i := range filler {
		filler[i] = payment(h.of, [32]byte{9}, credits.TxID{Seq: h.cut + 1000, Index: int32(1000 - i)}, 1)
	}
	h.added = filler
	fail := false
	e.L.Chain = failing{h, &fail}
	e.L.SetStepPages(1)
	step := func() {
		e.refresh(t)
		_ = loops.SetsStep(ctx, e.L)
	}
	step() // the first pass, two pages
	step()
	step() // the first page of the next one
	fail = true
	step()
	fail = false
	h.added = append([]credits.ContractTx{payment(h.of, c.W.Identities[2].NodeWallet,
		credits.TxID{Seq: h.cut + 2000}, 100_000)}, filler...)
	for range 10 {
		step()
		if e.setSigned(t, 1) {
			t.Fatal("bound despite the payment")
		}
	}
}
