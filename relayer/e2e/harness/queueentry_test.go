package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
)

// Run 52244820646: a queued withdrawal older than the records of Custody and Token is still in the vault's queue.
func TestQueuedInVault(t *testing.T) {
	file, err := os.Open("../../internal/evm/vaultabi/vault.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	vault, err := abi.JSON(file)
	if err != nil {
		t.Fatal(err)
	}
	type entry struct {
		WithdrawalId          uint64
		Kind                  uint8
		Delayed, Paid         bool
		UnlockTime, FirstSeen uint64
		To, FallbackTo        common.Address
		Amount                *big.Int
		CreditsTo             [32]byte
	}
	user := common.HexToAddress("0x00000000000000000000000000000000000000aa")
	queue := []entry{{WithdrawalId: 320, To: user, Amount: big.NewInt(5_000_000)},
		{WithdrawalId: 7, Paid: true, To: user, Amount: big.NewInt(1)}, {WithdrawalId: 900, Amount: big.NewInt(2)}}
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ID     json.RawMessage
			Params []json.RawMessage
		}
		var call struct{ Data hexutil.Bytes }
		if json.NewDecoder(r.Body).Decode(&q) != nil || json.Unmarshal(q.Params[0], &call) != nil {
			t.Error("not a call")
			return
		}
		out, err := vault.Methods["queueTail"].Outputs.Pack(big.NewInt(int64(len(queue))))
		if m := vault.Methods["queued"]; bytes.HasPrefix(call.Data, m.ID) {
			out, err = m.Outputs.Pack(queue[new(big.Int).SetBytes(call.Data[4:]).Int64()])
		}
		if err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": hexutil.Bytes(out)})
	}))
	defer node.Close()
	client, err := rpc.Dial(node.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	e := &Env{Anvil: &Anvil{rpc: client}, vaultABI: vault}
	to, amount, found, err := e.QueuedInVault(context.Background(), 320)
	if err != nil || !found || to != user || amount.Int64() != 5_000_000 {
		t.Fatal(to, amount, found, err)
	}
	for _, id := range []uint64{7, 8} { // paid; never queued
		if _, _, found, err := e.QueuedInVault(context.Background(), id); err != nil || found {
			t.Fatal(id, found, err)
		}
	}
}
