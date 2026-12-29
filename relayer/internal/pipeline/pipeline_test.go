package pipeline_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

func TestSignOnceRecordFirst(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	r.sign(burnItem(f), 0)
	r.sign(burnItem(f), 0)
	recs, err := n.st.CertsSince(0)
	must(t, err)
	if len(recs) != 1 || n.signer.n != 1 {
		t.Fatalf("%d records, %d signatures", len(recs), n.signer.n)
	}
	file, ok, err := n.pub.GetCert(cert.Burn, f.Key())
	must(t, err)
	if !ok || file.Signer != r.w.Identities[0].Signer.Address().Hex() && !strings.EqualFold(file.Signer, r.w.Identities[0].Signer.Address().Hex()) {
		t.Fatalf("file %+v", file)
	}
	sig := hexutil.MustDecode(file.Signature)
	a, err := eip712.Recover(cert.Digest(r.w.ChainID(), f, r.w.Bridge(), r.w.VaultAddress()), [65]byte(sig))
	must(t, err)
	if a != r.w.Identities[0].Signer.Address() || recs[0].Sig != [65]byte(sig) {
		t.Fatal("not the signature of the record")
	}
	other, err := cert.NewBurn(0, 0, user(1), common.HexToAddress("0x33"), usd, [32]byte{}, common.Address{})
	if err != nil {
		other, err = cert.NewBurn(0, 0, user(1), common.HexToAddress("0x33"), usd, user(2), common.HexToAddress("0x44"))
	}
	must(t, err)
	err = n.p.Sign(ctx, burnItem(other))
	if !errors.Is(err, store.ErrConflict) || !n.alarm("cert-conflict") || n.signer.n != 1 {
		t.Fatalf("conflict: %v, %v", err, n.p.Alarms())
	}
	again, _, err := n.pub.GetCert(cert.Burn, f.Key())
	must(t, err)
	if again != file {
		t.Fatal("file replaced")
	}
}

func TestNothingSignedWhenStoreFails(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	n.wrapStore = func(s *store.Store) pipeline.Store { return failStore{s} }
	n.build()
	if err := n.p.Sign(ctx, burnItem(f)); err == nil {
		t.Fatal("signed with a failed store")
	}
	if _, ok, _ := n.pub.GetCert(cert.Burn, f.Key()); ok || n.signer.n != 0 || len(n.p.Pending()) != 0 {
		t.Fatalf("file %v, %d signatures", ok, n.signer.n)
	}
}

func peerAnswer(t *testing.T, body []byte) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(body) }))
	t.Cleanup(s.Close)
	return s.URL
}

func TestCollectIgnoresForeignAndBadSignatures(t *testing.T) {
	r := newRig(t, 6, 1)
	facts := r.burns(2)
	f := facts[0]
	n := r.nodes[0]
	r.sign(burnItem(f), 0, 1, 2)
	fileOf := func(i int, of cert.Fact, signed cert.Fact) []byte {
		sig := r.w.Sign(signed, i).Sigs[0]
		h := of.StructHash(r.w.Bridge())
		b, err := json.Marshal(publish.CertFile{Type: of.Type.Name(), Key: of.Key(), StructHash: hexutil.Encode(h[:]),
			Fields: of.FieldsText(), Payload: of.Payload, Signer: r.w.Identities[i].Signer.Address().Hex(),
			Signature: hexutil.Encode(sig[:])})
		must(t, err)
		return b
	}
	outsider := 6
	urls := map[common.Address]string{}
	for i, body := range map[int][]byte{
		1: fileOf(1, f, f),        // honest
		2: fileOf(outsider, f, f), // not a member
		3: fileOf(3, f, facts[1]), // a signature over another fact
		4: []byte(strings.Repeat("a", 70<<10)),
		5: []byte("{not json"),
	} {
		urls[r.w.Identities[i].Signer.Address()] = peerAnswer(t, body)
	}
	n.urls = urls
	n.peers = publish.NewPeers(r.w.ChainID(), r.w.Bridge(), true)
	n.build()
	r.sign(burnItem(f), 0)
	n.collect()
	p := n.p.Pending()
	if len(p) != 1 || p[0].Targets[0].Signers != 2 || len(n.p.Alarms()) != 0 {
		t.Fatalf("%+v, alarms %v", p, n.p.Alarms())
	}
}

func TestThresholdCountedOnTargetCopy(t *testing.T) {
	r := newRig(t, 5, 1)
	w := r.w
	set := w.SignerSetFact(1, []int{0, 1, 2, 3, 5}, false)
	res, err := w.Token(0).Relay(ctx, w.Sign(set, 0, 1, 2))
	if err != nil {
		t.Fatal(describe(res, err))
	}
	view, err := cert.NewVaultView(uint64(w.NowMs()/3_600_000), cert.VaultValues{})
	must(t, err)
	toExchange := 0
	n := r.nodes[0]
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Exchange = exchangeHook{ten.Exchange, hooks{
			relay: func(context.Context, cert.Signed) (contracts.RelayResult, error) {
				toExchange++
				return contracts.RelayResult{Answer: "applied"}, nil
			},
			certDone: func(context.Context, cert.Type, string) (contracts.CertDone, error) {
				return contracts.CertDone{State: "none"}, nil
			}}}
		return ten
	}
	n.build()
	it := pipeline.Item{Fact: view, Targets: []cert.Target{cert.TargetToken, cert.TargetExchange}}
	r.sign(it, 0, 1, 5)
	n.collect()
	n.run()
	p := n.p.Pending()
	if toExchange != 0 || r.relays(cert.VaultView) != 1 || len(p) != 1 {
		t.Fatalf("exchange %d, relays %v, %+v", toExchange, w.Relays(cert.VaultView), p)
	}
	signers := map[cert.Target]int{}
	for _, x := range p[0].Targets {
		signers[x.Target] = x.Signers
	}
	if signers[cert.TargetExchange] != 2 || n.state(cert.VaultView, view.Key(), cert.TargetToken).State != store.RelayDone {
		t.Fatalf("%+v", p[0])
	}
}

