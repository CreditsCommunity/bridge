package contracts

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// ten2 is the five adapters of part 2 on one stub, with a timed reader.
type ten2 struct {
	h        *stub
	registry Registry
	attest   Attest
	tally    Tally
	rewards  Rewards
	gov      Gov
}

func newPart2(t *testing.T) ten2 {
	t.Helper()
	h, n := newStub(t)
	tr := WithTimed(NewTimedReader(n, signer, maxFee(), &memStore{}, 1_000_000, nil))
	return ten2{h: h,
		registry: NewRegistry(n, signer, address0, maxFee(), tr),
		attest:   NewAttest(n, signer, address0, maxFee(), tr),
		tally:    NewTally(n, signer, address0, maxFee(), tr),
		rewards:  NewRewards(n, signer, address0, maxFee(), tr),
		gov:      NewGov(n, signer, address0, maxFee(), tr),
	}
}

func lastCall(t *testing.T, h *stub) *api.Transaction {
	t.Helper()
	sent := h.sentCalls()
	if len(sent) == 0 {
		t.Fatal("nothing sent")
	}
	return sent[len(sent)-1]
}

func sigN(n byte) (s [65]byte) {
	for i := range s {
		s[i] = n
	}
	return s
}

func hex65(n byte) string { s := sigN(n); return hexutil.Encode(s[:]) }

func TestApplyRelayerParams(t *testing.T) {
	p := newPart2(t)
	p.h.setFlow(func(*api.Transaction) *api.TransactionFlowResult_ { return success(num(7)) })
	a := Application{EvmWallet: common.HexToAddress("0xAAbb000000000000000000000000000000000001"),
		EvmSigner: common.HexToAddress("0x0000000000000000000000000000000000000002"), CsReturn: [32]byte{9},
		SignatureURL: "https://r.example/sig", NodeAPI: "r.example:9090", Version: "1.0.0",
		WalletSig: sigN(1), SignerSig: sigN(2)}
	id, err := p.registry.ApplyRelayer(ctx, a)
	if err != nil || id != 7 {
		t.Fatal(id, err)
	}
	wantParams(t, lastCall(t, p.h), "applyRelayer", str("0xaabb000000000000000000000000000000000001"),
		str("0x0000000000000000000000000000000000000002"), str(b58(a.CsReturn)), str(a.SignatureURL), str(a.NodeAPI),
		str(a.Version), str(hex65(1)), str(hex65(2)))
	if len(hex65(1)) != 132 {
		t.Fatal("signature text")
	}
}

func TestPostParams(t *testing.T) {
	p := newPart2(t)
	if err := p.registry.Post(ctx, cert.Mint, "7", sigN(3)); err != nil {
		t.Fatal(err)
	}
	wantParams(t, lastCall(t, p.h), "post", str("Mint"), str("7"), str(hex65(3)))
	if err := p.registry.Post(ctx, cert.Type(99), "7", sigN(3)); err == nil {
		t.Fatal("unknown type sent")
	}
}

func TestPart2CallParams(t *testing.T) {
	p := newPart2(t)
	wallet := [32]byte{5}
	signerAddr := common.HexToAddress("0x0000000000000000000000000000000000000009")
	digest := [32]byte{4}
	sig := sigN(1)
	strAns := func(s string) { answerGetter(p.h, s) }
	check := func(err error, method string, want ...any) {
		t.Helper()
		if err != nil {
			t.Fatal(method, err)
		}
		tx := lastCall(t, p.h)
		if tx.SmartContract.Method != method || len(params(tx)) != len(want) {
			t.Fatalf("%s: sent %s %v", method, tx.SmartContract.Method, params(tx))
		}
		for i, w := range want {
			var v *general.Variant
			switch x := w.(type) {
			case string:
				v = str(x)
			case int64:
				v = num(x)
			case int32:
				v = credits.VInt(x)
			case bool:
				v = credits.VBool(x)
			}
			if !reflect.DeepEqual(params(tx)[i], v) {
				t.Fatalf("%s param %d = %s, want %v", method, i, params(tx)[i], w)
			}
		}
	}
	r := p.registry
	check(r.CancelApplication(ctx), "cancelApplication")
	check(r.SetSignatureURL(ctx, "https://x.example"), "setSignatureUrl", "https://x.example")
	check(r.SetRelayerReturn(ctx, wallet, sig), "setRelayerReturn", b58(wallet), hex65(1))
	check(r.RotateSigner(ctx, signerAddr, sig, sigN(2)), "rotateSigner", "0x0000000000000000000000000000000000000009",
		hex65(1), hex65(2))
	check(r.Leave(ctx, sig[:]), "leave", hex65(1))
	check(r.Leave(ctx, nil), "leave", "")
	if err := r.Leave(ctx, []byte{1, 2}); err == nil {
		t.Fatal("short leave signature sent")
	}
	check(r.ActivateBootstrap(ctx), "activateBootstrap")
	strAns("passed")
	got, err := r.Activate(ctx, 3)
	check(err, "activate", int64(3))
	strAns("Inactive")
	got2, err := r.UpdateStatus(ctx, 4)
	check(err, "updateStatus", int64(4))
	if got != "passed" || got2 != "Inactive" {
		t.Fatal(got, got2)
	}

	strAns("pending 1")
	_, err = p.attest.Attest(ctx, 19000, "conditions", "1:1111", "1.0.0")
	check(err, "attest", int64(19000), "conditions", "1:1111", "1.0.0")
	_, err = p.tally.SubmitVoters(ctx, 19000, 2, "2|3|x:1", "1.0.0")
	check(err, "submitVoters", int64(19000), int32(2), "2|3|x:1", "1.0.0")
	check(p.tally.VoteApplication(ctx, 5, true), "voteApplication", int64(5), true)
	check(p.tally.SubmitDigest(ctx, 12, digest, "1.0.0"), "submitDigest", int64(12), hexutil.Encode(digest[:]), "1.0.0")
	p.h.setFlow(func(*api.Transaction) *api.TransactionFlowResult_ { return success(num(3)) })
	slot, err := p.tally.RegisterVoter(ctx)
	check(err, "registerVoter")
	id, err := p.gov.Propose(ctx, "param", "swapFee", "0.001")
	check(err, "propose", "param", "swapFee", "0.001")
	if slot != 3 || id != 3 {
		t.Fatal(slot, id)
	}
	strAns("pending 2")
	_, err = p.gov.Vote(ctx, 8, false)
	check(err, "vote", int64(8), false)
	strAns("executed")
	_, err = p.gov.Execute(ctx, 8)
	check(err, "execute", int64(8))
	check(p.gov.AttachReserveList(ctx, 8, "x:1"), "attachReserveList", int64(8), "x:1")
}

