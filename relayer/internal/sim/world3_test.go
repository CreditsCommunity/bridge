package sim_test

import (
	"context"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// relayStatuses relays Registry's status of every identity to the contracts that lack it.
func relayStatuses(t *testing.T, w *sim.World, ids []int) {
	t.Helper()
	for i := range w.Identities {
		s, ok, err := w.Registry(0).RelayerStatus(ctx, w.Identities[i].NodeWallet)
		must(t, err)
		if !ok {
			continue
		}
		f := fact(cert.NewRelayerStatus(s))
		for _, c := range []contracts.Common{w.Attest(0), w.Tally(0), w.Rewards(0), w.Bonds(0)} {
			if certState(t, c, f) != "applied" {
				relay(t, w, c, f, ids)
			}
		}
	}
}

// relayNewSet relays Registry's latest set to every contract that holds a copy.
func relayNewSet(t *testing.T, w *sim.World, ids []int) {
	t.Helper()
	s, ok, err := w.Registry(0).SignerSetRecord(ctx, -1)
	must(t, err)
	if !ok {
		t.Fatal("no set")
	}
	f := fact(cert.NewSignerSet(s.Nonce, s.Members, s.FreezeFounders))
	ten := w.Ten(0)
	for _, c := range []contracts.Common{ten.Token, ten.Custody, ten.Exchange, ten.Attest, ten.Tally, ten.Gov, ten.Bonds,
		ten.Mint, ten.Rewards} {
		relay(t, w, c, f, ids)
	}
}

// attestDay: every member says that every other one meets the four conditions today.
func attestDay(t *testing.T, w *sim.World, n int) {
	t.Helper()
	for i := range n {
		var entries []string
		for j := range n {
			v := "1111"
			if i == j {
				v = "uuuu"
			}
			entries = append(entries, strconv.Itoa(j)+":"+v)
		}
		_, err := w.Attest(i).Attest(ctx, dayOf(w), "conditions", strings.Join(entries, ","), version)
		if err != nil {
			t.Fatalf("%d: %v (%s)", i, err, w.LastRefusal())
		}
	}
}

// Thirty days of attestations and three weekly accountings: the outputs of Attest and Tally feed Registry and Rewards,
// and Rewards feeds Exchange.
func TestThirtyDaysOfWorkRunFast(t *testing.T) {
	start := time.Now()
	w := world(5, 0)
	mintAndOrder(t, w, user(1), 1000*usd, seq(3))
	var closed []uint64
	nextEpoch := uint64(0)
	for d := range 30 {
		attestDay(t, w, 5)
		yesterday := dayOf(w) - 1
		for i := range 5 {
			_, err := w.Attest(i).Attest(ctx, yesterday, "participation", report(yesterday, 1), version)
			if err != nil {
				t.Fatalf("day %d: %v (%s)", d, err, w.LastRefusal())
			}
			must(t, w.Tally(i).SubmitDigest(ctx, uint64(w.NowMs()/3_600_000)-1, [32]byte{byte(d)}, version))
		}
		toNextDay(w)
		if payload, ok, err := w.Attest(0).ConditionsDay(ctx, dayOf(w)-1); err == nil && ok {
			t.Fatalf("recorded before a call: %s", payload)
		}
		attestDay(t, w, 5)
		s, ok, err := w.Attest(0).ConditionsDay(ctx, dayOf(w)-1)
		must(t, err)
		if !ok || !strings.HasSuffix(s, "|0,1,2,3,4") {
			t.Fatalf("day %d: %q", d, s)
		}
		f := fact(cert.NewConditionsDay(dayOf(w)-1, []uint64{0, 1, 2, 3, 4}))
		relay(t, w, w.Registry(0), f, seq(3))
		for _, c := range []contracts.Rewards{w.Rewards(0)} {
			for _, src := range []struct {
				target cert.Target
				get    func() (string, error)
			}{
				{cert.TargetAttest, func() (string, error) { return w.Attest(0).Participation(ctx, nextEpoch) }},
				{cert.TargetMint, func() (string, error) { return w.Mint(0).Participation(ctx, nextEpoch) }},
				{cert.TargetTally, func() (string, error) { return w.Tally(0).Participation(ctx, nextEpoch) }},
			} {
				s, err := src.get()
				must(t, err)
				if s == "" {
					continue
				}
				pf := participationOf(t, s)
				if certState(t, c, pf) == "none" && !slices.Contains(closed, nextEpoch) {
					relay(t, w, c, pf, seq(3))
				}
			}
		}
		a, err := w.Rewards(0).Accounting(ctx, nextEpoch)
		must(t, err)
		if a.Sources&5 == 5 {
			w.Advance(2 * day)
			if n := closeAll(t, w, nextEpoch); n != 1 {
				t.Logf("epoch %d took %d calls", nextEpoch, n)
			}
			payload, ok, err := w.Rewards(0).Payout(ctx, nextEpoch, 0)
			must(t, err)
			if !ok || payload == "" {
				t.Fatalf("no payout of %d", nextEpoch)
			}
			closed = append(closed, nextEpoch)
			nextEpoch++
		}
	}
	if len(closed) < 3 {
		t.Fatalf("closed %v", closed)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Fatalf("30 days took %v", took)
	}
}

// participationOf is the certificate of a getParticipation answer.
func participationOf(t *testing.T, s string) cert.Fact {
	t.Helper()
	p := strings.SplitN(s, "|", 4)
	epoch, _ := strconv.ParseUint(p[0], 10, 64)
	source, _ := strconv.ParseUint(p[1], 10, 8)
	var entries []cert.PartEntry
	for _, row := range strings.Split(p[3], ",") {
		x := strings.Split(row, ":")
		done, _ := strconv.ParseUint(x[1], 10, 64)
		expected, _ := strconv.ParseUint(x[2], 10, 64)
		entries = append(entries, cert.PartEntry{NodeWallet: unb58(x[0]), Done: done, Expected: expected})
	}
	return fact(cert.NewParticipation(epoch, cert.Target(source), entries))
}

// Thirty days of a condition decided false raise Attest's flag, which makes the relayer Inactive in Registry.
func TestThirtyFailedDaysRaiseTheConditionsFlag(t *testing.T) {
	w := world(5, 0)
	for range 30 {
		conditionsFalse(t, w, []int{1, 2, 3})
		toNextDay(w)
	}
	_, err := w.Attest(1).Attest(ctx, dayOf(w), "conditions", "0:1uuu", version)
	must(t, err)
	f, err := w.Attest(0).Flag(ctx, w.Identities[0].NodeWallet, 2)
	must(t, err)
	if !f.On {
		t.Fatalf("%+v", f)
	}
	flag := fact(cert.NewRelayerFlag(cert.TargetAttest, f.Seq, w.Identities[0].NodeWallet, 2, true, uint64(f.AtMs)))
	relay(t, w, w.Registry(0), flag, seq(3))
	if w.Status(0) != "Inactive" || certState(t, w.Registry(0), flag) != "applied" {
		t.Fatal(w.Status(0))
	}
	// the set without it, to the copies
	relayNewSet(t, w, []int{1, 2, 3})
	relayStatuses(t, w, []int{1, 2, 3})
}

// Three divergent digests in 24 periods raise Tally's flag; a divergence alone keeps the relayer in the set 7 days.
func TestDivergentDigestsRaiseTheFlag(t *testing.T) {
	w := world(5, 0)
	for range 3 {
		period := uint64(w.NowMs() / 3_600_000)
		for i := range 5 {
			h := [32]byte{1}
			if i == 4 {
				h = [32]byte{2}
			}
			if err := w.Tally(i).SubmitDigest(ctx, period, h, version); err != nil {
				t.Fatalf("%d: %v (%s)", i, err, w.LastRefusal())
			}
		}
		d, err := w.Tally(0).Digests(ctx)
		must(t, err)
		last := d.Periods[len(d.Periods)-1]
		if !last.HasAccepted || last.Accepted != [32]byte{1} || len(last.Marked) != 1 {
			t.Fatalf("%+v", last)
		}
		w.Advance(time.Hour + time.Minute)
	}
	must(t, w.Tally(0).SubmitDigest(ctx, uint64(w.NowMs()/3_600_000), [32]byte{1}, version))
	f, err := w.Tally(0).Flag(ctx, w.Identities[4].NodeWallet, 4)
	must(t, err)
	if !f.On {
		t.Fatalf("%+v", f)
	}
	relay(t, w, w.Registry(0), fact(cert.NewRelayerFlag(cert.TargetTally, f.Seq, w.Identities[4].NodeWallet, 4, true,
		uint64(f.AtMs))), seq(3))
	set, _, err := w.Registry(0).SignerSetRecord(ctx, -1)
	must(t, err)
	if w.Status(4) != "Inactive" || len(set.Members) != 5 {
		t.Fatalf("%s %d", w.Status(4), len(set.Members))
	}
	w.Advance(7*day + time.Hour)
	_, err = w.Registry(0).UpdateStatus(ctx, 0)
	must(t, err)
	set, _, err = w.Registry(0).SignerSetRecord(ctx, -1)
	must(t, err)
	if len(set.Members) != 4 {
		t.Fatalf("%d members", len(set.Members))
	}
}

// Bootstrap: applicants, their BootstrapConditions, activateBootstrap, then the genesis on every contract.
func TestBootstrapToGenesis(t *testing.T) {
	w := sim.NewWorld(sim.Options{Relayers: 3, NoGenesis: true})
	var ids []uint64
	for i := range 3 {
		id, err := apply(t, w, i)
		if err != nil {
			t.Fatalf("%v (%s)", err, w.LastRefusal())
		}
		ids = append(ids, id)
	}
	refusedWith(t, w, w.Registry(0).ActivateBootstrap(ctx), "state")
	entries := []cert.BootEntry{}
	for _, id := range ids {
		entries = append(entries, cert.BootEntry{RelayerID: id, D: cert.True, T: cert.True, F: cert.True, B: cert.True})
	}
	f := fact(cert.NewBootstrapConditions(dayOf(w), entries))
	relay(t, w, w.Registry(0), f, seq(3))
	got, err := w.Registry(0).Bootstrap(ctx, dayOf(w))
	must(t, err)
	if len(got) != 3 || got[0].D != cert.True || certState(t, w.Registry(0), f) != "applied" {
		t.Fatalf("%+v", got)
	}
	must(t, w.Registry(0).ActivateBootstrap(ctx))
	g := w.GenesisFact()
	ten := w.Ten(0)
	for _, c := range []contracts.Common{ten.Registry, ten.Token, ten.Custody, ten.Exchange, ten.Attest, ten.Tally,
		ten.Gov, ten.Bonds, ten.Mint, ten.Rewards} {
		relay(t, w, c, g, seq(2))
		if _, ok, _ := c.Genesis(ctx); !ok {
			t.Fatal("no genesis")
		}
	}
	relayStatuses(t, w, seq(2))
	if w.Status(2) != "Active" {
		t.Fatal(w.Status(2))
	}
	attestDay(t, w, 3)
}

// A full list of applications gives way only to a stale one: 3 days into its vote, never listed, no passed outcome.
func TestFullListDisplacesTheOldestStaleApplication(t *testing.T) {
	w := world(3, 10)
	var ids []uint64
	for i := 3; i < 11; i++ {
		id, err := apply(t, w, i)
		if err != nil {
			t.Fatalf("%v (%s)", err, w.LastRefusal())
		}
		ids = append(ids, id)
		w.Advance(time.Minute)
	}
	_, err := apply(t, w, 11)
	refusedWith(t, w, err, "limit")
	// the oldest one is listed in a ConditionsDay: it stays
	relay(t, w, w.Registry(0), fact(cert.NewConditionsDay(dayOf(w), []uint64{ids[0]})), seq(2))
	if r := relayer(t, w, ids[0]); !r.HasListed || !r.Listed {
		t.Fatalf("%+v", r)
	}
	w.Advance(3 * day)
	_, err = apply(t, w, 11)
	must(t, err)
	if w.Status(3) != "Applied" || w.Status(4) != "Cancelled" {
		t.Fatalf("%s %s", w.Status(3), w.Status(4))
	}
}

// The community vote: eligibility by T members, votes, VoteOutcome from Tally to Registry.
func TestCommunityVoteActivates(t *testing.T) {
	w := world(3, 1)
	voter := user(7)
	_, err := w.RegisterVoter(voter)
	must(t, err)
	w.Advance(time.Hour)
	id, err := apply(t, w, 3)
	must(t, err)
	relayStatuses(t, w, seq(2))
	payload := "0|1|" + b58(voter) + ":1"
	for i, want := range []string{"pending 1", "accepted"} {
		got, err := w.Tally(i).SubmitVoters(ctx, dayOf(w), 0, payload, version)
		must(t, err)
		if got != want {
			t.Fatal(got)
		}
	}
	must(t, w.VoteApplication(voter, id, true))
	refusedWith(t, w, w.VoteApplication(voter, id, true), "vote")
	v, ok, err := w.Tally(0).Application(ctx, id)
	must(t, err)
	if !ok || v.Passes || v.YesTotal != 1 || v.E != 4 {
		t.Fatalf("%+v", v)
	}
	must(t, w.Tally(0).VoteApplication(ctx, id, true))
	out, ok, err := w.Tally(0).VoteOutcome(ctx, id)
	must(t, err)
	if !ok {
		t.Fatal("no outcome")
	}
	relay(t, w, w.Registry(0), out, seq(2))
	if relayer(t, w, id).Status != contracts.RelayerApplied {
		t.Fatal("activated by the outcome alone")
	}
	relay(t, w, w.Registry(0), fact(cert.NewConditionsDay(dayOf(w), []uint64{id})), seq(2))
	got, err := w.Registry(0).Activate(ctx, id)
	must(t, err)
	if got != "Active" {
		t.Fatal(got)
	}
}

// A vote nobody passes is rejected at voteEnd.
func TestVoteWithoutSupportIsRejected(t *testing.T) {
	w := world(3, 1)
	id, err := apply(t, w, 3)
	must(t, err)
	relayStatuses(t, w, seq(2))
	w.Advance(14 * day)
	must(t, w.Tally(0).SubmitDigest(ctx, uint64(w.NowMs()/3_600_000), [32]byte{1}, version))
	out, ok, err := w.Tally(0).VoteOutcome(ctx, id)
	must(t, err)
	if !ok || out.Fields[2] != "0" {
		t.Fatalf("%+v %v", out, ok)
	}
	relay(t, w, w.Registry(0), out, seq(2))
	if w.Status(3) != "Rejected" {
		t.Fatal(w.Status(3))
	}
}

// The relayer's own calls of Registry, and post in the history of the contract.
func TestRegistryCallsOfARelayer(t *testing.T) {
	w := world(4, 1)
	reg := w.Registry(3)
	must(t, reg.SetSignatureURL(ctx, "https://new.example/x"))
	id := w.Identities[3]
	chain := new(big.Int).SetUint64(w.ChainID())
	b := eip712.Bind{NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address(), EvmSigner: w.Identities[4].Signer.Address(),
		CsReturn: id.CsReturn, ChainID: chain, CreditsContract: w.Bridge(), Nonce: 1}
	d := eip712.Digest(eip712.BindDomain(chain), b)
	ws, err := id.Wallet.SignDigest(d)
	must(t, err)
	ss, err := w.Identities[4].Signer.SignDigest(d)
	must(t, err)
	must(t, reg.RotateSigner(ctx, b.EvmSigner, ws, ss))
	set, _, err := w.Registry(0).SignerSetRecord(ctx, -1)
	must(t, err)
	old, _, err := w.Registry(0).SignerSetRecord(ctx, 0)
	must(t, err)
	if set.Nonce != 1 || !old.Kept || relayer(t, w, 3).Keys != 2 {
		t.Fatalf("%+v", set)
	}
	bind, ok, err := reg.Bind(ctx, 3, 1)
	must(t, err)
	if !ok || bind.EvmSigner != b.EvmSigner || bind.Nonce != 1 {
		t.Fatalf("%+v", bind)
	}
	must(t, reg.Post(ctx, cert.SignerSet, "1", ws))
	txs, err := w.Chain().ContractTxs(ctx, w.Address(cert.TargetRegistry), 0, 1)
	must(t, err)
	if len(txs) != 1 || txs[0].Method != "post" || len(txs[0].Params) != 3 || txs[0].Source != id.NodeWallet {
		t.Fatalf("%+v", txs)
	}
	leave := eip712.Digest(eip712.BindDomain(chain), eip712.Leave{NodeWallet: id.NodeWallet, ChainID: chain,
		CreditsContract: w.Bridge(), Nonce: 2})
	sig, err := id.Wallet.SignDigest(leave)
	must(t, err)
	must(t, reg.Leave(ctx, sig[:]))
	r := relayer(t, w, 3)
	if r.Status != contracts.RelayerExiting || r.ExitNonce != 2 {
		t.Fatalf("%+v", r)
	}
	w.Advance(30*day + time.Minute)
	_, err = w.Registry(0).UpdateStatus(ctx, 0)
	must(t, err)
	_, err = reg.Relayer(ctx, 3)
	if err == nil {
		t.Fatal("the exited record stays")
	}
	s, ok, err := reg.RelayerStatus(ctx, id.NodeWallet)
	must(t, err)
	if !ok || s.Status != contracts.RelayerExited {
		t.Fatalf("%+v", s)
	}
}

// slash proves a false signature of identity of and applies it to Bonds; it returns the Slashed certificate.
func slash(t *testing.T, w *sim.World, of int, falseID uint64) cert.Fact {
	t.Helper()
	wid := 100 + falseID
	c := eip712.Claim{WithdrawalID: wid, To: evmUser, Amount: big.NewInt(1)}
	p := contracts.Proof{ID: wid, To: evmUser, Amount: 1, Sig: w.SignClaim(c, of)[0]}
	id, err := w.Custody(0).ProveFalseSignature(ctx, p)
	if err != nil {
		t.Fatalf("%v (%s)", err, w.LastRefusal())
	}
	rec, _, err := w.Custody(0).FalseClaim(ctx, id)
	must(t, err)
	relay(t, w, w.Bonds(0), rec.Fact(), []int{0, 1, 2})
	s, ok, err := w.Bonds(0).Slash(ctx, falseID)
	must(t, err)
	if !ok {
		t.Fatal("no slash")
	}
	return fact(cert.NewSlashed(cert.SlashValues{SlashID: s.SlashID, NodeWallet: s.NodeWallet, Signer: s.Signer,
		SlashedAt: s.SlashedAt, Prover: s.Prover, ReserveCS: s.ReserveCS}))
}

// The slash reserve: Slashed to Gov and Registry, the automatic pay-prover proposal, a reimbursement by list.
func TestReserveIsPaidByDecisions(t *testing.T) {
	w := world(5, 0)
	f := slash(t, w, 4, 0)
	relay(t, w, w.Gov(0), f, seq(3))
	relay(t, w, w.Registry(0), f, seq(3))
	if w.Status(4) != "Slashed" || certState(t, w.Gov(0), f) != "applied" {
		t.Fatal(w.Status(4))
	}
	relayNewSet(t, w, seq(3))
	w.Advance(30*day + time.Minute)
	// any call makes the automatic proposal; key <slashId>:p, creator nobody
	_, err := w.Gov(0).Propose(ctx, "param", "bridgeFee", "0.01")
	must(t, err)
	p, ok, err := w.Gov(0).Proposal(ctx, 0)
	must(t, err)
	if !ok || p.Kind != "reserve" || p.Key != "0:p" || p.Value != "prover" || p.Creator != [32]byte{} || !p.TwoThirds {
		t.Fatalf("%+v", p)
	}
	for i := range 4 {
		_, err := w.Gov(i).Vote(ctx, 0, true)
		must(t, err)
	}
	w.Advance(14 * day)
	d := execute(t, w, 0)
	// risk-raising: waits 7 days, then the prover is paid
	r, err := w.Bonds(0).Relay(ctx, w.Sign(d, seq(4)...))
	must(t, err)
	if r.Answer != "pending" {
		t.Fatalf("%+v", r)
	}
	refusedWith(t, w, w.Bonds(0).PayReserve(ctx, 0, 0), "state")
	w.Advance(7 * day)
	before, err := w.Chain().Balance(ctx, w.Identities[0].NodeWallet)
	must(t, err)
	must(t, w.Bonds(1).PayReserve(ctx, 0, 0))
	after, err := w.Chain().Balance(ctx, w.Identities[0].NodeWallet)
	must(t, err)
	if after-before != 10_000*1_000_000 {
		t.Fatalf("prover got %v", after-before)
	}
	// a reimbursement of the pool, once the slash is pooled (90 days)
	list := b58(user(3)) + ":100.000000"
	value := "reimburse|0x" + common.Bytes2Hex(crypto.Keccak256([]byte(list)))
	_, err = w.Gov(0).Propose(ctx, "reserve", "pool", value)
	refusedWith(t, w, err, "state")
	w.Advance(40 * day)
	p1, err := w.Gov(0).Propose(ctx, "reserve", "pool", value)
	must(t, err)
	_, err = w.Gov(0).Vote(ctx, p1, true)
	refusedWith(t, w, err, "state")
	must(t, w.Gov(0).AttachReserveList(ctx, p1, list))
	for i := range 4 {
		_, err := w.Gov(i).Vote(ctx, p1, true)
		must(t, err)
	}
	w.Advance(14 * day)
	d = execute(t, w, p1)
	r, err = w.Bonds(0).Relay(ctx, w.Sign(d, seq(4)...))
	must(t, err)
	w.Advance(7 * day)
	must(t, w.Bonds(1).PayReserve(ctx, p1, 0))
	got, err := w.Chain().Balance(ctx, user(3))
	must(t, err)
	if got != 100*1_000_000 {
		t.Fatalf("reimbursed %v (%+v)", got, r)
	}
}

// An appealed slash is upheld by a decision of the reserve; the appeal then stops counting.
func TestAppealIsUpheldByDecision(t *testing.T) {
	w := world(5, 0)
	relay(t, w, w.Gov(0), slash(t, w, 4, 0), seq(3))
	must(t, w.Bonds(4).Appeal(ctx, 0, [32]byte{1}))
	d := decide(t, w, "reserve", "0", "uphold", seq(4))
	relay(t, w, w.Bonds(0), d, seq(4))
	s, _, err := w.Bonds(0).Slash(ctx, 0)
	must(t, err)
	if !s.Upheld {
		t.Fatalf("%+v", s)
	}
}

// End of life: the block reaches its targets, Registry closes applications, and after the vault holds no user funds
// bondRelease `final` frees the bonds held by the block.
func TestEndOfLife(t *testing.T) {
	w := world(3, 1)
	p := propose(t, w, "block", "", "", seq(2))
	block := execute(t, w, p)
	ten := w.Ten(0)
	for _, c := range []contracts.Common{ten.Token, ten.Registry, ten.Attest, ten.Tally, ten.Bonds, ten.Mint,
		ten.Rewards} {
		relay(t, w, c, block, seq(2))
	}
	_, err := apply(t, w, 3)
	refusedWith(t, w, err, "blocked")
	refusedWith(t, w, w.Bonds(2).WithdrawBond(ctx), "blocked")
	_, err = w.Gov(0).Propose(ctx, "bondRelease", "final", "")
	must(t, err)
	// an empty vault view of an hour after the block
	w.Advance(time.Hour + time.Minute)
	view := fact(cert.NewVaultView(uint64(w.NowMs()/3_600_000), cert.VaultValues{}))
	relay(t, w, w.Bonds(0), view, seq(2))
	p1, err := w.Gov(0).Propose(ctx, "bondRelease", "final", "")
	must(t, err)
	for i := range 2 {
		_, err := w.Gov(i).Vote(ctx, p1, true)
		must(t, err)
	}
	w.Advance(14 * day)
	d := execute(t, w, p1)
	r, err := w.Bonds(0).Relay(ctx, w.Sign(d, seq(2)...))
	if err != nil {
		t.Fatalf("%v (%s)", err, w.LastRefusal())
	}
	if r.Answer != "pending" {
		t.Fatalf("%+v", r)
	}
	w.Advance(7 * day)
	before, err := w.Chain().Balance(ctx, w.Identities[2].CsReturn)
	must(t, err)
	must(t, w.Bonds(2).WithdrawBond(ctx))
	after, err := w.Chain().Balance(ctx, w.Identities[2].CsReturn)
	must(t, err)
	if after-before != units.CS(100_000*1_000_000) || !w.BondReleased(w.Identities[2].NodeWallet) {
		t.Fatalf("returned %v", after-before)
	}
}

// ---- the vault's founders, whitelist and migration ------------------------------------------

func submit(t *testing.T, w *sim.World, kind string, m eip712.Message, ids []int) error {
	t.Helper()
	_, err := w.Submitter(0).Submit(context.Background(), vaultMsg(t, w, kind, m, ids))
	return err
}

func vaultRefused(t *testing.T, w *sim.World, err error, name string) {
	t.Helper()
	if err == nil || w.LastRefusal() != name {
		t.Fatalf("%v, refused %q, want %q", err, w.LastRefusal(), name)
	}
}

func TestFounderRemovalAndWhitelist(t *testing.T) {
	w := world(5, 0)
	a := func(i int) common.Address { return w.Identities[i].Signer.Address() }
	// a threshold removal waits 30 days and a majority of the founders cancels it
	must(t, submit(t, w, "founderremoval", eip712.FounderRemoval{Nonce: 1, Founder: a(4)}, seq(3)))
	vaultRefused(t, w, w.FinalizeFounderRemoval(a(4)), "RemovalNotMature")
	vaultRefused(t, w, submit(t, w, "founderremovalcancel", eip712.FounderRemovalCancel{Nonce: 1, Founder: a(4)}, seq(2)),
		"NotEnoughSignatures")
	must(t, submit(t, w, "founderremovalcancel", eip712.FounderRemovalCancel{Nonce: 1, Founder: a(4)}, seq(3)))
	vaultRefused(t, w, w.FinalizeFounderRemoval(a(4)), "RemovalNotPending")
	must(t, submit(t, w, "founderremoval", eip712.FounderRemoval{Nonce: 2, Founder: a(4)}, seq(3)))
	w.Advance(30*day + time.Minute)
	must(t, w.FinalizeFounderRemoval(a(4)))
	// the founder's own signature removes at once
	must(t, submit(t, w, "founderremoval", eip712.FounderRemoval{Nonce: 3, Founder: a(3)}, []int{3}))
	vaultRefused(t, w, submit(t, w, "founderremoval", eip712.FounderRemoval{Nonce: 4, Founder: a(3)}, []int{3}),
		"NotFounder")
	list := []common.Address{a(0), a(1)}
	slices.SortFunc(list, common.Address.Cmp)
	vaultRefused(t, w, submit(t, w, "whitelist", eip712.Whitelist{Nonce: 1, Whitelist: list}, []int{0, 3, 4}),
		"NotEnoughSignatures")
	must(t, submit(t, w, "whitelist", eip712.Whitelist{Nonce: 1, Whitelist: list}, seq(3)))
	// with fewer than 2 founders in the set for 30 days, a majority of the set installs a list after 7 days
	for n, i := range []int{0, 1} {
		must(t, submit(t, w, "founderremoval", eip712.FounderRemoval{Nonce: uint64(4 + n), Founder: a(i)}, []int{i}))
	}
	w.Advance(30*day + time.Minute)
	must(t, submit(t, w, "whitelist", eip712.Whitelist{Nonce: 2, Whitelist: []common.Address{a(2)}}, seq(3)))
}

func TestMigrationOfVaultAndToken(t *testing.T) {
	w := world(3, 0)
	mintAndOrder(t, w, user(1), 100*usd, seq(2))
	newVault := common.HexToAddress("0x3333333333333333333333333333333333333333")
	m := eip712.Migration{Nonce: 1, Target: newVault}
	vaultRefused(t, w, submit(t, w, "migration", m, seq(2)), "NotWithdrawOnly")
	must(t, submit(t, w, "block", eip712.Block{Nonce: 1}, seq(2)))
	_, err := w.TryDeposit(user(1), 10*usd, 0)
	vaultRefused(t, w, err, "DepositsClosed")
	must(t, submit(t, w, "migration", m, seq(2)))
	// Gov blocks, then names the new Token and vault; Token applies both once its view is withdraw-only
	block := execute(t, w, propose(t, w, "block", "", "", seq(2)))
	relay(t, w, w.Token(0), block, seq(2))
	ct := user(9)
	d := decide(t, w, "migration", b58(ct), strings.ToLower(newVault.Hex()), seq(2))
	_, err = w.Token(0).Relay(ctx, w.Sign(d, 0, 1))
	refusedWith(t, w, err, "state")
	view := fact(cert.NewVaultView(uint64(w.NowMs()/3_600_000), cert.VaultValues{WithdrawOnly: true, DailyCap: 4000 * usd,
		Cap: 20000 * usd}))
	relay(t, w, w.Token(0), view, seq(2))
	relay(t, w, w.Token(0), d, seq(2))
	_, err = w.Migrate(user(1), 10*usd, ct, evmUser)
	if err == nil {
		t.Fatal("migrated to the new Token itself")
	}
	_, err = w.Migrate(user(1), 10*usd, user(2), evmUser)
	refusedWith(t, w, err, "time")
	w.Advance(7 * day)
	id, err := w.Migrate(user(1), 10*usd, user(2), evmUser)
	if err != nil {
		t.Fatalf("%v (%s)", err, w.LastRefusal())
	}
	b, _, err := w.Token(0).Burn(ctx, id)
	must(t, err)
	if b.Kind != 1 || b.To != newVault {
		t.Fatalf("%+v", b)
	}
}

// A debit that the credit's backing does not cover stops its range; the voidShortfall decision of its id, held 7 days,
// lets the range pass with the missing part written off.
func TestShortfallIsVoidedByDecision(t *testing.T) {
	w := world(3, 0)
	mintAndOrder(t, w, user(1), 100*usd, seq(2))
	w.SetBalance(user(5), 1_000_000_000)
	_, _, ceil := w.Band()
	_, err := w.Ask(user(5), 100_000_000, ceil)
	must(t, err)
	_, err = w.ToExchange(user(1), 20*usd, 0)
	must(t, err)
	cs, err := w.Token(0).CreditsFrom(ctx, 0, 100)
	must(t, err)
	for _, c := range cs {
		relay(t, w, w.Exchange(0), c.Fact(), seq(2))
	}
	ds, err := w.Exchange(0).DebitsFrom(ctx, 0, 64)
	must(t, err)
	var debits []cert.Debit
	for _, d := range ds {
		debits = append(debits, cert.Debit{ID: d.ID, CreditID: d.CreditID, Kind: d.Kind, Wallet: d.Wallet, Amount: d.Amount})
	}
	if len(debits) == 0 {
		t.Fatal("no debits")
	}
	f := fact(cert.NewExchangeDebits(0, uint64(len(debits))-1, debits))
	// EXCHANGE loses what backs the credits
	for range 25_000_000 / 1_000_000 {
		for range 1_000_000 / 1_000 {
			w.ForceShortfall()
		}
	}
	r, err := w.Token(0).Relay(ctx, w.Sign(f, 0, 1))
	must(t, err)
	if r.Answer != "limit" || !strings.HasPrefix(r.Detail, "shortfall ") {
		t.Fatalf("%+v", r)
	}
	s, err := w.Token(0).Shortfalls(ctx)
	must(t, err)
	if s.Count != 1 || s.FromID != 0 {
		t.Fatalf("%+v", s)
	}
	var ids []string
	for _, d := range debits {
		ids = append(ids, strconv.FormatUint(d.ID, 10))
	}
	d := decide(t, w, "voidShortfall", "", strings.Join(ids, ","), seq(2))
	r, err = w.Token(0).Relay(ctx, w.Sign(d, 0, 1))
	must(t, err)
	if r.Answer != "pending" {
		t.Fatalf("%+v", r)
	}
	w.Advance(7*day + time.Minute)
	must(t, w.Token(0).Register(ctx))
	relay(t, w, w.Token(0), f, seq(2))
	after, err := w.Token(0).Shortfalls(ctx)
	must(t, err)
	if after.WrittenOff == 0 || len(after.Voided) != 0 {
		t.Fatalf("%+v", after)
	}
}

// With 15 members one call's budget of 50 does not close an epoch: closeAccounting answers more, and Rewards takes no
// input meanwhile.
func TestCloseAccountingAnswersMore(t *testing.T) {
	w := world(30, 0)
	rw := w.Rewards(0)
	e := toEpochEnd(w)
	relay(t, w, rw, parts(w, e, cert.TargetAttest, seq(30), 1, 1), seq(16))
	w.Advance(2 * day)
	got, err := rw.CloseAccounting(ctx, e)
	must(t, err)
	if got != "more" {
		t.Fatal(got)
	}
	_, err = rw.Relay(ctx, w.Sign(parts(w, e, cert.TargetMint, seq(30), 1, 1), seq(16)...))
	refusedWith(t, w, err, "state")
	if closeAll(t, w, e) < 1 {
		t.Fatal("closed")
	}
}

// A status whose relay is dropped answers applied and never arrives: the counters of the channel show it.
func TestDroppedStatusShowsInTheChannel(t *testing.T) {
	w := world(3, 1)
	_, err := apply(t, w, 3)
	must(t, err)
	s, ok, err := w.Registry(0).RelayerStatus(ctx, w.Identities[3].NodeWallet)
	must(t, err)
	if !ok {
		t.Fatal("no status")
	}
	f := fact(cert.NewRelayerStatus(s))
	w.DropRelay("statuses", f.Key())
	relay(t, w, w.Attest(0), f, seq(2))
	count := func(c contracts.Common) uint64 {
		ends, err := c.Channels(ctx)
		must(t, err)
		for _, e := range ends {
			if e.Channel == "statuses" {
				return e.Counter
			}
		}
		t.Fatal("no channel")
		return 0
	}
	if count(w.Attest(0)) != count(w.Registry(0))-1 || certState(t, w.Attest(0), f) != "none" {
		t.Fatal(count(w.Attest(0)), count(w.Registry(0)), certState(t, w.Attest(0), f))
	}
}
