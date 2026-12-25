package loops_test

// The reads by pages (spec 9.19): a page that fails or is not in order is an error of every id of its block, never an
// empty list, and a bad record in the middle of a page is found as when it was read alone.

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// pageFault is how a node answers one of its list getters: not at all, with a record missing at the front, or
// backwards.
type pageFault int

const (
	pageFails pageFault = iota + 1
	pageShifted
	pageBackwards
)

type badNode struct {
	getter string
	fault  pageFault
	asked  *int
}

func faulty[T any](b badNode, getter string, page []T, err error) ([]T, error) {
	if b.getter != getter || err != nil {
		return page, err
	}
	*b.asked++
	switch {
	case b.fault == pageFails:
		return nil, credits.ErrUnreachable
	case b.fault == pageShifted && len(page) > 0:
		return page[1:], nil
	case b.fault == pageBackwards:
		out := slices.Clone(page)
		slices.Reverse(out)
		return out, nil
	}
	return page, nil
}

type badMintPages struct {
	mintTen
	badNode
}

func (b badMintPages) MintsFrom(ctx context.Context, id uint64, n int) ([]contracts.MintRecord, error) {
	page, err := b.mintTen.MintsFrom(ctx, id, n)
	return faulty(b.badNode, "getMintsFrom", page, err)
}

type badTokenPages struct {
	contracts.Token
	badNode
}

// With a fault of getCertsDone the watermark is at 0: every applied mint is above it, and the page says which are.
func (b badTokenPages) OrdersApplied(ctx context.Context) (contracts.Window, error) {
	w, err := b.Token.OrdersApplied(ctx)
	if b.getter == "getCertsDone" {
		w.MintedBelow = 0
	}
	return w, err
}

func (b badTokenPages) BurnsFrom(ctx context.Context, id uint64, n int) ([]contracts.BurnRecord, error) {
	page, err := b.Token.BurnsFrom(ctx, id, n)
	return faulty(b.badNode, "getBurnsFrom", page, err)
}

func (b badTokenPages) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	list, err := b.Token.CertsDone(ctx, t, keys)
	return faulty(b.badNode, "getCertsDone", list, err)
}

// A check whose page the node does not answer is not complete: it finds nothing, clears nothing and pauses nothing. A
// page that is answered and out of order or short is read one record at a time, and the check ends.
func TestWatchdogPageThatIsNoAnswer(t *testing.T) {
	t.Parallel()
	for name, x := range map[string]struct {
		getter string
		fault  pageFault
	}{
		"mints unreachable":         {"getMintsFrom", pageFails},
		"mints shifted":             {"getMintsFrom", pageShifted},
		"burns unreachable":         {"getBurnsFrom", pageFails},
		"burns backwards":           {"getBurnsFrom", pageBackwards},
		"token applied unreachable": {"getCertsDone", pageFails},
		"token applied short":       {"getCertsDone", pageShifted},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := funded(t, 3)
			for range 3 {
				c.W.Deposit(user(1), 10*usd, 0)
			}
			c.finalize()
			c.run(t, 4)
			for range 3 {
				c.recorded(t, 10*usd) // Custody's records are compared with Token's requests
			}
			e, asked := c.Envs[0], 0
			bad := badNode{x.getter, x.fault, &asked}
			e.L.Ten.Mint = badMintPages{e.L.Ten.Mint, bad}
			e.L.Ten.Token = badTokenPages{e.L.Ten.Token, bad}
			c.jump(t, 20*time.Second)
			watch(t, e)
			if asked == 0 {
				t.Fatal("never asked")
			}
			if e.L.WatchdogOK != (x.fault != pageFails) || len(failures(e)) != 0 || c.pauseKind() != 0 {
				t.Fatalf("complete %v, %v, pause %d, %v", e.L.WatchdogOK, failures(e), c.pauseKind(), e.L.Alarms)
			}
		})
	}
}

// cutShort is a Mint whose page ends after its first two records, as if nothing was minted above.
type cutShort struct{ mintTen }

func (c cutShort) MintsFrom(ctx context.Context, id uint64, n int) ([]contracts.MintRecord, error) {
	page, err := c.mintTen.MintsFrom(ctx, id, n)
	return page[:min(2, len(page))], err
}

// A page cut short below what the window shows does not say that the ids after it are unminted: they are read.
func TestShortMintPageHidesNothing(t *testing.T) {
	t.Parallel()
	c, e := middleMint(t, true, func(r contracts.MintRecord) contracts.MintRecord {
		r.Hash = [32]byte{1}
		return r
	})
	e.L.Ten.Mint = cutShort{e.L.Ten.Mint}
	c.pausedFor(t, e, "mint-hash")
}