func TestSubmitWaitsItsTurnThenOnce(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	// the relayer that is second in turn
	var members []cert.Member
	for _, id := range r.w.Identities {
		members = append(members, cert.Member{Signer: id.Signer.Address()})
	}
	n := r.nodes[slices.IndexFunc(members, func(m cert.Member) bool {
		return pipeline.Distance(members, m.Signer, cert.Burn, f.Key(), cert.TargetCustody, 0) == 1
	})]
	n.turn = 15 * time.Second
	var sent []cert.Signed
	n.hook = func(ten contracts.Ten) contracts.Ten {
		real := ten.Custody
		ten.Custody = custodyHook{real, hooks{relay: func(ctx context.Context, s cert.Signed) (contracts.RelayResult, error) {
			sent = append(sent, s)
			return real.Relay(ctx, s)
		}}}
		return ten
	}
	n.build()
	r.sign(burnItem(f), seq(5)...)
	n.collect()
	n.submit()
	r.w.Advance(n.turn - time.Millisecond)
	n.submit()
	if len(sent) != 0 {
		t.Fatal("sent before its turn")
	}
	r.w.Advance(time.Millisecond)
	n.submit()
	n.submit()
	r.w.Advance(time.Hour)
	n.submit()
	if len(sent) != 1 || len(sent[0].Sigs) != 3 {
		t.Fatalf("%d relays", len(sent))
	}
	digest := cert.Digest(r.w.ChainID(), f, r.w.Bridge(), r.w.VaultAddress())
	var prev common.Address
	for _, s := range sent[0].Sigs {
		a, err := eip712.Recover(digest, s)
		must(t, err)
		if strings.Compare(string(prev[:]), string(a[:])) >= 0 {
			t.Fatal("not sorted by signer")
		}
		prev = a
	}
	if _, ok := r.w.Record(0); !ok || len(n.p.Pending()) != 0 {
		t.Fatalf("not applied, %+v", n.p.Pending())
	}
}

func TestSubmitSkipsWhenCertDone(t *testing.T) {
	r := newRig(t, 5, 0)
	facts := r.burns(2)
	n := r.nodes[0]
	r.sign(burnItem(facts[0]), 0, 1, 2)
	n.collect()
	_, err := r.w.Custody(1).Relay(ctx, r.w.Sign(facts[0], 1, 2, 3))
	must(t, err)
	n.run()
	if r.relays(cert.Burn) != 1 || n.state(cert.Burn, "0", cert.TargetCustody).State != store.RelayDone {
		t.Fatalf("%+v", r.w.Relays(cert.Burn))
	}
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Custody = custodyHook{ten.Custody, hooks{certDone: func(context.Context, cert.Type, string) (contracts.CertDone, error) {
			return contracts.CertDone{State: "pending", UntilMs: 123}, nil
		}}}
		return ten
	}
	n.build()
	r.sign(burnItem(facts[1]), 0, 1, 2)
	n.collect()
	n.run()
	if r.relays(cert.Burn) != 1 || n.state(cert.Burn, "1", cert.TargetCustody).State != store.RelayDone {
		t.Fatalf("%+v", r.w.Relays(cert.Burn))
	}
}

// refusing makes every relay of n's Custody a refusal and counts them.
func refusing(n *node) *int {
	count := new(int)
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Custody = custodyHook{ten.Custody, hooks{relay: func(context.Context, cert.Signed) (contracts.RelayResult, error) {
			*count++
			return contracts.RelayResult{}, refused()
		}}}
		return ten
	}
	n.build()
	return count
}

func TestRefusedBacksOff(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	count := refusing(n)
	r.sign(burnItem(f), 0, 1, 2)
	n.collect()
	n.run()
	at := func(want int) {
		t.Helper()
		n.collect()
		n.submit()
		n.submit()
		if *count != want {
			t.Fatalf("%d relays, want %d", *count, want)
		}
	}
	at(1)
	if n.alarm("relay-refused:Burn") {
		t.Fatal("alarm at the first refusal")
	}
	r.w.Advance(8 * time.Minute)
	at(1)
	r.w.Advance(time.Minute)
	at(2)
	if !n.alarm("relay-refused:Burn") {
		t.Fatalf("alarms %v", n.p.Alarms())
	}
	r.w.Advance(59 * time.Minute)
	at(2)
	r.w.Advance(time.Minute)
	at(3)
	r.w.Advance(23 * time.Hour)
	at(3)
	r.w.Advance(time.Hour)
	n.submit()
	r.w.Advance(61 * time.Second) // the last in turn also waits a random part of a minute
	at(4)
	r.w.Advance(time.Hour)
	at(4)
	r.sign(burnItem(f), 3)
	at(5)
	at(5)
}

func TestRestartKeepsBackOff(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	count := refusing(n)
	r.sign(burnItem(f), 0, 1, 2)
	n.collect()
	n.run()
	n.open()
	must(t, n.p.Restore(ctx))
	n.collect()
	n.run()
	if *count != 1 {
		t.Fatalf("%d relays after a restart", *count)
	}
	r.w.Advance(10 * time.Minute)
	n.collect()
	n.run()
	if *count != 2 {
		t.Fatalf("%d relays after the back-off", *count)
	}
}

