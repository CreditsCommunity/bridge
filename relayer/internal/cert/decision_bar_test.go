package cert

import (
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

// A reimburse value holds `|` itself; the payload key|value splits at the first one, as Decisions.java does.
func TestDecisionValueWithBars(t *testing.T) {
	key := "2nXeGvo9DFtD4PCtaaTv1hz8QfPAXY8ykCSDfGrmUi7P"
	value := "reimburse|0x9ee792bf63a78ca59d98395af8c76d406c66b0c2bc2301d5aefcc5abb8a70f6f|" + key + ":1.500000"
	f, err := NewDecision(DecisionValues{ProposalID: 4, Kind: 12, Seq: 1, ExecutedAt: 7, Targets: []Target{TargetBonds}},
		key, value)
	if err != nil {
		t.Fatal(err)
	}
	if f.Payload != key+"|"+value {
		t.Fatal(f.Payload)
	}
	hash := func(s string) string { h := crypto.Keccak256Hash([]byte(s)); return hexutil.Encode(h[:]) }
	if f.Fields[3] != hash(key) || f.Fields[4] != hash(value) {
		t.Fatal("hashes", f.Fields)
	}
	got, err := Parse(Decision, f.FieldsText(), f.Payload)
	if err != nil || got.StructHash([32]byte{1}) != f.StructHash([32]byte{1}) {
		t.Fatal(err)
	}
	// the key taken up to the last bar instead would not match its hash
	if _, err := Parse(Decision, f.FieldsText(), key+"|reimburse|"+value); err == nil {
		t.Fatal("accepted another payload")
	}
}
