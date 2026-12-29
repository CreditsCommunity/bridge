package links

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/attest"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const cs = units.CS(1_000_000)

var (
	ctx = context.Background()
	now = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	// delegated is when the made-up delegations start
	delegated = now.Add(-30 * 24 * time.Hour)
)

// w is a made-up wallet.
func w(name string) (k [32]byte) {
	copy(k[:], name)
	return k
}

func b58(name string) string { k := w(name); return base58.Encode(k[:]) }

// fake is a node: the delegations to each wallet and its history, newest first.
type fake struct {
	delegations map[[32]byte][]credits.Delegation
	history     map[[32]byte][]credits.Movement
	// total is the count the node gives where it is not the number of rows it holds: a pruned node
	total  map[[32]byte]int64
	fail   map[[32]byte]error
	lag    int64
	reads  []string
	block  chan struct{}
	nextID int64
}

func newFake() *fake {
	return &fake{delegations: map[[32]byte][]credits.Delegation{}, history: map[[32]byte][]credits.Movement{},
		total: map[[32]byte]int64{}, fail: map[[32]byte]error{}}
}

func (f *fake) Sync(context.Context) (credits.SyncInfo, error) {
	return credits.SyncInfo{LastBlock: 1000, CurrRound: 1000 + f.lag}, nil
}

func (f *fake) Delegations(_ context.Context, wallet [32]byte) ([]credits.Delegation, error) {
	return f.delegations[wallet], f.fail[wallet]
}

func (f *fake) History(c context.Context, wallet [32]byte, offset, limit int64) (credits.WalletHistory, error) {
	if f.block != nil {
		select {
		case <-f.block:
		case <-c.Done():
			return credits.WalletHistory{}, c.Err()
		}
	}
	f.reads = append(f.reads, strings.TrimRight(string(wallet[:]), "\x00"))
	if err := f.fail[wallet]; err != nil {
		return credits.WalletHistory{}, err
	}
	rows := f.history[wallet]
	total := int64(len(rows))
	if n, ok := f.total[wallet]; ok {
		total = n
	}
	a := min(offset, int64(len(rows)))
	b := min(a+limit, int64(len(rows)))
	return credits.WalletHistory{Rows: rows[a:b], Total: total}, nil
}

// send moves CS from one wallet to another, ago before the delegations start.
func (f *fake) send(from, to string, amount units.CS, ago time.Duration) {
	f.nextID++
	m := credits.Movement{ID: credits.TxID{Seq: f.nextID}, Source: w(from), Target: w(to), Amount: amount, Funds: true,
		TimeMs: delegated.Add(-ago).UnixMilli()}
	for _, k := range []string{from, to} {
		rows := append(f.history[w(k)], m)
		slices.SortStableFunc(rows, func(a, b credits.Movement) int { return int(b.TimeMs/1000 - a.TimeMs/1000) })
		f.history[w(k)] = rows
	}
}

// delegate is a counted delegation of one year from donor to relayer.
func (f *fake) delegate(donor, relayer string, amount units.CS) {
	f.delegations[w(relayer)] = append(f.delegations[w(relayer)], credits.Delegation{From: w(donor), Sum: amount,
		Coeff: 4, FromTime: delegated.Unix(), ValidUntil: delegated.Add(366 * 24 * time.Hour).Unix()})
}

// applicant has two donors of 1000 and 3000 CS.
func applicant(f *fake) Party {
	f.delegate("d1", "node", 1000*cs)
	f.delegate("d2", "node", 3000*cs)
	return Party{ID: 5, Wallet: w("node"), CsReturn: w("return")}
}

