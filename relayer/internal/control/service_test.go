package control_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/signer/core/apitypes"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// typedDigest is what a wallet signs of eth_signTypedData_v4, by go-ethereum's own reading of the typed data.
func typedDigest(t testing.TB, data []byte) [32]byte {
	t.Helper()
	var td apitypes.TypedData
	must(t, json.Unmarshal(data, &td))
	hash, _, err := apitypes.TypedDataAndHash(td)
	must(t, err)
	return [32]byte(hash)
}

func user(i int) [32]byte { return [32]byte(crypto.Keccak256([]byte("user" + strconv.Itoa(i)))) }

func allOps(t *testing.T, g *rig) []control.Op {
	ev := json.RawMessage(`{"why":"test"}`)
	a := "0x1111111111111111111111111111111111111111"
	ret := user(9)
	key := filepath.Join(g.Nodes[0].keys, "next.key")
	_, err := keys.GenerateECKey(key)
	must(t, err)
	return []control.Op{
		{Kind: "pause", Contract: "all", Evidence: ev}, {Kind: "unpause", Contract: "all"},
		{Kind: "vote-application", ID: 1, Yes: true}, {Kind: "vote-proposal", ID: 1, Yes: true},
		{Kind: "propose", ProposalKind: "block"}, {Kind: "execute", ID: 1},
		{Kind: "attach-reserve-list", ID: 1, Payload: "x"}, {Kind: "deliver-cs"}, {Kind: "leave"},
		{Kind: "withdraw-bond"}, {Kind: "withdraw-bond-deposit"}, {Kind: "release-excess-bond"}, {Kind: "lock-bond"},
		{Kind: "set-return", CsReturn: base58.Encode(ret[:])}, {Kind: "rotate-signer", NewSignerKeyFile: key},
		{Kind: "set-signature-url", URL: "https://new.example/sig"}, {Kind: "cancel-application"},
		{Kind: "appeal", ID: 1, Value: "0x" + strings.Repeat("11", 32)}, {Kind: "return-slash", ID: 1},
		{Kind: "sign-whitelist", Members: []string{a}}, {Kind: "sign-founder-removal", Members: []string{a}},
		{Kind: "sign-founder-removal-cancel", Members: []string{a}}, {Kind: "resend", Channel: "burns"},
		{Kind: "why", ProposalKind: "Burn", Key: "0", Value: "Custody"},
		{Kind: "prove-false-claim", Payload: "{}", Members: []string{"0x00"}},
	}
}

func TestPrepareDoesNotSend(t *testing.T) {
	t.Parallel()
	g := three(t)
	ops := allOps(t, g)
	before := g.sent(t)
	for _, op := range ops {
		p, err := g.S.Prepare(ctx, op)
		if err == nil && (p.ID == "" || p.ExpiresAtMs == 0 || p.Summary == "") {
			t.Errorf("%s: %+v", op.Kind, p)
		}
		if got := g.sent(t); got != before {
			t.Fatalf("%s: prepare sent something (%d, %d)", op.Kind, before, got)
		}
		for _, kind := range []string{"whitelist", "founderremoval", "founderremovalcancel", "unpause"} {
			if _, ok, _ := g.Nodes[0].pub.GetUpdate(kind, 1); ok {
				t.Fatalf("%s: prepare published a %s", op.Kind, kind)
			}
		}
	}
	if _, err := g.S.Prepare(ctx, control.Op{Kind: "nonsense"}); err == nil {
		t.Fatal("an unknown op")
	}
}

func TestPlanExpires(t *testing.T) {
	t.Parallel()
	g := three(t)
	p := g.prepare(t, control.Op{Kind: "set-signature-url", URL: "https://new.example/sig"})
	if want := g.W.NowMs(); p.ExpiresAtMs < want+9*60_000 || p.ExpiresAtMs > want+11*60_000 {
		t.Fatal(p.ExpiresAtMs, want)
	}
	g.jump(t, 10*time.Minute+time.Second)
	before := g.sent(t)
	if _, err := g.S.Execute(ctx, p.ID, nil); err == nil || !strings.Contains(err.Error(), "expired") || g.sent(t) != before {
		t.Fatal(err)
	}
	if _, err := g.S.Execute(ctx, "nothing", nil); err == nil {
		t.Fatal("an unknown plan")
	}
}

