package harness

import (
	"crypto/ecdsa"
	"errors"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

type reverted struct{ data string }

func (r reverted) Error() string  { return "execution reverted" }
func (r reverted) ErrorData() any { return r.data }
func (r reverted) ErrorCode() int { return 3 }

func TestRevertName(t *testing.T) {
	contract, err := abi.JSON(strings.NewReader(`[{"type":"error","name":"FullyPaused","inputs":[]}]`))
	if err != nil {
		t.Fatal(err)
	}
	id := contract.Errors["FullyPaused"].ID
	if name, ok := revertName(contract, reverted{hexutil.Encode(id[:4])}); !ok || name != "FullyPaused" {
		t.Fatal(name, ok)
	}
	if _, ok := revertName(contract, errors.New("connection refused")); ok {
		t.Fatal("an error with no data is no revert")
	}
	if _, ok := revertName(contract, reverted{"0x01020304"}); ok {
		t.Fatal("an unknown selector has no name")
	}
}

// The contracts and the vault take signatures only in the ascending order of their signers.
func TestSortKeys(t *testing.T) {
	var keys []*ecdsa.PrivateKey
	for _, name := range []string{"a", "b", "c", "d"} {
		keys = append(keys, testKey(name))
	}
	sortKeys(keys)
	for i := 1; i < len(keys); i++ {
		if crypto.PubkeyToAddress(keys[i-1].PublicKey).Cmp(crypto.PubkeyToAddress(keys[i].PublicKey)) >= 0 {
			t.Fatal("not ascending at", i)
		}
	}
}