func read(t *testing.T, f *fake, subject Party, others ...Party) Report {
	t.Helper()
	l := DefaultLimits
	l.Now = func() time.Time { return now }
	r, err := Read(ctx, f, subject, others, l)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func links(r Report, kind string) (out []Link) {
	for _, l := range r.Links {
		if l.Kind == kind {
			out = append(out, l)
		}
	}
	return out
}

func one(t *testing.T, r Report, kind string) Link {
	t.Helper()
	l := links(r, kind)
	if len(l) != 1 {
		t.Fatalf("%d links of kind %q: %+v", len(l), kind, r.Links)
	}
	return l[0]
}

func TestNoLink(t *testing.T) {
	f := newFake()
	s := applicant(f)
	f.send("x", "d1", 5000*cs, time.Hour)
	f.send("y", "d2", 5000*cs, time.Hour)
	f.send("d1", "z", 1*cs, time.Hour)
	r := read(t, f, s)
	if len(r.Links) != 0 || len(r.Gaps) != 0 || r.Donors != 2 || r.Total != 4000*cs {
		t.Fatalf("%+v", r)
	}
	if got := r.Summary(); got != "no possible link found (one hop)" {
		t.Errorf("%q", got)
	}
	text := strings.Join(r.Lines(), "\n")
	for _, want := range []string{"A link is not proof: ask the applicant.", "One hop"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
}

// The counted delegations are those the D condition counts.
func TestCountedAsTheCondition(t *testing.T) {
	f := newFake()
	s := applicant(f)
	f.delegate("node", "node", 500*cs)
	short := f.delegations[w("node")][0]
	short.From, short.Coeff = w("d3"), 1
	ended := f.delegations[w("node")][0]
	ended.From, ended.ValidUntil = w("d4"), now.Unix()
	f.delegations[w("node")] = append(f.delegations[w("node")], short, ended)
	want := attest.CountDelegations(f.delegations[w("node")], s.Wallet, now.Unix(), attest.DefaultRule)
	r := read(t, f, s)
	if r.Total != want.Total || r.Donors != want.Donors {
		t.Errorf("%s of %d, the condition counts %s of %d", r.Total, r.Donors, want.Total, want.Donors)
	}
}

func TestDirectFromNodeAndReturnWallet(t *testing.T) {
	f := newFake()
	s := applicant(f)
	f.send("node", "d1", 600*cs, 48*time.Hour)
	f.send("node", "d1", 500*cs, 24*time.Hour)
	f.send("return", "d2", 3000*cs, time.Hour)
	r := read(t, f, s)
	got := links(r, Direct)
	if len(got) != 2 {
		t.Fatalf("%+v", r.Links)
	}
	// the largest first
	ret, node := got[0], got[1]
	if ret.Source != b58("return") || !slices.Equal(ret.Wallets, []string{b58("d2")}) || ret.CS != 3000*cs ||
		ret.ShareBps != 7500 {
		t.Errorf("%+v", ret)
	}
	if node.Source != b58("node") || !slices.Equal(node.Wallets, []string{b58("d1")}) || node.CS != 1100*cs ||
		node.ShareBps != 2500 || node.FirstMs != delegated.Add(-48*time.Hour).UnixMilli() ||
		node.LastMs != delegated.Add(-24*time.Hour).UnixMilli() {
		t.Errorf("%+v", node)
	}
	text := strings.Join(r.Lines(), "\n")
	for _, want := range []string{"possible link", b58("node"), b58("d1"), "1100", "25.00 %", "2026-11-26", "2026-11-27"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	for _, never := range []string{"fraud", "fake", "same owner"} {
		if strings.Contains(strings.ToLower(text), never) {
			t.Errorf("%q said:\n%s", never, text)
		}
	}
}

// The csReturn wallet that is itself a donor is a link.
func TestReturnWalletAsDonor(t *testing.T) {
	f := newFake()
	s := applicant(f)
	f.delegate("return", "node", 1000*cs)
	l := one(t, read(t, f, s), Direct)
	if !slices.Equal(l.Wallets, []string{b58("return")}) || l.ShareBps != 2000 {
		t.Errorf("%+v", l)
	}
}

// A source counts from 10 % of what the donor delegated, summed over its transfers.
func TestTenPercentBoundary(t *testing.T) {
	for _, c := range []struct {
		name string
		sent []units.CS
		link bool
	}{
		{"one short", []units.CS{100*cs - 1}, false},
		{"exactly", []units.CS{100 * cs}, true},
		{"two halves", []units.CS{50 * cs, 50 * cs}, true},
		{"dust", []units.CS{1, 1, 1}, false},
	} {
		f := newFake()
		s := applicant(f)
		for _, v := range c.sent {
			f.send("node", "d1", v, time.Hour)
		}
		if got := len(read(t, f, s).Links) == 1; got != c.link {
			t.Errorf("%s: link %v", c.name, got)
		}
	}
}

// Only what was received before the delegation counts, and only what moved CS to the donor.
func TestOnlyFundingBeforeTheDelegation(t *testing.T) {
	f := newFake()
	s := applicant(f)
	f.send("node", "d1", 1000*cs, -time.Hour) // after it
	f.send("node", "d2", 1000*cs, time.Hour)
	f.history[w("d2")][0].Funds = false // a delegation or a call
	f.send("d1", "node", 1000*cs, time.Hour)
	if r := read(t, f, s); len(r.Links) != 0 {
		t.Errorf("%+v", r.Links)
	}
}

func TestCommonSource(t *testing.T) {
	f := newFake()
	s := applicant(f)
	f.send("x", "d1", 1000*cs, 2*time.Hour)
	f.send("x", "d2", 2000*cs, time.Hour)
	l := one(t, read(t, f, s), Common)
	if l.Source != b58("x") || l.CS != 3000*cs || l.ShareBps != 10000 || !slices.Equal(l.Wallets, []string{b58("d2"), b58("d1")}) ||
		l.ManyWallets {
		t.Errorf("%+v", l)
	}
}

// A donor that funded another donor is the split the rule is about.
func TestDonorFundsDonor(t *testing.T) {
	f := newFake()
	s := applicant(f)
	f.send("d2", "d1", 1000*cs, time.Hour)
	l := one(t, read(t, f, s), Common)
	if l.Source != b58("d2") || !slices.Equal(l.Wallets, []string{b58("d2"), b58("d1")}) || l.CS != 1000*cs || l.ShareBps != 10000 {
		t.Errorf("%+v", l)
	}
}

func TestSourceThatSendsToMany(t *testing.T) {
	f := newFake()
	s := applicant(f)
	f.send("x", "d1", 1000*cs, 2*time.Hour)
	f.send("x", "d2", 2000*cs, time.Hour)
	for i := range DefaultLimits.Many {
		f.send("x", "o"+string(rune('a'+i)), 150*cs, 3*time.Hour)
	}
	r := read(t, f, s)
	l := one(t, r, Common)
	if !l.ManyWallets {
		t.Errorf("%+v", l)
	}
	if got := r.Summary(); !strings.Contains(got, "possible links: 1") || !strings.Contains(got, "1 through a wallet that sends to many") {
		t.Errorf("%q", got)
	}
	if text := strings.Join(r.Lines(), "\n"); !strings.Contains(text, "sends to many wallets") || !strings.Contains(text, b58("x")) {
		t.Error(text)
	}
}

// Small amounts sent around do not make a source look like an exchange: a recipient counts from a tenth of what the
// donors got on average.
func TestDustDoesNotMakeASourceSendToMany(t *testing.T) {
	for _, c := range []struct {
		name string
		each units.CS
		many bool
	}{{"one short", 150*cs - 1, false}, {"exactly", 150 * cs, true}} {
		f := newFake()
		s := applicant(f)
		f.send("x", "d1", 1000*cs, 2*time.Hour)
		f.send("x", "d2", 2000*cs, time.Hour)
		for i := range DefaultLimits.Many - 2 { // and the two donors
			f.send("x", "o"+string(rune('a'+i)), c.each, 3*time.Hour)
		}
		if l := one(t, read(t, f, s), Common); l.ManyWallets != c.many {
			t.Errorf("%s: %+v", c.name, l)
		}
	}
}

// What cannot be told of a source is said.
func TestSourceUnread(t *testing.T) {
	f := newFake()
	s := applicant(f)
	f.send("x", "d1", 1000*cs, 2*time.Hour)
	f.send("x", "d2", 2000*cs, time.Hour)
	f.total[w("x")] = 500
	l := one(t, read(t, f, s), Common)
	if l.ManyWallets || !l.ManyUnread {
		t.Errorf("%+v", l)
	}
}

func TestAcrossRelayers(t *testing.T) {
	other := Party{ID: 2, Wallet: w("other"), CsReturn: w("otherReturn")}
	find := func(t *testing.T, r Report, source, how string) Link {
		t.Helper()
		for _, l := range links(r, Across) {
			if l.Source == b58(source) && l.How == how && l.Relayer == 2 {
				return l
			}
		}
		t.Fatalf("no %q of %s: %+v", how, source, r.Links)
		return Link{}
	}
	t.Run("a donor delegates to another", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.delegate("d1", "other", 700*cs)
		l := find(t, read(t, f, s, other), "d1", DelegatesTo)
		if l.CS != 700*cs || l.ShareBps != 2500 || !slices.Equal(l.Wallets, []string{b58("d1")}) {
			t.Errorf("%+v", l)
		}
	})
	t.Run("a source delegates to another", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.send("x", "d2", 3000*cs, time.Hour)
		f.delegate("x", "other", 700*cs)
		l := find(t, read(t, f, s, other), "x", DelegatesTo)
		if l.ShareBps != 7500 || !slices.Equal(l.Wallets, []string{b58("d2")}) {
			t.Errorf("%+v", l)
		}
	})
	t.Run("a source funds a donor of another", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.send("x", "d2", 3000*cs, time.Hour)
		f.delegate("e", "other", 1000*cs)
		f.send("x", "e", 400*cs, time.Hour)
		l := find(t, read(t, f, s, other), "x", Funds)
		if l.CS != 400*cs || l.ShareBps != 7500 {
			t.Errorf("%+v", l)
		}
	})
	t.Run("a donor funds a donor of another", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.delegate("e", "other", 1000*cs)
		f.send("d1", "e", 400*cs, time.Hour)
		find(t, read(t, f, s, other), "d1", Funds)
	})
	t.Run("a source is the node wallet of another", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.send("other", "d2", 3000*cs, time.Hour)
		find(t, read(t, f, s, other), "other", IsNode)
	})
	t.Run("a donor is the csReturn wallet of another", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.delegate("otherReturn", "node", 1000*cs)
		find(t, read(t, f, s, other), "otherReturn", IsReturn)
	})
	t.Run("dust is no funding of another's donor", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.send("x", "d2", 3000*cs, time.Hour)
		f.delegate("e", "other", 1000*cs)
		f.send("x", "e", cs, time.Hour)
		if r := read(t, f, s, other); len(r.Links) != 0 {
			t.Errorf("%+v", r.Links)
		}
	})
	t.Run("its own record is not another", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		if r := read(t, f, s, s, Party{ID: 1, Wallet: s.Wallet}); len(r.Links) != 0 {
			t.Errorf("%+v", r.Links)
		}
	})
}