// oneUnreadable is a Token with one burn request, or one credit, that does not decode: it fails that record and every
// page that would hold it.
type oneUnreadable struct {
	contracts.Token
	burns, credits map[uint64]bool
}

func holds(bad map[uint64]bool, from uint64, n int) bool {
	for id := range bad {
		if id >= from && id-from < uint64(n) {
			return true
		}
	}
	return false
}

func (o oneUnreadable) Burn(ctx context.Context, id uint64) (contracts.BurnRecord, bool, error) {
	if o.burns[id] {
		return contracts.BurnRecord{}, false, contracts.ErrAnswer
	}
	return o.Token.Burn(ctx, id)
}

func (o oneUnreadable) BurnsFrom(ctx context.Context, id uint64, n int) ([]contracts.BurnRecord, error) {
	if holds(o.burns, id, n) {
		return nil, contracts.ErrAnswer
	}
	return o.Token.BurnsFrom(ctx, id, n)
}

func (o oneUnreadable) Credit(ctx context.Context, id uint64) (contracts.CreditRecord, bool, error) {
	if o.credits[id] {
		return contracts.CreditRecord{}, false, credits.ErrGetterFailed
	}
	return o.Token.Credit(ctx, id)
}

func (o oneUnreadable) CreditsFrom(ctx context.Context, id uint64, n int) ([]contracts.CreditRecord, error) {
	if holds(o.credits, id, n) {
		return nil, credits.ErrGetterFailed
	}
	return o.Token.CreditsFrom(ctx, id, n)
}

// One burn request that cannot be read hides only itself: those before it in its page are certified, and compared with
// Custody's records.
func TestUnreadableBurnHidesNoNeighbour(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	var ids []uint64
	for range 3 {
		ids = append(ids, c.burn(t, 10*usd))
	}
	c.deep(t)
	e := c.Envs[0]
	e.L.Ten.Token = oneUnreadable{Token: e.L.Ten.Token, burns: map[uint64]bool{ids[2]: true}}
	e.refresh(t)
	_ = loops.BurnStep(ctx, e.L)
	for _, id := range ids[:2] {
		if _, ok := e.signed(t, cert.Burn, id); !ok {
			t.Fatal("not certified", id, e.L.Alarms)
		}
	}
}

func TestUnreadableBurnHidesNoRecordThatDiffers(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	var ids []uint64
	for range 4 {
		ids = append(ids, c.recorded(t, 10*usd))
	}
	e := c.Envs[0]
	e.L.Ten.Token = oneUnreadable{Token: otherAmount{e.L.Ten.Token, ids[1]}, burns: map[uint64]bool{ids[3]: true}}
	c.pausedFor(t, e, "burn-record-differs")
}

func TestUnreadableCreditHidesNoNeighbour(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.toExchange(t, wallet(1), 5*usd)
	x.toExchange(t, wallet(1), 5*usd)
	x.settle(t)
	e := x.Envs[0]
	e.L.Ten.Token = oneUnreadable{Token: e.L.Ten.Token, credits: map[uint64]bool{1: true}}
	e.refresh(t)
	_ = loops.CreditStep(ctx, e.L)
	if _, ok := e.signed(t, cert.ExchangeCredit, 0); !ok {
		t.Fatal("never signed", e.L.Alarms)
	}
}

// oneUnreadableKey is a Custody with one burn whose getCertDone does not decode: it fails that key and every page that
// asks it. Of the others it says that key none was never received and all the rest were applied.
type oneUnreadableKey struct {
	contracts.Custody
	bad, none string
}

func (o oneUnreadableKey) answer(t cert.Type, key string) (contracts.CertDone, error) {
	switch {
	case t == cert.Burn && key == o.bad:
		return contracts.CertDone{}, contracts.ErrAnswer
	case t == cert.Burn && key == o.none:
		return contracts.CertDone{State: "none"}, nil
	}
	return contracts.CertDone{State: "applied"}, nil
}

func (o oneUnreadableKey) CertDone(_ context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	return o.answer(t, key)
}