// An answer that is not of the method's words is a landed call with an unknown result, never a success.
func TestSendAnswersAreChecked(t *testing.T) {
	p := newPart2(t)
	calls := map[string]func() error{
		"activate":     func() error { _, err := p.registry.Activate(ctx, 1); return err },
		"updateStatus": func() error { _, err := p.registry.UpdateStatus(ctx, 1); return err },
		"attest":       func() error { _, err := p.attest.Attest(ctx, 1, "conditions", "x", "1"); return err },
		"submitVoters": func() error { _, err := p.tally.SubmitVoters(ctx, 1, 0, "x", "1"); return err },
		"close":        func() error { _, err := p.rewards.CloseAccounting(ctx, 1); return err },
		"vote":         func() error { _, err := p.gov.Vote(ctx, 1, true); return err },
		"execute":      func() error { _, err := p.gov.Execute(ctx, 1); return err },
	}
	for name, call := range calls {
		for _, bad := range []string{"", "nonsense", "pending -1", "DONE"} {
			answerGetter(p.h, bad)
			err := call()
			if !errors.Is(err, ErrAnswer) || !errors.Is(err, credits.ErrOutcomeUnknown) || errors.Is(err, ErrRefused) {
				t.Fatalf("%s %q: %v", name, bad, err)
			}
		}
	}
}

func TestCloseAccountingMore(t *testing.T) {
	p := newPart2(t)
	for _, want := range []string{"more", "done"} {
		answerGetter(p.h, want)
		got, err := p.rewards.CloseAccounting(ctx, 4)
		if err != nil || got != want {
			t.Fatal(got, err)
		}
		wantParams(t, lastCall(t, p.h), "closeAccounting", num(4))
	}
}

