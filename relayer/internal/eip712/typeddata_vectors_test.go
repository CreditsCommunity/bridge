package eip712

import (
	"bytes"
	"encoding/json"
	"math/big"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

// testvectors/typed-data.json is what the operator commands print for the Polygon wallet to sign, for the messages of
// testvectors/bind.json: claimpage/sign.js takes exactly these, so a change here is a change of that page.
func TestTypedDataOfTheSignPage(t *testing.T) {
	word := func(s string) [32]byte { return [32]byte(hexutil.MustDecode(s)) }
	var f struct {
		Vectors []struct {
			Name, PrimaryType string
			Message           map[string]string
		}
	}
	read := func(path string, v any) {
		raw, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(raw, v)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	read("../../../testvectors/bind.json", &f)
	var want map[string]json.RawMessage
	read("../../../testvectors/typed-data.json", &want)
	n := 0
	for _, v := range f.Vectors {
		chain, _ := new(big.Int).SetString(v.Message["chainId"], 10)
		nonce, _ := new(big.Int).SetString(v.Message["nonce"], 10)
		var m Message
		switch v.PrimaryType {
		case "Bind":
			m = Bind{NodeWallet: word(v.Message["nodeWallet"]), EvmWallet: common.HexToAddress(v.Message["evmWallet"]),
				EvmSigner: common.HexToAddress(v.Message["evmSigner"]), CsReturn: word(v.Message["csReturn"]),
				ChainID: chain, CreditsContract: word(v.Message["creditsContract"]), Nonce: nonce.Uint64()}
		case "Leave":
			m = Leave{NodeWallet: word(v.Message["nodeWallet"]), ChainID: chain,
				CreditsContract: word(v.Message["creditsContract"]), Nonce: nonce.Uint64()}
		default:
			t.Fatal(v.PrimaryType)
		}
		got, err := TypedDataJSON(BindDomain(chain), m)
		if err != nil {
			t.Fatal(err)
		}
		var a, b bytes.Buffer
		if err := json.Compact(&a, got); err != nil {
			t.Fatal(err)
		}
		if err := json.Compact(&b, want[v.Name]); err != nil {
			t.Fatal(err)
		}
		if a.String() != b.String() {
			t.Errorf("%s:\n%s\nwant\n%s", v.Name, a.String(), b.String())
		}
		n++
	}
	if n == 0 || n != len(want) {
		t.Fatal(n, len(want))
	}
}
