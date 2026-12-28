package sim_test

import (
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

const (
	day     = 24 * time.Hour
	week    = 7 * day
	version = "0.1.0"
)

// relay sends f, signed by ids, and wants it applied.
func relay(t *testing.T, w *sim.World, c contracts.Common, f cert.Fact, ids []int) {
	t.Helper()
	r, err := c.Relay(ctx, w.Sign(f, ids...))
	applied(t, w, r, err)
}

func dayOf(w *sim.World) uint64 { return uint64(w.NowMs() / 86_400_000) }

// toNextDay moves to one hour after the next UTC midnight.
func toNextDay(w *sim.World) {
	w.Advance(time.Duration((dayOf(w)+1)*86_400_000-uint64(w.NowMs()))*time.Millisecond + time.Hour)
}

// toEpochEnd moves past the end of the current 7-day epoch and its 10-minute close window.
func toEpochEnd(w *sim.World) uint64 {
	// the world's genesis: the 14th field of its certificate
	t0, err := strconv.ParseInt(w.GenesisFact().Fields[14], 10, 64)
	if err != nil {
		panic(err)
	}
	e := uint64((w.NowMs() - t0) / week.Milliseconds())
	w.Advance(time.Duration(t0+int64(e+1)*week.Milliseconds()-w.NowMs())*time.Millisecond + 11*time.Minute)
	return e
}

func fact(f cert.Fact, err error) cert.Fact {
	if err != nil {
		panic(err)
	}
	return f
}

// ---- the tests the brief names --------------------------------------------------------------

func TestSecondDistinctPauserFullFor72h(t *testing.T) {
	w := world(3, 0)
	mintAndOrder(t, w, user(1), 100*usd, seq(2))
	state := func() contracts.PauseState {
		t.Helper()
		w.AdvanceCreditsBlocks(1) // a call has its outcome with its state row, in the next block
		p, err := w.Token(1).Pause(ctx)
		must(t, err)
		return p
	}
	must(t, w.Token(0).PauseCall(ctx, "look"))
	if p := state(); p.Kind != 1 {
		t.Fatalf("%+v", p)
	}
	refusedWith(t, w, w.Token(0).PauseCall(ctx, "again"), "state")
	must(t, w.Token(1).PauseCall(ctx, "me too"))
	if p := state(); p.Kind != 2 || w.PauseState().Kind != 2 {
		t.Fatalf("%+v", p)
	}
	_, err := w.BurnForEvm(user(1), 10*usd, evmUser)
	if err == nil {
		t.Fatal("burned under a full pause")
	}
	w.Advance(72*time.Hour + time.Minute)
	if p := state(); p.Kind != 1 {
		t.Fatalf("full did not expire: %+v", p)
	}
	must(t, w.Token(2).PauseCall(ctx, "renew"))
	// the answer cannot show a third pauser: it is believed once the node's last block is past the call's outcome
	w.AdvanceCreditsBlocks(1)
	if p := state(); p.Kind != 2 {
		t.Fatalf("%+v", p)
	}
}

// conditionsFalse sends by each of ids the statement that relayer 0 has no delegations.
func conditionsFalse(t *testing.T, w *sim.World, ids []int) {
	t.Helper()
	for _, i := range ids {
		_, err := w.Attest(i).Attest(ctx, dayOf(w), "conditions", "0:0uuu", version)
		if err != nil {
			t.Fatalf("%d: %v (%s)", i, err, w.LastRefusal())
		}
	}
}

func today(t *testing.T, w *sim.World) cert.Tri {
	t.Helper()
	c, err := w.Attest(1).Conditions(ctx, 0)
	must(t, err)
	return c.Today[0]
}

func TestNegativeConditionNeedsMajority(t *testing.T) {
	for _, c := range []struct{ n, short, enough int }{{7, 3, 4}, {8, 4, 5}} {
		w := world(c.n, 0)
		conditionsFalse(t, w, seq(c.n)[1:1+c.short])
		if got := today(t, w); got != cert.Unknown {
			t.Fatalf("N=%d, %d false: %v", c.n, c.short, got)
		}
		conditionsFalse(t, w, seq(c.n)[1+c.short:1+c.enough])
		if got := today(t, w); got != cert.False {
			t.Fatalf("N=%d, %d false: %v", c.n, c.enough, got)
		}
		if !w.Attested("conditions", dayOf(w)) {
			t.Fatal("not attested")
		}
	}
}

// apply makes spare i an applicant.
func apply(t *testing.T, w *sim.World, i int) (uint64, error) {
	t.Helper()
	id := w.Identities[i]
	chain := new(big.Int).SetUint64(w.ChainID())
	nonce, err := w.Registry(i).ApplyNonce(ctx, id.NodeWallet)
	must(t, err)
	d := eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address(),
		EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, ChainID: chain, CreditsContract: w.Bridge(), Nonce: nonce})
	ws, err := id.Wallet.SignDigest(d)
	must(t, err)
	ss, err := id.Signer.SignDigest(d)
	must(t, err)
	return w.Registry(i).ApplyRelayer(ctx, contracts.Application{EvmWallet: id.Wallet.Address(),
		EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, SignatureURL: "https://r.example/s",
		NodeAPI: "https://r.example:9090", Version: version, WalletSig: ws, SignerSig: ss})
}