// Every answer the real contracts gave decodes.
func TestPart2FixturesDecode(t *testing.T) {
	p := newPart2(t)
	all := func(contract, getter string, decode func(l getterLine) error) {
		t.Helper()
		n := 0
		for _, l := range getterLines(t, contract, getter) {
			if _, ok := l.Ret.(string); !ok {
				continue
			}
			n++
			answerGetter(p.h, ret(l))
			if err := decode(l); err != nil && !(ret(l) == "" && errors.Is(err, ErrNoRecord)) {
				t.Fatalf("%s.%s %v %q: %v", contract, getter, l.Args, ret(l), err)
			}
		}
		if n == 0 {
			t.Fatal("no fixture", contract, getter)
		}
	}
	argInt := func(l getterLine, i int) int { return int(l.Args[i]["v_int"].(float64)) }
	argLongAt := func(l getterLine, i int) uint64 { return uint64(l.Args[i]["v_long"].(float64)) }
	wallet := func(l getterLine) [32]byte {
		k, ok := base58Key(argString(l))
		if !ok {
			t.Fatal("wallet argument")
		}
		return k
	}
	reason := func(l getterLine) uint8 { return uint8(argInt(l, 1)) }
	nonce := func(l getterLine) int64 { return int64(l.Args[0]["v_long"].(float64)) }

	r := p.registry
	all("registry", "getRelayers", func(getterLine) error { _, err := r.Relayers(ctx); return err })
	all("registry", "getRelayer", func(l getterLine) error { _, err := r.Relayer(ctx, argLong(l)); return err })
	all("registry", "getRelayerStatus", func(l getterLine) error { _, _, err := r.RelayerStatus(ctx, wallet(l)); return err })
	all("registry", "getBind", func(l getterLine) error { _, _, err := r.Bind(ctx, argLong(l), argInt(l, 1)); return err })
	all("registry", "getSignerSet", func(l getterLine) error { _, _, err := r.SignerSetRecord(ctx, nonce(l)); return err })
	all("registry", "getSignerSet", func(l getterLine) error { _, err := r.CopySet(ctx, nonce(l)); return err })
	all("registry", "getVersions", func(getterLine) error { _, err := r.Versions(ctx); return err })
	all("registry", "getBootstrap", func(l getterLine) error { _, err := r.Bootstrap(ctx, argLong(l)); return err })

	a := p.attest
	all("attest", "getAttestation", func(l getterLine) error {
		_, err := a.Attestation(ctx, argString(l), argLongAt(l, 1), argInt(l, 2))
		return err
	})
	all("attest", "getConditions", func(l getterLine) error { _, err := a.Conditions(ctx, argLong(l)); return err })
	all("attest", "getConditionsDay", func(l getterLine) error { _, _, err := a.ConditionsDay(ctx, argLong(l)); return err })
	all("attest", "getTrust", func(l getterLine) error { _, err := a.Trust(ctx, wallet(l)); return err })
	all("attest", "getReportDays", func(getterLine) error { _, err := a.ReportDays(ctx); return err })
	all("attest", "getFlag", func(l getterLine) error { _, err := a.Flag(ctx, wallet(l), reason(l)); return err })
	all("attest", "getParticipation", func(l getterLine) error { _, err := a.Participation(ctx, argLong(l)); return err })

	ta := p.tally
	all("tally", "getVoter", func(l getterLine) error { _, err := ta.Voter(ctx, wallet(l)); return err })
	all("tally", "getVoters", func(l getterLine) error { _, err := ta.Voters(ctx, argInt(l, 0), argInt(l, 1)); return err })
	all("tally", "getApplication", func(l getterLine) error { _, _, err := ta.Application(ctx, argLong(l)); return err })
	all("tally", "getVoteOutcome", func(l getterLine) error { _, _, err := ta.VoteOutcome(ctx, argLong(l)); return err })
	all("tally", "getDigests", func(getterLine) error { _, err := ta.Digests(ctx); return err })
	all("tally", "getParticipation", func(l getterLine) error { _, err := ta.Participation(ctx, argLong(l)); return err })
	all("tally", "getFlag", func(l getterLine) error { _, err := ta.Flag(ctx, wallet(l), reason(l)); return err })

	rw := p.rewards
	all("rewards", "getAccounting", func(l getterLine) error { _, err := rw.Accounting(ctx, argLong(l)); return err })
	all("rewards", "getPayout", func(l getterLine) error {
		_, _, err := rw.Payout(ctx, argLong(l), uint32(argInt(l, 1)))
		return err
	})
	all("rewards", "getFlag", func(l getterLine) error { _, err := rw.Flag(ctx, wallet(l), reason(l)); return err })

	g := p.gov
	all("gov", "getProposal", func(l getterLine) error { _, _, err := g.Proposal(ctx, argLong(l)); return err })
	all("gov", "getDecision", func(l getterLine) error { _, _, err := g.Decision(ctx, argLong(l)); return err })
	all("gov", "getApproved", func(getterLine) error { _, err := g.Approved(ctx); return err })
	all("gov", "getBandParams", func(getterLine) error { _, err := g.BandParams(ctx); return err })
	all("gov", "getSlash", func(l getterLine) error { _, _, err := g.Slash(ctx, argLong(l)); return err })

	// what every contract has
	for name, c := range map[string]Common{"registry": r, "attest": a, "tally": ta, "rewards": rw, "gov": g} {
		if name != "registry" {
			all(name, "getSignerSet", func(l getterLine) error { _, err := c.CopySet(ctx, nonce(l)); return err })
		}
		all(name, "getSnapshot", func(getterLine) error { _, err := c.Snapshot(ctx); return err })
		all(name, "getChannels", func(getterLine) error { _, err := c.Channels(ctx); return err })
		all(name, "getGenesis", func(getterLine) error { _, _, err := c.Genesis(ctx); return err })
		all(name, "getCertDone", func(l getterLine) error {
			_, err := c.CertDone(ctx, typeNamed(t, argString(l)), l.Args[1]["v_string"].(string))
			return err
		})
		if name != "registry" && name != "gov" {
			all(name, "getParams", func(getterLine) error { _, err := c.Params(ctx); return err })
		}
	}
}