// A history cut short is never "no links".
func TestHistoryNotAllRead(t *testing.T) {
	notAll := func(t *testing.T, r Report, part string) {
		t.Helper()
		if len(r.Gaps) == 0 {
			t.Fatalf("no gap: %+v", r)
		}
		text := r.Summary() + "\n" + strings.Join(r.Lines(), "\n")
		if strings.Contains(text, "no possible link") || strings.Contains(text, "no links") {
			t.Errorf("said there is none:\n%s", text)
		}
		if !strings.Contains(text, part) || !strings.Contains(r.Summary(), "not") {
			t.Errorf("no %q in\n%s", part, text)
		}
	}
	t.Run("pruned: nothing", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.total[w("d1")] = 142
		notAll(t, read(t, f, s), "not checked: the node returned none of the 142")
	})
	t.Run("pruned: a part", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.send("x", "d1", cs, time.Hour)
		f.total[w("d1")] = 142
		notAll(t, read(t, f, s), "history read back to 2026-11-28")
	})
	t.Run("page limit", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		for range DefaultLimits.Pages*pageSize + 1 {
			f.send("x", "d1", cs/1000, time.Hour)
		}
		notAll(t, read(t, f, s), "history read back to")
	})
	t.Run("all pages are read", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.send("node", "d1", 1000*cs, 100*time.Hour)
		for range 2 * pageSize {
			f.send("x", "d1", 1, time.Hour)
		}
		r := read(t, f, s)
		if len(r.Gaps) != 0 || len(r.Links) != 1 {
			t.Errorf("%+v", r)
		}
	})
	t.Run("an error", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.fail[w("d1")] = errors.New("boom")
		notAll(t, read(t, f, s), "not checked: boom")
	})
	t.Run("too many wallets", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		l := DefaultLimits
		l.Wallets, l.Now = 1, func() time.Time { return now }
		r, err := Read(ctx, f, s, nil, l)
		if err != nil {
			t.Fatal(err)
		}
		notAll(t, r, "limit of wallets")
		if len(f.reads) != 1 {
			t.Error(f.reads)
		}
	})
	t.Run("time limit", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.block = make(chan struct{})
		l := DefaultLimits
		l.Time, l.Now = 10*time.Millisecond, func() time.Time { return now }
		r, err := Read(ctx, f, s, nil, l)
		if err != nil {
			t.Fatal(err)
		}
		notAll(t, r, "not checked")
	})
	t.Run("no date of the delegation", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.delegations[w("node")][0].FromTime = 0
		notAll(t, read(t, f, s), "no date")
	})
	t.Run("the node is behind", func(t *testing.T) {
		f := newFake()
		s := applicant(f)
		f.lag = 5000
		notAll(t, read(t, f, s), "behind")
	})
}

