package credits_test

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// testdata/tx_vectors.json is written by scripts/gen_tx_vectors.py from the
// code the node was proven with; CI regenerates it and diffs.
type txVectors struct {
	NodeCommit  string `json:"nodeCommit"`
	Seed        string `json:"seed"`
	PublicKey   string `json:"publicKey"`
	MaxFeeTable []struct {
		CS      float64 `json:"cs"`
		Encoded uint16  `json:"encoded"`
	} `json:"maxFeeTable"`
	Cases []txCase `json:"cases"`
}

type txCase struct {
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	InnerID       uint64 `json:"innerId"`
	Target        string `json:"target"`
	AmountUnits   int64  `json:"amountUnits"`
	Text          string `json:"text"`
	Expiry        uint64 `json:"expiry"`
	Method        string `json:"method"`
	Source        string `json:"source"`
	TokenStandard int32  `json:"tokenStandard"`
	ByteCode      []struct {
		Name string `json:"name"`
		Hex  string `json:"hex"`
	} `json:"byteCode"`
	Params []struct {
		Type  string          `json:"type"`
		Value json.RawMessage `json:"value"`
	} `json:"params"`
	Type           int    `json:"type"`
	Currency       int    `json:"currency"`
	MaxFee         uint16 `json:"maxFee"`
	AmountIntegral int32  `json:"amountIntegral"`
	AmountFraction int64  `json:"amountFraction"`
	SignedBytesHex string `json:"signedBytesHex"`
	SignatureHex   string `json:"signatureHex"`
	UserFieldsHex  string `json:"userFieldsHex"`
	InvocationHex  string `json:"invocationHex"`
}

var txNow = time.UnixMilli(1_700_000_000_123)

func loadTxVectors(t *testing.T) txVectors {
	t.Helper()
	b, err := os.ReadFile("testdata/tx_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v txVectors
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Cases) == 0 || len(v.MaxFeeTable) == 0 || len(v.NodeCommit) != 40 {
		t.Fatal("vector file is empty or has no node commit")
	}
	return v
}

// recorder is a Signer that keeps the bytes it was asked to sign.
type recorder struct {
	*keys.NodeKey
	signed []byte
}

func (r *recorder) Sign(msg []byte) []byte {
	r.signed = append([]byte(nil), msg...)
	return r.NodeKey.Sign(msg)
}

// testKey loads the fixed test seed through the node key file format.
func testKey(t *testing.T) *recorder {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = 9
	}
	path := filepath.Join(t.TempDir(), "node.key")
	if err := os.WriteFile(path, []byte(base58.Encode(ed25519.NewKeyFromSeed(seed))), 0o600); err != nil {
		t.Fatal(err)
	}
	k, err := keys.LoadNodeKey(path)
	if err != nil {
		t.Fatal(err)
	}
	return &recorder{NodeKey: k}
}

var _ credits.Signer = (*keys.NodeKey)(nil)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func addr(t *testing.T, s string) (a [32]byte) {
	t.Helper()
	if copy(a[:], unhex(t, s)) != 32 {
		t.Fatalf("address %q is not 32 bytes", s)
	}
	return a
}