func TestRefusedThenAppliedByPeer(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	count := 0
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Custody = custodyHook{ten.Custody, hooks{relay: func(ctx context.Context, s cert.Signed) (contracts.RelayResult, error) {
			count++
			_, err := r.w.Custody(1).Relay(ctx, r.w.Sign(f, 1, 2, 3))
			must(t, err)
			return contracts.RelayResult{}, refused()
		}}}
		return ten
	}
	n.build()
	r.sign(burnItem(f), 0, 1, 2)
	n.collect()
	n.run()
	r.w.Advance(24 * time.Hour)
	n.run()
	if count != 1 || n.state(cert.Burn, "0", cert.TargetCustody).State != store.RelayDone || len(n.p.Alarms()) != 0 {
		t.Fatalf("%d relays, %v", count, n.p.Alarms())
	}
}

func decision(t *testing.T, id, seqNo uint64, kind uint8, key, value string, at int64, targets ...cert.Target) cert.Fact {
	t.Helper()
	f, err := cert.NewDecision(cert.DecisionValues{ProposalID: id, Kind: kind, Seq: seqNo, ExecutedAt: uint64(at),
		Targets: targets}, key, value)
	must(t, err)
	return f
}

func TestSupersededDecisionIsFinal(t *testing.T) {
	r := newRig(t, 5, 0)
	w := r.w
	n := r.nodes[0]
	d3 := decision(t, 3, 3, 1, "swapFee", "0.000100", w.NowMs(), cert.TargetToken, cert.TargetMint)
	d4 := decision(t, 4, 4, 1, "swapFee", "0.000200", w.NowMs(), cert.TargetToken, cert.TargetMint)
	count := 0
	n.hook = func(ten contracts.Ten) contracts.Ten {
		real := ten.Token
		ten.Token = tokenHook{real, hooks{relay: func(ctx context.Context, s cert.Signed) (contracts.RelayResult, error) {
			count++
			if s.Fact.Key() == "3" {
				_, err := w.Token(1).Relay(ctx, w.Sign(d4, 1, 2, 3))
				must(t, err)
			}
			return real.Relay(ctx, s)
		}}}
		return ten
	}
	n.build()
	for _, f := range []cert.Fact{d3, d4} {
		r.sign(pipeline.Item{Fact: f, Targets: []cert.Target{cert.TargetToken}}, 0, 1, 2)
	}
	n.collect()
	n.run()
	if rec := n.state(cert.Decision, "3", cert.TargetToken); rec.State != store.RelayFinal {
		t.Fatalf("%+v", rec)
	}
	before := count
	r.w.Advance(48 * time.Hour)
	n.run()
	if count != before || len(n.p.Alarms()) != 0 || len(n.p.Pending()) != 0 {
		t.Fatalf("%d relays, %v, %+v", count, n.p.Alarms(), n.p.Pending())
	}
}

// A decision past 14 days for a subject its target has not seen is dropped from the queue with an alarm, which stands
// after a restart and ends when the subject's next decision is signed.
func TestExpiredDecisionDropped(t *testing.T) {
	r := newRig(t, 5, 0)
	n := r.nodes[0]
	d := decision(t, 3, 3, 1, "swapFee", "0.000100", r.w.NowMs(), cert.TargetToken, cert.TargetMint)
	r.sign(pipeline.Item{Fact: d, Targets: []cert.Target{cert.TargetToken}}, 0, 1, 2)
	r.w.Advance(14 * 24 * time.Hour)
	n.collect()
	n.run()
	if r.relays(cert.Decision) != 0 || !n.alarm("decision-expired") || len(n.p.Pending()) != 0 {
		t.Fatalf("%d relays, %v, %+v", r.relays(cert.Decision), n.p.Alarms(), n.p.Pending())
	}
	n.open()
	must(t, n.p.Restore(ctx))
	if !n.alarm("decision-expired") || len(n.p.Pending()) != 0 {
		t.Fatalf("%v %+v", n.p.Alarms(), n.p.Pending())
	}
	again := decision(t, 4, 4, 1, "swapFee", "0.000100", r.w.NowMs(), cert.TargetToken, cert.TargetMint)
	r.sign(pipeline.Item{Fact: again, Targets: []cert.Target{cert.TargetToken}}, 0)
	if n.alarm("decision-expired") {
		t.Fatalf("%v", n.p.Alarms())
	}
}

// What Gov shows (Deps.Decisions) tells that a target has seen a subject this relayer never signed before.
func TestGovDecisionsShowTheSubjectSeen(t *testing.T) {
	r := newRig(t, 5, 0)
	w := r.w
	first := decision(t, 1, 1, 1, "swapFee", "0.000100", w.NowMs(), cert.TargetToken, cert.TargetMint)
	_, err := w.Token(1).Relay(ctx, w.Sign(first, 1, 2, 3))
	must(t, err)
	n := r.nodes[0]
	n.decisions = func(context.Context) ([]cert.Fact, error) { return []cert.Fact{first}, nil }
	n.build()
	d := decision(t, 2, 2, 1, "swapFee", "0.000090", w.NowMs(), cert.TargetToken, cert.TargetMint)
	r.sign(pipeline.Item{Fact: d, Targets: []cert.Target{cert.TargetToken}}, 0, 1, 2)
	w.Advance(15 * 24 * time.Hour)
	n.collect()
	n.run()
	if n.state(cert.Decision, "2", cert.TargetToken).State != store.RelayDone || n.alarm("decision-expired") {
		t.Fatalf("%+v %v %s", n.state(cert.Decision, "2", cert.TargetToken), n.p.Alarms(), w.LastRefusal())
	}
}

