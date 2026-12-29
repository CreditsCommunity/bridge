package sim_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

var ctx = context.Background()

const usd = units.CsUSDC(1_000_000)

func user(n byte) [32]byte { return [32]byte{0: 0xee, 31: n} }

var evmUser = common.HexToAddress("0x2222222222222222222222222222222222222222")

func world(n, spares int) *sim.World {
	return sim.NewWorld(sim.Options{Relayers: n, Founders: n, Spares: spares})
}

func seq(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

// refusedWith checks that err is a refusal without a word and that the world knows the word.
func refusedWith(t *testing.T, w *sim.World, err error, word string) {
	t.Helper()
	var ce *contracts.CallError
	if !errors.As(err, &ce) || !errors.Is(err, contracts.ErrRefused) {
		t.Fatalf("error %v, want a refusal", err)
	}
	if ce.Prefix != "" || ce.Message != "" {
		t.Fatalf("refusal gives its reason: %q %q", ce.Prefix, ce.Message)
	}
	if got := w.LastRefusal(); !strings.HasPrefix(got, word+":") {
		t.Fatalf("refused with %q, want %q", got, word)
	}
}

func applied(t *testing.T, w *sim.World, r contracts.RelayResult, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("relay: %v (%s)", err, w.LastRefusal())
	}
	if r.Answer != "applied" {
		t.Fatalf("relay answered %+v", r)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// mintAndOrder mints a deposit and applies its order, both signed by ids.
func mintAndOrder(t *testing.T, w *sim.World, to [32]byte, amt units.CsUSDC, ids []int) uint64 {
	t.Helper()
	id := w.Deposit(to, amt, 0)
	s := w.Sign(w.MintFact(id), ids...)
	must(t, w.Mint(0).Mint(ctx, s.Fact, s.Sigs))
	o, ok, err := w.Mint(0).Order(ctx, id)
	must(t, err)
	if !ok {
		t.Fatal("no order")
	}
	r, err := w.Token(0).Relay(ctx, w.Sign(o.Fact(), ids...))
	applied(t, w, r, err)
	return id
}

func TestMintNeedsTMembersOfMintCopy(t *testing.T) {
	w := world(3, 0)
	id := w.Deposit(user(1), 100*usd, 0)
	f := w.MintFact(id)
	one := w.Sign(f, 0)
	refusedWith(t, w, w.Mint(0).Mint(ctx, f, one.Sigs), "signature")
	if w.Minted(id) {
		t.Fatal("minted with one signature")
	}
	two := w.Sign(f, 0, 1)
	must(t, w.Mint(0).Mint(ctx, f, two.Sigs))
	if !w.Minted(id) {
		t.Fatal("not minted")
	}
	refusedWith(t, w, w.Mint(0).Mint(ctx, f, two.Sigs), "done")
}

func TestMintOrderNeedsTMembersOfTokenCopy(t *testing.T) {
	w := world(3, 0)
	id := w.Deposit(user(1), 100*usd, 0)
	f := w.MintFact(id)
	must(t, w.Mint(0).Mint(ctx, f, w.Sign(f, 0, 1).Sigs))
	o, ok, err := w.Mint(0).Order(ctx, id)
	must(t, err)
	if !ok || o.Net+o.Fee+o.Conversion != 100*usd || o.Fee == 0 || o.Conversion == 0 {
		t.Fatalf("order %+v", o)
	}
	_, err = w.Token(0).Relay(ctx, w.Sign(o.Fact(), 0))
	refusedWith(t, w, err, "signature")
	if w.Credited(id) {
		t.Fatal("credited with one signature")
	}
	r, err := w.Token(0).Relay(ctx, w.Sign(o.Fact(), 0, 1))
	applied(t, w, r, err)
	if !w.Credited(id) {
		t.Fatal("not credited")
	}
	b, err := w.Token(0).BalanceOf(ctx, user(1))
	must(t, err)
	if b != o.Net {
		t.Fatalf("balance %v, net %v", b, o.Net)
	}
	// the conversion waits in EXCHANGE as a credit of kind 1
	c, ok, err := w.Token(0).Credit(ctx, 0)
	must(t, err)
	if !ok || c.Kind != 1 || c.Amount != o.Conversion || c.Wallet != user(1) {
		t.Fatalf("credit %+v", c)
	}
}

// falseClaim relays a false claim on member of's key to Bonds, signed by ids.
func falseClaim(t *testing.T, w *sim.World, falseID uint64, of int, ids []int) (contracts.RelayResult, error) {
	t.Helper()
	f, err := cert.NewFalseClaim(falseID, w.Identities[of].Signer.Address(), 999, [32]byte{1}, user(9), uint64(w.NowMs()))
	must(t, err)
	return w.Bonds(0).Relay(ctx, w.Sign(f, ids...))
}

func relaySet(t *testing.T, w *sim.World, c contracts.Common, nonce uint64, members, signers []int) {
	t.Helper()
	r, err := c.Relay(ctx, w.Sign(w.SignerSetFact(nonce, members, false), signers...))
	applied(t, w, r, err)
}

func TestFalseClaimMajorityBondClearTwoThirds(t *testing.T) {
	w := world(7, 1)
	_, err := falseClaim(t, w, 0, 6, seq(3))
	refusedWith(t, w, err, "signature")
	if w.Slashed(w.Identities[6].NodeWallet) {
		t.Fatal("slashed by three")
	}
	r, err := falseClaim(t, w, 0, 6, seq(4))
	applied(t, w, r, err)
	node6, node5 := w.Identities[6].NodeWallet, w.Identities[5].NodeWallet
	if !w.Slashed(node6) {
		t.Fatal("not slashed")
	}

	// member 5 leaves the copy; the view of the vault shows the new set
	relaySet(t, w, w.Bonds(0), 1, []int{0, 1, 2, 3, 4, 6, 7}, []int{0, 1, 2, 3})
	view, err := cert.NewVaultView(uint64(w.NowMs()/3_600_000), cert.VaultValues{SignerNonce: 1})
	must(t, err)
	r, err = w.Bonds(0).Relay(ctx, w.Sign(view, 0, 1, 2, 3))
	applied(t, w, r, err)
	w.Advance(31 * 24 * time.Hour)
	bond, ok, err := w.Bonds(0).Bond(ctx, node5)
	must(t, err)
	if !ok || bond.ExitNonce != 1 || bond.RemovedFromVaultAt == 0 {
		t.Fatalf("bond %+v", bond)
	}
	clear, err := cert.NewBondClear(node5, 1, uint64(w.NowMs()))
	must(t, err)
	_, err = w.Bonds(0).Relay(ctx, w.Sign(clear, seq(4)...))
	refusedWith(t, w, err, "signature")
	if w.BondReleased(node5) {
		t.Fatal("released by four")
	}
	r, err = w.Bonds(0).Relay(ctx, w.Sign(clear, seq(5)...))
	applied(t, w, r, err)
	if !w.BondReleased(node5) {
		t.Fatal("not released")
	}
}

func TestSignerSetNeedsMajority(t *testing.T) {
	w := world(14, 0)
	f := w.SignerSetFact(1, seq(14), false)
	_, err := w.Token(0).Relay(ctx, w.Sign(f, seq(7)...))
	refusedWith(t, w, err, "signature")
	sub := w.Submitter(0)
	if _, err := sub.Submit(ctx, w.SignerSetUpdate(f, seq(7)...)); err == nil {
		t.Fatal("the vault took seven of fourteen")
	}
	r, err := w.Token(0).Relay(ctx, w.Sign(f, seq(8)...))
	applied(t, w, r, err)
	_, err = sub.Submit(ctx, w.SignerSetUpdate(f, seq(8)...))
	must(t, err)
	if w.CopyNonce(cert.TargetToken) != 1 || w.CopyNonce(cert.TargetExchange) != 0 {
		t.Fatal("copy nonces")
	}
}

func TestBondDecisionBarCountsAtStake(t *testing.T) {
	w := world(7, 0)
	r, err := falseClaim(t, w, 0, 6, seq(4))
	applied(t, w, r, err)
	slashed := w.Identities[6]
	must(t, w.Bonds(6).Appeal(ctx, 0, [32]byte{7}))
	relaySet(t, w, w.Bonds(0), 1, seq(6), seq(4))
	_ = slashed
	d, err := cert.NewDecision(cert.DecisionValues{ProposalID: 1, Kind: 12, Seq: 1, ExecutedAt: uint64(w.NowMs()),
		Targets: []cert.Target{cert.TargetBonds}}, "0", "uphold")
	must(t, err)
	_, err = w.Bonds(0).Relay(ctx, w.Sign(d, seq(4)...))
	refusedWith(t, w, err, "signature")
	r, err = w.Bonds(0).Relay(ctx, w.Sign(d, seq(5)...))
	applied(t, w, r, err)
	s, ok, err := w.Bonds(0).Slash(ctx, 0)
	must(t, err)
	if !ok || !s.Upheld {
		t.Fatalf("slash %+v", s)
	}
}

func TestTimedGetterFailsPlain(t *testing.T) {
	w := world(3, 0)
	if _, err := w.Read(0, cert.TargetToken, "getTime"); !errors.Is(err, credits.ErrGetterFailed) {
		t.Fatalf("plain getTime: %v", err)
	}
	if _, err := w.Read(0, cert.TargetToken, "getState"); err != nil {
		t.Fatalf("plain getState: %v", err)
	}
	if w.TimedReads(0) != 0 {
		t.Fatal("a plain read counted")
	}
	tk, reads := w.OwnToken(0)
	p, err := tk.Pause(ctx)
	must(t, err)
	if p.Kind != 0 || reads() != 1 {
		t.Fatalf("pause %+v, %d reads", p, reads())
	}
	w.Advance(time.Hour)
	_, err = tk.Pause(ctx)
	must(t, err)
	if reads() != 1 {
		t.Fatal("read again without a pause call")
	}
	must(t, w.Token(1).PauseCall(ctx, "test"))
	w.AdvanceCreditsBlocks(1)
	p, err = tk.Pause(ctx)
	must(t, err)
	if p.Kind != 1 || !p.HasBy || p.By != w.Identities[1].NodeWallet || reads() != 2 {
		t.Fatalf("pause %+v, %d reads", p, reads())
	}
	must(t, w.Token(2).PauseCall(ctx, "second"))
	w.AdvanceCreditsBlocks(1)
	p, err = tk.Pause(ctx)
	must(t, err)
	if p.Kind != 2 {
		t.Fatalf("pause %+v", p)
	}
	w.Advance(73 * time.Hour)
	p, err = tk.Pause(ctx)
	must(t, err)
	if p.Kind != 1 || reads() != 3 {
		t.Fatalf("after the full level: %+v, %d reads", p, reads())
	}
	if w.TimedReads(0) != 0 {
		t.Fatal("a read of the pause was paid")
	}
}

func TestBandDayRatchet(t *testing.T) {
	w := world(3, 0)
	x := w.Exchange(0)
	ref, _, _ := w.Band()
	w.Advance(24*time.Hour + time.Minute)
	day := uint64(w.NowMs() / 86_400_000)
	band := func(d uint64, r, f, c units.Price) cert.Signed {
		fact, err := cert.NewBandDay(d, r, f, c)
		must(t, err)
		return w.Sign(fact, 0, 1)
	}
	_, err := x.Relay(ctx, band(day, 2*ref+1, 2*ref, 3*ref))
	refusedWith(t, w, err, "cap")
	_, err = x.Relay(ctx, band(day-1, ref, ref, ref+1))
	refusedWith(t, w, err, "done")
	_, err = x.Relay(ctx, band(day+1, ref, ref, ref+1))
	refusedWith(t, w, err, "time")
	r, err := x.Relay(ctx, band(day, 2*ref, 2*ref*80/100, 2*ref*2))
	applied(t, w, r, err)
	got, _, _ := w.Band()
	if got != 2*ref {
		t.Fatalf("ref %v", got)
	}
	m, err := x.Market(ctx)
	must(t, err)
	if m.Ref != 2*ref || m.Day != int64(day) || w.TimedReads(0) != 0 {
		t.Fatalf("market %+v", m)
	}
	held, err := x.HeldBand(ctx) // the free getter: the same held values, no timed read
	must(t, err)
	if held != (contracts.HeldBand{Day: m.Day, Ref: m.Ref, Floor: m.Floor, Ceil: m.Ceil}) || w.TimedReads(0) != 0 {
		t.Fatalf("held %+v", held)
	}
	cd, err := x.CertDone(ctx, cert.BandDay, itoa(day))
	must(t, err)
	if cd.State != "applied" || w.TimedReads(0) != 0 {
		t.Fatalf("certDone %+v", cd)
	}
}

func TestBurnRelayStrictAtMajority(t *testing.T) {
	w := world(5, 0)
	mintAndOrder(t, w, user(1), 100*usd, seq(3))
	for range 2 {
		_, err := w.BurnForEvm(user(1), 10*usd, evmUser)
		must(t, err)
	}
	b0, ok, err := w.Token(0).Burn(ctx, 0)
	must(t, err)
	if !ok {
		t.Fatal("no burn 0")
	}
	b1, _, err := w.Token(0).Burn(ctx, 1)
	must(t, err)
	c := w.Custody(0)
	_, err = c.Relay(ctx, w.Sign(b1.Fact(), seq(3)...))
	refusedWith(t, w, err, "state")
	_, err = c.Relay(ctx, w.Sign(b0.Fact(), seq(2)...))
	refusedWith(t, w, err, "signature")
	r, err := c.Relay(ctx, w.Sign(b0.Fact(), seq(3)...))
	applied(t, w, r, err)
	rec, ok := w.Record(0)
	if !ok || rec.Amount != b0.Amount || rec.To != evmUser {
		t.Fatalf("record %+v", rec)
	}
	if _, ok := w.Record(1); ok {
		t.Fatal("record 1")
	}
}

func TestCopyLagCountsOwnMembers(t *testing.T) {
	w := world(3, 1)
	relaySet(t, w, w.Token(0), 1, []int{0, 1, 3}, []int{0, 1})
	view, err := cert.NewVaultView(uint64(w.NowMs()/3_600_000), cert.VaultValues{})
	must(t, err)
	_, err = w.Token(0).Relay(ctx, w.Sign(view, 0, 2)) // 2 was removed
	refusedWith(t, w, err, "signature")
	r, err := w.Token(0).Relay(ctx, w.Sign(view, 0, 3))
	applied(t, w, r, err)

	credit, err := cert.NewExchangeCredit(0, 1, user(1), usd, 0)
	must(t, err)
	_, err = w.Exchange(0).Relay(ctx, w.Sign(credit, 0, 3)) // 3 is not in Exchange's copy yet
	refusedWith(t, w, err, "signature")
	r, err = w.Exchange(0).Relay(ctx, w.Sign(credit, 0, 2))
	applied(t, w, r, err)
}

func TestDebitsVoidBeyondResidual(t *testing.T) {
	w := world(3, 0)
	mintAndOrder(t, w, user(1), 100*usd, seq(2)) // credit 0, the conversion
	k, err := w.ToExchange(user(1), 10*usd, 0)
	must(t, err)
	c, ok, err := w.Token(0).Credit(ctx, k)
	must(t, err)
	if !ok || c.Kind != 0 {
		t.Fatalf("credit %+v", c)
	}
	relay := func(from uint64, d ...cert.Debit) (contracts.RelayResult, error) {
		f, err := cert.NewExchangeDebits(from, from+uint64(len(d))-1, d)
		must(t, err)
		return w.Token(0).Relay(ctx, w.Sign(f, 0, 1))
	}
	before, err := w.Token(0).BalanceOf(ctx, user(1))
	must(t, err)
	r, err := relay(0, cert.Debit{ID: 0, CreditID: k, Kind: 0, Wallet: user(1), Amount: c.Residual + 1})
	applied(t, w, r, err)
	d, err := w.Token(0).Debits(ctx)
	must(t, err)
	after, _ := w.Token(0).BalanceOf(ctx, user(1))
	if d.Next != 1 || d.Void != 1 || d.Paid != 0 || after != before {
		t.Fatalf("debits %+v, balance %v to %v", d, before, after)
	}
	w.ForceShortfall()
	r, err = relay(1, cert.Debit{ID: 1, CreditID: k, Kind: 0, Wallet: user(1), Amount: c.Residual})
	must(t, err)
	if r.Answer != "limit" || r.Detail != "shortfall 1" {
		t.Fatalf("answer %+v", r)
	}
	s, err := w.Token(0).Shortfalls(ctx)
	must(t, err)
	d, _ = w.Token(0).Debits(ctx)
	if s.Count != 1 || s.FromID != 1 || s.DebitID != 1 || d.Next != 1 {
		t.Fatalf("shortfalls %+v, debits %+v", s, d)
	}
}

func TestDeliverCsRefusesBelow0001(t *testing.T) {
	w := world(3, 0)
	maker := user(5)
	_, _, ceil := w.Band()
	w.SetBalance(maker, 1_000*1_000_000)
	_, err := w.Ask(maker, 100*1_000_000, ceil)
	must(t, err)
	credit := func(id uint64, to [32]byte, amt units.CsUSDC) {
		f, err := cert.NewExchangeCredit(id, 1, to, amt, 0)
		must(t, err)
		r, err := w.Exchange(0).Relay(ctx, w.Sign(f, 0, 1))
		applied(t, w, r, err)
	}
	credit(0, user(1), units.CsUSDC(int64(ceil)/2000)) // 0.0005 CS
	cs, err := w.Exchange(0).CsClaimable(ctx, user(1))
	must(t, err)
	if cs <= 0 || cs >= 1000 {
		t.Fatalf("claim %v", cs)
	}
	refusedWith(t, w, w.Exchange(0).DeliverCs(ctx, user(1)), "amount")

	credit(1, user(2), units.CsUSDC(ceil)) // 1 CS
	cs, _ = w.Exchange(0).CsClaimable(ctx, user(2))
	must(t, w.Exchange(0).DeliverCs(ctx, user(2)))
	bal, err := w.Chain().Balance(ctx, user(2))
	must(t, err)
	if bal != cs || cs == 0 {
		t.Fatalf("delivered %v, balance %v", cs, bal)
	}
}

func TestClaimNeedsThresholdSigs(t *testing.T) {
	w := world(3, 0)
	mintAndOrder(t, w, user(1), 100*usd, seq(2))
	id, err := w.BurnForEvm(user(1), 10*usd, evmUser)
	must(t, err)
	b, _, err := w.Token(0).Burn(ctx, id)
	must(t, err)
	r, err := w.Custody(0).Relay(ctx, w.Sign(b.Fact(), 0, 1))
	applied(t, w, r, err)
	rec, ok := w.Record(id)
	if !ok {
		t.Fatal("no record")
	}
	claim := rec.Claim()
	if err := w.Claim(claim, w.SignClaim(claim, 0)); err == nil || w.Paid(id) {
		t.Fatalf("paid with one signature: %v", err)
	}
	must(t, w.Claim(claim, w.SignClaim(claim, 0, 1)))
	if !w.Paid(id) {
		t.Fatal("not paid")
	}
	if err := w.Claim(claim, w.SignClaim(claim, 0, 1)); err == nil {
		t.Fatal("claimed twice")
	}
}

func TestNoFeeWhileBlocked(t *testing.T) {
	w := world(3, 0)
	d, err := cert.NewDecision(cert.DecisionValues{ProposalID: 1, Kind: 9, Seq: 1, ExecutedAt: uint64(w.NowMs()),
		Targets: []cert.Target{cert.TargetToken, cert.TargetRegistry, cert.TargetAttest, cert.TargetTally,
			cert.TargetBonds, cert.TargetMint, cert.TargetRewards}}, "", "")
	must(t, err)
	for _, c := range []contracts.Common{w.Token(0), w.Mint(0)} {
		r, err := c.Relay(ctx, w.Sign(d, 0, 1))
		applied(t, w, r, err)
	}
	id := w.Deposit(user(1), 100*usd, 0)
	f := w.MintFact(id)
	must(t, w.Mint(0).Mint(ctx, f, w.Sign(f, 0, 1).Sigs))
	o, _, err := w.Mint(0).Order(ctx, id)
	must(t, err)
	if o.Net != 100*usd || o.Fee != 0 || o.Conversion != 0 {
		t.Fatalf("order %+v", o)
	}
	r, err := w.Token(0).Relay(ctx, w.Sign(o.Fact(), 0, 1))
	applied(t, w, r, err)
	b, _ := w.Token(0).BalanceOf(ctx, user(1))
	if b != 100*usd {
		t.Fatalf("balance %v", b)
	}
	// the daily cap is 4,000: the whole hundred goes out without a fee
	wid, err := w.BurnForEvm(user(1), 100*usd, evmUser)
	must(t, err)
	burn, _, err := w.Token(0).Burn(ctx, wid)
	must(t, err)
	if burn.Amount != 100*usd {
		t.Fatalf("burn %v", burn.Amount)
	}
}

func itoa(v uint64) string { return strconv.FormatUint(v, 10) }
