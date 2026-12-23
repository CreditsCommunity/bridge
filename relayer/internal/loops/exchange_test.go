package loops_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	cs     = units.CS(1_000_000)
	dayDur = 24 * time.Hour
)

// xcluster is a cluster whose relayers have an archive, as the cycle runs it before the loops.
type xcluster struct {
	*cluster
	arch []*archive.Archive
}

func newExchange(t *testing.T, n int) *xcluster {
	t.Helper()
	x := &xcluster{cluster: newCluster(t, n)}
	for _, e := range x.Envs {
		x.wire(e)
	}
	return x
}

func (x *xcluster) wire(e *env) {
	w := x.W
	a := archive.New(e.Store, e.Pub, e.Peers, func() contracts.Ten { return e.Ten },
		archive.Options{Chain: w.Chain(), Bridge: w.Bridge()})
	e.L.Records = a
	x.arch = append(x.arch, a)
}

// see is one archive step of every relayer; settle makes what it saw deep and final.
func (x *xcluster) see(t *testing.T) {
	t.Helper()
	for i, e := range x.Envs {
		e.refresh(t)
		must(t, x.arch[i].Step(ctx, e.L.Health))
	}
}

func (x *xcluster) settle(t *testing.T) {
	t.Helper()
	x.see(t)
	x.W.AdvanceCreditsBlocks(deepBlocks)
	x.see(t)
}

// round is one cycle of the Exchange loops of every relayer, then the pipeline.
func (x *xcluster) round(t *testing.T) {
	t.Helper()
	for i, e := range x.Envs {
		e.refresh(t)
		must(t, x.arch[i].Step(ctx, e.L.Health))
		must(t, loops.CreditStep(ctx, e.L))
		must(t, loops.DebitStep(ctx, e.L))
		must(t, loops.DeliverStep(ctx, e.L))
	}
	x.pipe(t)
}

func (x *xcluster) rounds(t *testing.T, n int) {
	t.Helper()
	for range n {
		x.round(t)
	}
}

// relayCredit puts a credit of the test's own making into Exchange.
func (x *xcluster) relayCredit(t *testing.T, id uint64, kind uint8, wallet [32]byte, amount units.CsUSDC,
	price units.Price) {
	t.Helper()
	f, err := cert.NewExchangeCredit(id, kind, wallet, amount, price)
	must(t, err)
	s := x.W.Sign(f, x.all()...)
	if _, err := x.W.Exchange(0).Relay(ctx, s); err != nil {
		t.Fatalf("credit %d: %v (%s)", id, err, x.W.LastRefusal())
	}
}

func (x *xcluster) all() (ids []int) {
	for i := range x.Envs {
		ids = append(ids, i)
	}
	return ids
}

func wallet(n int) [32]byte { return [32]byte{0: 0xab, 30: byte(n >> 8), 31: byte(n)} }

// sell puts an ask of a wallet that is given the CS for it.
func (x *xcluster) sell(t *testing.T, seller [32]byte, amount units.CS, price units.Price) uint64 {
	t.Helper()
	x.W.SetBalance(seller, amount)
	id, err := x.W.Ask(seller, amount, price)
	if err != nil {
		t.Fatal(err, x.W.LastRefusal())
	}
	return id
}

// toExchange is a user with amount+1 csUSDC sending amount to Exchange.
func (x *xcluster) toExchange(t *testing.T, user [32]byte, amount units.CsUSDC) uint64 {
	t.Helper()
	x.W.ForceMint(user, amount+usd)
	id, err := x.W.ToExchange(user, amount, 0)
	must(t, err)
	return id
}

// debits puts n debits into Exchange, one for each of n credits that buy nothing (the book is empty).
func (x *xcluster) debits(t *testing.T, n int) {
	t.Helper()
	for i := range n {
		u := wallet(1000 + i)
		id := x.toExchange(t, u, 5*usd)
		rec, ok, err := x.W.Token(0).Credit(ctx, id)
		must(t, err)
		if !ok {
			t.Fatal("no credit", id)
		}
		x.relayCredit(t, id, rec.Kind, rec.Wallet, rec.Amount, rec.Price)
	}
}