func TestRelayerDecode(t *testing.T) {
	p := newPart2(t)
	line := answers(t, "registry", "getRelayer")
	raw := ret(line[0])
	var id struct{ ID uint64 }
	if err := json.Unmarshal([]byte(raw), &id); err != nil {
		t.Fatal(err)
	}
	get := func(s string) (Relayer, error) {
		answerGetter(p.h, s)
		return p.registry.Relayer(ctx, id.ID)
	}
	r, err := get(raw)
	if err != nil || r.ID != id.ID || r.Status != RelayerActive || !r.HasListed || r.Listed || r.ExitNonce != -1 ||
		r.SlashID != -1 || r.Keys != 1 || r.SignatureURL != "https://relayer.example/sig" || r.Version != "1.0.0" ||
		r.NodeAPI != "https://relayer.example:9090" || r.AppliedAtMs != 1700000000000 || r.BindNonce != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	// the key listed (spec 9.11), on getRelayer and on getRelayers; an answer without it still decodes
	without := strings.Replace(raw, `,"listed":0`, "", 1)
	if r, err = get(without); err != nil || without == raw || r.HasListed || r.Listed {
		t.Fatal(r.HasListed, r.Listed, err)
	}
	raw = without
	for _, v := range []string{"0", "1"} {
		with := strings.TrimSuffix(raw, "}") + `,"listed":` + v + "}"
		r, err = get(with)
		if err != nil || !r.HasListed || r.Listed != (v == "1") {
			t.Fatal(v, r.HasListed, r.Listed, err)
		}
		answerGetter(p.h, "["+with+"]")
		all, err := p.registry.Relayers(ctx)
		if err != nil || len(all) != 1 || !all[0].HasListed || all[0].Listed != (v == "1") {
			t.Fatal(all, err)
		}
	}
	if _, err := get(""); !errors.Is(err, ErrNoRecord) {
		t.Fatal(err)
	}
	bad := map[string]string{
		"listed 2":     strings.TrimSuffix(raw, "}") + `,"listed":2}`,
		"listed bool":  strings.TrimSuffix(raw, "}") + `,"listed":true}`,
		"unknown key":  strings.TrimSuffix(raw, "}") + `,"other":1}`,
		"duplicate":    strings.TrimSuffix(raw, "}") + `,"keys":1}`,
		"missing":      strings.Replace(raw, `,"keys":1`, "", 1),
		"leading zero": strings.Replace(raw, `"keys":1`, `"keys":01`, 1),
		"exponent":     strings.Replace(raw, `"keys":1`, `"keys":1e0`, 1),
		"negative":     strings.Replace(raw, `"bindNonce":1`, `"bindNonce":-1`, 1),
		"string num":   strings.Replace(raw, `"keys":1`, `"keys":"1"`, 1),
		"key case":     strings.Replace(raw, `"keys":1`, `"Keys":1`, 1),
		"status":       strings.Replace(raw, `"Active"`, `"Activ"`, 1),
		"tail":         raw + "{}",
		"null":         "null",
		"array":        "[" + raw + "]",
		"truncated":    raw[:len(raw)-3],
		"huge":         strings.Replace(raw, "https://relayer.example/sig", strings.Repeat("a", 5000), 1),
		"other id":     strings.Replace(raw, `"id":`+strconv.FormatUint(id.ID, 10), `"id":`+strconv.FormatUint(id.ID+1, 10), 1),
		"wallet":       strings.Replace(raw, `"evmWallet":"0x`, `"evmWallet":"0X`, 1),
	}
	for name, s := range bad {
		if s == raw {
			t.Fatal("mutation did nothing", name)
		}
		if _, err := get(s); !errors.Is(err, ErrAnswer) {
			t.Fatal(name, err)
		}
	}
}

func TestRelayerStatusFieldsInCatalogueOrder(t *testing.T) {
	p := newPart2(t)
	status := func(wallet [32]byte, s string) cert.StatusValues {
		t.Helper()
		answerGetter(p.h, s)
		v, ok, err := p.registry.RelayerStatus(ctx, wallet)
		if err != nil || !ok {
			t.Fatal(s, ok, err)
		}
		return v
	}
	for _, l := range answers(t, "registry", "getRelayerStatus") {
		wallet, _ := base58Key(argString(l))
		v := status(wallet, ret(l))
		f, err := cert.NewRelayerStatus(v)
		if err != nil || f.Key() != argString(l)+":"+strconv.FormatUint(v.Seq, 10) {
			t.Fatal(f.Key(), err)
		}
	}
	// the Credits vector: the same record read through the getter has the vector's hashStruct
	var file struct {
		Vectors []struct {
			Name       string            `json:"name"`
			Message    map[string]string `json:"message"`
			StructHash string            `json:"structHash"`
		} `json:"vectors"`
	}
	raw, err := os.ReadFile("../../../testvectors/certs.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range file.Vectors {
		if v.Name != "relayerstatus" {
			continue
		}
		found = true
		m := v.Message
		node, ok1 := hexWord(m["nodeWallet"])
		cs, ok2 := hexWord(m["csReturn"])
		if !ok1 || !ok2 || v.StructHash == "" {
			t.Fatal("vector")
		}
		s := status(node, `{"seq":`+m["seq"]+`,"relayerId":`+m["relayerId"]+`,"nodeWallet":"`+b58(node)+`","status":`+
			m["status"]+`,"csReturn":"`+b58(cs)+`","voteStart":`+m["voteStart"]+`,"voteEnd":`+m["voteEnd"]+`}`)
		f, err := cert.NewRelayerStatus(s)
		if err != nil {
			t.Fatal(err)
		}
		bridge, _ := hexWord(m["bridge"])
		h := f.StructHash(bridge)
		if hexutil.Encode(h[:]) != v.StructHash {
			t.Fatalf("hashStruct %x, want %s", h, v.StructHash)
		}
	}
	if !found {
		t.Fatal("no vector")
	}
	// a status read for another wallet is refused
	l := answers(t, "registry", "getRelayerStatus")[0]
	answerGetter(p.h, ret(l))
	if _, _, err := p.registry.RelayerStatus(ctx, [32]byte{1}); !errors.Is(err, ErrAnswer) {
		t.Fatal(err)
	}
}