func (o oneUnreadableKey) CertsDone(_ context.Context, t cert.Type, keys []string) (out []contracts.CertDone,
	_ error) {
	for _, k := range keys {
		d, err := o.answer(t, k)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

func TestUnreadableKeyHidesNoMissingRecord(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	var ids []string
	for range 4 {
		ids = append(ids, strconv.FormatUint(c.burn(t, 10*usd), 10))
	}
	e := c.Envs[0]
	e.L.Ten.Custody = oneUnreadableKey{e.L.Ten.Custody, ids[3], ids[1]}
	c.judged(t, e)
	var state struct{ Missing map[string]int64 }
	e.report(t, "watchdog/state", &state)
	if _, found := state.Missing["burns/"+ids[1]]; !found {
		t.Fatalf("%+v %v", state, e.L.Alarms)
	}
}

// deadPages is a node that answers no list getter; singles counts the single getters asked in their place.
type deadPages struct {
	pages, singles *int
	of             string
}

func (d deadPages) page() error {
	if calledBy(d.of) {
		*d.pages++
	}
	return credits.ErrUnreachable
}

func (d deadPages) single() {
	if calledBy(d.of) {
		*d.singles++
	}
}

type deadToken struct {
	contracts.Token
	deadPages
}

func (d deadToken) BurnsFrom(context.Context, uint64, int) ([]contracts.BurnRecord, error) {
	return nil, d.page()
}

func (d deadToken) Burn(ctx context.Context, id uint64) (contracts.BurnRecord, bool, error) {
	d.single()
	return d.Token.Burn(ctx, id)
}

type deadCustody struct {
	contracts.Custody
	deadPages
}

func (d deadCustody) CertsDone(context.Context, cert.Type, []string) ([]contracts.CertDone, error) {
	return nil, d.page()
}

func (d deadCustody) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	d.single()
	return d.Custody.CertDone(ctx, t, key)
}

type deadMint struct {
	mintTen
	deadPages
}

func (d deadMint) MintsFrom(context.Context, uint64, int) ([]contracts.MintRecord, error) {
	return nil, d.page()
}

func (d deadMint) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	d.single()
	return d.mintTen.MintRecord(ctx, id)
}

// A node that does not answer costs one read, not one for each id of the page.
func TestDeadNodeCostsOneReadNotAHundred(t *testing.T) {
	t.Parallel()
	for name, x := range map[string]struct {
		of   string
		wire func(*env, deadPages)
		run  func(*testing.T, *env)
	}{
		"burns": {".BurnStep", func(e *env, d deadPages) { e.L.Ten.Token = deadToken{e.L.Ten.Token, d} },
			func(_ *testing.T, e *env) { _ = loops.BurnStep(ctx, e.L) }},
		"done": {".walk", func(e *env, d deadPages) { e.L.Ten.Custody = deadCustody{e.L.Ten.Custody, d} },
			func(t *testing.T, e *env) { watch(t, e) }},
		"mints": {".checkOrders", func(e *env, d deadPages) { e.L.Ten.Mint = deadMint{e.L.Ten.Mint, d} },
			func(t *testing.T, e *env) {
				must(t, e.Store.PutReport("watchdog/ledger", []byte(`{}`)))
				watch(t, e)
			}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := funded(t, 3)
			for range 4 {
				c.W.Deposit(user(1), 10*usd, 0)
			}
			c.finalize()
			c.run(t, 6)
			for range 4 {
				c.burn(t, 10*usd)
			}
			c.deep(t)
			e, pages, singles := c.Envs[0], 0, 0
			e.refresh(t)
			x.wire(e, deadPages{&pages, &singles, x.of})
			x.run(t, e)
			if pages != 1 || singles != 0 {
				t.Fatalf("%d pages, %d single reads, %v", pages, singles, e.L.Alarms)
			}
		})
	}
}

// otherAmount is a Token that shows another amount for one burn, in the middle of its page.
type otherAmount struct {
	contracts.Token
	id uint64
}

func (o otherAmount) BurnsFrom(ctx context.Context, id uint64, n int) ([]contracts.BurnRecord, error) {
	page, err := o.Token.BurnsFrom(ctx, id, n)
	for i := range page {
		if page[i].ID == o.id {
			page[i].Amount++
		}
	}
	return page, err
}

func (o otherAmount) Burn(ctx context.Context, id uint64) (contracts.BurnRecord, bool, error) {
	b, ok, err := o.Token.Burn(ctx, id)
	if b.ID == o.id && ok {
		b.Amount++
	}
	return b, ok, err
}

