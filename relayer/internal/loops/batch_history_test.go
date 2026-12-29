package loops_test

import (
	"context"
	"encoding/json"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

var seven = []int{0, 1, 2, 3, 4, 5, 6}

// newDeposits makes n deposits and returns their ids, final on Polygon.
func (c *cluster) newDeposits(t *testing.T, n int) (ids []uint64) {
	t.Helper()
	for range n {
		ids = append(ids, c.W.Deposit(user(1), 100*usd, 0))
	}
	c.W.Advance(10 * time.Second)
	return ids
}

func (c *cluster) mintSigned(ids []uint64, signers ...int) (out []cert.Signed) {
	for _, id := range ids {
		out = append(out, c.W.Sign(c.W.MintFact(id), signers...))
	}
	return out
}

// mintMany sends the mints in one call and checks the words it answers.
func (c *cluster) mintMany(t *testing.T, list []cert.Signed, words ...string) {
	t.Helper()
	got, err := c.W.Mint(0).MintMany(ctx, list)
	must(t, err)
	for i, a := range got {
		if len(words) != len(got) || a.Word != words[i] {
			t.Fatalf("answered %+v, want %v", got, words)
		}
	}
}

// closeEpoch0 closes Mint's epoch 0 with a report that adds nobody, and returns what Mint shows of it.
func (c *cluster) closeEpoch0(t *testing.T, id uint64) string {
	t.Helper()
	advanceTo(t, c.W, 1, 20*time.Minute)
	s := c.W.Sign(c.W.MintFact(id), 0)
	_, err := c.W.Mint(0).ReportMintSigs(ctx, s.Fact, s.Sigs)
	must(t, err)
	source, err := c.W.Mint(0).Participation(ctx, 0)
	must(t, err)
	if source == "" {
		t.Fatal("not closed")
	}
	deepen(c.W)
	return source
}

// rederived is the participation relayer 0 signs of epoch 0, "" if it signs none.
func (c *cluster) rederived(t *testing.T) string {
	t.Helper()
	e := c.Envs[0]
	for range 60 {
		e.run(t, participate)
		if p, ok := c.signed(t, 0, cert.Participation, "0:9"); ok {
			return p
		}
		c.W.AdvanceCreditsBlocks(1)
	}
	return ""
}

// every is a participation payload of 7 members that each signed done of the expected mints.
func every(t *testing.T, payload string, done string) {
	t.Helper()
	rows := strings.Split(payload, ",")
	if len(rows) != 7 {
		t.Fatalf("payload %q", payload)
	}
	for _, r := range rows {
		if !strings.HasSuffix(r, ":"+done) {
			t.Fatalf("payload %q: want %s in every row", payload, done)
		}
	}
}

// A mint of an epoch made by mintMany with 7 signatures gives the same participation evidence as 7 single ones, and
// so does a report made by reportMany.
func TestParticipationOfMintsMadeInABatch(t *testing.T) {
	t.Parallel()
	single := func(c *cluster, list []cert.Signed) {
		for _, s := range list {
			must(t, c.W.Mint(0).Mint(ctx, s.Fact, s.Sigs))
		}
	}
	batch := func(c *cluster, list []cert.Signed) {
		c.mintMany(t, list, "applied", "applied", "applied")
	}
	reportSingle := func(c *cluster, ids []uint64) {
		single(c, c.mintSigned(ids, 0, 1, 2, 3, 4))
		for _, s := range c.mintSigned(ids, 5, 6) {
			answer, err := c.W.Mint(0).ReportMintSigs(ctx, s.Fact, s.Sigs)
			must(t, err)
			if answer != "ok 2 0" {
				t.Fatal(answer)
			}
		}
	}
	reportBatch := func(c *cluster, ids []uint64) {
		batch(c, c.mintSigned(ids, 0, 1, 2, 3, 4))
		got, err := c.W.Mint(0).ReportMany(ctx, c.mintSigned(ids, 5, 6))
		must(t, err)
		for _, a := range got {
			if a.Word != "ok" || a.Joined != 2 {
				t.Fatalf("%+v", got)
			}
		}
	}
	payloads := map[string]string{}
	for name, send := range map[string]func(*cluster, []uint64){
		"single":         func(c *cluster, ids []uint64) { single(c, c.mintSigned(ids, seven...)) },
		"batch":          func(c *cluster, ids []uint64) { batch(c, c.mintSigned(ids, seven...)) },
		"single reports": reportSingle,
		"batch reports":  reportBatch,
	} {
		c := newCluster(t, 7)
		ids := c.newDeposits(t, 3)
		send(c, ids)
		source := c.closeEpoch0(t, ids[0])
		payloads[name] = c.rederived(t)
		if !strings.HasSuffix(source, "|"+payloads[name]) || alarmed(c.Envs[0], loops.AlarmParticipationDiffers) {
			t.Fatalf("%s: signed %q, Mint shows %q, alarms %v", name, payloads[name], source, c.Envs[0].L.Alarms)
		}
		every(t, payloads[name], "3:3")
	}
	for name, p := range payloads {
		if p != payloads["single"] {
			t.Errorf("%s: %q, single %q", name, p, payloads["single"])
		}
	}
}

// Only an entry answered applied counts: done, signature and the rest count for nothing.
func TestParticipationCountsOnlyAppliedEntries(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	ids := c.newDeposits(t, 3)
	c.mintMany(t, c.mintSigned(ids[:1], seven...), "applied")
	list := append(c.mintSigned(ids[:2], seven...), c.mintSigned(ids[2:], 0, 1)...)
	c.mintMany(t, list, "done", "applied", "signature")
	source := c.closeEpoch0(t, ids[0])
	p := c.rederived(t)
	if !strings.HasSuffix(source, "|"+p) {
		t.Fatalf("%q of %q", p, source)
	}
	every(t, p, "2:2")
	if all, _ := c.Envs[0].mintCounts(t); all != 2 {
		t.Fatal("mints read", all)
	}
}

// Mints of a batch above the deep rows are counted as waiting, as single ones are: else the history never matches the
// channel while Mint is busy.
func TestBatchAboveTheDeepRowsIsCounted(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	ids := c.newDeposits(t, 1)
	c.mintMany(t, c.mintSigned(ids, seven...), "applied")
	c.closeEpoch0(t, ids[0])
	more := c.newDeposits(t, 3)
	c.mintMany(t, append(c.mintSigned(more[:2], seven...), c.mintSigned(more[2:], 0)...), "applied", "applied",
		"signature")
	// the pages are small: a call and its state row fall on different ones
	c.Envs[0].L.HistoryRows = 2
	if p := c.rederived(t); p == "" {
		t.Fatal("not signed", c.Envs[0].L.Alarms)
	}
}

// A batch whose answer cannot be read says nothing of its entries: nothing is derived of its epoch.
func TestBatchWithoutItsAnswerIsNotGuessed(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	ids := c.newDeposits(t, 2)
	c.mintMany(t, c.mintSigned(ids, seven...), "applied", "applied")
	c.closeEpoch0(t, ids[0])
	e := c.Envs[0]
	e.L.Chain = silentChain{e.L.Chain}
	if p := c.rederived(t); p != "" {
		t.Fatalf("signed %q", p)
	}
}

// silentChain gives the batch calls of a history without their answers.
type silentChain struct{ credits.Chain }

func (c silentChain) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	rows, err := c.Chain.ContractTxs(ctx, contract, offset, limit)
	rows = slices.Clone(rows)
	for i := range rows {
		if strings.Contains(rows[i].Return, "\n") {
			rows[i].Return = ""
		}
	}
	return rows, err
}