func TestSignerSetRecordHash(t *testing.T) {
	p := newPart2(t)
	lines := answers(t, "registry", "getSignerSet")
	for _, l := range lines {
		answerGetter(p.h, ret(l))
		s, ok, err := p.registry.SignerSetRecord(ctx, int64(argLongSigned(l)))
		if err != nil || !ok || !s.Kept || len(s.Members) < 2 {
			t.Fatal(s, ok, err)
		}
		f, err := cert.NewSignerSet(s.Nonce, s.Members, s.FreezeFounders)
		if err != nil || f.StructHash([32]byte{}) != s.Hash {
			t.Fatal("hash", err)
		}
		set, err := p.registry.CopySet(ctx, int64(argLongSigned(l)))
		if err != nil || set.Nonce != s.Nonce || set.AppliedAtMs != s.RecordedAtMs || !slices.Equal(set.Members, s.Members) {
			t.Fatal(set, err)
		}
	}
	answerGetter(p.h, `{"nonce":1,"hash":"0x`+strings.Repeat("ab", 32)+`"}`)
	s, ok, err := p.registry.SignerSetRecord(ctx, 1)
	if err != nil || !ok || s.Kept || s.Nonce != 1 || s.Hash[0] != 0xab || len(s.Members) != 0 {
		t.Fatal(s, ok, err)
	}
	if _, err := p.registry.CopySet(ctx, 1); !errors.Is(err, ErrNoRecord) {
		t.Fatal(err)
	}
	raw := ret(lines[0])
	for name, bad := range map[string]string{
		"lengths": strings.Replace(raw, `"signers":[`, `"signers":["0x`+strings.Repeat("11", 20)+`",`, 1),
		"nonce":   strings.Replace(raw, `"nonce":0`, `"nonce":9`, 1),
		"key":     strings.Replace(raw, `"nodeWallets":["`, `"nodeWallets":["0`, 1),
	} {
		answerGetter(p.h, bad)
		if _, _, err := p.registry.SignerSetRecord(ctx, 0); !errors.Is(err, ErrAnswer) {
			t.Fatal(name, err)
		}
	}
}

func argLongSigned(l getterLine) int64 { return int64(l.Args[0]["v_long"].(float64)) }

func TestVoteOutcomeFact(t *testing.T) {
	p := newPart2(t)
	answerGetter(p.h, "5|1700000002000|1|1700000002000")
	f, ok, err := p.tally.VoteOutcome(ctx, 5)
	want, _ := cert.NewVoteOutcome(5, 1700000002000, true, 1700000002000)
	if err != nil || !ok || !reflect.DeepEqual(f, want) || f.Key() != "5:1700000002000" {
		t.Fatal(f, ok, err)
	}
	relayed := signedOf(t, relayOf(t, "VoteOutcome")).Fact
	answerGetter(p.h, relayed.FieldsText())
	id, _ := strconv.ParseUint(relayed.Fields[0], 10, 64)
	f, ok, err = p.tally.VoteOutcome(ctx, id)
	if err != nil || !ok || f.StructHash([32]byte{}) != relayed.StructHash([32]byte{}) {
		t.Fatal(f, ok, err)
	}
	answerGetter(p.h, "")
	if _, ok, err := p.tally.VoteOutcome(ctx, 5); ok || err != nil {
		t.Fatal(ok, err)
	}
	for _, bad := range []string{"6|1|1|1", "5|1|2|1", "5|1|1", "5|01|1|1", "5|1|1|-1"} {
		answerGetter(p.h, bad)
		if _, _, err := p.tally.VoteOutcome(ctx, 5); !errors.Is(err, ErrAnswer) {
			t.Fatal(bad, err)
		}
	}
}

func decisionJSON(kind int, key, value, targets string) string {
	return `{"proposalId":3,"kind":` + strconv.Itoa(kind) + `,"seq":1,"key":"` + key + `","value":"` + value +
		`","executedAt":1700000000000,"targets":[` + targets + `]}`
}