// A certificate whose remaining targets are not configured does not stay in the queue.
func TestUnconfiguredTargetsDropped(t *testing.T) {
	r := newRig(t, 5, 0)
	w := r.w
	node := w.Identities[2].NodeWallet
	status, err := cert.NewRelayerStatus(cert.StatusValues{Seq: 7, RelayerID: 2, NodeWallet: node, Status: 2,
		CsReturn: w.Identities[2].CsReturn})
	must(t, err)
	part, err := cert.NewVoteOutcome(1, 2, true, 3)
	must(t, err)
	n := r.nodes[0]
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Attest, ten.Registry = nil, nil
		return ten
	}
	n.build()
	r.sign(pipeline.Item{Fact: part, Targets: []cert.Target{cert.TargetRegistry}}, 0)
	if _, ok, _ := n.pub.GetCert(cert.VoteOutcome, part.Key()); !ok || len(n.p.Pending()) != 0 ||
		!n.alarm("unconfigured-target") {
		t.Fatalf("%+v %v", n.p.Pending(), n.p.Alarms())
	}
	it := pipeline.Item{Fact: status, Targets: []cert.Target{cert.TargetBonds, cert.TargetAttest}}
	r.sign(it, 0, 1, 2)
	n.collect()
	n.run()
	if len(n.p.Pending()) != 0 || !n.alarm("unconfigured-target") ||
		n.state(cert.RelayerStatus, status.Key(), cert.TargetBonds).State != store.RelayDone {
		t.Fatalf("%+v %v", n.p.Pending(), n.p.Alarms())
	}
	n.hook = nil
	n.open()
	must(t, n.p.Restore(ctx))
	if len(n.p.Pending()) != 2 || n.alarm("unconfigured-target") {
		t.Fatalf("%+v %v", n.p.Pending(), n.p.Alarms())
	}
}

func TestDoneAnswerIsFinal(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	count := 0
	hook := func(ten contracts.Ten) contracts.Ten {
		ten.Custody = custodyHook{ten.Custody, hooks{relay: func(context.Context, cert.Signed) (contracts.RelayResult, error) {
			count++
			return contracts.RelayResult{Answer: "done", Detail: "decision seq not newer"}, nil
		}}}
		return ten
	}
	n.hook = hook
	n.build()
	r.sign(burnItem(f), 0, 1, 2)
	n.collect()
	n.run()
	if rec := n.state(cert.Burn, "0", cert.TargetCustody); rec.State != store.RelayFinal || rec.Answer != "done" ||
		len(n.p.Alarms()) != 0 || len(n.p.Pending()) != 0 {
		t.Fatalf("%+v %v", rec, n.p.Alarms())
	}
	n.open()
	must(t, n.p.Restore(ctx))
	r.sign(burnItem(f), 0)
	k, err := n.p.Resend(ctx, "burns", []string{"0"})
	must(t, err)
	k2, err := n.p.Resend(ctx, "burns", nil)
	must(t, err)
	n.collect()
	n.run()
	if count != 1 || k != 0 || k2 != 0 || len(n.p.Pending()) != 0 {
		t.Fatalf("%d relays, resent %d %d, %+v", count, k, k2, n.p.Pending())
	}
}

func TestBondDecisionWaitsForBar(t *testing.T) {
	r := newRig(t, 7, 0)
	w := r.w
	// member 6 is slashed and leaves the copy of Bonds, its bond still at stake
	fc, err := cert.NewFalseClaim(0, w.Identities[6].Signer.Address(), 999, [32]byte{1}, user(9), uint64(w.NowMs()))
	must(t, err)
	_, err = w.Bonds(0).Relay(ctx, w.Sign(fc, seq(4)...))
	must(t, err)
	must(t, w.Bonds(6).Appeal(ctx, 0, [32]byte{7}))
	_, err = w.Bonds(0).Relay(ctx, w.Sign(w.SignerSetFact(1, seq(6), false), seq(4)...))
	must(t, err)
	d := decision(t, 1, 1, 8, "", "90000.000000", w.NowMs(), cert.TargetBonds)
	it := pipeline.Item{Fact: d, Targets: []cert.Target{cert.TargetBonds}}
	n := r.nodes[0]
	r.sign(it, seq(4)...)
	n.collect()
	n.run()
	sent := func(want int) {
		t.Helper()
		n.collect()
		n.submit()
		if r.relays(cert.Decision) != want {
			t.Fatalf("relays %+v, want %d", w.Relays(cert.Decision), want)
		}
	}
	sent(1)
	if w.LastRefusal() == "" || !strings.HasPrefix(w.LastRefusal(), "signature") {
		t.Fatal(w.LastRefusal())
	}
	w.Advance(time.Hour)
	sent(1)
	w.Advance(22 * time.Hour)
	sent(1)
	w.Advance(time.Hour)
	sent(2)
	w.Advance(time.Hour)
	sent(2)
	r.sign(it, 4)
	sent(3)
	if rec := n.state(cert.Decision, "1", cert.TargetBonds); rec.State != store.RelayDone {
		t.Fatalf("%+v %s", rec, w.LastRefusal())
	}
}

func TestSignerSetSubmittedAtMajority(t *testing.T) {
	r := newRig(t, 14, 0)
	set := r.w.SignerSetFact(1, seq(14), false)
	it := pipeline.Item{Fact: set, Targets: []cert.Target{cert.TargetToken}}
	n := r.nodes[0]
	r.sign(it, seq(7)...)
	n.collect()
	n.run()
	if r.relays(cert.SignerSet) != 0 {
		t.Fatal("seven of fourteen sent")
	}
	r.sign(it, 7)
	n.collect()
	n.run()
	if r.relays(cert.SignerSet) != 1 || r.w.CopyNonce(cert.TargetToken) != 1 {
		t.Fatalf("%+v %s", r.w.Relays(cert.SignerSet), r.w.LastRefusal())
	}
}

