package loops

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// The hash rebuilt from a copy's nonce and members is the one Registry gave the set, in the contract's own answers.
func TestRebuiltSetHashIsRegistrys(t *testing.T) {
	t.Parallel()
	f, err := os.Open("../contracts/testdata/registry/getSignerSet.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	nonces := map[uint64]bool{}
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var line struct{ Ret string }
		var set struct {
			Nonce                            uint64
			Signers, NodeWallets, EvmWallets []string
			Hash                             common.Hash
		}
		if err := json.Unmarshal(lines.Bytes(), &line); err != nil {
			t.Fatal(err)
		}
		if line.Ret == "" || json.Unmarshal([]byte(line.Ret), &set) != nil || len(set.Signers) == 0 {
			continue
		}
		var members []cert.Member
		for i := len(set.Signers) - 1; i >= 0; i-- {
			node, err := base58.Decode(set.NodeWallets[i])
			if err != nil {
				t.Fatal(err)
			}
			members = append(members, cert.Member{Signer: common.HexToAddress(set.Signers[i]), NodeWallet: [32]byte(node),
				EvmWallet: common.HexToAddress(set.EvmWallets[i])})
		}
		got, ok := madeHash(set.Nonce, members, [32]byte{9})
		if !ok || got != [32]byte(set.Hash) {
			t.Errorf("set %d: %x, Registry's %x", set.Nonce, got, set.Hash)
		}
		nonces[set.Nonce] = true
	}
	if !nonces[0] || len(nonces) < 3 {
		t.Fatal("sets checked:", nonces)
	}
}
