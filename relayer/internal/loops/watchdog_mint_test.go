package loops_test

// The watchdog and a mint window of 4,096 above the vault view (review of spec 9.20): more deposits can be minted at
// once than Mint keeps records (256) and orders (1,024) of.

import (
	"context"
	"errors"
	"maps"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// sourceBehind is a Polygon source that is a constant time behind.
type sourceBehind struct {
	evm.Source
	now func() int64
	by  time.Duration
}

func (s sourceBehind) FinalizedHeader(ctx context.Context) (*types.Header, error) {
	h, err := s.Source.FinalizedHeader(ctx)
	for err == nil && int64(h.Time)*1000 > s.now()-s.by.Milliseconds() {
		h, err = s.Source.HeaderByNumber(ctx, new(big.Int).Sub(h.Number, big.NewInt(1)))
	}
	return h, err
}

// orderHistory is what a replay of Mint's history gives of an order (archive.Orders).
type orderHistory struct {
	loops.Records
	orders map[uint64]contracts.OrderRecord
	err    error
}

func (a *orderHistory) Get(_ context.Context, src archive.Source, id uint64) (archive.Record, error) {
	o, ok := a.orders[id]
	switch {
	case a.err != nil:
		return archive.Record{}, a.err
	case src != archive.Orders || !ok:
		return archive.Record{}, archive.ErrNotFound
	}
	return archive.Record{Source: src, ID: id, Final: true, Order: &o}, nil
}

// mintAll sends the certificates, 16 a call, and returns the order Mint made of each.
func (c *cluster) mintAll(t *testing.T, list []cert.Signed, ids []uint64) map[uint64]contracts.OrderRecord {
	t.Helper()
	orders := map[uint64]contracts.OrderRecord{}
	for from := 0; from < len(list); from += 16 {
		to := min(from+16, len(list))
		got, err := c.W.Mint(0).MintMany(ctx, list[from:to])
		must(t, err)
		for _, a := range got {
			if a.Word != "applied" {
				t.Fatalf("answered %+v", a)
			}
		}
		for _, id := range ids[from:to] {
			o, ok, err := c.W.Mint(0).Order(ctx, id)
			must(t, err)
			if !ok {
				t.Fatal("no order of", id)
			}
			orders[id] = o
		}
	}
	return orders
}

// deposited makes n deposits of user 9, final.
func (c *cluster) deposited(n int) (ids []uint64) {
	for range n {
		ids = append(ids, c.W.Deposit(user(9), 5*usd, 0))
	}
	c.finalize()
	return ids
}

// started is a cluster whose honest relayer 2 has run its watchdog once, so its ledger is made; 0 and 1 are T.
func started(t *testing.T) (*cluster, *env) {
	t.Helper()
	c := newCluster(t, 3)
	c.jump(t, time.Hour)
	c.view(t, cert.VaultValues{}, c.W.Mint(0))
	e := c.Envs[2]
	watch(t, e)
	return c, e
}

// redirect is T signers crediting the deposit victim to another wallet, together with the mints of the above real
// deposits that follow it, at once: the false record leaves Mint when above is 256 or more.
func (c *cluster) redirect(t *testing.T, victim uint64, above int) (forged contracts.OrderRecord,
	orders map[uint64]contracts.OrderRecord) {
	t.Helper()
	ids := c.deposited(above)
	d := c.W.MintFact(victim)
	b := c.W.MintFact(ids[0]) // of user 9
	f, err := cert.Parse(cert.Mint, strings.Join(append([]string{d.Fields[0], b.Fields[1]}, d.Fields[2:]...), "|"), d.Payload)
	must(t, err)
	orders = c.mintAll(t, append([]cert.Signed{c.W.Sign(f, 0, 1)}, c.mintSigned(ids, 0, 1)...),
		append([]uint64{victim}, ids...))
	forged = orders[victim]
	if forged.To != user(9) {
		t.Fatal("not redirected")
	}
	c.relayOrders(t, []contracts.OrderRecord{forged}, 0, 1)
	return forged, orders
}

// relayOrders is Token's part, by the signers.
func (c *cluster) relayOrders(t *testing.T, orders []contracts.OrderRecord, signers ...int) {
	t.Helper()
	for _, o := range orders {
		f, err := cert.NewMintOrder(o.DepositID, o.To, o.Net, o.Fee, o.Conversion, o.MaxCsPrice)
		must(t, err)
		_, err = c.W.Token(0).Relay(ctx, c.W.Sign(f, signers...))
		must(t, err)
	}
}

type runOutcome struct {
	seen  map[string]bool // the failed checks and the alarms
	err   error           // of the last run
	found []loops.Failure // of the last run
}

// honest is n cycles of an honest relayer, 20 s apart.
func (c *cluster) honest(t *testing.T, e *env, n int) runOutcome {
	t.Helper()
	w := runOutcome{seen: map[string]bool{}}
	for range n {
		c.jump(t, 20*time.Second)
		must(t, e.L.Refresh(ctx))
		must(t, loops.DepositStep(ctx, e.L))
		must(t, loops.ReportMintStep(ctx, e.L))
		w.found, w.err = loops.RunWatchdog(ctx, e.L)
		for _, x := range w.found {
			w.seen["FAILURE "+x.Check] = true
		}
		for _, a := range e.L.Alarms {
			w.seen[a] = true
		}
		e.L.WatchdogOK = w.err == nil && len(w.found) == 0
	}
	return w
}

func testRedirected(t *testing.T, above int) {
	t.Parallel()
	c, e := started(t)
	victim := c.W.Deposit(user(1), 1000*usd, 0)
	c.finalize()
	c.redirect(t, victim, above)
	w := c.honest(t, e, 6)
	if !w.seen["FAILURE mint-hash"] || e.L.WatchdogOK {
		t.Fatal("the redirected credit is no failure:", w.seen, w.err)
	}
	// a restart does not forget it
	e.restart()
	if w = c.honest(t, e, 2); !w.seen["FAILURE mint-hash"] {
		t.Fatal("after a restart:", w.seen, w.err)
	}
}

func TestRedirectedMintWithItsRecordKept(t *testing.T)    { testRedirected(t, 200) }
func TestRedirectedMintWithItsRecordEvicted(t *testing.T) { testRedirected(t, 256) }

// With more than 1,024 mints after the false one Mint has neither its record nor its order: the mint is read from
// Mint's history, and until it is, the check is not complete.
func TestRedirectedMintWithItsOrderEvicted(t *testing.T) {
	t.Parallel()
	c, e := started(t)
	victim := c.W.Deposit(user(1), 1000*usd, 0)
	c.finalize()
	forged, orders := c.redirect(t, victim, 1040)
	history := &orderHistory{err: archive.ErrReplaying}
	e.L.Records = history
	for _, wait := range []error{archive.ErrReplaying, archive.ErrUnverified, errors.New("the node does not answer"),
		archive.ErrNotFound} {
		history.err = wait
		w := c.honest(t, e, 3)
		if w.err == nil || e.L.WatchdogOK || !w.seen[loops.AlarmMintUnverified] || len(w.found) != 0 {
			t.Fatal(wait, "passes as clean:", w.seen, w.err)
		}
		e.restart()
		e.L.Records = history
	}
	// the history also has the honest orders
	orders[victim] = forged
	history.err, history.orders = nil, orders
	if w := c.honest(t, e, 5); !w.seen["FAILURE mint-hash"] {
		t.Fatal("the redirected credit is no failure:", w.seen, w.err)
	}
	// a history that gives another block's order, the deposit's own, clears it
	honest := forged
	honest.To = user(1)
	orders[victim] = honest
	if w := c.honest(t, e, 3); w.seen["FAILURE mint-hash"] && len(w.found) != 0 {
		t.Fatal("it stays:", w.found, w.err)
	}
}

// An evicted mint whose deposit this relayer has not kept is not compared, and not clean.
func TestEvictedMintWaitsForItsDeposit(t *testing.T) {
	t.Parallel()
	c, e := started(t)
	ids := c.deposited(300)
	c.mintAll(t, c.mintSigned(ids, 0, 1), ids)
	var w runOutcome
	for range 4 {
		c.jump(t, 20*time.Second)
		must(t, e.L.Refresh(ctx))
		must(t, loops.ReportMintStep(ctx, e.L))
		w.found, w.err = loops.RunWatchdog(ctx, e.L)
	}
	if w.err == nil || !slices.Contains(e.L.Alarms, loops.AlarmMintUnverified) || len(w.found) != 0 {
		t.Fatal(w.err, w.found, e.L.Alarms)
	}
}

// A relayer that was down during an honest burst, of more than the records and the orders Mint keeps, ends clean.
func TestWatchdogAfterAnHonestBurst(t *testing.T) {
	t.Parallel()
	for name, n := range map[string]int{"records evicted": 300, "orders evicted": 1100} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, e := started(t)
			history := &orderHistory{}
			ids := c.deposited(n)
			history.orders = c.mintAll(t, c.mintSigned(ids, 0, 1), ids)
			e.restart()
			e.L.Records = history
			w := c.honest(t, e, 8)
			if w.err != nil || len(w.found) != 0 || w.seen[loops.AlarmMintUnverified] || !e.L.WatchdogOK {
				t.Fatal(w.seen, w.err, w.found)
			}
		})
	}
}