func TestSubmitAfterUnknownOutcomeChecksCertDone(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	r.sign(burnItem(f), 0, 1, 2)
	n.collect()
	r.w.OutcomeUnknown(0, 1)
	n.submit()
	if n.state(cert.Burn, "0", cert.TargetCustody).State != store.RelaySent {
		t.Fatalf("%+v", n.state(cert.Burn, "0", cert.TargetCustody))
	}
	n.run()
	r.w.Advance(24 * time.Hour)
	n.run()
	if r.relays(cert.Burn) != 1 || n.state(cert.Burn, "0", cert.TargetCustody).State != store.RelayDone {
		t.Fatalf("%+v", r.w.Relays(cert.Burn))
	}
}

// A relay of unknown outcome that did not land is sent again, but only after the back-off.
func TestUnknownOutcomeNotLandedWaits(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	count := 0
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Custody = custodyHook{ten.Custody, hooks{relay: func(context.Context, cert.Signed) (contracts.RelayResult, error) {
			count++
			return contracts.RelayResult{}, credits.ErrOutcomeUnknown
		}}}
		return ten
	}
	n.build()
	r.sign(burnItem(f), 0, 1, 2)
	n.collect()
	n.run()
	r.w.Advance(8 * time.Minute)
	n.submit()
	if count != 1 {
		t.Fatalf("%d relays", count)
	}
	r.w.Advance(time.Minute)
	n.submit()
	if count != 2 || n.alarm("relay-refused:Burn") {
		t.Fatalf("%d relays %v", count, n.p.Alarms())
	}
}

func TestOrderSetsThenStrictThenRest(t *testing.T) {
	r := newRig(t, 5, 0)
	burn := func(id uint64) cert.Fact {
		f, err := cert.NewBurn(id, 0, user(1), common.HexToAddress("0x22"), usd, [32]byte{}, common.Address{})
		if err != nil {
			f, err = cert.NewBurn(id, 0, user(1), common.HexToAddress("0x22"), usd, user(2), common.HexToAddress("0x33"))
		}
		must(t, err)
		return f
	}
	status := func(s uint64) cert.Fact {
		f, err := cert.NewRelayerStatus(cert.StatusValues{Seq: s, RelayerID: 1, NodeWallet: user(3), Status: 2,
			CsReturn: user(4)})
		must(t, err)
		return f
	}
	mint, err := cert.NewMint(9, user(1), 100*usd, 100_000, [32]byte{5})
	must(t, err)
	debits, err := cert.NewExchangeDebits(10, 10, []cert.Debit{{ID: 10, CreditID: 1, Kind: 0, Wallet: user(1), Amount: usd}})
	must(t, err)
	items := []pipeline.Item{
		{Fact: mint}, {Fact: status(8)}, {Fact: burn(4), Strict: true},
		{Fact: r.w.SignerSetFact(2, seq(5), false)}, {Fact: status(7)}, {Fact: burn(3), Strict: true},
		{Fact: debits, Strict: true},
	}
	var got []string
	for _, it := range pipeline.Order(items) {
		got = append(got, it.Fact.Type.Name()+" "+it.Fact.Key())
	}
	node3 := status(7).Key()[:strings.Index(status(7).Key(), ":")]
	want := []string{"SignerSet 2", "Burn 3", "Burn 4", "ExchangeDebits 10", "RelayerStatus " + node3 + ":7",
		"RelayerStatus " + node3 + ":8", "Mint 9"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%v", got)
	}
}

func TestPostAfterTwoMinutesUnreachable(t *testing.T) {
	r := newRig(t, 5, 0)
	facts := r.burns(2)
	n := r.nodes[0]
	r.cut[[2]int{0, 1}] = true
	for _, f := range facts {
		r.sign(burnItem(f), 0)
	}
	step := func(want int) {
		t.Helper()
		n.collect()
		must(t, n.p.PostStep(ctx))
		if r.posts() != want {
			t.Fatalf("%d posts, want %d", r.posts(), want)
		}
	}
	step(0)
	r.w.Advance(119 * time.Second)
	step(0)
	r.w.Advance(time.Second)
	step(2)
	step(2)
	r.w.Advance(time.Hour)
	step(2)
	n.open()
	must(t, n.p.Restore(ctx))
	step(2)
	r.w.Advance(time.Hour)
	step(2)
}

func TestPostedSignaturesComplete(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	for _, j := range []int{1, 2} {
		r.cut[[2]int{0, j}], r.cut[[2]int{j, 0}] = true, true
	}
	r.sign(burnItem(f), 0, 1, 2)
	for range 2 {
		for _, i := range []int{1, 2} {
			r.nodes[i].collect()
			must(t, r.nodes[i].p.PostStep(ctx))
		}
		r.nodes[0].collect()
		r.w.Advance(2 * time.Minute)
	}
	r.nodes[0].collect()
	r.nodes[0].run()
	if _, ok := r.w.Record(0); !ok {
		t.Fatalf("not submitted: %+v, %d posts", r.nodes[0].p.Pending(), r.posts())
	}
}

// A posted signature that arrives before this relayer signed the fact is used once it signs.
func TestPostBeforeSigning(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	for _, i := range []int{1, 2} {
		sig := r.w.Sign(f, i).Sigs[0]
		r.post(i, cert.Burn, "0", sig)
	}
	n.collect()
	for _, j := range []int{1, 2, 3, 4} {
		r.cut[[2]int{0, j}] = true
	}
	r.sign(burnItem(f), 0)
	n.collect()
	if p := n.p.Pending(); p[0].Targets[0].Signers != 3 {
		t.Fatalf("%+v", p)
	}
}

func TestSlowPeerDoesNotStallCollect(t *testing.T) {
	r := newRig(t, 5, 0)
	facts := r.burns(3)
	n := r.nodes[0]
	n.peers = slowPeers{n.peers, url(4)}
	n.build()
	n.p.SetPeerBudget(200 * time.Millisecond)
	for _, f := range facts {
		r.sign(burnItem(f), 0, 1, 2)
	}
	start := time.Now()
	n.collect()
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("collect took %v", d)
	}
	for _, p := range n.p.Pending() {
		if p.Targets[0].Signers != 3 {
			t.Fatalf("%+v", p)
		}
	}
}