func relayer(t *testing.T, w *sim.World, id uint64) contracts.Relayer {
	t.Helper()
	r, err := w.Registry(0).Relayer(ctx, id)
	must(t, err)
	return r
}

func TestVoteOutcomeAtTBelowMajorityRefused(t *testing.T) {
	w := world(14, 1)
	id, err := apply(t, w, 14)
	must(t, err)
	r := relayer(t, w, id)
	f := fact(cert.NewVoteOutcome(id, uint64(r.VoteStartMs), true, uint64(w.NowMs())))
	_, err = w.Registry(0).Relay(ctx, w.Sign(f, seq(7)...))
	refusedWith(t, w, err, "signature")
	relay(t, w, w.Registry(0), f, seq(8))
	if got, err := w.Registry(0).Activate(ctx, id); err != nil || got != "passed" {
		t.Fatalf("%q %v", got, err)
	}
	// a ConditionsDay that lists it makes it Active and a member of a new set
	relay(t, w, w.Registry(0), fact(cert.NewConditionsDay(dayOf(w), []uint64{id})), seq(7))
	if got, err := w.Registry(0).Activate(ctx, id); err != nil || got != "Active" {
		t.Fatalf("%q %v (%s)", got, err, w.LastRefusal())
	}
	set, ok, err := w.Registry(0).SignerSetRecord(ctx, -1)
	must(t, err)
	if !ok || set.Nonce != 1 || len(set.Members) != 15 || w.Status(14) != "Active" {
		t.Fatalf("%+v %s", set, w.Status(14))
	}
}

func TestFlagOffNeedsMajority(t *testing.T) {
	w := world(14, 0)
	node := w.Identities[3].NodeWallet
	flag := func(seqNo uint64, on bool) cert.Fact {
		return fact(cert.NewRelayerFlag(cert.TargetToken, seqNo, node, 16, on, uint64(w.NowMs())))
	}
	relay(t, w, w.Registry(0), flag(1, true), seq(8))
	if w.Status(3) != "Inactive" || w.Flags(node) != 16 {
		t.Fatalf("%s %d", w.Status(3), w.Flags(node))
	}
	off := flag(2, false)
	_, err := w.Registry(0).Relay(ctx, w.Sign(off, seq(7)...))
	refusedWith(t, w, err, "signature")
	relay(t, w, w.Registry(0), off, seq(8))
	if w.Status(3) != "Active" {
		t.Fatal(w.Status(3))
	}
}

// decide proposes, votes by ids, waits the 14 days of the vote and executes: the Decision certificate.
func decide(t *testing.T, w *sim.World, kind, key, value string, ids []int) cert.Fact {
	t.Helper()
	p := propose(t, w, kind, key, value, ids)
	w.Advance(14*day + time.Hour)
	return execute(t, w, p)
}

func propose(t *testing.T, w *sim.World, kind, key, value string, ids []int) uint64 {
	t.Helper()
	p, err := w.Gov(ids[0]).Propose(ctx, kind, key, value)
	if err != nil {
		t.Fatalf("propose: %v (%s)", err, w.LastRefusal())
	}
	for _, i := range ids {
		if _, err := w.Gov(i).Vote(ctx, p, true); err != nil {
			t.Fatalf("vote %d: %v (%s)", i, err, w.LastRefusal())
		}
	}
	return p
}

