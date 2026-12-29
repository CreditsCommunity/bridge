package contracts

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// batchOf is n entries of the fixture certificate of typ, each with the signatures of the fixture.
func batchOf(t *testing.T, typ string, n int) []cert.Signed {
	t.Helper()
	var s cert.Signed
	if typ == "Mint" { // its fixture is of mint, not of relay
		s = mintFact(t)
	} else {
		s = signedOf(t, relayOf(t, typ))
	}
	out := make([]cert.Signed, n)
	for i := range out {
		out[i] = s
	}
	return out
}

func entryText(t *testing.T, list []cert.Signed) string {
	t.Helper()
	var out []string
	for _, s := range list {
		sigs, err := sigsText(s.Sigs)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, s.Fact.FieldsText()+"#"+sigs)
	}
	return strings.Join(out, "\n")
}

type batchCall struct {
	name, method string
	ty           cert.Type
	params       func(entries string) []*general.Variant
	call         func([]cert.Signed) ([]EntryAnswer, error)
	// words are all the answers the method can give; other is one of another method
	words, other []string
}

func batchCalls(t *testing.T, ctx context.Context) (*stub, []batchCall) {
	t.Helper()
	h, n := newStub(t)
	token, mint := NewToken(n, signer, address0, maxFee()), NewMint(n, signer, address0, maxFee())
	custody, exchange := NewCustody(n, signer, address0, maxFee()), NewExchange(n, signer, address0, maxFee())
	typed := func(ty cert.Type) func(string) []*general.Variant {
		return func(e string) []*general.Variant { return []*general.Variant{str(ty.Name()), str(e)} }
	}
	alone := func(e string) []*general.Variant { return []*general.Variant{str(e)} }
	relay := func(c interface {
		RelayMany(context.Context, cert.Type, []cert.Signed) ([]EntryAnswer, error)
	}, ty cert.Type) func([]cert.Signed) ([]EntryAnswer, error) {
		return func(l []cert.Signed) ([]EntryAnswer, error) { return c.RelayMany(ctx, ty, l) }
	}
	return h, []batchCall{
		{name: "token", method: "relayMany", ty: cert.MintOrder, params: typed(cert.MintOrder),
			call: relay(token, cert.MintOrder), words: []string{"applied", "done", "limit", "signature"},
			other: []string{"order", "later", "blocked", "state", "mismatch", "ok 1 0"}},
		{name: "custody", method: "relayMany", ty: cert.Burn, params: typed(cert.Burn),
			call: relay(custody, cert.Burn), words: []string{"applied", "done", "order", "signature"},
			other: []string{"limit", "later", "blocked", "state"}},
		{name: "exchange", method: "relayMany", ty: cert.ExchangeCredit, params: typed(cert.ExchangeCredit),
			call: relay(exchange, cert.ExchangeCredit), words: []string{"applied", "done", "limit", "signature", "later"},
			other: []string{"order", "blocked", "state"}},
		{name: "mint", method: "mintMany", ty: cert.Mint, params: alone,
			call:  func(l []cert.Signed) ([]EntryAnswer, error) { return mint.MintMany(ctx, l) },
			words: []string{"applied", "done", "limit", "blocked", "signature"},
			other: []string{"order", "later", "state", "mismatch", "ok 1 0"}},
		{name: "report", method: "reportMany", ty: cert.Mint, params: alone,
			call:  func(l []cert.Signed) ([]EntryAnswer, error) { return mint.ReportMany(ctx, l) },
			words: []string{"done", "state", "signature", "mismatch", "ok 3 1"},
			other: []string{"applied", "limit", "blocked", "later", "ok", "ok 1", "ok 1 65", "ok 01 0"}},
	}
}

// The batch calls send exactly FieldsText()#SigsText() lines joined by \n and read one known word a line; anything
// else is an error for the whole call, which has landed.
func TestBatchCalls(t *testing.T) {
	ctx := context.Background()
	h, calls := batchCalls(t, ctx)
	for _, c := range calls {
		list := batchOf(t, c.ty.Name(), len(c.words))
		h.setFlow(strResult(strings.Join(c.words, "\n")))
		got, err := c.call(list)
		if err != nil {
			t.Fatal(c.name, err)
		}
		var want []EntryAnswer
		for _, w := range c.words {
			if strings.HasPrefix(w, "ok ") {
				want = append(want, EntryAnswer{Word: "ok", Joined: 3, Orphans: 1})
			} else {
				want = append(want, EntryAnswer{Word: w})
			}
		}
		if !slices.Equal(got, want) {
			t.Fatal(c.name, got)
		}
		sent := h.sentCalls()
		wantParams(t, sent[len(sent)-1], c.method, c.params(entryText(t, list))...)

		bad := []string{"", c.words[0], strings.Repeat(c.words[0]+"\n", 2) + c.words[0], c.words[0] + "\n" + c.words[0] + "\n",
			c.words[0] + "\n", c.words[0] + "\nwhat"}
		for _, o := range c.other {
			bad = append(bad, c.words[0]+"\n"+o)
		}
		two := batchOf(t, c.ty.Name(), 2)
		for _, b := range bad {
			h.setFlow(strResult(b))
			got, err := c.call(two)
			if !errors.Is(err, credits.ErrOutcomeUnknown) || !errors.Is(err, ErrAnswer) || got != nil {
				t.Fatalf("%s %q: %v %v", c.name, b, got, err)
			}
		}
	}
}