func TestDelegationsUnreadIsAnError(t *testing.T) {
	f := newFake()
	s := applicant(f)
	f.fail[w("node")] = errors.New("boom")
	if _, err := Read(ctx, f, s, nil, DefaultLimits); err == nil {
		t.Error("no error")
	}
}

// The cache answers at once, reads in the background and keeps what it read.
func TestCache(t *testing.T) {
	f := newFake()
	s := applicant(f)
	f.send("node", "d1", 1000*cs, time.Hour)
	f.block = make(chan struct{})
	l := DefaultLimits
	clock := now
	l.Now = func() time.Time { return clock }
	c := NewCache(f, l)
	if got := c.Line(s, nil); !strings.Contains(got, "being read") {
		t.Errorf("%q", got)
	}
	close(f.block)
	c.Wait()
	if got := c.Line(s, nil); got != "possible links: 1" {
		t.Errorf("%q", got)
	}
	reads := len(f.reads)
	r, err := c.Report(ctx, s, nil)
	if err != nil || len(r.Links) != 1 || len(f.reads) != reads {
		t.Errorf("read again: %v %v", err, f.reads)
	}
	clock = now.Add(2 * cacheLife)
	if _, err := c.Report(ctx, s, nil); err != nil || len(f.reads) == reads {
		t.Errorf("an old report is given: %v", err)
	}
	c.Wait()
	f.fail[w("node")] = errors.New("boom")
	clock = now.Add(4 * cacheLife)
	c.Line(s, nil)
	c.Wait()
	if got := c.Line(s, nil); !strings.Contains(got, "not checked") {
		t.Errorf("%q", got)
	}
}