// ---- the block of an order made in a batch ----------------------------------------------------------------------

// stateSeqs are the blocks of the state rows of Mint's successful calls of method, oldest first.
func (c *cluster) stateSeqs(t *testing.T, method string) (out []int64) {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetMint), 0, 100)
	must(t, err)
	for _, r := range rows {
		if r.Method == method && r.Succeeded() {
			out = append(out, r.StateTx.Seq)
		}
	}
	slices.Reverse(out)
	return out
}

func (e *env) orderSeq(t *testing.T, id uint64) int64 {
	t.Helper()
	_, seq, _, ok, err := e.Store.Record("orders", id)
	must(t, err)
	if !ok {
		t.Fatal("not archived", id, e.L.Alarms)
	}
	return seq
}

// An order made by mintMany is found by the block of the batch that applied its entry, not of one that skipped it.
func TestMintOrderOfABatch(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	ids := c.newDeposits(t, 2)
	c.mintMany(t, append(c.mintSigned(ids[:1], 0, 1), c.mintSigned(ids[1:], 0)...), "applied", "signature")
	c.W.AdvanceCreditsBlocks(3)
	c.mintMany(t, c.mintSigned(ids, 0, 1), "done", "applied")
	c.W.AdvanceCreditsBlocks(20)
	e := c.Envs[0]
	seqs := c.stateSeqs(t, "mintMany")
	// the deposits are read first: the order is signed only as the deposit says
	e.refresh(t)
	must(t, loops.DepositStep(ctx, e.L))
	e.orderStep(t)
	if a, b := e.orderSeq(t, ids[0]), e.orderSeq(t, ids[1]); a != seqs[0] || b != seqs[1] {
		t.Fatalf("blocks %d %d, the batches are at %v", a, b, seqs)
	}
	for _, id := range ids {
		if _, ok := e.signed(t, cert.MintOrder, id); !ok {
			t.Fatal("not signed", id, e.L.Alarms)
		}
	}
	if n := e.cursor(t, store.CurNextOrderToCertify); n != 2 {
		t.Fatal("cursor", n)
	}
}