// Only a mint from before the ledger was first made may end in mint-unverified alone.
func TestMintsFromBeforeTheLedger(t *testing.T) {
	t.Parallel()
	before := func(t *testing.T) (*cluster, *env) {
		c := newCluster(t, 3)
		c.jump(t, time.Hour)
		c.view(t, cert.VaultValues{}, c.W.Mint(0))
		ids := c.deposited(1100)
		orders := c.mintAll(t, c.mintSigned(ids, 0, 1), ids)
		for _, id := range ids {
			c.relayOrders(t, []contracts.OrderRecord{orders[id]}, 0, 1)
		}
		return c, c.Envs[2]
	}
	t.Run("a new ledger", func(t *testing.T) {
		t.Parallel()
		c, e := before(t)
		w := c.honest(t, e, 8)
		if w.err != nil || len(w.found) != 0 || !w.seen[loops.AlarmMintUnverified] || !e.L.WatchdogOK {
			t.Fatal(w.seen, w.err, w.found)
		}
		// what is minted afterwards is not from before it, after a restart either
		e.restart()
		victim := c.W.Deposit(user(1), 1000*usd, 0)
		c.finalize()
		c.redirect(t, victim, 256)
		if w = c.honest(t, e, 8); !w.seen["FAILURE mint-hash"] {
			t.Fatal("a later mint counts as old:", w.seen, w.err)
		}
	})
	t.Run("a ledger of before the change", func(t *testing.T) {
		t.Parallel()
		c, e := before(t)
		must(t, e.Store.PutReport("watchdog/ledger", []byte(`{}`)))
		e.L.Records = &orderHistory{err: archive.ErrReplaying}
		w := c.honest(t, e, 8)
		if w.err == nil || e.L.WatchdogOK || len(w.found) != 0 {
			t.Fatal("its mints count as old:", w.seen, w.err)
		}
	})
}