// The subject and the others are taken from Registry's list: the live records, the newest of a wallet.
func TestSelect(t *testing.T) {
	list := []contracts.Relayer{
		{ID: 1, NodeWallet: w("node"), CsReturn: w("old"), Status: contracts.RelayerCancelled},
		{ID: 2, NodeWallet: w("other"), CsReturn: w("otherReturn"), Status: contracts.RelayerActive},
		{ID: 3, NodeWallet: w("gone"), Status: contracts.RelayerSlashed},
		{ID: 4, NodeWallet: w("node"), CsReturn: w("return"), Status: contracts.RelayerApplied, NodeAPI: "n:9090"},
	}
	others := []Party{{ID: 2, Wallet: w("other"), CsReturn: w("otherReturn")}, {ID: 4, Wallet: w("node"), CsReturn: w("return")}}
	for _, s := range []struct {
		id     uint64
		wallet [32]byte
	}{{id: 4}, {wallet: w("node")}} {
		p, o, rec, err := Select(list, s.id, s.wallet)
		if err != nil || p != (Party{ID: 4, Wallet: w("node"), CsReturn: w("return")}) || !slices.Equal(o, others) ||
			rec == nil || rec.NodeAPI != "n:9090" {
			t.Errorf("%+v: %+v %+v %+v %v", s, p, o, rec, err)
		}
	}
	p, o, rec, err := Select(list, 0, w("nobody"))
	if err != nil || p != (Party{Wallet: w("nobody")}) || rec != nil || len(o) != 2 {
		t.Errorf("%+v %+v %+v %v", p, o, rec, err)
	}
	if _, _, _, err := Select(list, 9, [32]byte{}); err == nil {
		t.Error("an id not listed")
	}
}