func TestDecisionFactAndTargets(t *testing.T) {
	p := newPart2(t)
	relayed := signedOf(t, relayOf(t, "Decision")).Fact
	matched := false
	for _, l := range answers(t, "gov", "getDecision") {
		answerGetter(p.h, ret(l))
		d, ok, err := p.gov.Decision(ctx, argLong(l))
		if err != nil || !ok || d.ProposalID != argLong(l) || len(d.Targets) == 0 {
			t.Fatal(d, ok, err)
		}
		if slices.Contains(d.Targets, cert.TargetExchange) || slices.Contains(d.Targets, cert.TargetGov) {
			t.Fatal("target", d.Targets)
		}
		f := d.Fact()
		if f.Payload != d.Key+"|"+d.Value || f.Fields[0] != strconv.FormatUint(d.ProposalID, 10) {
			t.Fatal(f)
		}
		matched = matched || f.StructHash([32]byte{}) == relayed.StructHash([32]byte{})
	}
	if !matched {
		t.Fatal("no decision of the getter is the relayed one")
	}
	get := func(s string) (DecisionRec, error) {
		answerGetter(p.h, s)
		d, _, err := p.gov.Decision(ctx, 3)
		return d, err
	}
	d, err := get(decisionJSON(1, "swapFee", "0.003", `"Token","Mint"`))
	if err != nil || !slices.Equal(d.Targets, []cert.Target{cert.TargetToken, cert.TargetMint}) {
		t.Fatal(d, err)
	}
	d, err = get(decisionJSON(14, "final", "", `"Bonds"`))
	if err != nil || !slices.Equal(d.Targets, []cert.Target{cert.TargetBonds}) {
		t.Fatal(d, err)
	}
	list := "reimburse|0x" + strings.Repeat("ab", 32) + "|x:1.000000"
	d, err = get(decisionJSON(12, "pool", list, `"Bonds"`))
	if err != nil || d.Value != list || d.Fact().Payload != "pool|"+list {
		t.Fatal(d, err)
	}
	for name, bad := range map[string]string{
		"exchange":   decisionJSON(1, "swapFee", "0.003", `"Token","Exchange"`),
		"gov":        decisionJSON(9, "", "", `"Gov"`),
		"wrong list": decisionJSON(1, "swapFee", "0.003", `"Token"`),
		"unknown":    decisionJSON(1, "swapFee", "0.003", `"Token","Mint","Other"`),
		"no target":  decisionJSON(4, "", "1", ``),
		"kind":       decisionJSON(257, "swapFee", "0.003", `"Token","Mint"`),
		"bar in key": decisionJSON(10, "a|b", "x", `"Token"`),
		"other id":   strings.Replace(decisionJSON(14, "final", "", `"Bonds"`), `"proposalId":3`, `"proposalId":4`, 1),
	} {
		if _, err := get(bad); !errors.Is(err, ErrAnswer) {
			t.Fatal(name, err)
		}
	}
	answerGetter(p.h, "")
	if _, ok, err := p.gov.Decision(ctx, 3); ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestApprovedOrderedBySeq(t *testing.T) {
	p := newPart2(t)
	lines := answers(t, "gov", "getApproved")
	raw := ""
	for _, l := range lines {
		if len(ret(l)) > len(raw) {
			raw = ret(l)
		}
	}
	var rows []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &rows); err != nil || len(rows) < 3 {
		t.Fatal(len(rows), err)
	}
	answerGetter(p.h, raw)
	want, err := p.gov.Approved(ctx)
	if err != nil || len(want) != len(rows) {
		t.Fatal(want, err)
	}
	slices.Reverse(rows)
	text := make([]string, len(rows))
	for i, r := range rows {
		text[i] = string(r)
	}
	answerGetter(p.h, "["+strings.Join(text, ",")+"]")
	got, err := p.gov.Approved(ctx)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
	seq := map[string]uint64{}
	for i, a := range got {
		if i > 0 && (a.ExecutedAtMs < got[i-1].ExecutedAtMs ||
			a.ExecutedAtMs == got[i-1].ExecutedAtMs && a.ProposalID < got[i-1].ProposalID) {
			t.Fatal("order", got)
		}
		if a.Seq <= seq[a.Kind] {
			t.Fatal("seq per kind", a.Kind, a.Seq)
		}
		seq[a.Kind] = a.Seq
	}
	byKind := map[string]VaultAction{}
	for _, a := range got {
		byKind[a.Kind] = a
	}
	if c := byKind["cap"]; c.Cap <= 0 || c.DailyCap <= 0 {
		t.Fatal(c)
	}
	if m := byKind["minDeposit"]; m.MinDeposit == nil || m.MinDeposit.Sign() <= 0 {
		t.Fatal(m)
	}
	if g := byKind["gasParams"]; g.Gas.GasFee == nil || g.Gas.MaxRefundPerHour == nil {
		t.Fatal(g)
	}
	addr := common.HexToAddress("0x1111111111111111111111111111111111111111")
	answerGetter(p.h, `[{"proposalId":1,"kind":"migration","seq":1,"cap":"","dailyCap":"","target":"0x1111111111111111111111111111111111111111",`+
		`"gasFee":"","gasPoolTarget":"","maxRefundPerTx":"","maxRefundGasPrice":"","maxRefundPerHour":"","minDeposit":"","executedAt":5}]`)
	got, err = p.gov.Approved(ctx)
	if err != nil || got[0].Target != addr || got[0].NewVault != addr {
		t.Fatal(got, err)
	}
	for name, bad := range map[string]string{
		"unused filled": strings.Replace(string(rows[0]), `"target":""`, `"target":"0x1111111111111111111111111111111111111111"`, 1),
		"kind":          strings.Replace(string(rows[0]), `"kind":"`, `"kind":"x`, 1),
	} {
		answerGetter(p.h, "["+bad+"]")
		if _, err := p.gov.Approved(ctx); !errors.Is(err, ErrAnswer) {
			t.Fatal(name, bad, err)
		}
	}
}

func TestProposalDecode(t *testing.T) {
	p := newPart2(t)
	seen := map[string]bool{}
	for _, l := range answers(t, "gov", "getProposal") {
		answerGetter(p.h, ret(l))
		v, ok, err := p.gov.Proposal(ctx, argLong(l))
		if err != nil || !ok || v.ID != argLong(l) {
			t.Fatal(v, ok, err)
		}
		seen[v.Status] = true
		if (v.PassedAtMs == 0) != (v.StartMs == -1) || v.Status == "executed" && v.ExecutedAtMs == 0 {
			t.Fatal(v)
		}
	}
	if !seen["executed"] || !seen["open"] {
		t.Fatal(seen)
	}
}

func TestGovSlashAppeal(t *testing.T) {
	p := newPart2(t)
	l := answers(t, "gov", "getSlash")[0]
	answerGetter(p.h, ret(l))
	s, ok, err := p.gov.Slash(ctx, argLong(l))
	if err != nil || !ok || s.SlashID != argLong(l) || s.ArrivedAtMs <= 0 || s.Pooled || s.ReserveCS != 100_000_000_000 {
		t.Fatal(s, ok, err)
	}
	if _, err := cert.NewSlashed(s.Values()); err != nil {
		t.Fatal(err)
	}
	answerGetter(p.h, strings.Replace(ret(l), `"pooled":false`, `"pooled":true`, 1))
	if s, _, err = p.gov.Slash(ctx, argLong(l)); err != nil || !s.Pooled {
		t.Fatal(s, err)
	}
	answerGetter(p.h, "")
	if _, ok, err := p.gov.Slash(ctx, argLong(l)); ok || err != nil {
		t.Fatal(ok, err)
	}
	answerGetter(p.h, strings.Replace(ret(l), `"100000.000000"`, `"100000"`, 1))
	if _, _, err := p.gov.Slash(ctx, argLong(l)); !errors.Is(err, ErrAnswer) {
		t.Fatal(err)
	}
}