func execute(t *testing.T, w *sim.World, p uint64) cert.Fact {
	t.Helper()
	if _, err := w.Gov(0).Execute(ctx, p); err != nil {
		t.Fatalf("execute: %v (%s)", err, w.LastRefusal())
	}
	d, ok, err := w.Gov(0).Decision(ctx, p)
	must(t, err)
	if !ok {
		t.Fatal("no decision")
	}
	return d.Fact()
}

func param(t *testing.T, c contracts.Common, name string) string {
	t.Helper()
	p, err := c.Params(ctx)
	must(t, err)
	return p[name]
}

func certState(t *testing.T, c contracts.Common, f cert.Fact) string {
	t.Helper()
	d, err := c.CertDone(ctx, f.Type, f.Key())
	must(t, err)
	return d.State
}

func TestRaisingDecisionWaits7Days(t *testing.T) {
	w := world(3, 0)
	f := decide(t, w, "param", "bridgeFee", "0.1", seq(2))
	r, err := w.Token(0).Relay(ctx, w.Sign(f, 0, 1))
	must(t, err)
	if r.Answer != "pending" || r.PendingUntilMs < w.NowMs()+week.Milliseconds()-2000 {
		t.Fatalf("%+v", r)
	}
	w.Advance(week - time.Minute)
	must(t, w.Token(0).Register(ctx))
	if got := param(t, w.Token(0), "bridgeFee"); got != "0.050000" {
		t.Fatal(got)
	}
	w.Advance(2 * time.Minute)
	must(t, w.Token(0).Register(ctx))
	if got := param(t, w.Token(0), "bridgeFee"); got != "0.100000" {
		t.Fatal(got)
	}
	// lowering applies at once
	f = decide(t, w, "param", "bridgeFee", "0.02", seq(2))
	relay(t, w, w.Token(0), f, seq(2))
	if got := param(t, w.Token(0), "bridgeFee"); got != "0.020000" {
		t.Fatal(got)
	}
}

func report(day uint64, wallets ...byte) string {
	var keys []byte
	var list []string
	for _, b := range wallets {
		k := user(b)
		keys = append(keys, k[:]...)
		list = append(list, b58(k))
	}
	return fmt.Sprintf("%d|0|1|0x%x|%s", day, crypto.Keccak256(keys), strings.Join(list, ","))
}

func TestAttestEvictedSlotRejoinsOnlyExisting(t *testing.T) {
	w := world(7, 0)
	d := dayOf(w) - 1
	send := func(i int, payload string) string {
		t.Helper()
		s, err := w.Attest(i).Attest(ctx, d, "participation", payload, version)
		if err != nil {
			t.Fatalf("%v (%s)", err, w.LastRefusal())
		}
		return s
	}
	for i := range 5 {
		send(i, report(d, byte(i+1))) // the fifth hash evicts the newest of the four weakest: member 3's
	}
	state, err := w.Attest(0).Attestation(ctx, "participation", d, 0)
	must(t, err)
	c, err := w.Attest(0).Conditions(ctx, 3)
	must(t, err)
	if len(state.Hashes) != 4 || !state.IsEvicted(c.Slot) || state.Counted(c.Slot) {
		t.Fatalf("%+v", state)
	}
	if got := send(3, report(d, 9)); got != "evicted" {
		t.Fatal(got)
	}
	if got := send(3, report(d, 1)); got != "pending 2" {
		t.Fatal(got)
	}
	send(5, report(d, 1))
	if got := send(6, report(d, 1)); got != "accepted" { // T = 4
		t.Fatal(got)
	}
	days, err := w.Attest(0).ReportDays(ctx)
	must(t, err)
	tr, err := w.Attest(0).Trust(ctx, user(1))
	must(t, err)
	if !slices.Equal(days, []uint64{d}) || tr.Trusted != 1 || !w.Attested("participation", d) {
		t.Fatalf("%v %+v", days, tr)
	}
}

// parts is a Participation of source with done of expected for every identity of ids.
func parts(w *sim.World, epoch uint64, source cert.Target, ids []int, done, expected uint64) cert.Fact {
	var e []cert.PartEntry
	for _, i := range ids {
		e = append(e, cert.PartEntry{NodeWallet: w.Identities[i].NodeWallet, Done: done, Expected: expected})
	}
	return fact(cert.NewParticipation(epoch, source, e))
}

