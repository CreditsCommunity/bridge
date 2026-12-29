package sim

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The batch calls of spec 5.4 "Several certificates in one call" on the model.

var bctx = context.Background()

const usdc = units.CsUSDC(1_000_000)

func wallet(n byte) [32]byte { return [32]byte{0: 0xee, 31: n} }

func ok[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// signed is each fact signed by ids.
func signed(w *World, ids []int, facts ...cert.Fact) []cert.Signed {
	out := make([]cert.Signed, len(facts))
	for i, f := range facts {
		out[i] = w.Sign(f, ids...)
	}
	return out
}

var both = []int{0, 1}

func answers(t *testing.T, w *World) func([]contracts.EntryAnswer, error) string {
	return func(a []contracts.EntryAnswer, err error) string {
		t.Helper()
		if err != nil {
			t.Fatalf("%v (%s)", err, w.LastRefusal())
		}
		var out []string
		for _, x := range a {
			s := x.Word
			if s == "ok" {
				s += " " + strconv.Itoa(x.Joined) + " " + strconv.Itoa(x.Orphans)
			}
			out = append(out, s)
		}
		return strings.Join(out, ",")
	}
}

// throws runs a batch that the contract refuses as a whole with word, and checks that nothing of it stayed.
func throws(t *testing.T, w *World, target cert.Target, word string, call func() ([]contracts.EntryAnswer, error)) {
	t.Helper()
	before := cloneModel(w.models[target])
	got, err := call()
	if err == nil || got != nil {
		t.Fatalf("%q: not refused: %v", word, got)
	}
	if !strings.HasPrefix(w.LastRefusal(), word+":") {
		t.Fatalf("refused with %q, want %q", w.LastRefusal(), word)
	}
	if !reflect.DeepEqual(before, w.models[target]) {
		t.Fatalf("%q: the refused call changed the model", word)
	}
}

// minted deposits and mints n deposits of amt to wallet(1), and returns their MintOrder facts.
func minted(t *testing.T, w *World, n int, amt units.CsUSDC) (mints, orders []cert.Fact) {
	t.Helper()
	for range n {
		id := w.Deposit(wallet(1), amt, 0)
		f := w.MintFact(id)
		if err := w.Mint(0).Mint(bctx, f, w.Sign(f, both...).Sigs); err != nil {
			t.Fatalf("%v (%s)", err, w.LastRefusal())
		}
		mints, orders = append(mints, f), append(orders, w.mint().orders[id].Fact())
	}
	return mints, orders
}

func orderFact(id uint64, to [32]byte, net units.CsUSDC) cert.Fact {
	return mustFact(cert.NewMintOrder(id, to, net, 0, 0, 0))
}

func TestRelayManyOfMintOrders(t *testing.T) {
	w := NewWorld(Options{})
	_, o := minted(t, w, 3, 100*usdc)
	token := w.Token(0)
	if _, err := token.Relay(bctx, w.Sign(o[0], both...)); err != nil {
		t.Fatal(err)
	}
	list := signed(w, both, o[0], o[1], o[1], o[2], orderFact(300, wallet(2), usdc))
	list[3] = w.Sign(o[2], 0)
	if got := answers(t, w)(token.RelayMany(bctx, cert.MintOrder, list)); got != "done,applied,done,signature,limit" {
		t.Fatal(got)
	}
	if !w.Credited(1) || w.Credited(2) || w.Credited(300) {
		t.Fatal("applied the wrong orders")
	}
	if w.token().end("mintOrders").count != 2 {
		t.Fatal("channel", w.token().end("mintOrders").count)
	}

	good := w.Sign(o[2], both...)
	many := func(bad ...cert.Signed) func() ([]contracts.EntryAnswer, error) {
		return func() ([]contracts.EntryAnswer, error) {
			return token.RelayMany(bctx, cert.MintOrder, append([]cert.Signed{good}, bad...))
		}
	}
	throws(t, w, cert.TargetToken, "cap", many(w.Sign(orderFact(3, wallet(2), maxDeposit+1), both...)))
	throws(t, w, cert.TargetToken, "address", many(w.Sign(orderFact(3, [32]byte{}, usdc), both...)))
	unsorted := w.Sign(orderFact(3, wallet(2), usdc), both...)
	unsorted.Sigs[0], unsorted.Sigs[1] = unsorted.Sigs[1], unsorted.Sigs[0]
	throws(t, w, cert.TargetToken, "signature", many(unsorted))
	throws(t, w, cert.TargetToken, "state", func() ([]contracts.EntryAnswer, error) {
		return token.RelayMany(bctx, cert.Burn, signed(w, both, burnFact(0)))
	})
	if err := token.PauseCall(bctx, "stop"); err != nil {
		t.Fatal(err)
	}
	throws(t, w, cert.TargetToken, "paused", many())
}

func burnFact(id uint64) cert.Fact {
	return mustFact(cert.NewBurn(id, 0, wallet(1), evmAccount, usdc, [32]byte{}, [20]byte{}))
}

var evmAccount = [20]byte{19: 0x22}

func TestRelayManyOfBurnsIsStrict(t *testing.T) {
	w := NewWorld(Options{})
	c := w.Custody(0)
	if _, err := c.Relay(bctx, w.Sign(burnFact(0), both...)); err != nil {
		t.Fatal(err)
	}
	list := signed(w, both, burnFact(0), burnFact(1), burnFact(3), burnFact(2), burnFact(3))
	if got := answers(t, w)(c.RelayMany(bctx, cert.Burn, list)); got != "done,applied,order,applied,applied" {
		t.Fatal(got)
	}
	list = []cert.Signed{w.Sign(burnFact(4), 0), w.Sign(burnFact(5), both...)}
	if got := answers(t, w)(c.RelayMany(bctx, cert.Burn, list)); got != "signature,order" {
		t.Fatal(got)
	}
	if n := w.custody().next; n != 4 {
		t.Fatal("next", n)
	}
	bad := burnFact(5)
	bad.Fields[1] = "1" // kind 1 with no creditsTo: thrown when the entry is applied
	throws(t, w, cert.TargetCustody, "mismatch", func() ([]contracts.EntryAnswer, error) {
		return c.RelayMany(bctx, cert.Burn, signed(w, both, burnFact(4), bad))
	})
	throws(t, w, cert.TargetCustody, "state", func() ([]contracts.EntryAnswer, error) {
		return c.RelayMany(bctx, cert.MintOrder, signed(w, both, orderFact(0, wallet(1), usdc)))
	})
}

func creditFact(id uint64, kind uint8, to [32]byte, amt units.CsUSDC) cert.Fact {
	return mustFact(cert.NewExchangeCredit(id, kind, to, amt, 0))
}

func TestRelayManyOfCredits(t *testing.T) {
	w := NewWorld(Options{})
	e := w.Exchange(0)
	if _, err := e.Relay(bctx, w.Sign(creditFact(0, 1, wallet(1), usdc), both...)); err != nil {
		t.Fatal(err)
	}
	list := signed(w, both, creditFact(0, 1, wallet(1), usdc), creditFact(1, 1, wallet(1), usdc),
		creditFact(1, 1, wallet(1), usdc), creditFact(2, 1, wallet(1), usdc), creditFact(1000, 1, wallet(1), usdc))
	list[3] = w.Sign(creditFact(2, 1, wallet(1), usdc), 0)
	if got := answers(t, w)(e.RelayMany(bctx, cert.ExchangeCredit, list)); got != "done,applied,done,signature,limit" {
		t.Fatal(got)
	}

	// kind 3 is refused in the first pass, the good entry before it included
	wrong := creditFact(3, 1, wallet(1), usdc)
	wrong.Fields[1] = "3"
	throws(t, w, cert.TargetExchange, "mismatch", func() ([]contracts.EntryAnswer, error) {
		return e.RelayMany(bctx, cert.ExchangeCredit, signed(w, both, creditFact(2, 1, wallet(1), usdc), wrong))
	})
	throws(t, w, cert.TargetExchange, "state", func() ([]contracts.EntryAnswer, error) {
		return e.RelayMany(bctx, cert.Burn, signed(w, both, burnFact(0)))
	})
}

// manyAsks places n asks of 10 CS at the top of the band.
func manyAsks(t *testing.T, w *World, n int) {
	t.Helper()
	_, _, ceil := w.Band()
	for i := range n {
		maker := wallet(byte(100 + i/asksPerWallet))
		w.SetBalance(maker, 1_000*oneCS)
		if _, err := w.Ask(maker, minAsk, ceil); err != nil {
			t.Fatalf("%v (%s)", err, w.LastRefusal())
		}
	}
}

// Once 50 fills were made in a call, that entry and every one after it answer `later`, whatever they are.
func TestRelayManyOfCreditsStopsAtFiftyFills(t *testing.T) {
	w := NewWorld(Options{})
	manyAsks(t, w, 110)
	e := w.Exchange(0)
	big := func(id uint64) cert.Fact { return creditFact(id, 1, wallet(1), 90*usdc) }
	// 49 asks filled by the first leaves room for one more credit of 50
	forAsks := func(id uint64, n int) cert.Fact {
		_, _, ceil := w.Band()
		return creditFact(id, 1, wallet(1), units.CsUSDC(cost(int64(n)*minAsk, int64(ceil))))
	}
	list := signed(w, both, forAsks(0, 49), big(1), big(2), big(1), big(5000))
	if got := answers(t, w)(e.RelayMany(bctx, cert.ExchangeCredit, list)); got != "applied,applied,later,later,later" {
		t.Fatal(got)
	}
	if n := len(w.exchange().asks); n != 110-49-50 {
		t.Fatal("asks left", n)
	}
	// 50 fills at once: the next entry is later
	manyAsks(t, w, 60)
	list = signed(w, both, big(2), big(3))
	if got := answers(t, w)(e.RelayMany(bctx, cert.ExchangeCredit, list)); got != "applied,later" {
		t.Fatal(got)
	}
}

func mintOf(w *World, id uint64, amt units.CsUSDC, price units.Price) cert.Fact {
	return mustFact(cert.NewMint(id, wallet(1), amt, price, [32]byte{byte(id)}))
}

func TestMintMany(t *testing.T) {
	w := NewWorld(Options{})
	m := w.Mint(0)
	var f []cert.Fact
	for range 4 {
		f = append(f, w.MintFact(w.Deposit(wallet(1), 100*usdc, 0)))
	}
	if err := m.Mint(bctx, f[0], w.Sign(f[0], both...).Sigs); err != nil {
		t.Fatal(err)
	}
	w.mint().blocked, w.mint().blockLimit = true, 3
	list := signed(w, both, f[0], f[1], f[1], f[2], mintOf(w, 500, 100*usdc, 0), f[3])
	list[3] = w.Sign(f[2], 0)
	if got := answers(t, w)(m.MintMany(bctx, list)); got != "done,applied,done,signature,limit,blocked" {
		t.Fatal(got)
	}
	if !w.Minted(1) || w.Minted(2) || w.Minted(3) {
		t.Fatal("minted the wrong ids")
	}

	// the bounds of the first pass, even of an entry that would be skipped
	for word, bad := range map[string]cert.Fact{"amount": mintOf(w, 0, 0, 0), "cap": mintOf(w, 0, maxDeposit+1, 0)} {
		throws(t, w, cert.TargetMint, word, func() ([]contracts.EntryAnswer, error) {
			return m.MintMany(bctx, signed(w, both, f[2], bad))
		})
	}
	price := mintOf(w, 0, usdc, 0)
	price.Fields[3] = strconv.FormatInt(vaultMaxCsPrice+1, 10)
	throws(t, w, cert.TargetMint, "amount", func() ([]contracts.EntryAnswer, error) {
		return m.MintMany(bctx, signed(w, both, f[2], price))
	})
	w.ForceMintConflict(0)
	throws(t, w, cert.TargetMint, "paused", func() ([]contracts.EntryAnswer, error) {
		return m.MintMany(bctx, signed(w, both, f[2]))
	})
}

func TestReportMany(t *testing.T) {
	w := NewWorld(Options{Spares: 1})
	m := w.Mint(0)
	f, _ := minted(t, w, 3, 100*usdc)
	delete(w.mint().recs, 2) // minted, its record evicted
	other := mintOf(w, 1, 50*usdc, 0)
	list := []cert.Signed{w.Sign(mintOf(w, 7, usdc, 0), 0), w.Sign(f[2], 0), w.Sign(f[0], 0), w.Sign(f[0], 3),
		w.Sign(f[0], 2), w.Sign(other, 0), w.Sign(other, 2), w.Sign(f[1], 2)}
	want := "state,done,ok 0 0,signature,ok 1 0,ok 0 1,mismatch,ok 1 0"
	if got := answers(t, w)(m.ReportMany(bctx, list)); got != want {
		t.Fatal(got)
	}
	throws(t, w, cert.TargetMint, "cap", func() ([]contracts.EntryAnswer, error) {
		return m.ReportMany(bctx, signed(w, both, mintOf(w, 0, usdc, 0), mintOf(w, 7, maxDeposit+1, 0)))
	})
}

// A batch leaves a contract as the same certificates one at a time do.
func TestBatchEqualsSingles(t *testing.T) {
	type world struct {
		w       *World
		batched []cert.Signed
	}
	for _, c := range []struct {
		name   string
		target cert.Target
		setup  func(t *testing.T, w *World) []cert.Signed
		batch  func(w *World, l []cert.Signed) ([]contracts.EntryAnswer, error)
		single func(w *World, s cert.Signed) error
	}{
		{"mint orders", cert.TargetToken, func(t *testing.T, w *World) []cert.Signed {
			_, o := minted(t, w, 3, 100*usdc)
			return signed(w, both, o...)
		}, func(w *World, l []cert.Signed) ([]contracts.EntryAnswer, error) {
			return w.Token(0).RelayMany(bctx, cert.MintOrder, l)
		}, func(w *World, s cert.Signed) error { _, err := w.Token(0).Relay(bctx, s); return err }},
		{"burns", cert.TargetCustody, func(t *testing.T, w *World) []cert.Signed {
			return signed(w, both, burnFact(0), burnFact(1), burnFact(2))
		}, func(w *World, l []cert.Signed) ([]contracts.EntryAnswer, error) {
			return w.Custody(0).RelayMany(bctx, cert.Burn, l)
		}, func(w *World, s cert.Signed) error { _, err := w.Custody(0).Relay(bctx, s); return err }},
		{"credits", cert.TargetExchange, func(t *testing.T, w *World) []cert.Signed {
			manyAsks(t, w, 5)
			return signed(w, both, creditFact(0, 0, wallet(1), usdc), creditFact(1, 1, wallet(2), 3*usdc),
				creditFact(2, 2, [32]byte{}, usdc))
		}, func(w *World, l []cert.Signed) ([]contracts.EntryAnswer, error) {
			return w.Exchange(0).RelayMany(bctx, cert.ExchangeCredit, l)
		}, func(w *World, s cert.Signed) error { _, err := w.Exchange(0).Relay(bctx, s); return err }},
		{"mints", cert.TargetMint, func(t *testing.T, w *World) []cert.Signed {
			var f []cert.Fact
			for range 3 {
				f = append(f, w.MintFact(w.Deposit(wallet(1), 100*usdc, 0)))
			}
			return signed(w, both, f...)
		}, func(w *World, l []cert.Signed) ([]contracts.EntryAnswer, error) { return w.Mint(0).MintMany(bctx, l) },
			func(w *World, s cert.Signed) error { return w.Mint(0).Mint(bctx, s.Fact, s.Sigs) }},
		{"reports", cert.TargetMint, func(t *testing.T, w *World) []cert.Signed {
			f, _ := minted(t, w, 2, 100*usdc)
			return []cert.Signed{w.Sign(f[0], 2), w.Sign(mintOf(w, 1, usdc, 0), 2), w.Sign(f[1], 2)}
		}, func(w *World, l []cert.Signed) ([]contracts.EntryAnswer, error) { return w.Mint(0).ReportMany(bctx, l) },
			func(w *World, s cert.Signed) error {
				_, err := w.Mint(0).ReportMintSigs(bctx, s.Fact, s.Sigs)
				return err
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, b := world{w: NewWorld(Options{})}, world{w: NewWorld(Options{})}
			a.batched, b.batched = c.setup(t, a.w), c.setup(t, b.w)
			got, err := c.batch(a.w, a.batched)
			if err != nil || len(got) != len(a.batched) {
				t.Fatalf("%v %v (%s)", got, err, a.w.LastRefusal())
			}
			for _, s := range b.batched {
				if err := c.single(b.w, s); err != nil {
					t.Fatalf("%v (%s)", err, b.w.LastRefusal())
				}
			}
			if !reflect.DeepEqual(a.w.models[c.target], b.w.models[c.target]) {
				t.Fatal("the states differ")
			}
		})
	}
}

// A batch is one paid transaction, kept in the history with its real parameters, and one relay in the log an entry.
func TestBatchInTheHistory(t *testing.T) {
	w := NewWorld(Options{})
	_, o := minted(t, w, 2, 100*usdc)
	from, fees := w.NowMs(), w.RelayFees(0)
	list := signed(w, both, o...)
	w.DropRelay("mintOrders", o[0].Key())
	if got := answers(t, w)(w.Token(0).RelayMany(bctx, cert.MintOrder, list)); got != "applied,applied" {
		t.Fatal(got)
	}
	if w.Credited(0) || !w.Credited(1) {
		t.Fatal("the dropped entry arrived")
	}
	if w.RelayFees(0)-fees != callFee {
		t.Fatal("fees", w.RelayFees(0)-fees)
	}
	rows := ok[[]txRow](t)(history(w, cert.TargetToken))
	text, err := contracts.BatchEntries(cert.MintOrder, list)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].method != "relayMany" || len(rows[0].params) != 2 || rows[0].params[0] != "MintOrder" ||
		rows[0].params[1] != text {
		t.Fatalf("%+v", rows[0])
	}
	if n := w.Calls(from, w.NowMs()+1e9)[0][Call{Contract: "Token", Method: "relayMany MintOrder"}]; n != 1 {
		t.Fatal("calls", n)
	}
	log := w.Relays(cert.MintOrder)
	if len(log) != 2 || log[0] != (RelayCall{Target: cert.TargetToken, Key: "0", Submitter: 0, Outcome: "applied"}) {
		t.Fatalf("%+v", log)
	}

	mf := signed(w, both, w.MintFact(w.Deposit(wallet(1), 100*usdc, 0)))
	fees = w.RelayFees(0)
	answers(t, w)(w.Mint(0).MintMany(bctx, mf))
	answers(t, w)(w.Mint(0).ReportMany(bctx, mf))
	if w.RelayFees(0)-fees != callFee {
		t.Fatal("fees of mintMany", w.RelayFees(0)-fees)
	}
	text, err = contracts.BatchEntries(cert.Mint, mf)
	if err != nil {
		t.Fatal(err)
	}
	rows = ok[[]txRow](t)(history(w, cert.TargetMint))
	if rows[0].method != "reportMany" || rows[1].method != "mintMany" || len(rows[1].params) != 1 ||
		rows[1].params[0] != text {
		t.Fatalf("%+v %+v", rows[0], rows[1])
	}
	if n := len(w.Relays(cert.Mint)); n != 3 {
		t.Fatal("mint log", n)
	}
}

