package cert

import (
	"crypto/ecdsa"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

func must(f Fact, err error) Fact {
	if err != nil {
		panic(err)
	}
	return f
}

// w is a 32-byte wallet with the last byte b and a fixed first byte, so that the raw order is the order of b.
func w(b byte) [32]byte { return [32]byte{0: 1, 31: b} }

func b58(k [32]byte) string { return base58.Encode(k[:]) }

func addr(b byte) common.Address { return common.Address{19: b} }

func member(b byte) Member {
	return Member{Signer: addr(b), NodeWallet: w(b), EvmWallet: addr(b + 100)}
}

func set(n int) []Member {
	out := make([]Member, n)
	for i := range out {
		out[i] = member(byte(i + 1))
	}
	return out
}

func genesis() GenesisValues {
	return GenesisValues{Token: w(1), Custody: w(2), Exchange: w(3), Attest: w(4), Tally: w(5), Gov: w(6),
		Bonds: w(7), Mint: w(8), Rewards: w(9), Vault: addr(200), Cap: 1, DailyCap: 1, ConservativePrice: 1, T0: 1}
}

// one builds one valid fact of every type, in catalogue order.
func one() []Fact {
	return []Fact{
		must(NewSignerSet(2, set(3), true)),
		must(NewGenesis(genesis(), set(3), []string{"1.0.0"})),
		must(NewVaultView(100, VaultValues{})),
		must(NewMint(7, w(1), 100, 3, w(2))),
		must(NewBurn(4, 1, w(1), addr(1), 5, w(2), addr(2))),
		must(NewExchangeCredit(6, 0, w(1), 5, 3)),
		must(NewExchangeDebits(11, 11, []Debit{{ID: 11, CreditID: 7, Wallet: w(1), Amount: 1}})),
		must(NewSlashed(SlashValues{SlashID: 2, NodeWallet: w(1), Signer: addr(1), SlashedAt: 1, Prover: w(2), ReserveCS: 3})),
		must(NewRelayerFlag(TargetMint, 3, w(5), 8, true, 9)),
		must(NewRelayerStatus(StatusValues{Seq: 9, RelayerID: 4, NodeWallet: w(6), Status: 1})),
		must(NewConditionsDay(20454, []uint64{2, 1})),
		must(NewVoteOutcome(3, 1000, true, 2000)),
		must(NewBootstrapConditions(20453, []BootEntry{{RelayerID: 1, D: True, T: True, F: True, B: True}})),
		must(NewParticipation(12, TargetAttest, []PartEntry{{NodeWallet: w(1), Done: 1, Expected: 2}})),
		must(NewPayees(12, w(7), []Payee{{Wallet: w(1), WholeCS: 5}})),
		must(NewPayout(12, 0, []Share{{Wallet: w(1), Ppb: 5}})),
		must(NewDecision(DecisionValues{ProposalID: 77, Kind: 1, Seq: 2, ExecutedAt: 3, Targets: []Target{TargetToken, TargetMint}}, "swapFee", "0.003000")),
		must(NewFalseClaim(12, addr(1), 41, w(1), w(2), 9)),
		must(NewBondClear(w(8), 3, 9)),
		must(NewBandDay(20455, 31000, 29450, 37200)),
		must(NewMintOrder(7, w(1), 96, 3, 1, 3)),
	}
}

func TestTypeStringsVerbatim(t *testing.T) {
	src, err := os.ReadFile("../../../contracts/credits/src/lib/Cert.java")
	if err != nil {
		t.Fatal(err)
	}
	lines := regexp.MustCompile(`(?m)^\s*"([^"]+)", // type:(\w+)$`).FindAllStringSubmatch(string(src), -1)
	if len(lines) != len(TypeStrings) {
		t.Fatalf("Cert.java has %d type strings", len(lines))
	}
	for i, l := range lines {
		if TypeStrings[i] != l[1] {
			t.Errorf("TypeStrings[%d] = %q, Cert.java has %q", i, TypeStrings[i], l[1])
		}
		if Type(i).Name() != l[2] {
			t.Errorf("Type(%d).Name() = %q, want %q", i, Type(i).Name(), l[2])
		}
	}
	if SignerSet != 0 || Decision != 16 || FalseClaim != 17 || BondClear != 18 || BandDay != 19 || MintOrder != 20 {
		t.Error("type numbers differ from Cert.C_*")
	}
}

func TestKeys(t *testing.T) {
	want := []string{"2", "0", "100", "7", "4", "6", "11", "2",
		"9:" + b58(w(5)) + ":8:3", b58(w(6)) + ":9", "20454", "3:1000", "20453", "12:5", "12:" + b58(w(7)), "12:0",
		"77", "12", b58(w(8)) + ":3", "20455", "7"}
	for i, f := range one() {
		if f.Type != Type(i) {
			t.Fatalf("fact %d has type %d", i, f.Type)
		}
		if got := f.Key(); got != want[i] {
			t.Errorf("%s: key %q, want %q", f.Type.Name(), got, want[i])
		}
	}
	f := must(NewRelayerFlag(TargetToken, 3, w(5), 16, false, 9))
	if got := f.Key(); got != "1:"+b58(w(5))+":16:3" {
		t.Errorf("flag key %q", got)
	}
}

func TestKeysRevision96(t *testing.T) {
	if got := must(NewBondClear(w(8), 3, 9)).Key(); got != b58(w(8))+":3" {
		t.Errorf("BondClear key %q", got)
	}
	if got := must(NewFalseClaim(12, addr(1), 41, w(1), w(2), 9)).Key(); got != "12" {
		t.Errorf("FalseClaim key %q", got)
	}
}

func TestCanonicalText(t *testing.T) {
	to := common.HexToAddress("0xABCDEF0123456789ABCDEF0123456789ABCDEF01")
	f := must(NewBurn(4, 0, w(1), to, 0, [32]byte{}, common.Address{}))
	want := "4|0|0x01" + strings.Repeat("0", 60) + "01|0xabcdef0123456789abcdef0123456789abcdef01|0|0x" +
		strings.Repeat("0", 64) + "|0x" + strings.Repeat("0", 40)
	if f.FieldsText() != want {
		t.Errorf("fields %q, want %q", f.FieldsText(), want)
	}
	on := must(NewRelayerFlag(TargetToken, 0, w(1), 16, true, 0))
	off := must(NewRelayerFlag(TargetToken, 0, w(1), 16, false, 0))
	if on.Fields[4] != "1" || off.Fields[4] != "0" || on.Fields[1] != "0" || on.Fields[5] != "0" {
		t.Errorf("flag fields %v %v", on.Fields, off.Fields)
	}
}

// The payload is the source contract's own, and its hash is recorded there: Attest can count done above
// expected, and Rewards clamps it.
func TestParticipationDoneAboveExpected(t *testing.T) {
	f, err := NewParticipation(1, TargetAttest, []PartEntry{{NodeWallet: w(1), Done: 8, Expected: 7}})
	if err != nil || f.Payload != b58(w(1))+":8:7" {
		t.Fatal(f.Payload, err)
	}
}

func TestBuilderRejectsBadValues(t *testing.T) {
	big := uint64(math.MaxInt64) + 1
	bad := map[string]func() (Fact, error){
		"uint64 above 2^63-1":  func() (Fact, error) { return NewVaultView(big, VaultValues{}) },
		"negative amount":      func() (Fact, error) { return NewMint(1, w(1), -1, 1, w(1)) },
		"negative price":       func() (Fact, error) { return NewBandDay(1, -1, 1, 1) },
		"mint price unclamped": func() (Fact, error) { return NewMint(1, w(1), 1, 1_000_000_000_001, w(1)) },
		"order price negative": func() (Fact, error) { return NewMintOrder(1, w(1), 1, 1, 1, -1) },
		"negative reserve":     func() (Fact, error) { return NewSlashed(SlashValues{ReserveCS: -1}) },
		"credit kind":          func() (Fact, error) { return NewExchangeCredit(1, 3, w(1), 1, 1) },
		"participation source": func() (Fact, error) { return NewParticipation(1, TargetToken, []PartEntry{{NodeWallet: w(1)}}) },
		"participation empty":  func() (Fact, error) { return NewParticipation(1, TargetAttest, nil) },
		"done above 10^12": func() (Fact, error) {
			return NewParticipation(1, TargetAttest, []PartEntry{{NodeWallet: w(1), Done: 1_000_000_000_001, Expected: 1}})
		},
		"participation repeat": func() (Fact, error) {
			return NewParticipation(1, TargetAttest, []PartEntry{{NodeWallet: w(1)}, {NodeWallet: w(1)}})
		},
		"payee zero":   func() (Fact, error) { return NewPayees(1, w(1), []Payee{{Wallet: w(1)}}) },
		"payee repeat": func() (Fact, error) { return NewPayees(1, w(1), []Payee{{w(1), 2}, {w(1), 1}}) },
		"share zero":   func() (Fact, error) { return NewPayout(1, 0, []Share{{Wallet: w(1)}}) },
		"shares above": func() (Fact, error) { return NewPayout(1, 0, []Share{{w(1), 600_000_000}, {w(2), 600_000_000}}) },
		"part":         func() (Fact, error) { return NewPayout(1, 64, []Share{{w(1), 1}}) },
		"one member":   func() (Fact, error) { return NewSignerSet(1, set(1), true) },
		"65 members":   func() (Fact, error) { return NewSignerSet(1, set(65), true) },
		"repeated signer": func() (Fact, error) {
			return NewSignerSet(1, []Member{member(1), member(1)}, true)
		},
		"repeated node": func() (Fact, error) {
			m := member(2)
			m.NodeWallet = w(1)
			return NewSignerSet(1, []Member{member(1), m}, true)
		},
		"zero evm": func() (Fact, error) {
			m := member(2)
			m.EvmWallet = common.Address{}
			return NewSignerSet(1, []Member{member(1), m}, true)
		},
		"genesis no version": func() (Fact, error) { return NewGenesis(genesis(), set(3), nil) },
		"genesis comma":      func() (Fact, error) { return NewGenesis(genesis(), set(3), []string{"a,b"}) },
		"genesis repeat":     func() (Fact, error) { return NewGenesis(genesis(), set(3), []string{"a", "a"}) },
		"genesis too large":  func() (Fact, error) { return NewGenesis(genesis(), set(40), []string{"a"}) },
		"debit gap": func() (Fact, error) {
			return NewExchangeDebits(1, 2, []Debit{{ID: 1, Wallet: w(1)}, {ID: 3, Wallet: w(1)}})
		},
		"debit count": func() (Fact, error) { return NewExchangeDebits(1, 2, []Debit{{ID: 1, Wallet: w(1)}}) },
		"debit reversed range": func() (Fact, error) {
			return NewExchangeDebits(2, 1, nil)
		},
		"debit amount negative": func() (Fact, error) {
			return NewExchangeDebits(1, 1, []Debit{{ID: 1, Wallet: w(1), Amount: -1}})
		},
		"debit amount too large": func() (Fact, error) {
			return NewExchangeDebits(1, 1, []Debit{{ID: 1, Wallet: w(1), Amount: 1_000_000_000_000_000_000}})
		},
		"ids repeated": func() (Fact, error) { return NewConditionsDay(1, []uint64{1, 1}) },
		"ids empty":    func() (Fact, error) { return NewConditionsDay(1, nil) },
		"boot tri":     func() (Fact, error) { return NewBootstrapConditions(1, []BootEntry{{RelayerID: 1, D: Tri(3)}}) },
		"decision targets": func() (Fact, error) {
			return NewDecision(DecisionValues{Kind: 1, Targets: []Target{TargetToken}}, "swapFee", "1")
		},
		"decision without target": func() (Fact, error) { return NewDecision(DecisionValues{Kind: 4}, "", "1") },
		"decision key with bar": func() (Fact, error) {
			return NewDecision(DecisionValues{Kind: 10, Targets: []Target{TargetToken}}, "a|b", "1")
		},
		"decision not ascii": func() (Fact, error) {
			return NewDecision(DecisionValues{Kind: 10, Targets: []Target{TargetToken}}, "a", "é")
		},
	}
	for name, build := range bad {
		if _, err := build(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// The vault accepts any uint64 withdrawal id, so a false claim on one must be certifiable.
	f := must(NewFalseClaim(1, addr(1), math.MaxUint64, w(1), w(2), 1))
	if f.Fields[2] != "18446744073709551615" {
		t.Errorf("withdrawalId %s", f.Fields[2])
	}
	f.StructHash(w(1))
}

func TestParseCanonical(t *testing.T) {
	for _, f := range one() {
		got, err := Parse(f.Type, f.FieldsText(), f.Payload)
		if err != nil {
			t.Fatalf("%s: %v", f.Type.Name(), err)
		}
		if got.StructHash(w(1)) != f.StructHash(w(1)) || got.Key() != f.Key() {
			t.Errorf("%s: parsed fact differs", f.Type.Name())
		}
	}
	facts := one()
	mint, ss, dec, gen, day := facts[3], facts[0], facts[16], facts[1], facts[10]
	z := "0x" + strings.Repeat("0", 64)
	cases := []struct {
		name            string
		t               Type
		fields, payload string
	}{
		{"unknown type", 21, "1", ""},
		{"negative type", -1, "1", ""},
		{"count", BondClear, z + "|1", ""},
		{"leading zero", BondClear, z + "|01|1", ""},
		{"sign", BondClear, z + "|+1|1", ""},
		{"empty number", BondClear, z + "||1", ""},
		{"too large", BondClear, z + "|9223372036854775808|1", ""},
		{"upper hex", BondClear, "0x" + strings.Repeat("A", 64) + "|1|1", ""},
		{"short bytes32", BondClear, "0x00|1|1", ""},
		{"bool", VoteOutcome, "1|1|true|1", ""},
		{"uint8", RelayerStatus, "1|1|" + z + "|256|" + z + "|1|1", ""},
		{"payload without one", Mint, mint.FieldsText(), "x"},
		{"wrong payload", ConditionsDay, day.FieldsText(), "1,3"},
		{"not ascii", ConditionsDay, day.FieldsText(), "1\n2"},
		{"set payload", SignerSet, ss.FieldsText(), "x"},
		{"decision payload", Decision, dec.FieldsText(), "swapFee|0.004000"},
		{"genesis payload", Genesis, gen.FieldsText(), strings.Replace(gen.Payload, "1.0.0", "1.0.1", 1)},
	}
	for _, c := range cases {
		if _, err := Parse(c.t, c.fields, c.payload); err == nil {
			t.Errorf("%s: no error", c.name)
		}
	}
}

func TestPayloadOrder(t *testing.T) {
	f := must(NewExchangeDebits(1, 3, []Debit{
		{ID: 3, CreditID: 9, Kind: 2, Wallet: w(1), Amount: 120_000},
		{ID: 1, CreditID: 7, Wallet: w(2), Amount: 12_500_000},
		{ID: 2, CreditID: 8, Kind: 1, Wallet: w(3), Amount: 0},
	}))
	want := "1:7:0:" + b58(w(2)) + ":12.500000,2:8:1:" + b58(w(3)) + ":0.000000,3:9:2:" + b58(w(1)) + ":0.120000"
	if f.Payload != want {
		t.Errorf("debits %q", f.Payload)
	}
	// Participation keeps the source's order (the members of its copy first), which the struct hash and the
	// channel accumulator of the source contract cover.
	f = must(NewParticipation(1, TargetMint, []PartEntry{{w(3), 1, 2}, {w(1), 0, 2}, {w(2), 2, 2}}))
	if f.Payload != b58(w(3))+":1:2,"+b58(w(1))+":0:2,"+b58(w(2))+":2:2" {
		t.Errorf("participation %q", f.Payload)
	}
	f = must(NewPayees(1, w(9), []Payee{{w(3), 5}, {w(2), 7}, {w(1), 5}}))
	if f.Payload != b58(w(2))+":7,"+b58(w(1))+":5,"+b58(w(3))+":5" {
		t.Errorf("payees %q", f.Payload)
	}
	// raw key order, which is not the order of the base58 texts
	low, high := [32]byte{31: 1}, w(1)
	f = must(NewPayout(1, 0, []Share{{high, 2}, {low, 1}}))
	if f.Payload != b58(low)+":1,"+b58(high)+":2" {
		t.Errorf("payout %q", f.Payload)
	}
	f = must(NewBootstrapConditions(1, []BootEntry{{RelayerID: 10, D: True}, {RelayerID: 2, D: False, T: True, F: Unknown, B: True}}))
	if f.Payload != "2:01u1,10:1uuu" {
		t.Errorf("bootstrap %q", f.Payload)
	}
	f = must(NewConditionsDay(1, []uint64{10, 2}))
	if f.Payload != "2,10" {
		t.Errorf("conditions %q", f.Payload)
	}
	f = must(NewGenesis(genesis(), []Member{member(3), member(1), member(2)}, []string{"1.1.0", "1.0.0"}))
	ss := must(NewSignerSet(0, set(3), false))
	if f.Payload != ss.Payload+"|1.0.0,1.1.0" {
		t.Errorf("genesis %q", f.Payload)
	}
	if !strings.HasPrefix(ss.Payload, "0x"+strings.Repeat("0", 39)+"1:"+b58(w(1))+":0x") {
		t.Errorf("set %q", ss.Payload)
	}
}

func TestPayeesCap16(t *testing.T) {
	p := make([]Payee, 17)
	for i := range p {
		p[i] = Payee{Wallet: w(byte(i + 1)), WholeCS: 1}
	}
	if _, err := NewPayees(1, w(1), p[:16]); err != nil {
		t.Fatal(err)
	}
	if _, err := NewPayees(1, w(1), p); err == nil {
		t.Error("17 payees: no error")
	}
}

func TestThresholds(t *testing.T) {
	for _, c := range []Thresholds{{3, 2, 2, 2, 2}, {5, 3, 3, 4, 4}, {7, 4, 4, 5, 5}, {14, 7, 8, 10, 10}, {64, 7, 33, 43, 43}} {
		if got := ThresholdsOf(c.N); got != c {
			t.Errorf("N=%d: %+v, want %+v", c.N, got, c)
		}
	}
}

func decision(kind uint8, key string, targets ...Target) Fact {
	return must(NewDecision(DecisionValues{Kind: kind, Targets: targets}, key, "v"))
}

func TestNeedPerType(t *testing.T) {
	th := ThresholdsOf(14)
	want := []int{8, 8, 7, 7, 8, 8, 7, 8, 8, 8, 7, 8, 1, 8, 7, 7, 8, 8, 10, 8, 7}
	for i, f := range one() {
		if got := Need(f, th); got != want[i] {
			t.Errorf("%s: %d, want %d", f.Type.Name(), got, want[i])
		}
	}
	all := []Target{TargetToken, TargetRegistry, TargetAttest, TargetTally, TargetBonds, TargetMint, TargetRewards}
	for _, c := range []struct {
		name string
		f    Fact
		want int
	}{
		{"minWithdrawal", decision(1, "minWithdrawal", TargetToken), 10},
		{"bridgeFee", decision(1, "bridgeFee", TargetMint, TargetToken), 8},
		{"minDeposit", decision(7, "", TargetMint), 10},
		{"bond", decision(8, "", TargetBonds), 10},
		{"block", decision(9, "", all...), 8},
		{"reserve", decision(12, "1", TargetBonds), 10},
		{"voidShortfall", decision(13, "", TargetToken), 10},
		{"bondRelease", decision(14, "final", TargetBonds), 8},
	} {
		if got := Need(c.f, th); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

func TestClampMaxPrice(t *testing.T) {
	vectors := certVectors(t)
	if len(vectors.MintPrice.Clamp) == 0 {
		t.Fatal("no mintPrice vectors")
	}
	seen := map[uint64]bool{}
	for _, c := range vectors.MintPrice.Clamp {
		d, err := strconv.ParseUint(c.Deposit, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		seen[d] = true
		want, err := strconv.ParseInt(c.Signed, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if got := ClampMaxPrice(d); got != units.Price(want) {
			t.Errorf("clamp(%d) = %d, want %d", d, got, want)
		}
	}
	if !seen[1<<63] || !seen[math.MaxUint64] {
		t.Error("vectors miss 2^63 or 2^64-1")
	}
}

func TestTargets(t *testing.T) {
	f := one()
	want := [][]Target{
		{TargetToken, TargetCustody, TargetExchange, TargetAttest, TargetTally, TargetGov, TargetBonds, TargetMint, TargetRewards},
		{TargetToken, TargetCustody, TargetExchange, TargetRegistry, TargetAttest, TargetTally, TargetGov, TargetBonds, TargetMint, TargetRewards},
		{TargetToken, TargetBonds, TargetMint},
		{TargetMint},
		{TargetCustody},
		{TargetExchange},
		{TargetToken},
		{TargetRegistry, TargetGov},
		{TargetRegistry},
		{TargetAttest, TargetTally, TargetBonds, TargetRewards},
		{TargetRegistry},
		{TargetRegistry},
		{TargetRegistry},
		{TargetRewards},
		{TargetRewards},
		{TargetExchange},
		{TargetToken, TargetMint},
		{TargetBonds},
		{TargetBonds},
		{TargetExchange},
		{TargetToken},
	}
	for i := range f {
		got := Targets(f[i])
		exp := slices.Clone(want[i])
		slices.Sort(exp)
		if !slices.Equal(got, exp) {
			t.Errorf("%s: %v, want %v", f[i].Type.Name(), got, exp)
		}
	}
	for _, src := range []Target{TargetAttest, TargetTally, TargetMint} {
		p := must(NewParticipation(1, src, []PartEntry{{NodeWallet: w(1)}}))
		if !slices.Equal(Targets(p), []Target{TargetRewards}) {
			t.Errorf("participation %v: %v", src, Targets(p))
		}
	}
	for src := TargetToken; src <= TargetRewards; src++ {
		for _, reason := range []uint8{1, 2, 4, 8, 16} {
			ok := src == TargetToken && reason == 16 || src == TargetMint && reason == 8 || src == TargetAttest && reason == 2 ||
				src == TargetTally && reason == 4 || src == TargetRewards && reason == 1
			if got := Targets(must(NewRelayerFlag(src, 1, w(1), reason, true, 1))); ok != slices.Equal(got, []Target{TargetRegistry}) || !ok && got != nil {
				t.Errorf("flag source %v reason %d: %v", src, reason, got)
			}
		}
	}
	// Facts not made by a builder: a wrong source or pair has no target.
	bad := one()[13]
	bad.Fields = slices.Clone(bad.Fields)
	bad.Fields[1] = "1"
	if Targets(bad) != nil {
		t.Error("participation source 1 has targets")
	}
}

// The decision targets of GovParams.targets; no Decision goes to Exchange or Gov.
func TestDecisionTargets(t *testing.T) {
	rows := []struct {
		kind uint8
		key  string
		want []Target
	}{
		{1, "bridgeFee", []Target{TargetToken, TargetMint}}, {1, "swapFee", []Target{TargetToken, TargetMint}}, {1, "bridgeFeeRate", []Target{TargetToken, TargetMint}}, {1, "minWithdrawal", []Target{TargetToken}},
		{1, "conversionRate", []Target{TargetMint}}, {1, "conversionMin", []Target{TargetMint}}, {1, "conversionMax", []Target{TargetMint}},
		{1, "bandDown", nil}, {1, "bandUp", nil}, {1, "bandMinTrade", nil}, {1, "bandIdleDays", nil},
		{1, "ownerShare", []Target{TargetRewards}}, {1, "delegationMin", []Target{TargetAttest}}, {1, "minDonors", []Target{TargetAttest}},
		{1, "maxDonorShare", []Target{TargetAttest}}, {1, "creditsConfirmations", []Target{TargetCustody}}, {1, "other", nil},
		{2, "1.0.0", []Target{TargetRegistry, TargetAttest, TargetTally, TargetRewards}}, {3, "1.0.0", []Target{TargetRegistry, TargetAttest, TargetTally, TargetRewards}},
		{4, "", nil}, {5, "", nil}, {6, "", nil}, {7, "", []Target{TargetMint}}, {8, "", []Target{TargetBonds}},
		{9, "", []Target{TargetToken, TargetRegistry, TargetAttest, TargetTally, TargetBonds, TargetMint, TargetRewards}}, {10, "k", []Target{TargetToken}},
		{11, "1", []Target{TargetMint}}, {12, "1", []Target{TargetBonds}}, {13, "", []Target{TargetToken}}, {14, "final", []Target{TargetBonds}},
		{0, "", nil}, {15, "", nil},
	}
	for _, r := range rows {
		exp := slices.Clone(r.want)
		slices.Sort(exp)
		got := decisionTargets(r.kind, r.key)
		if !slices.Equal(got, exp) {
			t.Errorf("kind %d key %q: %v, want %v", r.kind, r.key, got, exp)
		}
		if slices.Contains(got, TargetExchange) || slices.Contains(got, TargetGov) {
			t.Errorf("kind %d targets Exchange or Gov", r.kind)
		}
		_, err := NewDecision(DecisionValues{Kind: r.kind, Targets: r.want}, r.key, "v")
		if (err == nil) != (len(r.want) > 0) {
			t.Errorf("kind %d key %q: %v", r.kind, r.key, err)
		}
	}
}

func TestTargetNames(t *testing.T) {
	names := []string{"Token", "Custody", "Exchange", "Registry", "Attest", "Tally", "Gov", "Bonds", "Mint", "Rewards"}
	for i, n := range names {
		if got := Target(i + 1).String(); got != n {
			t.Errorf("%d: %q", i+1, got)
		}
	}
	if Target(0).String() != "Target(0)" || Type(21).Name() != "Type(21)" {
		t.Error("out of range names")
	}
}

func TestSigsText(t *testing.T) {
	f := one()[18]
	d := Digest(80002, f, w(1), addr(200))
	var keys []*ecdsa.PrivateKey
	var sigs [][65]byte
	for i := 0; i < 4; i++ {
		k, err := crypto.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k)
		s, err := crypto.Sign(d[:], k)
		if err != nil {
			t.Fatal(err)
		}
		s[64] += 27
		sigs = append(sigs, [65]byte(s))
	}
	slices.SortFunc(keys, func(a, b *ecdsa.PrivateKey) int {
		return crypto.PubkeyToAddress(a.PublicKey).Cmp(crypto.PubkeyToAddress(b.PublicKey))
	})
	var want string
	for _, k := range keys {
		s, _ := crypto.Sign(d[:], k)
		s[64] += 27
		want += "0x" + common.Bytes2Hex(s)
	}
	got, err := Signed{Fact: f, Sigs: append(slices.Clone(sigs), sigs[0])}.SigsText(d)
	if err != nil || got != want {
		t.Errorf("sigs %v\n%s\n%s", err, got, want)
	}
	if got, err := (Signed{Fact: f}).SigsText(d); err != nil || got != "" {
		t.Errorf("no sigs: %q %v", got, err)
	}
	if _, err := (Signed{Fact: f, Sigs: [][65]byte{{}}}).SigsText(d); err == nil {
		t.Error("bad signature: no error")
	}
}