func (c txCase) params(t *testing.T) []*general.Variant {
	t.Helper()
	var out []*general.Variant
	decode := func(raw json.RawMessage, v any) {
		if err := json.Unmarshal(raw, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range c.Params {
		var s string
		var n int64
		var b bool
		switch p.Type {
		case "string":
			decode(p.Value, &s)
			out = append(out, credits.VString(s))
		case "decimal":
			decode(p.Value, &s)
			out = append(out, credits.VDecimal(s))
		case "long":
			decode(p.Value, &n)
			out = append(out, credits.VLong(n))
		case "int":
			decode(p.Value, &n)
			out = append(out, credits.VInt(int32(n)))
		case "bool":
			decode(p.Value, &b)
			out = append(out, credits.VBool(b))
		default:
			t.Fatalf("unknown param type %q", p.Type)
		}
	}
	return out
}

// build makes the case's transaction with the constructor under test.
func (c txCase) build(t *testing.T, k credits.Signer) *api.Transaction {
	t.Helper()
	var tx *api.Transaction
	var err error
	switch c.Kind {
	case "transfer":
		tx, err = credits.NewTransfer(k, c.InnerID, addr(t, c.Target), units.CS(c.AmountUnits), c.MaxFee, txNow)
	case "textTransfer":
		tx, err = credits.NewTextTransfer(k, c.InnerID, addr(t, c.Target), units.CS(c.AmountUnits), []byte(c.Text), c.MaxFee, txNow)
	case "delegation":
		tx, err = credits.NewDelegation(k, c.InnerID, addr(t, c.Target), units.CS(c.AmountUnits), c.Expiry, c.MaxFee, txNow)
	case "call":
		tx, err = credits.NewCall(k, c.InnerID, addr(t, c.Target), c.Method, c.params(t), c.MaxFee, txNow)
	case "getter":
		tx = credits.NewGetter(k.Public(), addr(t, c.Target), c.Method, c.params(t), txNow)
	case "deploy":
		var bc []*general.ByteCodeObject
		for _, o := range c.ByteCode {
			bc = append(bc, &general.ByteCodeObject{Name: o.Name, ByteCode: unhex(t, o.Hex)})
		}
		var address [32]byte
		tx, address, err = credits.NewDeploy(k, c.InnerID, c.Source, bc, c.TokenStandard, c.MaxFee, txNow)
		if err == nil && hex.EncodeToString(address[:]) != c.Target {
			t.Errorf("deploy address %x, want %s", address, c.Target)
		}
	default:
		t.Fatalf("unknown case kind %q", c.Kind)
	}
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

func TestEncodeMaxFee(t *testing.T) {
	for _, f := range loadTxVectors(t).MaxFeeTable {
		if got := credits.EncodeMaxFee(f.CS); got != f.Encoded {
			t.Errorf("EncodeMaxFee(%v) = %d, want %d", f.CS, got, f.Encoded)
		}
	}
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), math.SmallestNonzeroFloat64, math.MaxFloat64} {
		credits.EncodeMaxFee(v) // must not panic
	}
}

func TestVectorsSignedBytes(t *testing.T) {
	v := loadTxVectors(t)
	for _, c := range v.Cases {
		t.Run(c.Name, func(t *testing.T) {
			k := testKey(t)
			if pk := k.Public(); hex.EncodeToString(pk[:]) != v.PublicKey {
				t.Fatalf("public key %x, want %s", pk, v.PublicKey)
			}
			tx := c.build(t, k)
			same := func(what string, got, want any) {
				if got != want {
					t.Errorf("%s:\n got %v\nwant %v", what, got, want)
				}
			}
			same("signed bytes", hex.EncodeToString(k.signed), c.SignedBytesHex)
			same("signature", hex.EncodeToString(tx.Signature), c.SignatureHex)
			same("user fields", hex.EncodeToString(tx.UserFields), c.UserFieldsHex)
			same("inner id", uint64(tx.ID), c.InnerID)
			pk := k.Public()
			same("source", hex.EncodeToString(tx.Source), hex.EncodeToString(pk[:]))
			same("target", hex.EncodeToString(tx.Target), c.Target)
			same("type", int(tx.Type), c.Type)
			same("currency", int(tx.Currency), c.Currency)
			same("max fee", uint16(tx.Fee.Commission), c.MaxFee)
			same("amount integral", tx.Amount.Integral, c.AmountIntegral)
			same("amount fraction", tx.Amount.Fraction, c.AmountFraction)
			same("balance", *tx.Balance, general.Amount{})
			same("time", int64(tx.TimeCreation), txNow.UnixMilli())
			same("pool number", tx.PoolNumber, int64(0))
			same("has invocation", tx.SmartContract != nil, c.InvocationHex != "")
		})
	}
}

func TestInvocationSerializationMatchesThriftpy(t *testing.T) {
	n := 0
	for _, c := range loadTxVectors(t).Cases {
		if c.InvocationHex == "" {
			continue
		}
		n++
		got, err := credits.SerializeInvocation(c.build(t, testKey(t)).SmartContract)
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(got) != c.InvocationHex {
			t.Errorf("%s:\n got %x\nwant %s", c.Name, got, c.InvocationHex)
		}
	}
	if n < 5 {
		t.Fatalf("only %d cases with an invocation", n)
	}
}

func TestConstants(t *testing.T) {
	if credits.TxTransfer != 0 || credits.TxDeploy != 1 || credits.TxExecute != 2 ||
		credits.CurrencyCS != 1 || credits.UFText != 1 || credits.UFDelegated != 5 {
		t.Fatal("constant changed")
	}
}

func TestBadInputIsAnError(t *testing.T) {
	k := testKey(t)
	var target [32]byte
	ok := []*general.Variant{credits.VString("x")}
	call := func(params ...*general.Variant) error {
		_, err := credits.NewCall(k, 1, target, "m", params, 1, txNow)
		return err
	}
	two := credits.VString("x")
	two.VLong = credits.VLong(1).VLong
	bc := []*general.ByteCodeObject{{Name: "C", ByteCode: []byte{1}}}
	deploy := func(inner uint64, source string, bc []*general.ByteCodeObject) error {
		tx, address, err := credits.NewDeploy(k, inner, source, bc, 0, 1, txNow)
		if err != nil && (tx != nil || address != [32]byte{}) {
			t.Error("NewDeploy returned a value with its error")
		}
		return err
	}
	text := func(amount units.CS, text []byte) error {
		_, err := credits.NewTextTransfer(k, 1, target, amount, text, 1, txNow)
		return err
	}
	const tooBig = units.CS((math.MaxInt32 + 1) * 1_000_000)
	for name, err := range map[string]error{
		"call: nil signer": func() error {
			_, err := credits.NewCall(nil, 1, target, "m", ok, 1, txNow)
			return err
		}(),
		"call: empty method": func() error {
			_, err := credits.NewCall(k, 1, target, "", ok, 1, txNow)
			return err
		}(),
		"call: inner id above 48 bits": func() error {
			_, err := credits.NewCall(k, 1<<48, target, "m", ok, 1, txNow)
			return err
		}(),
		"call: nil param":               call(nil),
		"call: empty variant":           call(general.NewVariant()),
		"call: two values in a variant": call(two),
		"call: nil element of an array": call(&general.Variant{VArray: []*general.Variant{nil}}),
		"call: nil element of a list":   call(&general.Variant{VList: []*general.Variant{nil}}),
		"call: nil element of a set":    call(&general.Variant{VSet: []*general.Variant{nil}}),
		"call: nil key of a map":        call(&general.Variant{VMap: map[*general.Variant]*general.Variant{nil: credits.VInt(1)}}),
		"call: nil value of a map":      call(&general.Variant{VMap: map[*general.Variant]*general.Variant{credits.VInt(1): nil}}),
		"text: negative amount":         text(-1, []byte("bond")),
		"text: amount above the node's": text(tooBig, []byte("bond")),
		"text: no text":                 text(1, nil),
		"transfer: negative amount": func() error {
			_, err := credits.NewTransfer(k, 1, target, -1, 1, txNow)
			return err
		}(),
		"delegation: no expiry": func() error {
			_, err := credits.NewDelegation(k, 1, target, 1, 0, 1, txNow)
			return err
		}(),
		"delegation: negative amount": func() error {
			_, err := credits.NewDelegation(k, 1, target, -1, 1798761600, 1, txNow)
			return err
		}(),
		"deploy: inner id above 48 bits": deploy(1<<48, "// C", bc),
		"deploy: empty source":           deploy(1, "", bc),
		"deploy: no byte code":           deploy(1, "// C", nil),
		"deploy: nil byte code object":   deploy(1, "// C", []*general.ByteCodeObject{nil}),
		"deploy: empty class":            deploy(1, "// C", []*general.ByteCodeObject{{Name: "C"}}),
		"deploy: unnamed class":          deploy(1, "// C", []*general.ByteCodeObject{{ByteCode: []byte{1}}}),
		"serialize: nil invocation": func() error {
			_, err := credits.SerializeInvocation(nil)
			return err
		}(),
		"serialize: nil deploy class": func() error {
			_, err := credits.SerializeInvocation(&api.SmartContractInvocation{
				SmartContractDeploy: &api.SmartContractDeploy{ByteCodeObjects: []*general.ByteCodeObject{nil}}})
			return err
		}(),
	} {
		if err == nil {
			t.Errorf("%s: no error", name)
		} else if !strings.HasPrefix(err.Error(), "credits: ") {
			t.Errorf("%s: error without package prefix: %v", name, err)
		}
	}
	if k.signed != nil {
		t.Error("something was signed for a refused input")
	}
}

type shortSigner struct{ *recorder }

func (shortSigner) Sign([]byte) []byte { return []byte{1} }

func TestSignatureLengthChecked(t *testing.T) {
	_, err := credits.NewCall(shortSigner{testKey(t)}, 1, [32]byte{}, "m", nil, 1, txNow)
	if err == nil {
		t.Fatal("a 1-byte signature was accepted")
	}
}