func TestPlanRunsOnce(t *testing.T) {
	t.Parallel()
	g := three(t)
	// an appeal is built on no state: only the plan itself can keep it from running again
	p := g.prepare(t, control.Op{Kind: "appeal", ID: 5, Value: "0x" + strings.Repeat("22", 32)})
	r, err := g.S.Execute(ctx, p.ID, nil)
	must(t, err)
	if len(r.Sent) != 1 {
		t.Fatalf("%+v", r)
	}
	_, err = g.S.Execute(ctx, p.ID, nil)
	if err == nil || !strings.Contains(err.Error(), "no such plan") {
		t.Fatal("a plan ran twice:", err)
	}
}

func setReturn(t *testing.T, g *rig, to [32]byte) control.Plan {
	return g.prepare(t, control.Op{Kind: "set-return", CsReturn: base58.Encode(to[:])})
}

func TestPlanStaleAfterStateChange(t *testing.T) {
	t.Parallel()
	g := three(t)
	a, b := setReturn(t, g, user(1)), setReturn(t, g, user(2))
	_, err := g.S.Execute(ctx, b.ID, g.wallet(t, b, 0))
	must(t, err)
	before := g.sent(t)
	_, err = g.S.Execute(ctx, a.ID, g.wallet(t, a, 0))
	if err == nil || !strings.Contains(err.Error(), "changed") || g.sent(t) != before {
		t.Fatal(err)
	}
}

func TestSetReturnSendsBondsThenRegistry(t *testing.T) {
	t.Parallel()
	g := three(t)
	p := setReturn(t, g, user(1))
	wants(t, p, "Bonds.bindUpdate", "Registry.setRelayerReturn")
	r, err := g.S.Execute(ctx, p.ID, g.wallet(t, p, 0))
	must(t, err)
	if r.Refusal != nil || len(r.Sent) != 2 || r.Sent[0].Contract != "Bonds" || r.Sent[1].Contract != "Registry" {
		t.Fatalf("%+v", r)
	}
	id := g.W.Identities[0]
	rec, err := g.W.Registry(0).Relayer(ctx, id.RelayerID)
	must(t, err)
	bond, _, err := g.W.Bonds(0).Bond(ctx, id.NodeWallet)
	must(t, err)
	if rec.CsReturn != user(1) || bond.CsReturn != user(1) {
		t.Fatalf("%x %x", rec.CsReturn, bond.CsReturn)
	}
}

func TestLeaveTypedDataMatchesVector(t *testing.T) {
	t.Parallel()
	g := three(t)
	publishGenesis(t, g)
	p := g.prepare(t, control.Op{Kind: "leave"})
	id := g.W.Identities[0]
	rec, err := g.W.Registry(0).Relayer(ctx, id.RelayerID)
	must(t, err)
	chain := new(big.Int).SetUint64(g.W.ChainID())
	// the rule of testvectors/bind.json: the Bind domain, and the message of the struct
	want := eip712.Digest(eip712.BindDomain(chain), eip712.Leave{NodeWallet: id.NodeWallet, ChainID: chain,
		CreditsContract: g.W.Bridge(), Nonce: rec.BindNonce})
	if typedDigest(t, p.TypedData) != want {
		t.Fatal("the typed data is not the Leave message:", string(p.TypedData))
	}
	wants(t, p, "Bonds.leaveBond", "Registry.leave")
}

func TestLeaveWrongSignerRefused(t *testing.T) {
	t.Parallel()
	g := three(t)
	publishGenesis(t, g)
	p := g.prepare(t, control.Op{Kind: "leave"})
	sig, err := g.W.Identities[1].Wallet.SignDigest(typedDigest(t, p.TypedData))
	must(t, err)
	before := g.sent(t)
	if _, err := g.S.Execute(ctx, p.ID, sig[:]); err == nil || !strings.Contains(err.Error(), "not the signature") ||
		g.sent(t) != before {
		t.Fatal(err)
	}
	p = g.prepare(t, control.Op{Kind: "leave"})
	if _, err := g.S.Execute(ctx, p.ID, nil); err == nil || g.sent(t) != before {
		t.Fatal("leave without a signature:", err)
	}
}

