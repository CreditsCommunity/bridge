// The scan of Bonds' history is spread over SetsStep calls (review gate G3, C-1).
package loops_test

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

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
	fail   bool // every read of the history fails
}

func (b *bigHistory) ContractTxs(ctx context.Context, c [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if c != b.of {
		return b.Chain.ContractTxs(ctx, c, offset, limit)
	}
	b.reads++
	if b.fail {
		return nil, errors.New("connection refused")
	}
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
	newer := append(slices.Clone(b.added), real...)
	slices.SortStableFunc(newer, func(x, y credits.ContractTx) int {
		return cmp.Or(cmp.Compare(y.ID.Seq, x.ID.Seq), cmp.Compare(y.ID.Index, x.ID.Index))
	})
	old := slices.IndexFunc(newer, func(r credits.ContractTx) bool { return r.ID.Seq <= b.cut })
	if old < 0 {
		old = len(newer)
	}
	older := newer[old:]
	newer = newer[:old]
	total := int64(len(newer)) + b.filler + int64(len(older))
	var out []credits.ContractTx
	for i := offset; i < min(offset+limit, total); i++ {
		switch n := int64(len(newer)); {
		case i < n:
			out = append(out, newer[i])
		case i < n+b.filler:
			out = append(out, credits.ContractTx{ID: credits.TxID{Seq: b.cut, Index: int32(1<<30 - (i - n))},
				Kind: credits.KindTransfer})
		default:
			out = append(out, older[i-n-b.filler])
		}
	}
	return out, nil
}

// lengthen relays the Binds, lets them get old and puts pages of filler over relayer e's view of Bonds' history.
func (c *cluster) lengthen(t *testing.T, e *env, pages int64, added ...credits.ContractTx) *bigHistory {
	t.Helper()
	e.refresh(t)
	must(t, loops.BindRelayStep(ctx, e.L))
	c.W.AdvanceCreditsBlocks(30)
	e.refresh(t)
	h := &bigHistory{Chain: e.L.Chain, of: c.W.Address(cert.TargetBonds), cut: e.L.Health.Head - 20,
		filler: pages * 100}
	h.added = added
	for i := range h.added {
		h.added[i].ID.Seq += h.cut // given above cut
		h.added[i].Target = h.of
	}
	e.L.Chain = h
	e.sets(t) // dates the sets, and reads a first share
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

// newerRows are rows newer than the position, which every pass reads again since they are not deep (Seq above cut).
func newerRows(n int) []credits.ContractTx {
	rows := make([]credits.ContractTx, n)
	for i := range rows {
		rows[i] = payment([32]byte{}, [32]byte{9}, credits.TxID{Seq: 1000, Index: int32(1000 - i)}, 1)
	}
	return rows
}

// A pass over the newer rows that a failed read interrupted is begun again: it may be taken up much later.
func TestInterruptedCatchUpSeesLaterPayments(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.rotate(t, 2, newKey(t))
	e := c.Envs[0]
	e.L.SetStepPages(1)
	h := c.lengthen(t, e, 0, newerRows(150)...) // the first page of the first pass
	filler := slices.Clone(h.added)
	step := func() {
		e.refresh(t)
		_ = loops.SetsStep(ctx, e.L)
	}
	step() // the second page of the first pass
	step() // the first page of the next one
	h.fail = true
	step()
	h.fail = false
	h.added = append([]credits.ContractTx{payment(h.of, c.W.Identities[2].NodeWallet,
		credits.TxID{Seq: h.cut + 2000}, 100_000)}, filler...)
	for range 10 {
		step()
		if e.setSigned(t, 1) {
			t.Fatal("bound despite the payment")
		}
	}
}

// A pass over the newer rows that took more than 100 blocks does not count the key as bound: what came meanwhile is
// read first.
func TestPaymentDuringASlowSecondPassIsSeen(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.rotate(t, 2, newKey(t))
	e := c.Envs[0]
	e.L.SetStepPages(1)
	h := c.lengthen(t, e, 0, newerRows(250)...) // the first page of the first pass
	filler := slices.Clone(h.added)
	for range 3 { // its other pages, and the first page of the next pass
		e.sets(t)
	}
	h.added = append([]credits.ContractTx{payment(h.of, c.W.Identities[2].NodeWallet,
		credits.TxID{Seq: h.cut + 2000}, 100_000)}, filler...)
	for range 2 { // the pass lasts 120 blocks
		c.W.AdvanceCreditsBlocks(60)
		c.jump(t, 0)
		e.sets(t)
	}
	seen := false
	for range 10 {
		e.sets(t)
		if e.setSigned(t, 1) {
			t.Fatal("bound on an old pass")
		}
		seen = seen || e.alarm(loops.AlarmSetUnboundKey)
	}
	if !seen {
		t.Fatal("no verdict")
	}
}

// A replaced block can put a payment below the place the scan had reached.
func TestPaymentInAReplacedBlockIsSeen(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.rotate(t, 2, newKey(t))
	e := c.Envs[0]
	h := c.lengthen(t, e, 0)
	e.refresh(t)
	head := e.L.Health.Head
	marker := payment(h.of, [32]byte{9}, credits.TxID{Seq: head - 12}, 1)
	h.added = []credits.ContractTx{marker} // deep: the scan's place is at it
	e.sets(t)
	if !e.setSigned(t, 1) {
		t.Fatal(e.L.Alarms)
	}
	h.added = []credits.ContractTx{marker,
		payment(h.of, c.W.Identities[2].NodeWallet, credits.TxID{Seq: head - 13}, 100_000)}
	c.W.ReplaceCreditsBlock(head - 13)
	e.refresh(t)
	if e.L.Health.LastUncertain != head-13 {
		t.Fatal("not seen as replaced", e.L.Health.LastUncertain)
	}
	c.W.AdvanceCreditsBlocks(1)
	c.rotate(t, 3, newKey(t)) // set 2 holds member 2's key too
	c.quiet(t, e)             // nothing is signed for 100 blocks after a replaced one
	for range 3 {
		e.sets(t)
		c.W.AdvanceCreditsBlocks(10)
	}
	if e.setSigned(t, 2) || !e.alarm(loops.AlarmSetUnboundKey) {
		t.Fatal("the payment was not seen", e.L.Alarms)
	}
}

// Blocks replaced at the head every few steps, each taking rows away from above what was read, do not start a long
// first pass over older rows again.
func TestReplacedHeadBlocksLetALongScanFinish(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.rotate(t, 2, newKey(t))
	e := c.Envs[0]
	h := c.lengthen(t, e, 2000)
	// the history is older than what a replaced block has read again
	c.quiet(t, e)
	c.quiet(t, e)
	row := func(seq int64, i int32) credits.ContractTx {
		return payment(h.of, [32]byte{9}, credits.TxID{Seq: seq, Index: i}, 1)
	}
	h.added = []credits.ContractTx{row(h.cut+1, 1), row(h.cut+1, 0)}
	// 2,000 pages take 100 steps; a block is replaced at the head every 15 of 300, so nothing is signed meanwhile
	for step := 1; step <= 300; step++ {
		scanStep(t, e, h)
		c.W.AdvanceCreditsBlocks(1)
		if step%15 == 0 {
			e.refresh(t)
			head := e.L.Health.Head
			// the replaced block has one row where it had two, or two again
			h.added = []credits.ContractTx{row(head, 0)}
			if step%30 == 0 {
				h.added = append([]credits.ContractTx{row(head, 1)}, h.added...)
			}
			c.W.ReplaceCreditsBlock(head)
		}
	}
	if e.setSigned(t, 1) {
		t.Fatal("signed among replaced blocks")
	}
	reads := h.reads
	c.quiet(t, e)
	// the scan was kept: what is left is short
	if h.reads-reads > 60 {
		t.Fatal("read again from the start", h.reads-reads)
	}
	for range 3 {
		scanStep(t, e, h)
		c.W.AdvanceCreditsBlocks(10)
	}
	if !e.setSigned(t, 1) {
		t.Fatal("the scan did not finish", h.reads, e.L.Alarms)
	}
}

// setsAt is one SetsStep with the watch showing head and its mark of the last uncertain block.
func (e *env) setsAt(t *testing.T, head, mark int64) {
	t.Helper()
	e.refresh(t)
	e.L.Health.Head, e.L.Health.LastUncertain = head, mark
	must(t, loops.SetsStep(ctx, e.L))
}

// watchCase is a relayer that has read a first share of member 2's history and signed nothing yet. head is the
// watch's; the key's own time is more than 100 blocks before it.
func watchCase(t *testing.T) (c *cluster, e *env, h *bigHistory, head int64,
	row func(seq int64, wallet [32]byte, cs int32) credits.ContractTx) {
	c = newCluster(t, 4)
	c.rotate(t, 2, newKey(t))
	e = c.Envs[0]
	e.refresh(t)
	must(t, loops.BindRelayStep(ctx, e.L))
	c.W.AdvanceCreditsBlocks(100)
	h = c.lengthen(t, e, 0)
	e.refresh(t)
	row = func(seq int64, wallet [32]byte, cs int32) credits.ContractTx {
		return payment(h.of, wallet, credits.TxID{Seq: seq}, cs)
	}
	return c, e, h, e.L.Health.Head, row
}

// notSigned runs the steps, the watch at each head with its mark, and wants the set unsigned for the payment.
func (e *env) notSigned(t *testing.T, mark int64, heads ...int64) {
	t.Helper()
	seen := false
	for _, head := range heads {
		e.setsAt(t, head, mark)
		if e.setSigned(t, 1) {
			t.Fatal("bound despite the payment, at head", head)
		}
		seen = seen || e.alarm(loops.AlarmSetUnboundKey)
	}
	if !seen {
		t.Fatal("no verdict", e.L.Alarms)
	}
}

// After a rollback the mark stays at the old head: what is replaced below it while the chain grows again does not move
// it, also below the blocks of the first rollback.
func TestPaymentReplacedDuringTheRegrowthIsSeen(t *testing.T) {
	t.Parallel()
	c, e, h, head, row := watchCase(t)
	e.setsAt(t, head-20, head) // rolled back
	h.added = []credits.ContractTx{row(head-59, [32]byte{9}, 1)}
	e.setsAt(t, head-10, head) // the scan reads past the row
	h.added = []credits.ContractTx{row(head-60, c.W.Identities[2].NodeWallet, 100_000)}
	e.setsAt(t, head-45, head) // rolled back again, further, same mark
	e.notSigned(t, head, head+50, head+101, head+111)
}

// The step where the mark is first settled reads again what the steps before could not count on.
func TestPaymentReplacedAsTheMarkSettlesIsSeen(t *testing.T) {
	t.Parallel()
	c, e, h, head, row := watchCase(t)
	e.setsAt(t, head, head)
	h.added = []credits.ContractTx{row(head-15, [32]byte{9}, 1)}
	e.setsAt(t, head+50, head)
	e.setsAt(t, head+99, head)
	h.added = []credits.ContractTx{row(head-15, c.W.Identities[2].NodeWallet, 100_000)} // same mark
	e.notSigned(t, head, head+101, head+111)
}

func TestPaymentAfterADeepRollbackIsSeen(t *testing.T) {
	t.Parallel()
	c, e, h, head, row := watchCase(t)
	h.added = []credits.ContractTx{row(head-65, c.W.Identities[2].NodeWallet, 100_000)}
	e.setsAt(t, head-60, head) // 60 blocks removed, more than twice the confirmations
	e.notSigned(t, head, head+20, head+101, head+111)
}

// Blocks nobody watched can have been replaced anywhere: the scan is dropped.
func TestPaymentBehindAGapIsSeen(t *testing.T) {
	t.Parallel()
	c, e, h, head, row := watchCase(t)
	h.added = []credits.ContractTx{row(head-15, [32]byte{9}, 1)}
	e.setsAt(t, head, head) // the scan reads past the block of the payment to come; nothing is signed
	h.added = append(h.added, row(head-30, c.W.Identities[2].NodeWallet, 100_000))
	e.setsAt(t, head+150, head+150)
	e.notSigned(t, head+150, head+200, head+251, head+261)
}

// quiet advances 110 blocks with a SetsStep every 10, so that the watch misses none.
func (c *cluster) quiet(t *testing.T, e *env) {
	t.Helper()
	for range 11 {
		c.W.AdvanceCreditsBlocks(10)
		c.jump(t, 0)
		e.sets(t)
	}
}

// twoRotations is a relayer with a page a step and two sets ahead of Bonds' copy: set 2 needs two history scans.
func twoRotations(t *testing.T) (*cluster, *env) {
	t.Helper()
	c := newCluster(t, 4)
	c.rotate(t, 2, newKey(t))
	c.rotate(t, 3, newKey(t))
	e := c.Envs[0]
	e.refresh(t)
	must(t, loops.BindRelayStep(ctx, e.L))
	c.W.AdvanceCreditsBlocks(30)
	e.L.SetStepPages(1)
	return c, e
}

func TestTwoScanningKeysAreKnownTogether(t *testing.T) {
	t.Parallel()
	c, e := twoRotations(t)
	for range 20 {
		e.sets(t)
		c.W.AdvanceCreditsBlocks(2)
		c.jump(t, 0)
	}
	if !e.setSigned(t, 1) || !e.setSigned(t, 2) {
		t.Fatal(e.setSigned(t, 1), e.setSigned(t, 2), e.L.Alarms)
	}
}

// Cycles so far apart that every scan starts again: the set cannot be signed, and says so after the grace.
func TestQuietSetAlarmsAfterTheGrace(t *testing.T) {
	t.Parallel()
	c, e := twoRotations(t)
	for hour := range 10 {
		e.sets(t)
		if e.setSigned(t, 2) {
			t.Fatal("two keys known from one page")
		}
		if got := e.alarm(loops.AlarmSetUnboundKey); hour < 5 && got || hour > 7 && !got {
			t.Fatal("alarm", got, "at hour", hour)
		}
		c.jump(t, time.Hour)
	}
}

// The mark is the highest block that changed: blocks further below it than twice the confirmations can have been
// replaced too.
func TestPaymentFarBelowTheMarkIsSeen(t *testing.T) {
	t.Parallel()
	c, e, h, head, row := watchCase(t)
	h.added = []credits.ContractTx{row(head-15, [32]byte{9}, 1)}
	e.setsAt(t, head, head) // the scan reads past the block of the payment to come; nothing is signed
	h.added = append(h.added, row(head-50, c.W.Identities[2].NodeWallet, 100_000))
	e.setsAt(t, head, head) // same mark
	e.notSigned(t, head, head+50, head+101, head+111)
}

// A set a later one ends the key of, but cannot follow yet, waits for the same history: it says so too.
func TestQuietWaivedSetAlarmsAfterTheGrace(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.rotate(t, 2, newKey(t)) // set 1 needs a history scan
	c.leave(t, 2)             // set 2 ends that key, and has only one signature
	e := c.Envs[0]
	c.lengthen(t, e, 2000)
	for hour := range 10 {
		e.sets(t)
		if e.setSigned(t, 1) {
			t.Fatal("signed")
		}
		if got := e.alarm(loops.AlarmSetUnboundKey); hour < 5 && got || hour > 7 && !got {
			t.Fatal("alarm", got, "at hour", hour, e.L.Alarms)
		}
		c.jump(t, time.Hour)
	}
}