func TestBurnRecordInTheMiddleOfAPage(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	var ids []uint64
	for range 5 {
		ids = append(ids, c.recorded(t, 10*usd))
	}
	e := c.Envs[0]
	e.L.Ten.Token = otherAmount{e.L.Ten.Token, ids[2]}
	c.pausedFor(t, e, "burn-record-differs")
}

// Deposits 1 to 4 are minted beside the first; Mint shows one of them, in the middle, as change says.
func middleMint(t *testing.T, orders bool, change func(contracts.MintRecord) contracts.MintRecord) (*wdCluster, *env) {
	t.Helper()
	c := funded(t, 3)
	for range 4 {
		c.W.Deposit(user(1), 10*usd, 0)
	}
	c.finalize()
	c.run(t, 6)
	e := c.Envs[0]
	must(t, e.Store.PutReport("watchdog/ledger", []byte(`{}`)))
	e.L.Ten.Mint = changedMint{e.L.Ten.Mint, func(id uint64, r contracts.MintRecord) contracts.MintRecord {
		if id == 2 {
			return change(r)
		}
		return r
	}, orders, 2}
	return c, e
}

func TestMintHashInTheMiddleOfAPage(t *testing.T) {
	t.Parallel()
	c, e := middleMint(t, true, func(r contracts.MintRecord) contracts.MintRecord {
		r.Hash = [32]byte{1}
		return r
	})
	c.pausedFor(t, e, "mint-hash")
}

func TestOrderDiffersInTheMiddleOfAPage(t *testing.T) {
	t.Parallel()
	c, e := middleMint(t, false, func(r contracts.MintRecord) contracts.MintRecord {
		return contracts.MintRecord{ID: r.ID}
	})
	c.pausedFor(t, e, "order-differs")
}

// forgottenKey is a Custody that says of one burn, in the middle of the keys asked, that it never had it, and of
// every other that it applied it.
type forgottenKey struct {
	contracts.Custody
	key string
}

func (f forgottenKey) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	list, err := f.Custody.CertsDone(ctx, t, keys)
	for i := range list {
		if err == nil && t == cert.Burn {
			list[i] = contracts.CertDone{State: "applied"}
			if keys[i] == f.key {
				list[i].State = "none"
			}
		}
	}
	return list, err
}

func TestMissingRecordInTheMiddleOfAPage(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	var ids []uint64
	for range 5 {
		ids = append(ids, c.burn(t, 10*usd))
	}
	e := c.Envs[0]
	e.L.Ten.Custody = forgottenKey{e.L.Ten.Custody, strconv.FormatUint(ids[2], 10)}
	c.judged(t, e)
	c.jump(t, 61*time.Minute)
	watch(t, e)
	report, err := loops.AlignmentReport(ctx, e.L)
	must(t, err)
	i := slices.IndexFunc(report, func(a loops.Alignment) bool { return a.Channel == "burns" })
	if i < 0 || !slices.Equal(report[i].Missing, []string{strconv.FormatUint(ids[2], 10)}) || report[i].OldestMissingMs == 0 {
		t.Fatalf("%+v %v", report, e.L.Alarms)
	}
}

// countedKeys counts the pages and the single answers Mint is asked for.
type countedKeys struct {
	mintTen
	pages, singles *int
}

func (c countedKeys) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	if calledBy(".signedMissing") {
		*c.pages++
	}
	return c.mintTen.CertsDone(ctx, t, keys)
}

func (c countedKeys) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	if calledBy(".signedMissing") {
		*c.singles++
	}
	return c.mintTen.CertDone(ctx, t, key)
}

// The records known only by this relayer's certificates are asked by pages: those Mint does not have, in the middle of
// a page with one it has, are still found.
func TestSignedRecordMissingInTheMiddleOfAPage(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	at := e.L.Clock.Now().UnixMilli()
	for _, key := range []string{"0", "50", "51"} {
		if _, ok, err := e.Store.Cert(cert.Mint, key); err != nil || ok {
			must(t, err)
			continue
		}
		must(t, e.Store.RecordFact(store.CertRecord{Type: cert.Mint, Key: key, Hash: [32]byte{1}, AtMs: at,
			Targets: 1 << cert.TargetMint}))
		must(t, e.Store.SetCertSig(cert.Mint, key, [32]byte{1}, [65]byte{1}))
	}
	var pages, singles int
	e.L.Ten.Mint = countedKeys{e.L.Ten.Mint, &pages, &singles}
	c.judged(t, e)
	var state struct{ Missing map[string]int64 }
	e.report(t, "watchdog/state", &state)
	var missing []string
	for id := range state.Missing {
		if strings.HasPrefix(id, "mints/") {
			missing = append(missing, id)
		}
	}
	slices.Sort(missing)
	if !slices.Equal(missing, []string{"mints/50", "mints/51"}) || pages == 0 || singles != 0 {
		t.Fatalf("%d pages, %d singles, %+v", pages, singles, state)
	}
}