func TestLeaveWithSignatureLeaves(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Relayers: 4, Founders: 4}, 4)
	g.run(t, 2)
	publishGenesis(t, g)
	p := g.prepare(t, control.Op{Kind: "leave"})
	r, err := g.S.Execute(ctx, p.ID, g.wallet(t, p, 0))
	must(t, err)
	rec, err := g.W.Registry(0).Relayer(ctx, g.W.Identities[0].RelayerID)
	must(t, err)
	if r.Refusal != nil || len(r.Sent) != 2 || rec.Status != contracts.RelayerExiting {
		t.Fatalf("%+v %d", r, rec.Status)
	}
	g.run(t, 2)
	st, err := g.S.Status(ctx)
	must(t, err)
	if st.Relayer.Status != "Exiting" || st.Bond == nil || st.Bond.Clear == "" || st.Bond.ClearWhy == "" {
		t.Fatalf("%+v", st.Bond)
	}
	// the BondClear step runs less often than a cycle
	g.jump(t, time.Hour+time.Minute)
	g.run(t, 2)
	st, err = g.S.Status(ctx)
	must(t, err)
	own := g.W.Identities[0].NodeWallet
	if len(st.LeavingBonds) != 1 || st.LeavingBonds[0].NodeWallet != base58.Encode(own[:]) ||
		st.LeavingBonds[0].Why == "" || st.LeavingBonds[0].SinceMs == 0 {
		t.Fatalf("%+v", st.LeavingBonds)
	}
}

func TestStatusShowsBondClear(t *testing.T) {
	t.Parallel()
	g := three(t)
	st, err := g.S.Status(ctx)
	must(t, err)
	if st.Relayer == nil || st.Relayer.ID != g.W.Identities[0].RelayerID || st.Relayer.Status != "Active" ||
		!st.Relayer.Founder || !st.Relayer.VersionAdmitted && st.Relayer.Version == "" {
		t.Fatalf("%+v", st.Relayer)
	}
	if st.Bond == nil || !st.Bond.Locked || st.Bond.BondCS == "" || st.Bond.Clear != "none" ||
		!strings.Contains(st.Bond.ClearWhy, "no exit") {
		t.Fatalf("%+v", st.Bond)
	}
	if len(st.Sets) < 10 || st.LastCycleMs == 0 || st.Watchdog != "ok" || st.NodeCS == "" || st.Pause == nil ||
		st.Vault == nil {
		t.Fatal(marshal(t, st))
	}
	for _, s := range st.Sets {
		if s.N != 3 || s.T < 2 || s.U < 2 {
			t.Fatalf("%+v", s)
		}
	}
}

func TestStatusShowsParked(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Relayers: 3, Founders: 3, HolderCap: 300}, 3)
	g.run(t, 2)
	st, err := g.S.Status(ctx)
	must(t, err)
	if st.Parked == nil || *st.Parked != (control.ParkedStatus{Max: 8192, CsUSDC: "0.000000"}) {
		t.Fatalf("%+v", st.Parked)
	}
	for i := range 256 {
		g.W.ForceMint([32]byte{0: 0xaa, 31: byte(i)}, 20_000)
	}
	must(t, g.W.Token(0).Register(ctx))
	st, err = g.S.Status(ctx)
	must(t, err)
	if st.Parked == nil || *st.Parked != (control.ParkedStatus{Buckets: 1, Max: 8192, CsUSDC: "5.120000"}) {
		t.Fatalf("%+v %v", st.Parked, st.Unread)
	}
}

func TestStatusShowsStoreLostFirst(t *testing.T) {
	t.Parallel()
	g := three(t)
	must(t, g.Nodes[0].st.SetFlag("store-lost", true))
	st, err := g.S.Status(ctx)
	must(t, err)
	if len(st.Warnings) == 0 || !strings.Contains(st.Warnings[0], "store") {
		t.Fatal(st.Warnings)
	}
}