// T signers mint more ids of no deposit than the watchdog's lists take: the failure stands all the same.
func TestInventedMintsBeyondTheListsFail(t *testing.T) {
	t.Parallel()
	c, e := started(t)
	var list []cert.Signed
	var ids []uint64
	for id := range uint64(1100) {
		f, err := cert.NewMint(id, user(9), 5*usd, 0, [32]byte{31: 1})
		must(t, err)
		list, ids = append(list, c.W.Sign(f, 0, 1)), append(ids, id)
	}
	orders := c.mintAll(t, list, ids)
	var all []contracts.OrderRecord
	for _, id := range ids {
		all = append(all, orders[id])
	}
	c.relayOrders(t, all, 0, 1)
	w := c.honest(t, e, 12)
	if !w.seen["FAILURE mint-beyond-deposits"] || e.L.WatchdogOK {
		t.Fatal("invented mints are hidden:", w.seen, w.err)
	}
}

// Two bursts minted and credited at once by honest signers; one of the two Polygon sources of relayer 2 is 10 minutes
// behind. Smooth: its watchdog also runs every 20 s in between.
func testTwoBursts(t *testing.T, first, second int, smooth, waits bool) {
	t.Parallel()
	c, e := started(t)
	m, err := evm.NewMulti([]evm.Source{c.W.Source(0), sourceBehind{c.W.Source(1), c.W.NowMs, 10 * time.Minute}})
	must(t, err)
	e.L.Polygon = m
	// the orders Mint no longer holds, as its history gives them
	history := &orderHistory{orders: map[uint64]contracts.OrderRecord{}}
	e.L.Records = history
	credit := func(n int) {
		ids := c.deposited(n)
		for from := 0; from < n; from += 16 {
			part := ids[from:min(from+16, n)]
			orders := c.mintAll(t, c.mintSigned(part, 0, 1), part)
			maps.Copy(history.orders, orders)
			for _, id := range part {
				c.relayOrders(t, []contracts.OrderRecord{orders[id]}, 0, 1)
			}
		}
	}
	waited := false
	run := func(d time.Duration) runOutcome {
		c.jump(t, d)
		must(t, e.L.Refresh(ctx))
		must(t, loops.DepositStep(ctx, e.L))
		must(t, loops.ReportMintStep(ctx, e.L))
		found, err := loops.RunWatchdog(ctx, e.L)
		for _, f := range found {
			if f.Critical {
				t.Fatal("an honest watchdog fails critically: ", f.Check, f.Details)
			}
		}
		if err != nil && strings.Contains(err.Error(), "i1") {
			waited = true
		}
		return runOutcome{err: err, found: found}
	}
	wait := func(d time.Duration) {
		if !smooth {
			run(d)
			return
		}
		for ; d > 0; d -= 20 * time.Second {
			run(20 * time.Second)
		}
	}
	credit(first)
	run(20 * time.Second)
	wait(300 * time.Second)
	if second > 0 {
		credit(second)
	}
	wait(400 * time.Second)
	if waits && !waited {
		t.Fatal("i1 was judged with more unseen mints than it can take off")
	}
	// the source has caught up: clean again
	// the records are read 500 a run
	run(11 * time.Minute)
	var w runOutcome
	for range 12 {
		w = run(20 * time.Second)
		if w.err == nil && len(w.found) == 0 {
			return
		}
	}
	t.Fatal("not clean at the end: ", w.err, w.found)
}

