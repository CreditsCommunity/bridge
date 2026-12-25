package loops_test

// The reads by pages (spec 9.19): a page that fails or is not in order is an error of every id of its block, never an
// empty list, and a bad record in the middle of a page is found as when it was read alone.

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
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
		return nil, errors.New("unreadable")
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

// A check whose page is not there or not in order is not complete: it finds nothing, clears nothing and pauses nothing.
func TestWatchdogPageThatIsNoAnswer(t *testing.T) {
	t.Parallel()
	for name, x := range map[string]struct {
		getter string
		fault  pageFault
	}{
		"mints unreadable":         {"getMintsFrom", pageFails},
		"mints shifted":            {"getMintsFrom", pageShifted},
		"burns unreadable":         {"getBurnsFrom", pageFails},
		"burns backwards":          {"getBurnsFrom", pageBackwards},
		"token applied unreadable": {"getCertsDone", pageFails},
		"token applied short":      {"getCertsDone", pageShifted},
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
			if e.L.WatchdogOK || len(failures(e)) != 0 || c.pauseKind() != 0 {
				t.Fatalf("complete %v, %v, pause %d, %v", e.L.WatchdogOK, failures(e), c.pauseKind(), e.L.Alarms)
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