func TestRewardsOnlyLastEndedEpoch(t *testing.T) {
	w := world(3, 0)
	toEpochEnd(w)
	toEpochEnd(w) // epoch 2 runs
	rw := w.Rewards(0)
	for _, e := range []uint64{0, 2} {
		_, err := rw.Relay(ctx, w.Sign(parts(w, e, cert.TargetAttest, seq(3), 1, 1), 0, 1))
		refusedWith(t, w, err, "time")
	}
	f := parts(w, 1, cert.TargetAttest, seq(3), 9, 4) // done above expected is clamped, not refused
	relay(t, w, rw, f, seq(2))
	if certState(t, rw, f) != "applied" {
		t.Fatal(certState(t, rw, f))
	}
	_, err := rw.Relay(ctx, w.Sign(f, 0, 1))
	refusedWith(t, w, err, "done")
	_, err = rw.CloseAccounting(ctx, 1)
	refusedWith(t, w, err, "time") // two sources missing and less than 2 days
	w.Advance(2 * day)
	closeAll(t, w, 1)
	a, err := rw.Accounting(ctx, 1)
	must(t, err)
	if !a.Closed || a.Sources != 0 || a.Eligible != 3 || a.Parts != 1 { // the inputs of a closed epoch are gone
		t.Fatalf("%+v", a)
	}
}

// closeAll closes the accounting of epoch, calling again while it answers more; the number of calls.
func closeAll(t *testing.T, w *sim.World, epoch uint64) int {
	t.Helper()
	for n := 1; ; n++ {
		s, err := w.Rewards(0).CloseAccounting(ctx, epoch)
		if err != nil {
			t.Fatalf("close: %v (%s)", err, w.LastRefusal())
		}
		if s == "done" {
			return n
		}
		if n > 20 {
			t.Fatal("never done")
		}
	}
}

func TestRewardsWaitsForPayees(t *testing.T) {
	w := world(3, 0)
	mintAndOrder(t, w, user(1), 1000*usd, seq(2))
	rw := w.Rewards(0)
	e := toEpochEnd(w)
	for _, s := range []cert.Target{cert.TargetAttest, cert.TargetMint, cert.TargetTally} {
		relay(t, w, rw, parts(w, e, s, seq(3), 1, 1), seq(2))
	}
	payees := func(i int) cert.Fact {
		return fact(cert.NewPayees(e, w.Identities[i].NodeWallet, []cert.Payee{{Wallet: user(byte(10 + i)), WholeCS: 500}}))
	}
	for i := range 2 {
		relay(t, w, rw, payees(i), seq(2))
	}
	_, err := rw.CloseAccounting(ctx, e)
	refusedWith(t, w, err, "time")
	_, err = rw.Relay(ctx, w.Sign(payees(2), 0))
	refusedWith(t, w, err, "signature")
	relay(t, w, rw, payees(2), seq(2))
	closeAll(t, w, e)
	payload, ok, err := rw.Payout(ctx, e, 0)
	must(t, err)
	if !ok {
		t.Fatal("no payout")
	}
	var shares []cert.Share
	sum := uint64(0)
	for _, row := range strings.Split(payload, ",") {
		k, v, _ := strings.Cut(row, ":")
		var ppb uint64
		fmt.Sscan(v, &ppb)
		shares = append(shares, cert.Share{Wallet: unb58(k), Ppb: ppb})
		sum += ppb
	}
	// 3 eligible: the owners get 50 % of 333,333,333, the single payee of each the rest
	if len(shares) != 6 || sum != 999_999_999 {
		t.Fatalf("%d shares, %d", len(shares), sum)
	}
	p := fact(cert.NewPayout(e, 0, shares))
	relay(t, w, w.Exchange(0), p, seq(2))
}