// countedOrders counts the orders read one by one.
type countedOrders struct {
	mintTen
	n *int
}

func (c countedOrders) Order(ctx context.Context, id uint64) (contracts.OrderRecord, bool, error) {
	if calledBy(".checkOrders") {
		*c.n++
	}
	return c.mintTen.Order(ctx, id)
}

// A mint Mint shows in a page holds its order: the order of each is not read.
func TestOrdersOfMintsInAPageNotReadOneByOne(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	for range 4 {
		c.W.Deposit(user(1), 10*usd, 0)
	}
	c.finalize()
	c.run(t, 6)
	e := c.Envs[0]
	must(t, e.Store.PutReport("watchdog/ledger", []byte(`{}`)))
	var n int
	e.L.Ten.Mint = countedOrders{e.L.Ten.Mint, &n}
	c.judged(t, e)
	if n != 0 || !e.L.WatchdogOK {
		t.Fatalf("%d orders read, %v", n, e.L.Alarms)
	}
}

// burnBetween is a Token on which a burn is made after the first page has been read.
type burnBetween struct {
	contracts.Token
	made func()
	done *bool
}

func (b burnBetween) BurnsFrom(ctx context.Context, id uint64, n int) ([]contracts.BurnRecord, error) {
	page, err := b.Token.BurnsFrom(ctx, id, n)
	if !*b.done {
		*b.done = true
		b.made()
	}
	return page, err
}

// A burn made between two pages of a step is certified, and every burn once, across the end of a block.
func TestBurnMadeBetweenTwoPagesIsCertified(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 6000*usd)
	c.credits(t)
	for range 105 {
		c.burn(t, 10*usd)
	}
	e := c.Envs[0]
	done := false
	e.L.Ten.Token = burnBetween{e.L.Ten.Token, func() { c.burn(t, 10*usd) }, &done}
	for range 8 {
		c.deep(t)
		e.refresh(t)
		must(t, loops.BurnStep(ctx, e.L))
	}
	if !done || e.cursor(t, "nextBurnToCertify") != 106 {
		t.Fatal(done, e.cursor(t, "nextBurnToCertify"), e.L.Alarms)
	}
	for id := range uint64(106) {
		if _, ok := e.signed(t, cert.Burn, id); !ok {
			t.Fatal("not certified", id)
		}
	}
}

// appliedKey is a Token with no watermark that says it applied one mint order, in the middle of the keys asked.
type appliedKey struct {
	contracts.Token
	key string
}

func (a appliedKey) OrdersApplied(context.Context) (contracts.Window, error) {
	return contracts.Window{MintedAbove: 8}, nil
}

func (a appliedKey) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	list, err := a.Token.CertsDone(ctx, t, keys)
	for i := range list {
		if err == nil && t == cert.MintOrder {
			list[i] = contracts.CertDone{State: "none"}
			if keys[i] == a.key {
				list[i].State = "applied"
			}
		}
	}
	return list, err
}

func TestAppliedOrderInTheMiddleOfAPageIsFound(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	e.L.Ten.Token = appliedKey{e.L.Ten.Token, "5"}
	c.pausedFor(t, e, "order-differs")
}

// I1 adds back what Token minted for deposits the finalized block does not have yet: the ids applied, read from a page
// of getCertsDone, and their mints, from a page of getMintsFrom. With the source held before three deposits, the sum
// holds only with all three; a node that does not show the middle one breaks it.
func TestYoungMintsInTheMiddleOfAPage(t *testing.T) {
	t.Parallel()
	for name, wire := range map[string]func(*env){
		"all shown": func(*env) {},
		"the applied order not shown": func(e *env) {
			e.L.Ten.Token = withoutOrder{e.L.Ten.Token, "2"}
		},
		"the mint not shown": func(e *env) {
			e.L.Ten.Mint = withoutMint{e.L.Ten.Mint, 2}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := funded(t, 3)
			e := c.Envs[0]
			c.lag(t, e)
			for range 3 {
				c.W.Deposit(user(2), 10*usd, 0)
			}
			c.finalize()
			for range 3 {
				for _, x := range c.Envs[1:] {
					x.cycle(t)
				}
				c.pipe(t)
			}
			// every applied mint is asked by its key
			e.L.Ten.Token = noWatermark{e.L.Ten.Token}
			wire(e)
			c.jump(t, 20*time.Second)
			watch(t, e)
			if holds := e.L.Invariant == loops.InvariantHolds; holds != (name == "all shown") {
				t.Fatal(e.L.Invariant, e.L.Alarms)
			}
		})
	}
}

