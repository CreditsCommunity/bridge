package contracts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

var ctx = context.Background()

func typeNamed(t *testing.T, name string) cert.Type {
	t.Helper()
	for i := range cert.TypeStrings {
		if cert.Type(i).Name() == name {
			return cert.Type(i)
		}
	}
	t.Fatalf("no type %s", name)
	return 0
}

func sigsOf(t *testing.T, text string) [][65]byte {
	t.Helper()
	var out [][65]byte
	for ; len(text) >= 132; text = text[132:] {
		out = append(out, [65]byte(hexutil.MustDecode(text[:132])))
	}
	if text != "" {
		t.Fatal("bad signatures")
	}
	return out
}

func signedOf(t *testing.T, f relayFixture) cert.Signed {
	t.Helper()
	fact, err := cert.Parse(typeNamed(t, f.str(0)), f.str(1), f.str(2))
	if err != nil {
		t.Fatal(err)
	}
	return cert.Signed{Fact: fact, Sigs: sigsOf(t, f.str(3))}
}

// relayTypes are the types that have a relay fixture; Mint arrives through mint.
func relayTypes(t *testing.T) []string {
	t.Helper()
	var out []string
	for i := range cert.TypeStrings {
		name := cert.Type(i).Name()
		if name != "Mint" {
			out = append(out, name)
		}
	}
	return out
}

func params(tx *api.Transaction) []*general.Variant { return tx.SmartContract.Params }

func wantParams(t *testing.T, tx *api.Transaction, method string, want ...*general.Variant) {
	t.Helper()
	if tx.SmartContract.Method != method {
		t.Fatalf("method %s, want %s", tx.SmartContract.Method, method)
	}
	got, w := params(tx), want
	if len(got) != len(w) {
		t.Fatalf("%d params, want %d", len(got), len(w))
	}
	for i := range w {
		if !reflect.DeepEqual(got[i], w[i]) {
			t.Fatalf("param %d = %s, want %s", i, got[i], w[i])
		}
	}
}

func TestRelayParams(t *testing.T) {
	h, n := newStub(t)
	token := NewToken(n, signer, address0, maxFee())
	for _, name := range relayTypes(t) {
		f := relayOf(t, name)
		answerGetter(h, f.Answer)
		s := signedOf(t, f)
		if _, err := token.Relay(ctx, s); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		sent := h.sentCalls()
		wantParams(t, sent[len(sent)-1], "relay", str(f.str(0)), str(f.str(1)), str(f.str(2)), str(f.str(3)))
		if strings.Contains(f.str(1), "|") && !strings.Contains(s.Fact.FieldsText(), "|") {
			t.Fatalf("%s: fields not joined with |", name)
		}
	}

	f := relayOf(t, "Burn")
	for answer, want := range map[string]RelayResult{
		"applied": {Answer: "applied"}, "received": {Answer: "received"}, "late": {Answer: "late"},
		"pending 1765756800000": {Answer: "pending", PendingUntilMs: 1765756800000},
	} {
		answerGetter(h, answer)
		got, err := token.Relay(ctx, signedOf(t, f))
		if err != nil || got != want || !got.Delivered() || got.Final() {
			t.Fatalf("%q: %+v %v", answer, got, err)
		}
	}
	// a Payout that waits for a claim slot: a bare "pending", with no time (Pots.java)
	answerGetter(h, "pending")
	if got, err := token.Relay(ctx, signedOf(t, f)); err != nil || got != (RelayResult{Answer: "pending"}) ||
		!got.Delivered() || got.Final() || !got.Waiting() {
		t.Fatalf("bare pending: %+v %v", got, err)
	}
	for _, bad := range []string{"", "Applied", "pending ", "pendingx", "pending -1", "pending 01", "limit: ", "ok"} {
		answerGetter(h, bad)
		_, err := token.Relay(ctx, signedOf(t, f))
		if !errors.Is(err, ErrAnswer) || !errors.Is(err, credits.ErrOutcomeUnknown) || errors.Is(err, ErrRefused) {
			t.Fatalf("answer %q: %v", bad, err)
		}
	}
	sigs := signedOf(t, f)
	sigs.Sigs = nil
	if _, err := token.Relay(ctx, sigs); err == nil {
		t.Fatal("relay without signatures sent")
	}
}

func TestRelayFinalAnswers(t *testing.T) {
	h, n := newStub(t)
	token := NewToken(n, signer, address0, maxFee())
	f := relayOf(t, "Burn")
	answerGetter(h, "stale")
	got, err := token.Relay(ctx, signedOf(t, f))
	if err != nil || !got.Final() || got.Answer != "stale" || got.Delivered() {
		t.Fatalf("stale: %+v %v", got, err)
	}
	thrownDone := answerFixtures(t)["thrown done"].Error
	for _, message := range []string{"java.lang.IllegalStateException: done: decision seq not newer", thrownDone} {
		h.setFlow(func(*api.Transaction) *api.TransactionFlowResult_ { return failed(message) })
		got, err = token.Relay(ctx, signedOf(t, f))
		if err != nil || !got.Final() || got.Answer != "done" {
			t.Fatalf("thrown done: %+v %v", got, err)
		}
	}
}

func TestRelayShortfallAnswer(t *testing.T) {
	h, n := newStub(t)
	token := NewToken(n, signer, address0, maxFee())
	a := answerFixtures(t)["limit: shortfall"]
	for answer, detail := range map[string]string{"limit: shortfall 12": "shortfall 12", a.Answer: "shortfall 1"} {
		answerGetter(h, answer)
		got, err := token.Relay(ctx, signedOf(t, a))
		if err != nil || got.Answer != "limit" || got.Detail != detail || got.Final() || got.Delivered() {
			t.Fatalf("%q: %+v %v", answer, got, err)
		}
	}
}