// The call of a batch and its state row, which carries the answer, may be on different pages.
func TestMintOrderOfABatchAcrossPages(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	ids := c.newDeposits(t, 1)
	list := c.mintSigned(ids, 0, 1)
	c.mintMany(t, list, "applied")
	// refused calls in the same block, above the batch's in the history
	for range 60 {
		if err := c.W.Mint(0).Mint(ctx, list[0].Fact, list[0].Sigs); err == nil {
			t.Fatal("minted twice")
		}
	}
	c.W.AdvanceCreditsBlocks(20)
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetMint), 0, 100)
	must(t, err)
	if slices.ContainsFunc(rows, func(r credits.ContractTx) bool { return r.Method == "mintMany" }) {
		t.Fatal("the call is on the first page")
	}
	e := c.Envs[0]
	e.orderStep(t)
	e.orderSeq(t, ids[0])
}

// An order made in a batch is signed from the own archive once Mint has evicted it.
func TestMintOrderOfABatchEvicted(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	ids := c.newDeposits(t, 2)
	c.finalize()
	e := c.Envs[0]
	e.refresh(t)
	must(t, loops.DepositStep(ctx, e.L))
	c.mintMany(t, c.mintSigned(ids, 0, 1), "applied", "applied")
	c.W.AdvanceCreditsBlocks(20)
	must(t, e.L.Refresh(ctx))
	must(t, loops.MintOrderStep(ctx, e.L)) // the watchdog fails: archived, not signed
	for _, id := range ids {
		if _, ok := e.signed(t, cert.MintOrder, id); ok {
			t.Fatal("signed while the watchdog fails")
		}
		if _, _, final, ok, _ := e.Store.Record("orders", id); !ok || !final {
			t.Fatal("not archived", id)
		}
	}
	for i := 2; i <= 1025; i++ {
		if i%200 == 2 {
			c.jump(t, time.Hour)
			c.view(t, cert.VaultValues{NextDepositID: uint64(i + 200)}, c.W.Mint(0))
		}
		c.W.Deposit(user(2), 5*usd, 0)
		c.mintDirect(t, uint64(i), 0, 1)
	}
	for _, id := range ids {
		if _, ok, _ := c.W.Mint(0).Order(ctx, id); ok {
			t.Fatal("not evicted", id)
		}
	}
	c.jump(t, time.Minute)
	e.orderStep(t)
	for _, id := range ids {
		if _, ok := e.signed(t, cert.MintOrder, id); !ok {
			t.Fatal("not signed from the archive", id, e.L.Alarms)
		}
	}
}