func TestAppealGoesToBonds(t *testing.T) {
	t.Parallel()
	g := three(t)
	p := g.prepare(t, control.Op{Kind: "appeal", ID: 5, Value: "0x" + strings.Repeat("22", 32)})
	wants(t, p, "Bonds.appeal")
	r, err := g.S.Execute(ctx, p.ID, nil)
	must(t, err)
	if r.Refusal == nil || r.Sent[0].Contract != "Bonds" || r.Sent[0].Outcome != "refused" {
		t.Fatalf("%+v", r)
	}
}

func (g *rig) propose(t *testing.T, kind, key, value string) uint64 {
	t.Helper()
	id, err := g.W.Gov(1).Propose(ctx, kind, key, value)
	must(t, err)
	return id
}

func (g *rig) pass(t *testing.T, id uint64, voters ...int) {
	t.Helper()
	for _, i := range voters {
		_, err := g.W.Gov(i).Vote(ctx, id, true)
		must(t, err)
	}
}

func TestPendingShowsOpenProposal(t *testing.T) {
	t.Parallel()
	g := three(t)
	id := g.propose(t, "block", "", "")
	p, err := g.S.Pending(ctx)
	must(t, err)
	if len(p.Proposals) == 0 || p.Proposals[0].ID != id || p.Proposals[0].OwnVote != "" {
		t.Fatalf("%+v %v", p.Proposals, p.Unread)
	}
}

func TestPendingShowsExpiredDecisionCommand(t *testing.T) {
	t.Parallel()
	g := three(t)
	// a decision the book holds, 15 days old, that no target has seen
	now := g.W.NowMs()
	book := `{"Next":8,"Items":{"7":{"SeenMs":1,"Rec":{"ProposalID":7,"Kind":1,"Seq":1,"ExecutedAt":` +
		strconv.FormatInt(now-15*86_400_000, 10) + `,"Key":"swapFee","Value":"0.5","Targets":[1,9]}}}}`
	must(t, g.Nodes[0].st.PutReport("gov/book", []byte(book)))
	p, err := g.S.Pending(ctx)
	must(t, err)
	if len(p.Decisions) != 1 || !p.Decisions[0].Expired || p.Decisions[0].Command != "relayer ctl propose param swapFee 0.5" {
		t.Fatalf("%+v", p.Decisions)
	}
}

func TestProposeReimburseShowsLock(t *testing.T) {
	t.Parallel()
	g := three(t)
	now := g.W.NowMs()
	book := `{"Next":8,"Items":{"7":{"SeenMs":1,"Done":true,"Rec":{"ProposalID":7,"Kind":12,"Seq":1,"ExecutedAt":` +
		strconv.FormatInt(now-86_400_000, 10) + `,"Key":"3:0xaa","Value":"reimburse|1","Targets":[4]}}}}`
	must(t, g.Nodes[0].st.PutReport("gov/book", []byte(book)))
	p := g.prepare(t, control.Op{Kind: "propose", ProposalKind: "reserve", Key: "3:0xaa", Value: "reimburse|1"})
	if !warned(p, "21 days") {
		t.Fatal(p.Warnings)
	}
}

func TestVaultRuleWarnings(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Relayers: 3, Founders: 3, Cap: 8_000_000_000}, 3)
	g.run(t, 2)
	p := g.prepare(t, control.Op{Kind: "propose", ProposalKind: "cap", Value: "19000|3000"})
	if !warned(p, "more than twice") {
		t.Fatal(p.Warnings)
	}
	// an approved raise waits: a cut proposed now is told which goes first
	raise := g.propose(t, "cap", "", "12000|2400")
	g.pass(t, raise, 0, 1)
	g.jump(t, 8*24*time.Hour)
	if _, err := g.W.Gov(1).Execute(ctx, raise); err != nil {
		g.jump(t, 6*24*time.Hour+time.Hour)
		_, err = g.W.Gov(1).Execute(ctx, raise)
		must(t, err)
	}
	for _, x := range g.Nodes {
		must(t, x.r.Cycle(ctx))
	}
	cut := g.propose(t, "cap", "", "5000|1000")
	p = g.prepare(t, control.Op{Kind: "vote-proposal", ID: cut, Yes: true})
	if !warned(p, "raise and a cut") || !warned(p, "voted again") {
		t.Fatal(p.Warnings)
	}
}