// Decision 36: the contract's text is there on the harness, not on a real node; the refusal is the same either way.
func TestRefusedWithAndWithoutText(t *testing.T) {
	h, n := newStub(t)
	token := NewToken(n, signer, address0, maxFee())
	mint := NewMint(n, signer, address0, maxFee())
	bonds := NewBonds(n, signer, address0, maxFee())
	relay := relayOf(t, "Burn")
	mf := mintFact(t)
	calls := map[string]func() error{
		"relay": func() error { _, err := token.Relay(ctx, signedOf(t, relay)); return err },
		"mint":  func() error { return mint.Mint(ctx, mf.Fact, mf.Sigs) },
		"lock":  func() error { return bonds.LockBond(ctx) },
	}
	thrown := answerFixtures(t)["thrown signature"].Error // java.lang.IllegalStateException: signature: ...
	for name, call := range calls {
		h.setFlow(func(*api.Transaction) *api.TransactionFlowResult_ { return failed(thrown) })
		err := call()
		var e *CallError
		if !errors.As(err, &e) || !errors.Is(err, ErrRefused) || !IsPrefix(err, "signature") ||
			e.Message != "signature: below the threshold" || errors.Is(err, credits.ErrOutcomeUnknown) {
			t.Fatalf("%s, text present: %v", name, err)
		}
		h.setFlow(func(*api.Transaction) *api.TransactionFlowResult_ { return failed("call to contract failed") })
		err = call()
		if !errors.As(err, &e) || !errors.Is(err, ErrRefused) || e.Prefix != "" || e.Message != "" ||
			errors.Is(err, credits.ErrOutcomeUnknown) || IsPrefix(err, "") || e.NodeCode != 1 {
			t.Fatalf("%s, text hidden: %v %+v", name, err, e)
		}
	}
}

func TestUnknownOutcomeIsNotARefusal(t *testing.T) {
	h, n := newStub(t)
	bonds := NewBonds(n, signer, address0, maxFee())
	h.drop = true
	err := bonds.LockBond(ctx)
	if !errors.Is(err, credits.ErrOutcomeUnknown) || errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v", err)
	}
}

func mintFact(t *testing.T) cert.Signed {
	t.Helper()
	f := relayOf(t, "Mint")
	to, ok := base58Key(f.Params[1]["v_string"].(string))
	if !ok {
		t.Fatal("to")
	}
	tx, _ := hexWord(f.str(4))
	amount, _ := units.ParseCsUSDC(f.Params[2]["v_big_decimal"].(string))
	price, _ := units.ParseCsUSDC(f.Params[3]["v_big_decimal"].(string))
	fact, err := cert.NewMint(uint64(f.Params[0]["v_long"].(float64)), to, amount, price, tx)
	if err != nil {
		t.Fatal(err)
	}
	return cert.Signed{Fact: fact, Sigs: sigsOf(t, f.str(5))}
}

func TestMintParams(t *testing.T) {
	h, n := newStub(t)
	m := NewMint(n, signer, address0, maxFee())
	f := relayOf(t, "Mint")
	s := mintFact(t)
	if err := m.Mint(ctx, s.Fact, s.Sigs); err != nil {
		t.Fatal(err)
	}
	want := []*general.Variant{num(int64(f.Params[0]["v_long"].(float64))), str(f.str(1)),
		dec(f.Params[2]["v_big_decimal"].(string)), dec(f.Params[3]["v_big_decimal"].(string)), str(f.str(4)), str(f.str(5))}
	wantParams(t, h.sentCalls()[0], "mint", want...)
	if a := *params(h.sentCalls()[0])[2].VBigDecimal; len(a) < 8 || a[len(a)-7] != '.' {
		t.Fatalf("amount %s not at scale 6", a)
	}
	if l := len(f.str(5)); l%132 != 0 || !strings.HasPrefix(f.str(5), "0x") {
		t.Fatalf("sigs of %d characters", l)
	}
	answerGetter(h, "ok 1 0")
	got, err := m.ReportMintSigs(ctx, s.Fact, s.Sigs)
	if err != nil || got != "ok 1 0" {
		t.Fatal(got, err)
	}
	wantParams(t, h.sentCalls()[1], "reportMintSigs", want...)
	if err := m.Mint(ctx, signedOf(t, relayOf(t, "Burn")).Fact, s.Sigs); err == nil {
		t.Fatal("a Burn minted")
	}
}

func TestPauseByMinusOne(t *testing.T) {
	seen := map[uint8]bool{}
	for _, l := range answers(t, "token", "getPause") {
		p, err := pauseState(ret(l))
		if err != nil {
			t.Fatal(err)
		}
		f := strings.Split(ret(l), "|")
		if p.HasBy != (f[2] != "-1") || p.HasSecond != (f[3] != "-1") || !p.HasBy && p.By != ([32]byte{}) {
			t.Fatalf("%s: %+v", ret(l), p)
		}
		seen[p.Kind] = true
		if p.Kind == 0 && (p.HasBy || p.SinceMs != -1) {
			t.Fatalf("%s: %+v", ret(l), p)
		}
		if _, err := pauseState(ret(l) + "|0"); !errors.Is(err, ErrAnswer) {
			t.Fatal("extra field accepted")
		}
	}
	for k := uint8(0); k <= 2; k++ {
		if !seen[k] {
			t.Fatalf("no fixture of kind %d", k)
		}
	}
}

// pauseStub is Token's copy and pause getter, with a call history the test writes.
type pauseStub struct {
	*stub
	member, other [32]byte
	state         string
	copySet       string
	id            int64
}

