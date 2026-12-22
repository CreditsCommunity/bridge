package loops

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// A full list takes no more and keeps what it has: the caller is told to hold its cursor.
func TestOpenMintsFullKeepsEveryEntry(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "db", "s.db"), store.Identity{ChainID: 1, Vault: common.Address{1},
		Registry: [32]byte{1}, NodeWallet: [32]byte{2}})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	e := &Env{Store: st}
	for id := range uint64(maxOpenMints) {
		if held, err := e.addOpenMint(id, [32]byte{1}, [32]byte{2}, 1); !held || err != nil {
			t.Fatal(id, held, err)
		}
	}
	held, err := e.addOpenMint(maxOpenMints, [32]byte{1}, [32]byte{2}, 1)
	if held || err != nil || !slices.Contains(e.Alarms, AlarmMintListFull) {
		t.Fatal(held, err, e.Alarms)
	}
	list, err := e.OpenMints()
	if err != nil || len(list) != maxOpenMints || list[0].DepositID != 0 {
		t.Fatal(len(list), err)
	}
	// one already in the list is still held
	if held, _ := e.addOpenMint(0, [32]byte{1}, [32]byte{2}, 1); !held {
		t.Fatal("not held")
	}
}