func TestOldDecisionDone(t *testing.T) {
	w := world(3, 0)
	f := decide(t, w, "param", "bridgeFee", "0.01", seq(2))
	w.Advance(14*day + time.Hour)
	_, err := w.Token(0).Relay(ctx, w.Sign(f, 0, 1))
	refusedWith(t, w, err, "done")
	if w.LastRefusal() != "done: decision seq not newer" || certState(t, w.Token(0), f) != "none" {
		t.Fatalf("%q %q", w.LastRefusal(), certState(t, w.Token(0), f))
	}
	// the same subject again, fresh: applied
	f = decide(t, w, "param", "bridgeFee", "0.01", seq(2))
	relay(t, w, w.Token(0), f, seq(2))
	_, err = w.Token(0).Relay(ctx, w.Sign(f, 0, 1))
	refusedWith(t, w, err, "done")
	if certState(t, w.Token(0), f) != "applied" {
		t.Fatal(certState(t, w.Token(0), f))
	}
}

func TestRefundOnlyRegisteredSubmitter(t *testing.T) {
	w := world(3, 0)
	w.Deposit(user(1), 100*usd, 0) // the deposit's gas fee fills the pool
	from := w.Submitter(0).Address()
	pause := func(nonce uint64, i int) {
		t.Helper()
		m := eip712.Pause{Nonce: nonce, Deadline: uint64(w.NowMs()/1000) + 600}
		_, err := w.Submitter(i).Submit(ctx, vaultMsg(t, w, "pause", m, []int{i}))
		must(t, err)
	}
	pause(1, 0)
	if w.Refunds(from).Sign() != 0 {
		t.Fatal("an unregistered submitter was refunded")
	}
	must(t, w.SetSubmitter(1))
	pause(1, 1)
	if w.Refunds(w.Submitter(1).Address()).Sign() <= 0 {
		t.Fatal("no refund")
	}
	if w.Refunds(from).Sign() != 0 {
		t.Fatal("refund of another")
	}
}

// ---- helpers for the vault ------------------------------------------------------------------

// vaultMsg is a vault message signed by ids, sorted by signer.
func vaultMsg(t *testing.T, w *sim.World, kind string, m eip712.Message, ids []int) (u evmUpdate) {
	t.Helper()
	d := eip712.Digest(eip712.VaultDomain(new(big.Int).SetUint64(w.ChainID()), w.VaultAddress()), m)
	ids = slices.Clone(ids)
	slices.SortFunc(ids, func(a, b int) int {
		return w.Identities[a].Signer.Address().Cmp(w.Identities[b].Signer.Address())
	})
	u = evmUpdate{Kind: kind, Message: m}
	for _, i := range ids {
		s, err := w.Identities[i].Signer.SignDigest(d)
		must(t, err)
		u.Sigs = append(u.Sigs, s)
	}
	return u
}

// evmUpdate is what a submitter takes.
type evmUpdate = evm.SignedUpdate

func b58(k [32]byte) string { return base58.Encode(k[:]) }

func unb58(s string) (k [32]byte) {
	b, err := base58.Decode(s)
	if err != nil {
		panic(err)
	}
	return [32]byte(b)
}

// ownerShare is from 50 % to 80 %, both included (spec 5.9.4); 50 % at the genesis.
func TestOwnerShareRange(t *testing.T) {
	w := world(3, 0)
	rw := w.Rewards(0)
	if got := param(t, rw, "ownerShare"); got != "0.500000" {
		t.Fatalf("at the genesis %q", got)
	}
	decision := func(seq uint64, value string) cert.Fact {
		return fact(cert.NewDecision(cert.DecisionValues{ProposalID: seq, Kind: 1, Seq: seq,
			ExecutedAt: uint64(w.NowMs()), Targets: []cert.Target{cert.TargetRewards}}, "ownerShare", value))
	}
	for i, bad := range []string{"0", "0.499999", "0.800001", "1"} {
		_, err := rw.Relay(ctx, w.Sign(decision(uint64(1+i), bad), 0, 1))
		refusedWith(t, w, err, "cap")
	}
	r, err := rw.Relay(ctx, w.Sign(decision(5, "0.800000"), 0, 1))
	must(t, err)
	if got := param(t, rw, "ownerShare"); r.Answer != "pending" || got != "0.500000" {
		t.Fatalf("a raise: %q, %q", r.Answer, got)
	}
	w.Advance(7 * day)
	relay(t, w, rw, decision(6, "0.600000"), seq(2))
	if got := param(t, rw, "ownerShare"); got != "0.600000" {
		t.Fatalf("after the cut %q", got)
	}
}