func newPauseStub(t *testing.T) (*pauseStub, Token, *memStore) {
	h, n := newStub(t)
	set := answers(t, "token", "getSignerSet")
	cs, err := copySet(ret(set[len(set)-1]))
	if err != nil {
		t.Fatal(err)
	}
	p := &pauseStub{stub: h, member: cs.Members[0].NodeWallet, other: [32]byte{9}, state: "0|0|-1|-1|-1|-1", id: 10,
		copySet: ret(set[len(set)-1])}
	h.setFlow(func(tx *api.Transaction) *api.TransactionFlowResult_ {
		switch tx.SmartContract.Method {
		case "getSignerSet":
			p.mu.Lock()
			defer p.mu.Unlock()
			return success(str(p.copySet))
		case "getPause":
			p.mu.Lock()
			defer p.mu.Unlock()
			return success(str(p.state))
		}
		return nil
	})
	st := &memStore{}
	tr := NewTimedReader(n, signer, maxFee(), st, 500, nil)
	return p, NewToken(n, signer, address0, maxFee(), WithTimed(tr)), st
}

// add puts a call at the head of the history.
func (p *pauseStub) add(method string, source [32]byte, state api.SmartOperationState) *api.SealedTransaction {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.id++
	row := &api.SealedTransaction{
		ID: &api.TransactionId{PoolSeq: p.id},
		Trxn: &api.Transaction{Source: source[:], Target: address0[:], Amount: &general.Amount{}, Balance: &general.Amount{},
			Fee: &api.AmountCommission{}, Type: api.TransactionType_TT_ContractCall,
			SmartContract: &api.SmartContractInvocation{Method: method},
			SmartInfo: &api.SmartTransInfo{VSmartExecution: &api.SmartExecutionTransInfo{Method: method, State: state,
				StateTransaction: &api.TransactionId{PoolSeq: p.id, Index: 1}}}},
	}
	p.history = append([]*api.SealedTransaction{row}, p.history...)
	p.head = p.id + 1 // the node's last block is past the call's outcome
	return row
}

func (p *pauseStub) pauseReads() int {
	n := 0
	for _, tx := range p.readCalls() {
		if tx.SmartContract.Method == "getPause" {
			n++
		}
	}
	return n
}

func (p *pauseStub) set(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state = s
}

func TestPauseReadOnlyAfterMemberPauseCall(t *testing.T) {
	p, token, _ := newPauseStub(t)
	check := func(reads int, kind uint8) PauseState {
		t.Helper()
		got, err := token.Pause(ctx)
		if err != nil || got.Kind != kind || p.pauseReads() != reads {
			t.Fatalf("kind %d reads %d err %v, want kind %d reads %d", got.Kind, p.pauseReads(), err, kind, reads)
		}
		return got
	}
	p.add("transfer", p.member, api.SmartOperationState_SOS_Success)
	check(1, 0) // at start
	check(1, 0) // nothing new: no read
	p.add("pause", p.other, api.SmartOperationState_SOS_Failed)
	check(1, 0) // a failed call of a non-member
	p.add("pause", p.member, api.SmartOperationState_SOS_Failed)
	check(1, 0) // a failed call causes no read
	row := p.add("pause", p.member, api.SmartOperationState_SOS_Pending)
	check(1, 0) // no outcome yet
	p.add("transfer", p.member, api.SmartOperationState_SOS_Success)
	check(1, 0)
	full := int64(1_700_000_000_000) + 3_600_000
	wallet := hexutil.Encode(p.member[:])
	p.set(fmt.Sprintf("2|1|%s|%s|1700000000000|%d", wallet, wallet, full))
	p.mu.Lock()
	row.Trxn.SmartInfo.VSmartExecution.State = api.SmartOperationState_SOS_Success
	p.mu.Unlock()
	check(2, 2) // the pending call landed: one read
	check(2, 2)
	p.mu.Lock()
	p.nowMs = full - 1
	p.mu.Unlock()
	check(2, 2)
	p.mu.Lock()
	p.nowMs = full
	p.mu.Unlock()
	got := check(2, 1) // past fullUntil: single, computed
	if !got.HasSecond || got.FullUntilMs != full {
		t.Fatalf("%+v", got)
	}
	p.set("0|1|-1|-1|-1|-1")
	p.add("approveUnpause", p.member, api.SmartOperationState_SOS_Success)
	check(3, 0)
	check(3, 0)

	p.mu.Lock()
	p.histErr = true
	p.mu.Unlock()
	if _, err := token.Pause(ctx); err == nil {
		t.Fatal("unreadable history read as a state")
	}
}

func TestPauseFailedReadIsTriedAgain(t *testing.T) {
	p, token, _ := newPauseStub(t)
	if _, err := token.Pause(ctx); err != nil {
		t.Fatal(err)
	}
	p.add("pause", p.member, api.SmartOperationState_SOS_Success)
	p.set("not a state")
	if _, err := token.Pause(ctx); !errors.Is(err, ErrAnswer) {
		t.Fatal(err)
	}
	wallet := hexutil.Encode(p.member[:])
	p.set("1|1|" + wallet + "|-1|1700000000000|-1")
	p.later(time.Minute)
	got, err := token.Pause(ctx)
	if err != nil || got.Kind != 1 || p.pauseReads() != 3 {
		t.Fatal(got, err, p.pauseReads())
	}
}

func TestBandDayCertDoneFromState(t *testing.T) {
	h, n := newStub(t)
	e := NewExchange(n, signer, address0, maxFee())
	states := answers(t, "exchange", "getState")
	last := ret(states[len(states)-1])
	held, err := strconv.ParseInt(strings.Split(last, "|")[5], 10, 64)
	if err != nil || held < 0 {
		t.Fatal(last)
	}
	answerGetter(h, last)
	for day, want := range map[int64]string{held - 1: "applied", held: "applied", held + 1: "none"} {
		got, err := e.CertDone(ctx, cert.BandDay, strconv.FormatInt(day, 10))
		if err != nil || got.State != want {
			t.Fatalf("day %d: %+v %v", day, got, err)
		}
	}
	if len(h.sentCalls()) != 0 || h.reads("getCertDone") != 0 {
		t.Fatal("a timed read or a getCertDone was made")
	}
}