type txRow struct {
	method string
	params []string
}

// history is the calls of a contract, newest first, their text parameters.
func history(w *World, t cert.Target) ([]txRow, error) {
	rows, err := w.Chain().ContractTxs(bctx, w.Address(t), 0, 100)
	var out []txRow
	for _, r := range rows {
		if r.Method == "" {
			continue
		}
		x := txRow{method: r.Method}
		for _, p := range r.Params {
			if p.VString != nil {
				x.params = append(x.params, *p.VString)
			}
		}
		out = append(out, x)
	}
	return out, err
}

// Contracts that are not linked refuse every batch call as a whole.
func TestBatchOnUnlinked(t *testing.T) {
	w := NewWorld(Options{NoGenesis: true})
	throws(t, w, cert.TargetToken, "state", func() ([]contracts.EntryAnswer, error) {
		return w.Token(0).RelayMany(bctx, cert.MintOrder, signed(w, both, orderFact(0, wallet(1), usdc)))
	})
	throws(t, w, cert.TargetCustody, "state", func() ([]contracts.EntryAnswer, error) {
		return w.Custody(0).RelayMany(bctx, cert.Burn, signed(w, both, burnFact(0)))
	})
	throws(t, w, cert.TargetExchange, "state", func() ([]contracts.EntryAnswer, error) {
		return w.Exchange(0).RelayMany(bctx, cert.ExchangeCredit, signed(w, both, creditFact(0, 1, wallet(1), usdc)))
	})
	for _, call := range []func([]cert.Signed) ([]contracts.EntryAnswer, error){
		func(l []cert.Signed) ([]contracts.EntryAnswer, error) { return w.Mint(0).MintMany(bctx, l) },
		func(l []cert.Signed) ([]contracts.EntryAnswer, error) { return w.Mint(0).ReportMany(bctx, l) },
	} {
		throws(t, w, cert.TargetMint, "state", func() ([]contracts.EntryAnswer, error) {
			return call(signed(w, both, mintOf(w, 0, usdc, 0)))
		})
	}
}

// TestMintWindows: Mint takes an id below 4,096 above its vault view's nextDepositId and below 256 above mintedBelow.
func TestMintWindows(t *testing.T) {
	w := NewWorld(Options{})
	m := w.mint()
	m.done.below = 3856 // nothing below it is left, and the view's nextDepositId is 0
	for id, want := range map[uint64]string{4095: "", 4096: "limit", 3856 + 255: "limit"} {
		if got := m.refusal(id); got != want {
			t.Error(id, got)
		}
	}
	m.view.nextDepositID = 100
	for id, want := range map[uint64]string{4096: "", 3856 + 255: "", 3856 + 256: "limit"} {
		if got := m.refusal(id); got != want {
			t.Error("view at 100:", id, got)
		}
	}
}