// Reports of a batch without its answer are not left out: the mints match Mint's counters without them, and signing
// would take from the relayers what they reported.
func TestReportsOfABatchWithoutTheirAnswerAreNotGuessed(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	ids := c.newDeposits(t, 2)
	c.mintMany(t, c.mintSigned(ids, 0, 1, 2, 3, 4), "applied", "applied")
	_, err := c.W.Mint(0).ReportMany(ctx, c.mintSigned(ids, 5, 6))
	must(t, err)
	c.closeEpoch0(t, ids[0])
	e := c.Envs[0]
	e.L.Chain = silentReports{e.L.Chain}
	if p := c.rederived(t); p != "" || alarmed(e, loops.AlarmParticipationDiffers) {
		t.Fatalf("signed %q, alarms %v", p, e.L.Alarms) // nor is Mint said to differ from a history half read
	}
}

// silentReports gives the reportMany calls without their answers.
type silentReports struct{ credits.Chain }

func (c silentReports) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	rows, err := c.Chain.ContractTxs(ctx, contract, offset, limit)
	rows = slices.Clone(rows)
	for i := range rows {
		if strings.HasPrefix(rows[i].Return, "ok ") && strings.Contains(rows[i].Return, "\n") {
			rows[i].Return = ""
		}
	}
	return rows, err
}

// A batch above the deep rows is counted as waiting: while Mint takes one after another, the epoch before them is
// signed all the same.
func TestBatchAboveTheDeepRowsDoesNotHoldAnEpochBack(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	ids := c.newDeposits(t, 1)
	c.mintMany(t, c.mintSigned(ids, seven...), "applied")
	c.closeEpoch0(t, ids[0])
	e := c.Envs[0]
	for range 60 {
		// there is always one on the chain and not deep
		c.mintMany(t, c.mintSigned(c.newDeposits(t, 2), seven...), "applied", "applied")
		c.W.AdvanceCreditsBlocks(2)
		e.run(t, participate)
		if _, ok := c.signed(t, 0, cert.Participation, "0:9"); ok {
			return
		}
	}
	t.Fatal("not signed", e.L.Alarms)
}

// A successful batch whose text cannot be read is never passed over: its epoch is marked as one with an answer that
// cannot be read.
func TestBatchThatCannotBeReadMarksItsEpoch(t *testing.T) {
	t.Parallel()
	for name, params := range map[string][]*general.Variant{
		"not a text":  {credits.VInt(1)},
		"no argument": {},
		"seventeen":   {credits.VString(strings.Repeat("1|a#\n", 16) + "1|a#")},
	} {
		c := newCluster(t, 3)
		ids := c.newDeposits(t, 2)
		c.mintMany(t, c.mintSigned(ids, 0, 1, 2), "applied", "applied")
		deepen(c.W)
		e := c.Envs[0]
		e.L.Chain = editedChain{e.L.Chain, func(rows []credits.ContractTx) []credits.ContractTx {
			for i := range rows {
				if rows[i].Method == "mintMany" {
					rows[i].Params = params
				}
			}
			return rows
		}}
		for range 5 {
			e.run(t, participate)
		}
		raw, _, err := e.Store.Report("rewards-inputs/mint")
		must(t, err)
		var st struct {
			Now struct{ Unreadable map[uint64]bool }
		}
		must(t, json.Unmarshal(raw, &st))
		if len(st.Now.Unreadable) == 0 {
			t.Fatal(name, "passed over")
		}
	}
}