func TestLaggingSourceTwoBurstsSmooth(t *testing.T)      { testTwoBursts(t, 1040, 1040, true, true) }
func TestLaggingSourceTwoBurstsStep(t *testing.T)        { testTwoBursts(t, 1040, 10, false, true) }
func TestLaggingSourceTwoBurstsSmallSecond(t *testing.T) { testTwoBursts(t, 1040, 100, true, false) }
func TestLaggingSourceOneBurst(t *testing.T)             { testTwoBursts(t, 2080, 0, true, false) }
func TestLaggingSourceBelowTheList(t *testing.T)         { testTwoBursts(t, 500, 500, true, false) }

// i1 neither fails nor holds while the applied mints of unseen deposits are more than it can take off.
func TestI1NotJudgeableIsNotHolding(t *testing.T) {
	t.Parallel()
	c, e := started(t)
	m, err := evm.NewMulti([]evm.Source{c.W.Source(0), sourceBehind{c.W.Source(1), c.W.NowMs, 10 * time.Minute}})
	must(t, err)
	e.L.Polygon = m
	ids := c.deposited(1100)
	orders := c.mintAll(t, c.mintSigned(ids, 0, 1), ids)
	for _, id := range ids {
		c.relayOrders(t, []contracts.OrderRecord{orders[id]}, 0, 1)
	}
	for range 3 {
		c.jump(t, 20*time.Second)
		must(t, e.L.Refresh(ctx))
		must(t, loops.WatchdogStep(ctx, e.L))
	}
	if e.L.Invariant != loops.InvariantUnknown || e.L.WatchdogOK || slices.Contains(failures(e), "i1") || c.pauseKind() != 0 {
		t.Fatal(e.L.Invariant, e.L.WatchdogOK, e.L.Alarms)
	}
}