type slowPeers struct {
	publish.PeerFetcher
	slow string
}

func (s slowPeers) Cert(ctx context.Context, base string, t cert.Type, key string) (publish.CertFile, error) {
	if base == s.slow {
		<-ctx.Done()
		return publish.CertFile{}, publish.ErrPeer
	}
	return s.PeerFetcher.Cert(ctx, base, t, key)
}

func TestQueueFullSignsNothing(t *testing.T) {
	r := newRig(t, 5, 0)
	facts := r.burns(3)
	n := r.nodes[0]
	n.p.SetQueueLimit(2)
	r.sign(burnItem(facts[0]), 0)
	r.sign(burnItem(facts[1]), 0)
	if err := n.p.Sign(ctx, burnItem(facts[2])); !errors.Is(err, pipeline.ErrQueueFull) {
		t.Fatal(err)
	}
	if recs, _ := n.st.CertsSince(0); len(recs) != 2 || n.signer.n != 2 {
		t.Fatalf("%d records", len(recs))
	}
	r.sign(burnItem(facts[0]), 0)
}

func TestRelayFeesRecorded(t *testing.T) {
	r := newRig(t, 5, 0)
	facts := r.burns(3)
	n := r.nodes[0]
	for _, f := range facts {
		r.sign(burnItem(f), 0, 1, 2)
	}
	n.collect()
	before := r.w.RelayFees(0) // the mint and the order of the set-up
	n.run()
	sum, err := n.st.FeesSince(0)
	must(t, err)
	if r.relays(cert.Burn) != 3 || sum == 0 || sum != r.w.RelayFees(0)-before {
		t.Fatalf("%d relays, fees %d, sim %d", r.relays(cert.Burn), sum, r.w.RelayFees(0)-before)
	}
}

func channel(t *testing.T, c contracts.Common, name string) contracts.ChannelEnd {
	t.Helper()
	ends, err := c.Channels(ctx)
	must(t, err)
	for _, e := range ends {
		if e.Channel == name {
			return e
		}
	}
	t.Fatal("no channel " + name)
	return contracts.ChannelEnd{}
}

func TestResendMissingKeysReusesStoredFacts(t *testing.T) {
	r := newRig(t, 5, 0)
	w := r.w
	facts := r.burns(7)
	for _, f := range facts[:3] {
		_, err := w.Custody(1).Relay(ctx, w.Sign(f, 1, 2, 3))
		must(t, err)
	}
	n := r.nodes[0]
	for _, f := range facts[3:] {
		r.sign(burnItem(f), 0, 1, 2)
	}
	n.collect()
	w.DropRelay("burns", "5")
	// a turn begins when Custody can take the id (spec 7.10): each id after the one before it
	for i := 0; i < 12 && n.state(cert.Burn, "5", cert.TargetCustody).State != store.RelayDone; i++ {
		if i > 0 {
			w.Advance(61 * time.Second)
		}
		n.submit()
	}
	if _, ok := w.Record(5); ok {
		t.Fatal("5 not dropped")
	}
	before, signed := n.signer.n, map[string][32]byte{}
	recs, err := n.st.CertsSince(0)
	must(t, err)
	for _, x := range recs {
		signed[x.Key] = x.Hash
	}
	k, err := n.p.Resend(ctx, "burns", nil)
	must(t, err)
	if k != 1 {
		t.Fatalf("resent %d", k)
	}
	n.collect()
	n.run()
	n.run()
	recs, err = n.st.CertsSince(0)
	must(t, err)
	for _, x := range recs {
		if signed[x.Key] != x.Hash {
			t.Fatal("another fact")
		}
	}
	src, dst := channel(t, w.Token(0), "burns"), channel(t, w.Custody(0), "burns")
	if _, ok := w.Record(6); !ok || n.signer.n != before || src.Counter != dst.Counter || src.Acc != dst.Acc {
		t.Fatalf("record %v, signatures %d/%d, %d/%d %s", ok, n.signer.n, before, src.Counter, dst.Counter, w.LastRefusal())
	}
}

func TestResendOrderIrrelevant(t *testing.T) {
	r := newRig(t, 5, 0)
	w := r.w
	node := w.Identities[2].NodeWallet
	status := func(s uint64) cert.Fact {
		f, err := cert.NewRelayerStatus(cert.StatusValues{Seq: s, RelayerID: 2, NodeWallet: node, Status: 2,
			CsReturn: w.Identities[2].CsReturn})
		must(t, err)
		return f
	}
	start := channel(t, w.Bonds(0), "statuses") // the statuses of set 0 are there
	f7, f9 := status(7), status(9)
	n := r.atOnce(f7, f9, cert.TargetBonds) // both are sent in the first step
	for _, f := range []cert.Fact{f7, f9} {
		r.sign(pipeline.Item{Fact: f, Targets: []cert.Target{cert.TargetBonds}}, 0, 1, 2)
		w.DropRelay("statuses", f.Key())
	}
	n.collect()
	n.submit()
	r.w.Advance(61 * time.Second)
	if channel(t, w.Bonds(0), "statuses") != start {
		t.Fatal("not dropped")
	}
	// both before the next step, which would find them gone at depth and send them again by itself
	for _, f := range []cert.Fact{f9, f7} {
		k, err := n.p.Resend(ctx, "statuses", []string{f.Key()})
		must(t, err)
		if k != 1 {
			t.Fatalf("resent %d", k)
		}
	}
	n.collect()
	n.run()
	acc := start.Acc
	for _, f := range []cert.Fact{f7, f9} {
		h := f.StructHash(w.Bridge())
		term := crypto.Keccak256(crypto.Keccak256([]byte("statuses")), crypto.Keccak256([]byte(f.Key())), h[:])
		carry := 0
		for i := 31; i >= 0; i-- {
			carry += int(acc[i]) + int(term[i])
			acc[i] = byte(carry)
			carry >>= 8
		}
		cd, err := w.Bonds(0).CertDone(ctx, cert.RelayerStatus, f.Key())
		must(t, err)
		if cd.State == "none" {
			t.Fatalf("%s not received", f.Key())
		}
	}
	if e := channel(t, w.Bonds(0), "statuses"); e.Counter != start.Counter+2 || e.Acc != acc {
		t.Fatalf("%+v", e)
	}
}