// What the contract would throw for the whole call for its form is refused before anything is sent.
func TestBatchRefusedBeforeSending(t *testing.T) {
	ctx := context.Background()
	h, calls := batchCalls(t, ctx)
	for _, c := range calls {
		ok := batchOf(t, c.ty.Name(), 1)[0]
		other := batchOf(t, "VaultView", 1)[0]
		sigs := func(n int) cert.Signed {
			s := ok
			s.Sigs = nil
			for i := range n {
				s.Sigs = append(s.Sigs, sigN(byte(i)))
			}
			return s
		}
		hand := ok
		hand.Fact.Fields = slices.Clone(ok.Fact.Fields)
		hand.Fact.Fields[0] = "01"
		for name, list := range map[string][]cert.Signed{
			"none":           nil,
			"17 entries":     batchOf(t, c.ty.Name(), 17),
			"65 signatures":  {sigs(33), sigs(32)},
			"no signature":   {ok, sigs(0)},
			"another type":   {ok, other},
			"not canonical":  {hand},
			"with a payload": {{Fact: cert.Fact{Type: ok.Fact.Type, Fields: ok.Fact.Fields, Payload: "x"}, Sigs: ok.Sigs}},
		} {
			if got, err := c.call(list); err == nil || got != nil {
				t.Fatal(c.name, name, got, err)
			}
		}
		if len(h.sentCalls()) != 0 {
			t.Fatal(c.name, "sent")
		}
	}
	// 16 entries and 64 signatures are within the bounds
	full := batchOf(t, "Burn", 16)
	for i := range full {
		full[i].Sigs = [][65]byte{sigN(1), sigN(2), sigN(3), sigN(4)}
	}
	if _, err := BatchEntries(cert.Burn, full); err != nil {
		t.Fatal(err)
	}
}

func TestParkedReads(t *testing.T) {
	ctx := context.Background()
	h, n := newStub(t)
	token := NewToken(n, signer, address0, maxFee())
	answerGetter(h, "5|8192|1|12.345678")
	info, err := token.ParkedInfo(ctx)
	if err != nil || info != (ParkedInfo{Buckets: 5, Max: 8192, FirstKept: 1, Parked: 12_345_678}) {
		t.Fatal(info, err)
	}
	wantParams(t, h.lastRead(t), "getParkedInfo")
	for _, bad := range []string{"", "5|8192|1", "5|8192|1|12", "5|8192|6|0.000000", "8193|8192|0|0.000000",
		"5|8192|1|12.345678|0"} {
		answerGetter(h, bad)
		if _, err := token.ParkedInfo(ctx); !errors.Is(err, ErrAnswer) {
			t.Fatalf("%q: %v", bad, err)
		}
	}

	rows := make([]string, 256)
	for i := range rows {
		rows[i] = "-"
	}
	rows[0], rows[255] = ks(1)+"|0.010000", ks(2)+"|0.999999"
	answerGetter(h, hw(9)+"\n"+strings.Join(rows, "\n"))
	list, ok, err := token.Parked(ctx, 3)
	if err != nil || !ok || list.Root != kw(9) || len(list.Rows) != 256 {
		t.Fatal(ok, err, len(list.Rows))
	}
	for i, want := range map[int]ParkedRow{0: {Wallet: kw(1), Amount: 10_000}, 1: {Taken: true},
		255: {Wallet: kw(2), Amount: 999_999}} {
		if list.Rows[i] != want {
			t.Fatal(i, list.Rows[i])
		}
	}
	wantParams(t, h.lastRead(t), "getParked", num(3))
	answerGetter(h, hw(9))
	if list, ok, err := token.Parked(ctx, 0); err != nil || !ok || list.Root != kw(9) || list.Rows != nil {
		t.Fatal(list, ok, err)
	}
	answerGetter(h, "")
	if _, ok, err := token.Parked(ctx, 7); err != nil || ok {
		t.Fatal(ok, err)
	}
	full := hw(9) + "\n" + strings.Join(rows, "\n")
	for _, bad := range []string{"0x12", hw(9) + "\n-", full + "\n-", full + "\n",
		hw(9) + "\n" + strings.Join(append(slices.Clone(rows[1:]), "x"), "\n"),
		hw(9) + "\n" + strings.Join(append(slices.Clone(rows[1:]), ks(1)+"|0.000000"), "\n"),
		hw(9) + "\n" + strings.Join(append(slices.Clone(rows[1:]), ks(1)+"|1.000000"), "\n"),
		hw(9) + "\n" + strings.Join(append(slices.Clone(rows[1:]), ks(1)+"|0.5"), "\n")} {
		answerGetter(h, bad)
		if _, ok, err := token.Parked(ctx, 0); !errors.Is(err, ErrAnswer) || ok {
			t.Fatalf("%.80q: %v %v", bad, ok, err)
		}
	}
}

// getAccounts has `parked` as its sixth and last field (spec 5.5.2).
func TestAccountsReadsParked(t *testing.T) {
	ctx := context.Background()
	h, n := newStub(t)
	token := NewToken(n, signer, address0, maxFee())
	answerGetter(h, "6.000000|1.000000|0.000001|0.000002|0.500000|0.250000")
	got, err := token.Accounts(ctx)
	want := Accounts{Supply: 6_000_000, Exchange: 1_000_000, Dust: 1, Fund: 2, Residuals: 500_000,
		Parked: units.CsUSDC(250_000)}
	if err != nil || got != want {
		t.Fatal(got, err)
	}
	answerGetter(h, "6.000000|1.000000|0.000001|0.000002|0.500000")
	if _, err := token.Accounts(ctx); !errors.Is(err, ErrAnswer) {
		t.Fatal("five fields:", err)
	}
}