// debitStep is one refresh and DebitStep of relayer i.
func (x *xcluster) debitStep(t *testing.T, i int) {
	t.Helper()
	e := x.Envs[i]
	e.refresh(t)
	must(t, loops.DebitStep(ctx, e.L))
}

func (x *xcluster) tokenDebits(t *testing.T) contracts.DebitsState {
	t.Helper()
	d, err := x.W.Token(0).Debits(ctx)
	must(t, err)
	return d
}

// TestConversionCreditCertified: the conversion of a mint order is certified once deep and fills in Exchange.
func TestConversionCreditCertified(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.sell(t, wallet(1), 100*cs, 100_000)
	x.W.Deposit(user(1), 100*usd, 0)
	x.finalize()
	x.run(t, 3)
	if !x.W.Credited(0) {
		t.Fatal("not minted on Token")
	}
	// the credit record of the order, not yet deep for the archive
	rec, ok, err := x.W.Token(0).Credit(ctx, 0)
	must(t, err)
	if !ok || rec.Kind != 1 {
		t.Fatalf("%+v", rec)
	}
	e := x.Envs[0]
	x.see(t)
	must(t, loops.CreditStep(ctx, e.L))
	if _, ok := e.signed(t, cert.ExchangeCredit, 0); ok {
		t.Fatal("signed before depth")
	}
	x.settle(t)
	for _, e := range x.Envs {
		must(t, loops.CreditStep(ctx, e.L))
		f, ok := e.signed(t, cert.ExchangeCredit, 0)
		if !ok || f.FieldsText() != rec.Fact().FieldsText() {
			t.Fatalf("%v %v", ok, f.Fields)
		}
	}
	x.pipe(t)
	a, err := x.W.Exchange(0).CreditApplied(ctx, 0)
	must(t, err)
	got, err := x.W.Exchange(0).CsClaimable(ctx, user(1))
	must(t, err)
	if a.Spent == 0 || got == 0 || len(x.W.Relays(cert.ExchangeCredit)) != 1 {
		t.Fatalf("spent %v, claim %v, %v", a.Spent, got, x.W.Relays(cert.ExchangeCredit))
	}
	for _, e := range x.Envs {
		e.refresh(t)
		must(t, loops.CreditStep(ctx, e.L))
		x.W.AdvanceCreditsBlocks(10) // the cursor passes what is applied once that is deep
		e.refresh(t)
		must(t, loops.CreditStep(ctx, e.L))
		if v := e.cursor(t, store.CurNextCreditToCertify); v != 1 {
			t.Fatal("cursor", v)
		}
	}
}

// TestCreditWindowFromExchangeWatermark: an id 256 or more above the lowest one Exchange has not applied waits.
func TestCreditWindowFromExchangeWatermark(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	for i := range 258 {
		x.toExchange(t, wallet(i), 5*usd)
	}
	x.settle(t)
	e := x.Envs[0]
	e.refresh(t)
	must(t, loops.CreditStep(ctx, e.L))
	signed := func(id uint64) bool { _, ok := e.signed(t, cert.ExchangeCredit, id); return ok }
	if !signed(0) || !signed(255) || signed(256) || signed(257) {
		t.Fatal(signed(0), signed(255), signed(256), signed(257))
	}
	// Exchange applies 0: the window moves by one
	rec, _, err := x.W.Token(0).Credit(ctx, 0)
	must(t, err)
	x.relayCredit(t, 0, rec.Kind, rec.Wallet, rec.Amount, rec.Price)
	e.refresh(t)
	must(t, loops.CreditStep(ctx, e.L))
	if !signed(256) || signed(257) {
		t.Fatal(signed(256), signed(257))
	}
	x.W.AdvanceCreditsBlocks(10)
	e.refresh(t)
	must(t, loops.CreditStep(ctx, e.L))
	if e.cursor(t, store.CurNextCreditToCertify) != 1 {
		t.Fatal(signed(256), signed(257), e.cursor(t, store.CurNextCreditToCertify))
	}
}