// waitingPayout is a rig whose Exchange holds a Payout that a peer relayed and whose entry waits; slots is what
// getBounds answers. Every relay of the relayers 0 and 1 is counted and pays the entry.
func waitingPayout(t *testing.T, slots func() (uint64, uint64, error)) (*rig, cert.Fact, *int) {
	t.Helper()
	r := newRig(t, 5, 0)
	f, err := cert.NewPayout(1, 0, []cert.Share{{Wallet: user(1), Ppb: 1000}})
	must(t, err)
	state, count := "pending", new(int)
	for _, n := range r.nodes[:2] {
		n.hook = func(ten contracts.Ten) contracts.Ten {
			ten.Exchange = exchangeHook{ten.Exchange, hooks{
				relay: func(context.Context, cert.Signed) (contracts.RelayResult, error) {
					*count++
					state = "applied"
					return contracts.RelayResult{Answer: "applied"}, nil
				},
				certDone: func(context.Context, cert.Type, string) (contracts.CertDone, error) {
					return contracts.CertDone{State: state}, nil
				},
				slots: slots}}
			return ten
		}
		n.build()
	}
	it := pipeline.Item{Fact: f, Targets: []cert.Target{cert.TargetExchange}}
	r.sign(it, 0, 1, 2)
	r.nodes[0].collect()
	r.nodes[1].collect()
	return r, f, count
}

func TestWaitingPayoutNeedsAFreeSlot(t *testing.T) {
	used := uint64(1024)
	r, f, count := waitingPayout(t, func() (uint64, uint64, error) { return used, 1024, nil })
	n := r.nodes[0]
	for range 3 {
		r.w.Advance(25 * time.Hour)
		n.run()
	}
	if *count != 0 || len(n.p.Pending()) != 1 || len(n.p.Alarms()) != 0 {
		t.Fatalf("%d relays with no free slot", *count)
	}
	used = 1023
	n.submit()
	r.nodes[1].submit()
	r.w.Advance(61 * time.Second)
	n.submit()
	r.nodes[1].submit() // a fresh getCertDone: the other relayer paid
	if *count != 1 || n.state(cert.Payout, f.Key(), cert.TargetExchange).State != store.RelayDone ||
		r.nodes[1].state(cert.Payout, f.Key(), cert.TargetExchange).State != store.RelayDone {
		t.Fatalf("%d relays", *count)
	}
}

func TestWaitingPayoutHourlyWithoutBounds(t *testing.T) {
	r, _, count := waitingPayout(t, func() (uint64, uint64, error) { return 0, 0, credits.ErrGetterFailed })
	n := r.nodes[0]
	n.run()
	r.w.Advance(57 * time.Minute)
	n.run()
	if *count != 0 {
		t.Fatal("sent before an hour")
	}
	r.w.Advance(time.Minute)
	n.run()
	if *count != 1 {
		t.Fatalf("%d relays", *count)
	}
}

func TestMintOrderHeldWhileTokenPaused(t *testing.T) {
	r := newRig(t, 5, 0)
	w := r.w
	id := w.Deposit(user(1), 100*usd, 0)
	s := w.Sign(w.MintFact(id), 0, 1, 2)
	must(t, w.Mint(0).Mint(ctx, s.Fact, s.Sigs))
	o, ok, err := w.Mint(0).Order(ctx, id)
	must(t, err)
	if !ok {
		t.Fatal("no order")
	}
	must(t, w.Token(1).PauseCall(ctx, "test"))
	n := r.nodes[0]
	r.sign(pipeline.Item{Fact: o.Fact(), Targets: []cert.Target{cert.TargetToken}}, 0, 1, 2)
	n.collect()
	n.run()
	if r.relays(cert.MintOrder) != 0 {
		t.Fatalf("%+v", w.Relays(cert.MintOrder))
	}
}

// A full queue refuses a new certificate, not one already settled that a caller signs again.
func TestSettledSignedAgainWhenFull(t *testing.T) {
	r := newRig(t, 5, 0)
	facts := r.burns(2)
	n := r.nodes[0]
	r.sign(burnItem(facts[0]), 0, 1, 2)
	n.collect()
	n.run()
	n.p.SetQueueLimit(1)
	r.sign(burnItem(facts[1]), 0)
	r.sign(burnItem(facts[0]), 0)
	n.open()
	n.p.SetQueueLimit(1)
	must(t, n.p.Restore(ctx))
	if p := n.p.Pending(); len(p) != 1 || p[0].Key != "1" {
		t.Fatalf("%+v", p)
	}
}