func TestPauseManualAllContracts(t *testing.T) {
	t.Parallel()
	g := three(t)
	p := g.prepare(t, control.Op{Kind: "pause", Contract: "all", Evidence: json.RawMessage(`{"why":"test"}`)})
	wants(t, p, "Token.pause", "vault.pause")
	first := g.W.NowMs()
	r, err := g.S.Execute(ctx, p.ID, nil)
	must(t, err)
	if r.Refusal != nil || len(r.Sent) != 2 {
		t.Fatalf("%+v", r)
	}
	if g.W.PauseState().Kind == 0 {
		t.Fatal("Token is not paused")
	}
	g.jump(t, time.Minute)
	h := g.Nodes[0].r.ControlEnv
	var paused bool
	must(t, g.Nodes[0].r.Locked(func() error {
		e := h()
		b, err := e.Polygon.CommonFinalized(ctx)
		if err != nil {
			return err
		}
		paused, _, err = g.W.VaultReader().Paused(ctx, b.Number.Uint64())
		return err
	}))
	if !paused {
		t.Fatal("the vault is not paused")
	}
	files, err := filepath.Glob(filepath.Join(g.Nodes[0].dir, "pub", "*", "*", "evidence", "*.json"))
	must(t, err)
	if len(files) == 0 {
		t.Fatal("no evidence published")
	}
	data, err := os.ReadFile(files[len(files)-1])
	must(t, err)
	if !strings.Contains(string(data), "test") {
		t.Fatal(string(data))
	}
	// a second pause within 7 days is refused with the next date
	g.run(t, 1)
	_, err = g.S.Prepare(ctx, control.Op{Kind: "pause", Contract: "all", Evidence: json.RawMessage(`{}`)})
	next := time.UnixMilli(first).Add(7 * 24 * time.Hour).UTC().Format("2006-01-02")
	if err == nil || !strings.Contains(err.Error(), "refused") || !strings.Contains(err.Error(), next) {
		t.Fatal(err, next)
	}
}

func TestPauseWithoutEvidenceNeedsAFailingWatchdog(t *testing.T) {
	t.Parallel()
	g := three(t)
	if _, err := g.S.Prepare(ctx, control.Op{Kind: "pause", Contract: "all"}); err == nil ||
		!strings.Contains(err.Error(), "evidence") {
		t.Fatal(err)
	}
}

func TestUnpauseTokenRefusedWithShortfallsOrMismatch(t *testing.T) {
	t.Parallel()
	g := three(t)
	exchanged(t, g)
	g.do(t, control.Op{Kind: "pause", Contract: "token", Evidence: json.RawMessage(`{}`)})
	g.run(t, 1)
	p := g.prepare(t, control.Op{Kind: "unpause", Contract: "token"})
	wants(t, p, "Token.approveUnpause")
	g.W.ForceShortfall()
	g.run(t, 3)
	if _, err := g.S.Prepare(ctx, control.Op{Kind: "unpause", Contract: "token"}); err == nil ||
		!strings.Contains(err.Error(), "shortfall") {
		t.Fatal(err)
	}
	g = three(t)
	g.do(t, control.Op{Kind: "pause", Contract: "token", Evidence: json.RawMessage(`{}`)})
	funded(t, g)
	g.W.ForceMintConflict(0)
	g.run(t, 3)
	if _, err := g.S.Prepare(ctx, control.Op{Kind: "unpause", Contract: "token"}); err == nil ||
		!strings.Contains(err.Error(), "mismatch") {
		t.Fatal(err)
	}
}