// flakyOrder fails the reads of the order of id, the first fails times.
type flakyOrder struct {
	wdMint
	id    uint64
	fails *int
}

func (f flakyOrder) Order(ctx context.Context, id uint64) (contracts.OrderRecord, bool, error) {
	if id == f.id && *f.fails > 0 {
		*f.fails--
		return contracts.OrderRecord{}, false, errors.New("the node does not answer")
	}
	return f.wdMint.Order(ctx, id)
}

// A mint of before the ledger whose order Mint still holds is tried again when it could not be compared: only an order
// Mint says it does not hold leaves it unverified.
func TestOldEvictedMintIsTriedAgain(t *testing.T) {
	old := func(t *testing.T) (*cluster, *env, uint64) {
		c := newCluster(t, 3)
		c.jump(t, time.Hour)
		c.view(t, cert.VaultValues{}, c.W.Mint(0))
		victim := c.W.Deposit(user(1), 1000*usd, 0)
		c.finalize()
		c.redirect(t, victim, 256)
		return c, c.Envs[2], victim
	}
	ends := func(t *testing.T, c *cluster, e *env) {
		if w := c.honest(t, e, 6); !w.seen["FAILURE mint-hash"] || e.L.WatchdogOK {
			t.Fatal("the redirected credit is no failure:", w.seen, w.err)
		}
	}
	t.Run("the order is not read", func(t *testing.T) {
		t.Parallel()
		c, e, victim := old(t)
		fails := 1
		e.L.Ten.Mint = flakyOrder{e.L.Ten.Mint.(wdMint), victim, &fails}
		ends(t, c, e)
		if fails != 0 {
			t.Fatal("the order was not read")
		}
	})
	t.Run("the deposit is not kept yet", func(t *testing.T) {
		t.Parallel()
		c, e, _ := old(t)
		c.jump(t, 20*time.Second)
		must(t, e.L.Refresh(ctx))
		// the mints are archived past it
		must(t, e.Store.SetCursor("nextMintToReport", 1))
		if _, err := loops.RunWatchdog(ctx, e.L); err == nil {
			t.Fatal("complete without the deposit")
		}
		ends(t, c, e)
	})
}

// behindAt is a source whose finalized block is not after the node time at, when that is set.
type behindAt struct {
	evm.Source
	at *int64
}

func (s behindAt) FinalizedHeader(ctx context.Context) (*types.Header, error) {
	h, err := s.Source.FinalizedHeader(ctx)
	for err == nil && *s.at != 0 && int64(h.Time)*1000 > *s.at {
		h, err = s.Source.HeaderByNumber(ctx, new(big.Int).Sub(h.Number, big.NewInt(1)))
	}
	return h, err
}