// The fee of a refused relay is recorded even when getCertDone cannot be read afterwards.
func TestRefusedFeeRecorded(t *testing.T) {
	r := newRig(t, 5, 0)
	facts := r.burns(2)
	n := r.nodes[0]
	broken := false
	n.hook = func(ten contracts.Ten) contracts.Ten {
		real := ten.Custody
		ten.Custody = custodyHook{real, hooks{
			relay: func(ctx context.Context, s cert.Signed) (contracts.RelayResult, error) {
				// a Burn the sim refuses (out of order), so that it is paid
				broken = true
				return real.Relay(ctx, r.w.Sign(facts[1], 1, 2, 3))
			},
			certDone: func(ctx context.Context, ty cert.Type, key string) (contracts.CertDone, error) {
				if broken {
					return contracts.CertDone{}, credits.ErrGetterFailed
				}
				return real.CertDone(ctx, ty, key)
			}}}
		return ten
	}
	n.build()
	r.sign(burnItem(facts[0]), 0, 1, 2)
	n.collect()
	before := r.w.RelayFees(0)
	if err := n.p.SubmitStep(ctx); !errors.Is(err, credits.ErrGetterFailed) {
		t.Fatal(err)
	}
	sum, err := n.st.FeesSince(0)
	must(t, err)
	if sum == 0 || sum != r.w.RelayFees(0)-before {
		t.Fatalf("fees %d, sim %d", sum, r.w.RelayFees(0)-before)
	}
}

// Before its genesis a contract holds no copy: the members are set 0, which Genesis carries.
func TestGenesisCountedOnSetZero(t *testing.T) {
	r := newRig(t, 5, 0)
	r.w = sim.NewWorld(sim.Options{Relayers: 5, Founders: 5, NoGenesis: true})
	for _, n := range r.nodes {
		n.st = nil
		n.dir = t.TempDir()
		n.open()
	}
	n := r.nodes[0]
	it := pipeline.Item{Fact: r.w.GenesisFact(), Targets: []cert.Target{cert.TargetToken}}
	r.sign(it, 0, 1)
	n.collect()
	n.run()
	if r.relays(cert.Genesis) != 0 {
		t.Fatal("two of five")
	}
	r.sign(it, 2)
	n.collect()
	n.run()
	if _, ok, _ := r.w.Token(0).Genesis(ctx); !ok {
		t.Fatalf("%+v %s", r.w.Relays(cert.Genesis), r.w.LastRefusal())
	}
}

// A Mint queued when Mint goes into mismatch waits: it would be refused and paid for.
func TestMintHeldWhileMismatch(t *testing.T) {
	r := newRig(t, 3, 0)
	r.burns(0) // deposit 0, minted and credited
	id := r.w.Deposit(user(1), 10*usd, 0)
	it := pipeline.Item{Fact: r.w.MintFact(id)}
	r.sign(it, 0, 1)
	r.w.ForceMintConflict(0)
	r.nodes[0].collect()
	before := r.relays(cert.Mint)
	r.nodes[0].run()
	if got := r.relays(cert.Mint); got != before {
		t.Fatalf("sent during a mismatch: %d calls", got-before)
	}
}

// The alarm of a missed epoch ends when a later epoch's certificate of its type is applied, or after one more epoch,
// and does not hide the next.
func TestMissedEpochAlarmEnds(t *testing.T) {
	const epoch = 7 * 24 * time.Hour
	for name, later := range map[string]bool{"a later one applied": true, "one more epoch": false} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, 3, 0)
			n := r.nodes[0]
			node := r.w.Identities[0].NodeWallet
			sign := func(ep uint64, notBefore int64) {
				f, err := cert.NewPayees(ep, node, nil)
				must(t, err)
				r.sign(pipeline.Item{Fact: f, NotBefore: notBefore}, 0, 1, 2)
				n.collect()
				n.run()
			}
			r.w.Advance(3 * epoch)
			sign(0, r.w.NowMs()-epoch.Milliseconds()-1)
			if !n.alarm(pipeline.AlarmEpochExpired) {
				t.Fatalf("%v", n.p.Alarms())
			}
			if later {
				sign(2, r.w.NowMs()-time.Minute.Milliseconds())
			} else {
				r.w.Advance(epoch)
			}
			if n.alarm(pipeline.AlarmEpochExpired) {
				t.Fatalf("%v", n.p.Alarms())
			}
			sign(1, r.w.NowMs()-epoch.Milliseconds()-1)
			if !n.alarm(pipeline.AlarmEpochExpired) {
				t.Fatalf("the next miss is hidden: %v", n.p.Alarms())
			}
		})
	}
}

// atOnce is a relayer that is not among the last in turn of either certificate, so that it waits no random part.
func (r *rig) atOnce(a, b cert.Fact, target cert.Target) *node {
	r.t.Helper()
	var members []cert.Member
	for _, id := range r.w.Identities {
		members = append(members, cert.Member{Signer: id.Signer.Address()})
	}
	for i, m := range members {
		if pipeline.Distance(members, m.Signer, a.Type, a.Key(), target, 0) < 4 &&
			pipeline.Distance(members, m.Signer, b.Type, b.Key(), target, 0) < 4 {
			return r.nodes[i]
		}
	}
	r.t.Fatal("no relayer is early for both")
	return nil
}

// A Decision record the start could not read is not forgotten: what asks for the Decisions reads them again, and says
// so, instead of going on without it.
func TestRestoreDoesNotPassADecisionItCannotRead(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	f := decision(t, 1, 1, 9, "block", "1", 1, cert.TargetToken, cert.TargetRegistry, cert.TargetAttest, cert.TargetTally,
		cert.TargetBonds, cert.TargetMint, cert.TargetRewards)
	must(t, n.st.RecordFact(store.CertRecord{Type: f.Type, Key: f.Key(), Hash: [32]byte{1}, Fields: f.FieldsText(),
		Payload: f.Payload, AtMs: 1}))
	if err := n.p.Restore(ctx); err == nil {
		t.Fatal("the record is taken")
	}
	if got, err := n.p.Decisions(ctx); err == nil {
		t.Fatalf("answered without it: %v", got)
	}
}