// noWatermark is a Token whose applied mint orders are known only key by key.
type noWatermark struct{ contracts.Token }

func (n noWatermark) OrdersApplied(ctx context.Context) (contracts.Window, error) {
	w, err := n.Token.OrdersApplied(ctx)
	w.MintedBelow = 0
	return w, err
}

// withoutOrder is a Token that says it has not applied one mint order.
type withoutOrder struct {
	contracts.Token
	key string
}

func (w withoutOrder) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	list, err := w.Token.CertsDone(ctx, t, keys)
	if i := slices.Index(keys, w.key); err == nil && t == cert.MintOrder && i >= 0 {
		list[i] = contracts.CertDone{State: "none"}
	}
	return list, err
}

// withoutMint is a Mint whose page shows one id as not minted.
type withoutMint struct {
	mintTen
	id uint64
}

func (w withoutMint) MintsFrom(ctx context.Context, id uint64, n int) ([]contracts.MintRecord, error) {
	page, err := w.mintTen.MintsFrom(ctx, id, n)
	for i := range page {
		if page[i].ID == w.id {
			page[i] = contracts.MintRecord{ID: w.id}
		}
	}
	return page, err
}

// countedBurns counts the burn requests WithdrawalStep reads one by one, and the pages it reads.
type countedBurns struct {
	contracts.Token
	pages, singles *int
}

func (c countedBurns) BurnsFrom(ctx context.Context, id uint64, n int) ([]contracts.BurnRecord, error) {
	if calledBy(".WithdrawalStep") {
		*c.pages++
	}
	return c.Token.BurnsFrom(ctx, id, n)
}

func (c countedBurns) Burn(ctx context.Context, id uint64) (contracts.BurnRecord, bool, error) {
	if calledBy(".WithdrawalStep") {
		*c.singles++
	}
	return c.Token.Burn(ctx, id)
}

func recordedBurns(t *testing.T, n int) (*wcluster, []uint64) {
	t.Helper()
	c := newWithdrawals(t, 3, 1000*usd)
	var ids []uint64
	for range n {
		ids = append(ids, c.burn(t, 10*usd))
		c.record(t, ids[len(ids)-1])
	}
	return c, ids
}

// WithdrawalStep reads the requests of its records by pages.
func TestWithdrawalRequestsReadByPage(t *testing.T) {
	t.Parallel()
	c, ids := recordedBurns(t, 4)
	e := c.Envs[0]
	var pages, singles int
	e.L.Ten.Token = countedBurns{e.L.Ten.Token, &pages, &singles}
	c.sign(t, e)
	for _, id := range ids {
		if !e.claimed(t, id) {
			t.Fatal("not signed", id, e.L.Alarms)
		}
	}
	if pages == 0 || singles != 0 {
		t.Fatalf("%d pages, %d single reads", pages, singles)
	}
}

func TestWithdrawalDiffersInTheMiddleOfAPage(t *testing.T) {
	t.Parallel()
	c, ids := recordedBurns(t, 4)
	e := c.Envs[0]
	e.L.Ten.Token = otherAmount{e.L.Ten.Token, ids[2]}
	c.sign(t, e)
	if !e.claimed(t, ids[1]) || e.claimed(t, ids[2]) || !e.alarm(loops.AlarmBurnDiffers) {
		t.Fatal(e.L.Alarms)
	}
}

func TestUnreadableBurnHidesNoWithdrawal(t *testing.T) {
	t.Parallel()
	c, ids := recordedBurns(t, 4)
	e := c.Envs[0]
	e.L.Ten.Token = oneUnreadable{Token: e.L.Ten.Token, burns: map[uint64]bool{ids[3]: true}}
	for range 2 {
		e.refresh(t)
		_ = loops.WithdrawalStep(ctx, e.L)
		c.W.AdvanceCreditsBlocks(10)
	}
	for _, id := range ids[:3] {
		if !e.claimed(t, id) {
			t.Fatal("not signed", id, e.L.Alarms)
		}
	}
}