type memStore struct {
	count int
	fee   units.CS
}

func (m *memStore) TimedReads(uint64) (int, units.CS, error) { return m.count, m.fee, nil }
func (m *memStore) AddTimedRead(_ uint64, fee units.CS) (int, error) {
	m.count, m.fee = m.count+1, m.fee+fee
	return m.count, nil
}

func TestTimedBudget(t *testing.T) {
	h, n := newStub(t)
	sums := ret(answers(t, "exchange", "getBandDay")[0])
	day, err := strconv.ParseUint(strings.Split(sums, "|")[0], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	h.setFlow(func(tx *api.Transaction) *api.TransactionFlowResult_ {
		r := success(str("1|0|0|0|0|0"))
		if tx.SmartContract.Method == "getBandDay" {
			r = success(str(sums))
		}
		r.Fee = &general.Amount{Fraction: 20_000_000_000_000_000}
		return r
	})
	st := &memStore{count: 499}
	var alarms []string
	tr := NewTimedReader(n, signer, maxFee(), st, 500, func(a string) { alarms = append(alarms, a) })
	e := NewExchange(n, signer, address0, maxFee(), WithTimed(tr))
	if _, err := e.BandDay(ctx, day); err != nil { // read 500
		t.Fatal(err)
	}
	if st.count != 500 || st.fee != 20_000 || len(alarms) != 0 {
		t.Fatal(st.count, st.fee, alarms)
	}
	if _, err := e.BandDay(ctx, day); !errors.Is(err, ErrTimedBudget) { // read 501
		t.Fatal(err)
	}
	if st.count != 500 || len(alarms) != 1 || alarms[0] != "timed-reads" || len(h.sentCalls()) != 1 {
		t.Fatal(st.count, alarms)
	}
	// an essential read is still made above the budget
	v, err := tr.read(ctx, address0, "getPause", true)
	if err != nil || *v.VString != "1|0|0|0|0|0" || st.count != 501 || len(alarms) != 2 {
		t.Fatal(err, st.count, alarms)
	}
	if _, err := NewExchange(n, signer, address0, maxFee()).BandDay(ctx, day); !errors.Is(err, ErrNoTimedReader) {
		t.Fatal(err)
	}
}

func TestPlainReadOfTimedGetterPanics(t *testing.T) {
	_, n := newStub(t)
	c := newConn(n, signer, address0, maxFee(), cert.TargetToken, nil, nil)
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	_, _ = c.text(ctx, "getTime")
}

func TestCertDoneDecodes(t *testing.T) {
	h, n := newStub(t)
	token := NewToken(n, signer, address0, maxFee())
	seen := map[string]bool{}
	for _, contract := range []string{"token", "mint", "custody", "bonds", "exchange", "attest", "tally", "rewards", "gov", "registry"} {
		for _, l := range getterLines(t, contract, "getCertDone") {
			if s, ok := l.Ret.(string); ok {
				got, err := certDone(s)
				if err != nil {
					t.Fatal(err)
				}
				seen[got.State] = true
			}
		}
	}
	if !seen["applied"] || !seen["none"] || !seen["received"] || !seen["pending"] {
		t.Fatalf("fixtures hold %v", seen)
	}
	// late and stale are the other words of the contracts' receipt (lib/Chan.java)
	for answer, want := range map[string]CertDone{
		"none": {State: "none"}, "applied": {State: "applied"}, "late": {State: "late"},
		"received": {State: "received"}, "stale": {State: "stale"},
		"pending 1765756800000": {State: "pending", UntilMs: 1765756800000},
	} {
		answerGetter(h, answer)
		got, err := token.CertDone(ctx, cert.Burn, "3")
		if err != nil || got != want {
			t.Fatalf("%q: %+v %v", answer, got, err)
		}
	}
	answerGetter(h, "pending")
	if got, err := token.CertDone(ctx, cert.Payout, "3:0"); err != nil || got != (CertDone{State: "pending"}) || !got.Waiting() {
		t.Fatalf("bare pending: %+v %v", got, err)
	}
	if got, err := certDone("pending 5"); err != nil || got.Waiting() {
		t.Fatalf("dated pending: %+v %v", got, err)
	}
	for _, bad := range []string{"", "done", "pending ", "pending x", "applied "} {
		if _, err := certDone(bad); !errors.Is(err, ErrAnswer) {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestTextGetters(t *testing.T) {
	h, n := newStub(t)
	timed := WithTimed(NewTimedReader(n, signer, maxFee(), &memStore{}, 500, nil))
	token := NewToken(n, signer, address0, maxFee(), timed)
	mint := NewMint(n, signer, address0, maxFee())
	custody := NewCustody(n, signer, address0, maxFee())
	bonds := NewBonds(n, signer, address0, maxFee())
	exchange := NewExchange(n, signer, address0, maxFee(), timed)

	cases := []struct {
		contract, getter string
		get              func(l getterLine) (any, error)
	}{
		{"token", "getBurn", func(l getterLine) (any, error) {
			v, _, err := token.Burn(ctx, argLong(l))
			return v, err
		}},
		{"token", "getCredit", func(l getterLine) (any, error) {
			v, _, err := token.Credit(ctx, argLong(l))
			return v, err
		}},
		{"mint", "getOrder", func(l getterLine) (any, error) {
			v, _, err := mint.Order(ctx, argLong(l))
			return v, err
		}},
		{"mint", "getMint", func(l getterLine) (any, error) { return mint.MintRecord(ctx, argLong(l)) }},
		{"mint", "getMismatch", func(l getterLine) (any, error) {
			v, _, err := mint.Mismatch(ctx)
			return v, err
		}},
		{"custody", "getWithdrawal", func(l getterLine) (any, error) {
			v, _, err := custody.Withdrawal(ctx, argLong(l))
			return v, err
		}},
		{"custody", "getFalseClaim", func(l getterLine) (any, error) {
			v, _, err := custody.FalseClaim(ctx, argLong(l))
			return v, err
		}},
		{"bonds", "getBond", func(l getterLine) (any, error) {
			k, _ := base58Key(argString(l))
			v, _, err := bonds.Bond(ctx, k)
			return v, err
		}},
		{"bonds", "getSlash", func(l getterLine) (any, error) {
			v, _, err := bonds.Slash(ctx, argLong(l))
			return v, err
		}},
		{"bonds", "getKey", func(l getterLine) (any, error) {
			v, _, err := bonds.Key(ctx, common.HexToAddress(argString(l)))
			return v, err
		}},
		{"exchange", "getDebit", func(l getterLine) (any, error) {
			v, _, err := exchange.Debit(ctx, argLong(l))
			return v, err
		}},
		{"exchange", "getBandDay", func(l getterLine) (any, error) { return exchange.BandDay(ctx, argLong(l)) }},
		{"exchange", "getCreditApplied", func(l getterLine) (any, error) { return exchange.CreditApplied(ctx, argLong(l)) }},
		{"exchange", "getPot", func(l getterLine) (any, error) { return exchange.Pot(ctx, argLong(l)) }},
		{"bonds", "getBounds", func(getterLine) (any, error) {
			used, bound, err := bonds.KeyTable(ctx)
			if err == nil && bound != 2048 {
				err = errors.New("keys bound")
			}
			return used, err
		}},
		{"exchange", "getBounds", func(getterLine) (any, error) {
			used, bound, err := exchange.ClaimSlots(ctx)
			if err == nil && bound != 1024 {
				err = errors.New("claims bound")
			}
			return used, err
		}},
		{"exchange", "getMarket", func(l getterLine) (any, error) { return exchange.Market(ctx) }},
		{"exchange", "getCreditWindow", func(l getterLine) (any, error) { return exchange.CreditWindow(ctx) }},
		{"token", "getShortfalls", func(l getterLine) (any, error) { return token.Shortfalls(ctx) }},
		{"token", "getOpenCredits", func(l getterLine) (any, error) { return token.OpenCredits(ctx) }},
		{"token", "getDebits", func(l getterLine) (any, error) { return token.Debits(ctx) }},
		{"token", "getEpoch", func(l getterLine) (any, error) { return token.Epoch(ctx) }},
		{"token", "getOrdersApplied", func(l getterLine) (any, error) { return token.OrdersApplied(ctx) }},
		{"token", "getFlag", func(l getterLine) (any, error) { return token.Flag(ctx, [32]byte{1}, 16) }},
		{"bonds", "getReserve", func(l getterLine) (any, error) { return bonds.Reserve(ctx) }},
		{"bonds", "getState", func(l getterLine) (any, error) { return bonds.Health(ctx) }},
	}
	for _, c := range cases {
		for _, l := range answers(t, c.contract, c.getter) {
			answerGetter(h, ret(l))
			if _, err := c.get(l); err != nil && !(errors.Is(err, ErrNoRecord) && ret(l) == "") {
				t.Fatalf("%s.%s %q: %v", c.contract, c.getter, ret(l), err)
			}
			for _, bad := range []string{ret(l) + "|0", ret(l)[:strings.LastIndex(ret(l), "|")]} {
				answerGetter(h, bad)
				if _, err := c.get(l); !errors.Is(err, ErrAnswer) {
					t.Fatalf("%s.%s: %q: %v", c.contract, c.getter, bad, err)
				}
			}
		}
	}
}

func TestListGetters(t *testing.T) {
	h, n := newStub(t)
	token := NewToken(n, signer, address0, maxFee())
	mint := NewMint(n, signer, address0, maxFee())
	custody := NewCustody(n, signer, address0, maxFee())
	exchange := NewExchange(n, signer, address0, maxFee())
	cases := []struct {
		contract, getter string
		get              func() (int, error)
	}{
		{"token", "getBurnsFrom", func() (int, error) { v, err := token.BurnsFrom(ctx, 0, 100); return len(v), err }},
		{"token", "getCreditsFrom", func() (int, error) { v, err := token.CreditsFrom(ctx, 0, 100); return len(v), err }},
		{"mint", "getOrdersFrom", func() (int, error) { v, err := mint.OrdersFrom(ctx, 0, 100); return len(v), err }},
		{"custody", "getWithdrawalsFrom", func() (int, error) { v, err := custody.WithdrawalsFrom(ctx, 0, 100); return len(v), err }},
		{"custody", "getSignerHistory", func() (int, error) { v, err := custody.SignerHistory(ctx, 0, 100); return len(v), err }},
		{"exchange", "getDebitsFrom", func() (int, error) { v, err := exchange.DebitsFrom(ctx, 0, 100); return len(v), err }},
		{"exchange", "getClaims", func() (int, error) { v, err := exchange.Claims(ctx, 0, 100); return len(v), err }},
	}
	for _, c := range cases {
		for _, l := range answers(t, c.contract, c.getter) {
			answerGetter(h, ret(l))
			got, err := c.get()
			if err != nil || got != strings.Count(ret(l), "\n")+1 {
				t.Fatalf("%s.%s: %d %v", c.contract, c.getter, got, err)
			}
		}
		answerGetter(h, "")
		if got, err := c.get(); err != nil || got != 0 {
			t.Fatalf("%s.%s of nothing: %d %v", c.contract, c.getter, got, err)
		}
	}
	answerGetter(h, strings.Repeat("\n", 200))
	if _, err := token.BurnsFrom(ctx, 0, 100); !errors.Is(err, ErrAnswer) {
		t.Fatal(err)
	}
	if _, err := token.BurnsFrom(ctx, 0, 101); err == nil {
		t.Fatal("101 records asked")
	}
}

func TestScalarGetters(t *testing.T) {
	h, n := newStub(t)
	token := NewToken(n, signer, address0, maxFee())
	exchange := NewExchange(n, signer, address0, maxFee())
	custody := NewCustody(n, signer, address0, maxFee())
	for _, l := range getterLines(t, "token", "balanceOf") {
		h.setFlow(func(*api.Transaction) *api.TransactionFlowResult_ { return success(dec(ret(l))) })
		got, err := token.BalanceOf(ctx, [32]byte{5})
		if err != nil || got.String() != ret(l) {
			t.Fatal(got, err)
		}
	}
	h.setFlow(func(*api.Transaction) *api.TransactionFlowResult_ { return success(dec("-1.000000")) })
	if _, err := token.TotalSupply(ctx); !errors.Is(err, ErrAnswer) {
		t.Fatal(err)
	}
	h.setFlow(func(*api.Transaction) *api.TransactionFlowResult_ { return success(str("1")) })
	if _, err := token.TotalSupply(ctx); !errors.Is(err, ErrAnswer) {
		t.Fatal("a String taken as a BigDecimal", err)
	}
	for _, l := range getterLines(t, "exchange", "getNextDebitId") {
		h.setFlow(func(*api.Transaction) *api.TransactionFlowResult_ { return success(num(int64(l.Ret.(float64)))) })
		if got, err := exchange.NextDebitID(ctx); err != nil || got != uint64(l.Ret.(float64)) {
			t.Fatal(got, err)
		}
	}
	h.setFlow(func(*api.Transaction) *api.TransactionFlowResult_ { return success(num(-1)) })
	if _, err := custody.NextWithdrawalID(ctx); !errors.Is(err, ErrAnswer) {
		t.Fatal(err)
	}
}

func TestCommonGetters(t *testing.T) {
	h, n := newStub(t)
	token := NewToken(n, signer, address0, maxFee())
	for _, l := range answers(t, "token", "getSignerSet") {
		answerGetter(h, ret(l))
		set, err := token.CopySet(ctx, -1)
		if err != nil || len(set.Members) != strings.Count(strings.Split(ret(l), "|")[2], ",")+1 {
			t.Fatal(set, err)
		}
	}
	answerGetter(h, "")
	if set, err := token.CopySet(ctx, -1); err != nil || len(set.Members) != 0 {
		t.Fatal(set, err)
	}
	if _, ok, err := token.Genesis(ctx); err != nil || ok {
		t.Fatal(ok, err)
	}
	for _, l := range answers(t, "token", "getGenesis") {
		answerGetter(h, ret(l))
		g, ok, err := token.Genesis(ctx)
		if err != nil || !ok || hexutil.Encode(g[:]) != ret(l) {
			t.Fatal(g, ok, err)
		}
	}
	for _, l := range answers(t, "token", "getSnapshot") {
		answerGetter(h, ret(l))
		snaps, err := token.Snapshot(ctx)
		if err != nil || len(snaps) == 0 || len(snaps[len(snaps)-1].Words) != 21 {
			t.Fatal(err)
		}
		f := strings.Split(strings.Split(ret(l), "\n")[0], "|")
		if f[7] == "-1" && snaps[0].Words[6] != [32]byte(bytes.Repeat([]byte{0xff}, 32)) {
			t.Fatalf("copy nonce -1 = %x", snaps[0].Words[6])
		}
	}
	// JSON snapshots of the four JSON contracts
	for contract, words := range map[string]int{"registry": 24, "tally": 13, "rewards": 17, "gov": 21} {
		for _, l := range answers(t, contract, "getSnapshot") {
			snaps, err := snapshots(ret(l), true, words)
			if err != nil || ret(l) != "[]" && len(snaps) == 0 {
				t.Fatal(contract, err)
			}
		}
	}
	for contract, words := range map[string]int{"token": 21, "mint": 16, "custody": 12, "bonds": 15, "exchange": 15, "attest": 13} {
		for _, l := range answers(t, contract, "getSnapshot") {
			if _, err := snapshots(ret(l), false, words); err != nil {
				t.Fatal(contract, err)
			}
			if _, err := snapshots(ret(l), false, words+1); !errors.Is(err, ErrAnswer) {
				t.Fatal(contract, "word count not checked")
			}
		}
	}
	for _, c := range []struct {
		contract string
		common   Common
		n        int
	}{{"token", token, 5}, {"mint", NewMint(n, signer, address0, maxFee()), 7},
		{"custody", NewCustody(n, signer, address0, maxFee()), 2}, {"bonds", NewBonds(n, signer, address0, maxFee()), 2},
		{"exchange", NewExchange(n, signer, address0, maxFee()), 5}} {
		for _, l := range answers(t, c.contract, "getParams") {
			answerGetter(h, ret(l))
			p, err := c.common.Params(ctx)
			if err != nil || len(p) != c.n {
				t.Fatal(c.contract, p, err)
			}
		}
		answerGetter(h, "1|2|3|4|5|6|7|8")
		if _, err := c.common.Params(ctx); !errors.Is(err, ErrAnswer) {
			t.Fatal(c.contract, err)
		}
	}
	for _, l := range answers(t, "rewards", "getParams") {
		answerGetter(h, ret(l))
		p, err := token.Params(ctx)
		if err != nil || p["ownerShare"] == "" || p["versions"] == "" {
			t.Fatal(p, err)
		}
	}
	for _, l := range answers(t, "token", "getVaultView") {
		answerGetter(h, ret(l))
		v, hour, err := token.VaultView(ctx)
		if strings.HasPrefix(ret(l), "-1|") {
			if !errors.Is(err, ErrNoRecord) {
				t.Fatal(err)
			}
		} else if err != nil || hour == 0 || v.Cap == 0 {
			t.Fatal(v, hour, err)
		}
	}
	answerGetter(h, "3|0")
	if s, err := token.StateRaw(ctx); err != nil || s != "3|0" {
		t.Fatal(s, err)
	}
	h.nowMs = 1_700_000_123_000
	if now, err := token.Time(ctx); err != nil || now != 1_700_000_123_000 || h.reads("getTime") != 0 {
		t.Fatal(now, err)
	}
}

func TestChannelsDecodeTextAndJSON(t *testing.T) {
	for _, l := range answers(t, "registry", "getChannels") {
		fromJSON, err := channels(ret(l), true)
		if err != nil || len(fromJSON) != 11 {
			t.Fatal(err)
		}
		var rows []struct {
			Channel, Role, Acc string
			Counter            uint64
		}
		if err := json.Unmarshal([]byte(ret(l)), &rows); err != nil {
			t.Fatal(err)
		}
		var text []string
		for _, r := range rows {
			text = append(text, fmt.Sprintf("%s|%s|%d|%s", r.Channel, r.Role, r.Counter, r.Acc))
		}
		fromText, err := channels(strings.Join(text, "\n"), false)
		if err != nil || !slices.Equal(fromText, fromJSON) {
			t.Fatal(fromText, err)
		}
	}
	for _, l := range answers(t, "token", "getChannels") {
		got, err := channels(ret(l), false)
		if err != nil || len(got) != 7 {
			t.Fatal(got, err)
		}
	}
	for _, bad := range []string{"a|source|1", "a|both|1|0x" + strings.Repeat("0", 64), "[1]"} {
		if _, err := channels(bad, false); !errors.Is(err, ErrAnswer) {
			t.Fatal(bad)
		}
	}
	if _, err := channels(`[{"channel":"a","role":"source","counter":1,"acc":"0x00","x":1}]`, true); !errors.Is(err, ErrAnswer) {
		t.Fatal("unknown field accepted")
	}
}

func TestOrderFactMatchesCert(t *testing.T) {
	f := relayOf(t, "MintOrder")
	want, err := cert.Parse(cert.MintOrder, f.str(1), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range answers(t, "mint", "getOrder") {
		if ret(l) == "" || strings.Split(ret(l), "|")[0] != want.Fields[0] {
			continue
		}
		o, err := parseOne(ret(l), 6, fillOrder)
		if err != nil || o.Fact().FieldsText() != want.FieldsText() {
			t.Fatal(o.Fact().FieldsText(), want.FieldsText(), err)
		}
		return
	}
	t.Fatal("no order fixture for the relayed id")
}

func TestFalseClaimFactMatchesCert(t *testing.T) {
	f := relayOf(t, "FalseClaim")
	want, err := cert.Parse(cert.FalseClaim, f.str(1), "")
	if err != nil {
		t.Fatal(err)
	}
	h, n := newStub(t)
	c := NewCustody(n, signer, address0, maxFee())
	l := answers(t, "custody", "getFalseClaim")[0]
	answerGetter(h, ret(l))
	got, ok, err := c.FalseClaim(ctx, argLong(l))
	if err != nil || !ok || got.Fact().FieldsText() != want.FieldsText() || got.Fact().Type != cert.FalseClaim {
		t.Fatal(got.Fact().FieldsText(), want.FieldsText(), err)
	}
}

func TestBurnLeafIsStructHash(t *testing.T) {
	bridge := [32]byte{0xbb}
	l := answers(t, "token", "getBurn")[0]
	b, err := parseOne(ret(l), 8, fillBurn)
	if err != nil {
		t.Fatal(err)
	}
	f, err := cert.NewBurn(b.ID, b.Kind, b.From, b.To, b.Amount, b.CreditsTo, b.Fallback)
	if err != nil || b.Leaf(bridge) != f.StructHash(bridge) {
		t.Fatal(err)
	}
	// the field texts are those the harness relayed for the same id
	relayed := relayOf(t, "Burn")
	if relayed.str(1) != f.FieldsText() {
		t.Fatalf("%s, relayed %s", f.FieldsText(), relayed.str(1))
	}
}

func TestCreditLeafIgnoresResidual(t *testing.T) {
	bridge := [32]byte{0xbb}
	l := answers(t, "token", "getCredit")[0]
	c, err := parseOne(ret(l), 7, fillCredit)
	if err != nil {
		t.Fatal(err)
	}
	other := c
	other.Residual, other.TimeMs = c.Residual+1, c.TimeMs+1
	f, err := cert.NewExchangeCredit(c.ID, c.Kind, c.Wallet, c.Amount, c.Price)
	if err != nil || c.Leaf(bridge) != other.Leaf(bridge) || c.Leaf(bridge) != f.StructHash(bridge) {
		t.Fatal(err)
	}
}

func TestDebitLeafBytes(t *testing.T) {
	for _, l := range answers(t, "exchange", "getDebit") {
		d, err := parseOne(ret(l), 6, fillDebit)
		if err != nil {
			t.Fatal(err)
		}
		f := strings.Split(ret(l), "|")
		var data []byte
		word := func(s string) {
			v, _ := new(big.Int).SetString(s, 10)
			var w [32]byte
			v.FillBytes(w[:])
			data = append(data, w[:]...)
		}
		word(f[0])
		word(f[1])
		word(f[2])
		data = append(data, d.Wallet[:]...)
		word(strings.TrimLeft(strings.Replace(f[4], ".", "", 1), "0"))
		if d.Leaf() != [32]byte(crypto.Keccak256(data)) || len(data) != 160 {
			t.Fatalf("%s", ret(l))
		}
	}
}

func TestWithdrawalClaimKind0ZeroFields(t *testing.T) {
	l := answers(t, "custody", "getWithdrawal")[0]
	w, err := parseOne(ret(l), 9, fillWithdrawal)
	if err != nil {
		t.Fatal(err)
	}
	c := w.Claim()
	if w.Kind != 0 || c.CreditsTo != ([32]byte{}) || c.Fallback != (common.Address{}) || c.WithdrawalID != w.ID ||
		c.Amount.Int64() != int64(w.Amount) || c.To != w.To {
		t.Fatalf("%+v", c)
	}
	f := strings.Split(ret(l), "|")
	f[4] = b58([32]byte{3})
	if _, err := parseOne(strings.Join(f, "|"), 9, fillWithdrawal); !errors.Is(err, ErrAnswer) {
		t.Fatal("kind 0 with creditsTo accepted")
	}
}

func TestMaxFeeAtLeast003(t *testing.T) {
	_, n := newStub(t)
	for name, make := range map[string]func(uint16){
		"token":    func(f uint16) { NewToken(n, signer, address0, f) },
		"mint":     func(f uint16) { NewMint(n, signer, address0, f) },
		"custody":  func(f uint16) { NewCustody(n, signer, address0, f) },
		"bonds":    func(f uint16) { NewBonds(n, signer, address0, f) },
		"exchange": func(f uint16) { NewExchange(n, signer, address0, f) },
	} {
		make(credits.EncodeMaxFee(0.03))
		make(credits.EncodeMaxFee(0.1))
		for _, fee := range []uint16{0, credits.EncodeMaxFee(0.0299), credits.EncodeMaxFee(0.01), 0xffff} {
			func() {
				defer func() {
					if recover() == nil {
						t.Fatalf("%s accepts fee %#x", name, fee)
					}
				}()
				make(fee)
			}()
		}
	}
}

func TestSendingMethodParams(t *testing.T) {
	h, n := newStub(t)
	token := NewToken(n, signer, address0, maxFee())
	bonds := NewBonds(n, signer, address0, maxFee())
	custody := NewCustody(n, signer, address0, maxFee())
	exchange := NewExchange(n, signer, address0, maxFee())
	wallet := [32]byte{7}
	sig := [65]byte{1, 2}
	sigHex := hexutil.Encode(sig[:])
	evm := common.HexToAddress("0x00000000000000000000000000000000000000aa")
	bind := BindArgs{NodeWallet: wallet, EvmWallet: evm, EvmSigner: evm, CsReturn: [32]byte{8}, Nonce: 3, WalletSig: sig}
	evmHex := hexutil.Encode(evm[:])
	run := func(err error, method string, want ...*general.Variant) {
		t.Helper()
		if err != nil {
			t.Fatal(method, err)
		}
		sent := h.sentCalls()
		wantParams(t, sent[len(sent)-1], method, want...)
	}
	run(token.PauseCall(ctx, "why"), "pause", str("why"))
	run(token.ApproveUnpause(ctx, 2, true), "approveUnpause", num(2), credits.VBool(true))
	run(token.Register(ctx), "register")
	run(bonds.BindBond(ctx, bind), "bindBond", str(b58(wallet)), str(evmHex), str(evmHex), str(b58([32]byte{8})), num(3),
		str(sigHex), str(""))
	bind.SignerSig = sig[:]
	run(bonds.BindUpdate(ctx, bind), "bindUpdate", str(b58(wallet)), str(evmHex), str(b58([32]byte{8})), num(3),
		str(sigHex), str(sigHex))
	run(bonds.LockBond(ctx), "lockBond")
	run(bonds.LeaveBond(ctx, wallet, 4, sig), "leaveBond", str(b58(wallet)), num(4), str(sigHex))
	run(bonds.WithdrawBondDeposit(ctx), "withdrawBondDeposit")
	run(bonds.WithdrawBond(ctx), "withdrawBond")
	run(bonds.ReleaseExcessBond(ctx, wallet), "releaseExcessBond", str(b58(wallet)))
	run(bonds.PayReserve(ctx, 5, 2), "payReserve", num(5), credits.VInt(2))
	run(bonds.Appeal(ctx, 6, [32]byte{0xab}), "appeal", num(6), str(hexWordText([32]byte{0xab})))
	run(bonds.ReturnSlash(ctx, 6), "returnSlash", num(6))
	run(exchange.DeliverCs(ctx, wallet), "deliverCs", str(b58(wallet)))

	h.setFlow(func(*api.Transaction) *api.TransactionFlowResult_ { return success(num(9)) })
	id, err := bonds.SlashUnbound(ctx, wallet)
	run(err, "slashUnbound", str(b58(wallet)))
	falseID, err := custody.ProveFalseSignature(ctx, Proof{ID: 1, To: evm, Amount: 50_000_000, Sig: sig})
	run(err, "proveFalseSignature", num(1), credits.VInt(0), str(evmHex), dec("50.000000"), str(""), str(""), str(sigHex), str(""))
	if id != 9 || falseID != 9 {
		t.Fatal(id, falseID)
	}
	_, err = custody.ProveFalseSignature(ctx, Proof{ID: 2, Kind: 1, To: evm, Amount: 1, CreditsTo: [32]byte{8},
		Fallback: evm, Sig: sig, MerklePath: []byte{1, 2}})
	run(err, "proveFalseSignature", num(2), credits.VInt(1), str(evmHex), dec("0.000001"), str(b58([32]byte{8})), str(evmHex),
		str(sigHex), str("0x0102"))

	before := len(h.sentCalls())
	if err := bonds.PayBond(ctx, units.CS(100_000_000_000)); err != nil {
		t.Fatal(err)
	}
	tx := h.sentCalls()[before]
	if tx.SmartContract != nil || tx.Amount.Integral != 100_000 || !strings.Contains(string(tx.UserFields), "bond") {
		t.Fatalf("%+v", tx)
	}
	if err := bonds.PayBond(ctx, 0); err == nil {
		t.Fatal("zero payment sent")
	}
}