// TestDebitsRangeFromTokenNextMax64: 70 debits go as next..next+63, then as next+64..69 once the first applied.
func TestDebitsRangeFromTokenNextMax64(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 70)
	x.settle(t)
	x.debitStep(t, 0)
	e := x.Envs[0]
	f, ok := e.signed(t, cert.ExchangeDebits, 0)
	if !ok || f.Fields[0] != "0" || f.Fields[1] != "63" {
		t.Fatal(ok, f.Fields)
	}
	for i := 1; i < 3; i++ {
		x.debitStep(t, i)
	}
	x.pipe(t)
	if x.tokenDebits(t).Next != 64 {
		t.Fatal(x.tokenDebits(t))
	}
	x.W.Advance(time.Minute)
	for i := range 3 {
		x.debitStep(t, i)
	}
	g, ok := e.signed(t, cert.ExchangeDebits, 64)
	if !ok || g.Fields[1] != "69" {
		t.Fatal(ok, g.Fields)
	}
	x.pipe(t)
	if d := x.tokenDebits(t); d.Next != 70 || d.Void != 0 {
		t.Fatal(d)
	}
}

// TestDebitsSameRangeForAll: relayers that look at different times cut the same range, however many debits there are
// by then; one that looks while the range may still grow waits.
func TestDebitsSameRangeForAll(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 3)
	x.settle(t)
	x.debitStep(t, 0)
	if _, ok := x.Envs[0].signed(t, cert.ExchangeDebits, 0); ok {
		t.Fatal("signed while the range may still grow")
	}
	x.W.Advance(40 * time.Second)
	x.debits(t, 2) // later debits are of the next range
	x.settle(t)
	for i := range 3 {
		x.debitStep(t, i)
		f, ok := x.Envs[i].signed(t, cert.ExchangeDebits, 0)
		if !ok || f.Fields[1] != "2" {
			t.Fatal(i, ok, f.Fields)
		}
	}
}

// TestDebitsPayloadNamesCredits: the payload names each debit's credit, by id, as the contracts read it.
func TestDebitsPayloadNamesCredits(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 2)
	x.W.Advance(40 * time.Second)
	x.settle(t)
	x.debitStep(t, 0)
	f, ok := x.Envs[0].signed(t, cert.ExchangeDebits, 0)
	if !ok {
		t.Fatal("not signed")
	}
	recs, err := x.W.Exchange(0).DebitsFrom(ctx, 0, 2)
	must(t, err)
	var rows []string
	var list []cert.Debit
	for _, d := range recs {
		rows = append(rows, strconv.FormatUint(d.ID, 10)+":"+strconv.FormatUint(d.CreditID, 10)+":"+
			strconv.Itoa(int(d.Kind))+":"+base58Text(d.Wallet)+":"+d.Amount.String())
		list = append(list, cert.Debit{ID: d.ID, CreditID: d.CreditID, Kind: d.Kind, Wallet: d.Wallet, Amount: d.Amount})
	}
	want, err := cert.NewExchangeDebits(0, 1, list)
	must(t, err)
	if f.Payload != strings.Join(rows, ",") || f.FieldsText() != want.FieldsText() {
		t.Fatal(f.Payload, rows)
	}
}