func TestUnpauseSendsAndSigns(t *testing.T) {
	t.Parallel()
	g := three(t)
	g.do(t, control.Op{Kind: "pause", Contract: "all", Evidence: json.RawMessage(`{}`)})
	g.run(t, 2)
	r := g.do(t, control.Op{Kind: "unpause", Contract: "all"})
	if r.Refusal != nil || len(r.Sent) != 2 || r.Sent[1].Outcome != "published" {
		t.Fatalf("%+v", r)
	}
}

// funded is a world where user(1) holds csUSDC.
func funded(t *testing.T, g *rig) {
	t.Helper()
	d := g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	g.run(t, 8)
	if !g.W.Minted(d) {
		t.Fatal("not minted")
	}
}

// exchanged is a world where EXCHANGE owes something, so that a shortfall can be made.
func exchanged(t *testing.T, g *rig) {
	t.Helper()
	funded(t, g)
	_, err := g.W.ToExchange(user(1), 10_000_000, 0)
	must(t, err)
}

// burns makes two burns of a funded user; with drop, the target loses their relays.
func burns(t *testing.T, g *rig, drop bool) {
	t.Helper()
	funded(t, g)
	to := common.HexToAddress("0x00000000000000000000000000000000000000a1")
	keys := map[string]bool{}
	// several members relay one certificate: the target loses each of them
	lose := func() {
		if !drop {
			return
		}
		for key := range keys {
			g.W.DropRelay("burns", key)
		}
	}
	for range 2 {
		id, err := g.W.BurnForEvm(user(1), 10_000_000, to)
		must(t, err)
		keys[strconv.FormatUint(id, 10)] = true
	}
	for i := range 20 {
		for _, x := range g.Nodes {
			lose()
			must(t, x.r.Cycle(ctx))
		}
		g.W.Advance(61 * time.Second)
		relayed := map[string]bool{}
		for _, r := range g.W.Relays(cert.Burn) {
			relayed[r.Key] = true
		}
		if len(relayed) >= len(keys) || drop && i >= 8 && len(relayed) > 0 {
			return
		}
	}
	t.Fatal("the burns were not relayed")
}

func TestResendRequeuesMissing(t *testing.T) {
	t.Parallel()
	g := three(t)
	burns(t, g, true)
	p := g.prepare(t, control.Op{Kind: "resend", Channel: "burns"})
	if len(p.Op.Keys) != 2 || !strings.Contains(p.Summary, "2 certificates") {
		t.Fatalf("%+v", p)
	}
	// this relayer holds both as delivered: the target answered and kept nothing
	for _, key := range p.Op.Keys {
		must(t, g.Nodes[0].st.SetRelayState(cert.Burn, key, cert.TargetCustody, store.RelayRec{State: store.RelayDone}))
	}
	r, err := g.S.Execute(ctx, p.ID, nil)
	must(t, err)
	if r.Requeued != 2 {
		t.Fatalf("%+v", r)
	}
	_, err = g.S.Prepare(ctx, control.Op{Kind: "resend", Channel: "no-such", Keys: []string{"0"}})
	if err == nil || !strings.Contains(err.Error(), "getters list no channel") {
		t.Fatal("a channel the getters do not list:", err)
	}
}

// A certificate stored without a signature is signed by `ctl resend`, under the verdict of the gate.
func TestResendSignsACertificateStoredWithoutASignature(t *testing.T) {
	t.Parallel()
	g := three(t)
	funded(t, g)
	x := g.Nodes[0]
	id, err := g.W.BurnForEvm(user(1), 10_000_000, common.HexToAddress("0x00000000000000000000000000000000000000a1"))
	must(t, err)
	g.jump(t, 30*time.Second)
	// another member records the certificate; this one has the same fact and no signature, as after a refusal
	other := g.Nodes[1]
	key := strconv.FormatUint(id, 10)
	var rec store.CertRecord
	var ok bool
	for range 8 {
		must(t, other.r.Cycle(ctx))
		if rec, ok, err = other.st.Cert(cert.Burn, key); ok || err != nil {
			break
		}
		g.W.Advance(61 * time.Second)
	}
	must(t, err)
	if !ok {
		t.Fatal("no record", other.r.Alarms())
	}
	rec.Sig = [65]byte{}
	must(t, x.st.RecordFact(rec))
	signed := func() bool {
		rec, ok, err := x.st.Cert(cert.Burn, key)
		must(t, err)
		return ok && rec.Sig != ([65]byte{})
	}
	must(t, x.r.GuardRun(ctx))
	if signed() {
		t.Fatal("signed already")
	}
	r := g.do(t, control.Op{Kind: "resend", Channel: "burns", Keys: []string{key}})
	if !signed() {
		t.Fatalf("not signed: %+v %v", r, x.r.Alarms())
	}
}