func TestBandParamsDecode(t *testing.T) {
	p := newPart2(t)
	lines := answers(t, "gov", "getBandParams")
	raw := ret(lines[len(lines)-1])
	answerGetter(p.h, raw)
	b, err := p.gov.BandParams(ctx)
	want := BandParams{BandDown: BandParam{50_000, 0}, BandUp: BandParam{250_000, 1709244802000},
		BandMinTrade: BandParam{100_000_000, 0}, BandIdleDays: BandParam{3, 0}, Price: BandParam{60_000, 1705616002000}}
	if err != nil || b != want {
		t.Fatal(b, err)
	}
	for _, bad := range []string{strings.Replace(raw, `"3"`, `"3.0"`, 1), strings.Replace(raw, `"0.250000"`, `"0.25"`, 1),
		strings.Replace(raw, `"price"`, `"prise"`, 1), ""} {
		answerGetter(p.h, bad)
		if _, err := p.gov.BandParams(ctx); !errors.Is(err, ErrAnswer) {
			t.Fatal(bad, err)
		}
	}
}

func TestAttestationEvicted(t *testing.T) {
	p := newPart2(t)
	hash := "0x" + strings.Repeat("cd", 32)
	answerGetter(p.h, "conditions|19859|0|3,5\n"+hash+"|2|0,1|open")
	a, err := p.attest.Attestation(ctx, "conditions", 19859, 0)
	if err != nil || !a.IsEvicted(5) || !a.IsEvicted(3) || a.IsEvicted(0) || !a.Counted(1) || a.Counted(3) ||
		!slices.Equal(a.Evicted, []uint8{3, 5}) || len(a.Hashes) != 1 || a.Hashes[0].Count != 2 || a.Hashes[0].State != "open" {
		t.Fatal(a, err)
	}
	answerGetter(p.h, "")
	a, err = p.attest.Attestation(ctx, "conditions", 19859, 0)
	if err != nil || a.Pending() || a.Counted(0) || a.IsEvicted(0) {
		t.Fatal(a, err)
	}
	for _, bad := range []string{
		"participation|19859|0|", "conditions|1|0|", "conditions|19859|1|", "conditions|19859|0|64",
		"conditions|19859|0|1,1", "conditions|19859|0|2,1", "conditions|19859|0|\n" + hash + "|1|0|closed",
		"conditions|19859|0|\n" + hash + "|1|0", "conditions|19859|0|\nab|1|0|open",
		"conditions|19859|0|" + strings.Repeat("\n"+hash+"|1|0|open", 5),
	} {
		answerGetter(p.h, bad)
		if _, err := p.attest.Attestation(ctx, "conditions", 19859, 0); !errors.Is(err, ErrAnswer) {
			t.Fatal(bad, err)
		}
	}
}

func TestAttestDecode(t *testing.T) {
	p := newPart2(t)
	answerGetter(p.h, "5|1699920000000|0|19808|uuuu|10u1|2|5|1|"+b58([32]byte{7}))
	c, err := p.attest.Conditions(ctx, 5)
	if err != nil || c.ID != 5 || c.OkSinceMs != 1699920000000 || c.AcceptedDay != 19808 || c.Slot != 5 ||
		c.Status != RelayerActive || c.Divergences != 2 || c.NodeWallet != [32]byte{7} ||
		c.Today != [4]cert.Tri{} || c.Yesterday != [4]cert.Tri{cert.True, cert.False, cert.Unknown, cert.True} {
		t.Fatal(c, err)
	}
	answerGetter(p.h, "")
	if _, err := p.attest.Conditions(ctx, 5); !errors.Is(err, ErrNoRecord) {
		t.Fatal(err)
	}
	answerGetter(p.h, "19810|19801,19802")
	days, err := p.attest.ReportDays(ctx)
	if err != nil || !slices.Equal(days, []uint64{19801, 19802}) {
		t.Fatal(days, err)
	}
	payload := "0:4:4"
	h := crypto.Keccak256Hash([]byte(payload))
	answerGetter(p.h, "2|5|"+hexutil.Encode(h[:])+"|"+payload)
	got, err := p.attest.Participation(ctx, 2)
	if err != nil || got != "2|5|"+hexutil.Encode(h[:])+"|"+payload {
		t.Fatal(got, err)
	}
	for _, bad := range []string{"3|5|" + hexutil.Encode(h[:]) + "|" + payload, "2|6|" + hexutil.Encode(h[:]) + "|" + payload,
		"2|5|" + hexutil.Encode(h[:]) + "|0:4:5"} {
		answerGetter(p.h, bad)
		if _, err := p.attest.Participation(ctx, 2); !errors.Is(err, ErrAnswer) {
			t.Fatal(bad, err)
		}
	}
}