// lagCase is relayer 2 with a second source behind, and the credit of n deposits by the signers: mints, and of the
// first applied of them the order.
func lagCase(t *testing.T) (c *cluster, e *env, at *int64, credit func(n, applied int), run func() error) {
	t.Helper()
	c, e = started(t)
	at = new(int64)
	m, err := evm.NewMulti([]evm.Source{c.W.Source(0), behindAt{c.W.Source(1), at}})
	must(t, err)
	e.L.Polygon = m
	history := &orderHistory{orders: map[uint64]contracts.OrderRecord{}}
	e.L.Records = history
	credit = func(n, applied int) {
		ids := c.deposited(n)
		var held []contracts.OrderRecord
		for from := 0; from < n; from += 16 {
			part := ids[from:min(from+16, n)]
			orders := c.mintAll(t, c.mintSigned(part, 0, 1), part)
			maps.Copy(history.orders, orders)
			for _, id := range part {
				if len(held) < applied {
					held = append(held, orders[id])
				}
			}
			// Token takes them near its watermark
			if len(held) > from {
				c.relayOrders(t, held[from:], 0, 1)
			}
		}
	}
	run = func() error {
		c.jump(t, 20*time.Second)
		must(t, e.L.Refresh(ctx))
		must(t, loops.DepositStep(ctx, e.L))
		must(t, loops.ReportMintStep(ctx, e.L))
		found, err := loops.RunWatchdog(ctx, e.L)
		for _, f := range found {
			if f.Critical {
				t.Fatal("an honest watchdog fails critically: ", f.Check, f.Details)
			}
		}
		return err
	}
	return c, e, at, credit, run
}

// unjudged says that the run left I1 aside for the mints of unseen deposits.
func unjudged(err error) bool {
	return err != nil && strings.Contains(err.Error(), "of unseen deposits than")
}

// Token applied mints of deposits the source does not show, and Mint has already evicted their orders.
func TestLaggingSourceWithTheOrdersGone(t *testing.T) {
	t.Parallel()
	c, _, at, credit, run := lagCase(t)
	*at = c.W.NowMs()
	c.jump(t, time.Minute)
	credit(1100, 1000)
	for range 5 {
		if err := run(); !unjudged(err) {
			t.Fatal("i1 is judged:", err)
		}
	}
}

// The lists still hold the first burst when the source has passed it and a second one is unseen.
func TestLaggingSourceWithTheListsFull(t *testing.T) {
	t.Parallel()
	c, _, at, credit, run := lagCase(t)
	*at = c.W.NowMs()
	credit(1040, 1040)
	for range 5 {
		run()
	}
	c.jump(t, time.Minute)
	past := c.W.NowMs()
	c.jump(t, time.Minute)
	credit(100, 100)
	*at = past
	if err := run(); !unjudged(err) {
		t.Fatal("i1 is judged:", err)
	}
	for range 2 {
		run()
	}
}

// Real unseen deposits fill the lists, then T signers mint invented ids above them: never clean, and the invented ones
// fail.
func TestInventedMintsAboveUnseenDepositsFail(t *testing.T) {
	t.Parallel()
	c, e := started(t)
	m, err := evm.NewMulti([]evm.Source{c.W.Source(0), sourceBehind{c.W.Source(1), c.W.NowMs, 10 * time.Minute}})
	must(t, err)
	e.L.Polygon = m
	ids := c.deposited(1040)
	list := c.mintSigned(ids, 0, 1)
	for id := uint64(1040); id < 1100; id++ {
		f, err := cert.NewMint(id, user(9), 5*usd, 0, [32]byte{31: 1})
		must(t, err)
		list, ids = append(list, c.W.Sign(f, 0, 1)), append(ids, id)
	}
	orders := c.mintAll(t, list, ids)
	e.L.Records = &orderHistory{orders: orders}
	for _, id := range ids {
		c.relayOrders(t, []contracts.OrderRecord{orders[id]}, 0, 1)
	}
	for range 90 {
		w := c.honest(t, e, 1)
		if e.L.WatchdogOK {
			t.Fatal("clean:", w.seen)
		}
		if w.seen["FAILURE mint-beyond-deposits"] {
			return
		}
	}
	t.Fatal("the invented mints are never a failure")
}