func TestRotateSignerSwitchesKey(t *testing.T) {
	t.Parallel()
	g := three(t)
	file := filepath.Join(g.Nodes[0].keys, "next.key")
	_, err := keys.GenerateECKey(file)
	must(t, err)
	k, err := keys.LoadECKey(file)
	must(t, err)
	p := g.prepare(t, control.Op{Kind: "rotate-signer", NewSignerKeyFile: file})
	wants(t, p, "Bonds.bindUpdate", "Registry.rotateSigner")
	if !warned(p, "signer_key_file") {
		t.Fatal(p.Warnings)
	}
	r, err := g.S.Execute(ctx, p.ID, g.wallet(t, p, 0))
	must(t, err)
	rec, err := g.W.Registry(0).Relayer(ctx, g.W.Identities[0].RelayerID)
	must(t, err)
	bound, ok, err := g.W.Bonds(0).Key(ctx, k.Address())
	must(t, err)
	if r.Refusal != nil || rec.EvmSigner != k.Address() || !ok || bound.NodeWallet != g.W.Identities[0].NodeWallet {
		t.Fatalf("%+v %v %v", r, rec.EvmSigner, ok)
	}
	// a key outside keys.dir is refused
	out := filepath.Join(t.TempDir(), "k")
	_, err = keys.GenerateECKey(out)
	must(t, err)
	if _, err := g.S.Prepare(ctx, control.Op{Kind: "rotate-signer", NewSignerKeyFile: out}); err == nil {
		t.Fatal("a key outside keys.dir")
	}
}

func TestSignWhitelistPublishes(t *testing.T) {
	t.Parallel()
	g := three(t)
	a, b := "0x2222222222222222222222222222222222222222", "0x1111111111111111111111111111111111111111"
	r := g.do(t, control.Op{Kind: "sign-whitelist", Members: []string{a, b}})
	f, ok, err := g.Nodes[0].pub.GetUpdate("whitelist", 1)
	must(t, err)
	if !ok || len(r.Sent) != 1 || r.Sent[0].Outcome != "published" ||
		strings.Index(string(f.Message), b) > strings.Index(string(f.Message), a) {
		t.Fatalf("%+v %s", r, f.Message)
	}
	for _, bad := range [][]string{nil, {"0x0"}, {a, a}} {
		if _, err := g.S.Prepare(ctx, control.Op{Kind: "sign-whitelist", Members: bad}); err == nil {
			t.Fatal(bad)
		}
	}
}

func claimFile(c eip712.Claim) string {
	b, _ := json.Marshal(publish.ClaimFile{WithdrawalID: strconv.FormatUint(c.WithdrawalID, 10), Kind: c.Kind,
		To: c.To.Hex(), Amount: c.Amount.String(), CreditsTo: hexutil.Encode(c.CreditsTo[:]),
		Fallback: c.Fallback.Hex()})
	return string(b)
}

func TestProveFalseClaim(t *testing.T) {
	t.Parallel()
	g := three(t)
	// an id far above Custody's next: no record can exist
	c := eip712.Claim{WithdrawalID: 1000, To: common.HexToAddress("0xaa"), Amount: big.NewInt(5_000_000)}
	sig := g.W.SignClaim(c, 1)[0]
	p := g.prepare(t, control.Op{Kind: "prove-false-claim", Payload: claimFile(c), Members: []string{hexutil.Encode(sig[:])}})
	wants(t, p, "Custody.proveFalseSignature")
	signer := g.W.Identities[1].Signer.Address()
	if !strings.Contains(p.Summary, signer.Hex()) || !warned(p, "paid") {
		t.Fatalf("%+v", p)
	}
	r, err := g.S.Execute(ctx, p.ID, nil)
	must(t, err)
	if _, ok, _ := g.W.Custody(0).FalseClaimOf(ctx, signer); !ok || r.Refusal != nil {
		t.Fatalf("%+v", r)
	}
}