// TestDebitsWaitDuringFullPause: signed, not submitted under a full pause; submitted at the single level.
func TestDebitsWaitDuringFullPause(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 1)
	x.W.Advance(40 * time.Second)
	x.settle(t)
	for _, i := range []int{0, 1} {
		must(t, x.W.Token(i).PauseCall(ctx, "test"))
	}
	if k := x.W.PauseState().Kind; k != 2 {
		t.Fatal("not a full pause", k)
	}
	x.W.AdvanceCreditsBlocks(1) // the pauses are in a block, where the relayers' readers find them
	for i := range 3 {
		x.debitStep(t, i)
	}
	x.pipe(t)
	x.pipe(t)
	if x.tokenDebits(t).Next != 0 || len(x.W.Relays(cert.ExchangeDebits)) != 0 {
		t.Fatal("submitted under a full pause", x.W.Relays(cert.ExchangeDebits))
	}
	if _, ok := x.Envs[0].signed(t, cert.ExchangeDebits, 0); !ok {
		t.Fatal("not signed")
	}
	x.jump(t, 73*time.Hour) // the full level runs out: single
	for i := range 3 {
		x.debitStep(t, i)
	}
	x.pipe(t)
	if x.tokenDebits(t).Next != 1 {
		t.Fatal("not submitted at the single level")
	}
}

// TestDebitShortfallAnswerStopsChannel: an answer of shortfall stops the range without retries until a voidShortfall
// applies; then the same range goes once more and applies.
func TestDebitShortfallAnswerStopsChannel(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 1)
	x.W.ForceShortfall()
	x.W.Advance(40 * time.Second)
	x.settle(t)
	x.round(t)
	x.round(t)
	sent := len(x.W.Relays(cert.ExchangeDebits))
	if sent == 0 || sent > 3 || x.tokenDebits(t).Next != 0 {
		t.Fatal(sent, x.tokenDebits(t))
	}
	x.jump(t, 23*time.Hour)
	x.round(t)
	if n := len(x.W.Relays(cert.ExchangeDebits)); n != sent {
		t.Fatal("sent again within a day", n, sent)
	}
	// once a day it goes again, by the one relayer whose turn it is: the bug may have been repaired
	total := 0
	for day := range 4 {
		x.jump(t, 24*time.Hour)
		x.round(t)
		x.jump(t, 2*time.Minute)
		x.round(t)
		x.jump(t, 2*time.Minute)
		x.round(t)
		n := len(x.W.Relays(cert.ExchangeDebits))
		if n-sent > 1 {
			t.Fatal("day", day, "sent more than once:", n-sent)
		}
		total, sent = total+n-sent, n
	}
	if total < 2 || x.tokenDebits(t).Next != 0 {
		t.Fatal("not sent again once a day", total)
	}
	x.Envs[0].refresh(t)
	must(t, loops.DebitStep(ctx, x.Envs[0].L))
	if !x.Envs[0].alarm("shortfalls") {
		t.Fatal(x.Envs[0].L.Alarms)
	}
	// voidShortfall of debit 0: it applies 7 days after it arrived, on the next call of Token
	now := uint64(x.W.NowMs())
	d, err := cert.NewDecision(cert.DecisionValues{ProposalID: 1, Kind: 13, Seq: 1, ExecutedAt: now,
		Targets: []cert.Target{cert.TargetToken}}, "0", "0")
	if err != nil {
		t.Fatal(err)
	}
	_, err = x.W.Token(0).Relay(ctx, x.W.Sign(d, 0, 1, 2))
	if err != nil {
		t.Fatal(err, x.W.LastRefusal())
	}
	x.jump(t, 7*dayDur+time.Hour)
	must(t, x.W.Token(0).Register(ctx))
	x.rounds(t, 3)
	if x.tokenDebits(t).Next != 1 {
		t.Fatal(x.tokenDebits(t), x.W.Relays(cert.ExchangeDebits))
	}
	if n := len(x.W.Relays(cert.ExchangeDebits)); n != sent+1 {
		t.Fatal("sent", n, "after", sent)
	}
}

func base58Text(k [32]byte) string { return base58.Encode(k[:]) }