func TestDigestsDecode(t *testing.T) {
	p := newPart2(t)
	lines := answers(t, "tally", "getDigests")
	answerGetter(p.h, ret(lines[len(lines)-1]))
	d, err := p.tally.Digests(ctx)
	if err != nil || len(d.Periods) != 1 || !d.Periods[0].HasAccepted || d.Periods[0].Period != 472437 ||
		!slices.Equal(d.Periods[0].Marked, []uint8{4}) || len(d.Periods[0].Hashes) != 1 ||
		d.Periods[0].Hashes[0].Count != 2 || !slices.Equal(d.Periods[0].Hashes[0].Slots, []uint8{0, 1, 2, 3}) {
		t.Fatal(d, err)
	}
	answerGetter(p.h, "7|||")
	d, err = p.tally.Digests(ctx)
	if err != nil || d.Periods[0].HasAccepted || len(d.Periods[0].Hashes) != 0 {
		t.Fatal(d, err)
	}
}

func TestRewardsDecode(t *testing.T) {
	p := newPart2(t)
	answerGetter(p.h, `{"epoch":18,"sources":7,"closed":1,"parts":1,"eligible":5}`)
	a, err := p.rewards.Accounting(ctx, 18)
	if err != nil || a != (Accounting{Epoch: 18, Sources: 7, Closed: true, Parts: 1, Eligible: 5}) {
		t.Fatal(a, err)
	}
	for _, bad := range []string{`{"epoch":17,"sources":7,"closed":1,"parts":1,"eligible":5}`,
		`{"epoch":18,"sources":8,"closed":1,"parts":1,"eligible":5}`, `{"epoch":18,"sources":7,"closed":2,"parts":1,"eligible":5}`, ""} {
		answerGetter(p.h, bad)
		if _, err := p.rewards.Accounting(ctx, 18); !errors.Is(err, ErrAnswer) {
			t.Fatal(bad, err)
		}
	}
	var line getterLine
	for _, l := range answers(t, "rewards", "getPayout") {
		line = l
	}
	answerGetter(p.h, ret(line))
	payload, ok, err := p.rewards.Payout(ctx, argLong(line), 0)
	if err != nil || !ok || !strings.Contains(payload, ":106666666") {
		t.Fatal(payload, ok, err)
	}
	answerGetter(p.h, strings.Replace(ret(line), ":106666666", ":206666666", 1))
	if _, _, err := p.rewards.Payout(ctx, argLong(line), 0); !errors.Is(err, ErrAnswer) {
		t.Fatal("payload against its hash", err)
	}
	answerGetter(p.h, "")
	if _, ok, err := p.rewards.Payout(ctx, 1, 0); ok || err != nil {
		t.Fatal(ok, err)
	}
	answerGetter(p.h, "3|1|5000")
	f, err := p.rewards.Flag(ctx, [32]byte{1}, 1)
	if err != nil || f != (Flag{Seq: 3, On: true, AtMs: 5000}) {
		t.Fatal(f, err)
	}
}

func TestMissingGetters(t *testing.T) {
	p := newPart2(t)
	if _, err := p.registry.Params(ctx); !errors.Is(err, ErrNoGetter) {
		t.Fatal(err)
	}
	if _, err := p.gov.Params(ctx); !errors.Is(err, ErrNoGetter) {
		t.Fatal(err)
	}
	if _, err := p.tally.VotersAttestation(ctx, 1, 0); !errors.Is(err, ErrNoGetter) {
		t.Fatal(err)
	}
	if len(p.h.sentCalls()) != 0 || len(p.h.read) != 0 {
		t.Fatal("something was sent")
	}
}

func TestTenTargetMapping(t *testing.T) {
	_, n := newStub(t)
	a := func(i byte) [32]byte { return [32]byte{i} }
	k := signer
	f := maxFee()
	ten := Ten{Token: NewToken(n, k, a(1), f), Mint: NewMint(n, k, a(2), f), Custody: NewCustody(n, k, a(3), f),
		Bonds: NewBonds(n, k, a(4), f), Exchange: NewExchange(n, k, a(5), f), Registry: NewRegistry(n, k, a(6), f),
		Attest: NewAttest(n, k, a(7), f), Tally: NewTally(n, k, a(8), f), Rewards: NewRewards(n, k, a(9), f),
		Gov: NewGov(n, k, a(10), f)}
	want := map[cert.Target]Common{cert.TargetToken: ten.Token, cert.TargetCustody: ten.Custody,
		cert.TargetExchange: ten.Exchange, cert.TargetRegistry: ten.Registry, cert.TargetAttest: ten.Attest,
		cert.TargetTally: ten.Tally, cert.TargetGov: ten.Gov, cert.TargetBonds: ten.Bonds, cert.TargetMint: ten.Mint,
		cert.TargetRewards: ten.Rewards}
	for target := cert.TargetToken; target <= cert.TargetRewards; target++ {
		if ten.Target(target) != want[target] || want[target] == nil {
			t.Fatal(target)
		}
	}
	if ten.Target(0) != nil || ten.Target(11) != nil {
		t.Fatal("unknown target")
	}
	if !ten.Linked() {
		t.Fatal("linked")
	}
	v := reflect.ValueOf(&ten).Elem()
	for i := 0; i < v.NumField(); i++ {
		c := ten
		reflect.ValueOf(&c).Elem().Field(i).SetZero()
		if c.Linked() {
			t.Fatal("linked without", v.Type().Field(i).Name)
		}
	}
}