func TestProveFalseClaimRefusesARecordedOne(t *testing.T) {
	t.Parallel()
	g := three(t)
	burns(t, g, false)
	g.run(t, 8)
	w, ok, err := g.W.Custody(0).Withdrawal(ctx, 0)
	must(t, err)
	if !ok {
		t.Skip("Custody holds no record 0")
	}
	c := w.Claim()
	sig := g.W.SignClaim(c, 1)[0]
	g.jump(t, time.Hour)
	g.run(t, 3)
	// the command comes right after a cycle: the node's head is the present one
	for _, x := range g.Nodes {
		must(t, x.r.Cycle(ctx))
	}
	_, err = g.S.Prepare(ctx, control.Op{Kind: "prove-false-claim", Payload: claimFile(c),
		Members: []string{hexutil.Encode(sig[:])}})
	if err == nil || !strings.Contains(err.Error(), "records this payment") {
		t.Fatal(err)
	}
}

func TestStatusListsOpenMints(t *testing.T) {
	t.Parallel()
	g := three(t)
	must(t, g.Nodes[0].st.PutReport("openMints", []byte(`[{"depositId":4},{"depositId":9}]`)))
	st, err := g.S.Status(ctx)
	must(t, err)
	if !slices.Equal(st.OpenMints, []uint64{4, 9}) {
		t.Fatal(st.OpenMints)
	}
}

func TestOpsSerializedWithCycle(t *testing.T) {
	t.Parallel()
	g := three(t)
	p := g.prepare(t, control.Op{Kind: "set-signature-url", URL: "https://new.example/sig"})
	hold, held := make(chan struct{}), make(chan struct{})
	once := false
	g.Nodes[0].setOnStep(func(name string) {
		if name == "Refresh" && !once {
			once = true
			close(held)
			<-hold
		}
	})
	cycled := make(chan error, 1)
	go func() { cycled <- g.Nodes[0].r.Cycle(ctx) }()
	<-held
	done := make(chan error, 1)
	go func() { _, err := g.S.Execute(context.Background(), p.ID, nil); done <- err }()
	select {
	case <-done:
		t.Fatal("an operation ran during a cycle")
	case <-time.After(300 * time.Millisecond):
	}
	close(hold)
	must(t, <-cycled)
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the operation did not run")
	}
}

func TestResponsesHoldNoKeys(t *testing.T) {
	t.Parallel()
	g := three(t)
	var all []string
	st, err := g.S.Status(ctx)
	must(t, err)
	pn, err := g.S.Pending(ctx)
	must(t, err)
	al, err := g.S.Alignment(ctx)
	must(t, err)
	all = append(all, marshal(t, st), marshal(t, pn), marshal(t, al))
	for _, op := range allOps(t, g) {
		p, err := g.S.Prepare(ctx, op)
		if err != nil {
			all = append(all, err.Error())
			continue
		}
		r, err := g.S.Execute(ctx, p.ID, nil)
		all = append(all, marshal(t, p), marshal(t, r))
		if err != nil {
			all = append(all, err.Error())
		}
	}
	var secrets []string
	for i := range 3 {
		for _, kind := range []string{"node", "signer", "submitter", "wallet"} {
			seed := crypto.Keccak256([]byte("credits bridge sim " + kind + " " + strconv.Itoa(i)))
			secrets = append(secrets, hex.EncodeToString(seed), base58.Encode(seed))
		}
	}
	next, err := os.ReadFile(filepath.Join(g.Nodes[0].keys, "next.key"))
	must(t, err)
	secrets = append(secrets, strings.TrimSpace(string(next)))
	for _, text := range all {
		for _, s := range secrets {
			if strings.Contains(strings.ToLower(text), strings.ToLower(s)) {
				t.Fatal("a key in an answer:", text)
			}
		}
	}
}
