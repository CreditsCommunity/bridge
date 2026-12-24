package harness

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"math/big"
)

func TestUsageOfAProcess(t *testing.T) {
	stat := "12 (a b) c) S 1 12 12 0 -1 4194560 1 0 0 0 250 50 0 0 20 0 9 0 1 2 3"
	u, err := usageOf("5000 1000 10 1 0 300 0\n", stat)
	if err != nil || u.RSSKB != 4000 || u.CPUs != 3 {
		t.Fatalf("%+v %v", u, err)
	}
	if _, err := usageOf("1", stat); err == nil {
		t.Fatal("a short statm was taken")
	}
}

func TestDepositOfAReceipt(t *testing.T) {
	vault, topic := common.Address{1}, common.Hash{2}
	data := append(common.BigToHash(big.NewInt(77)).Bytes(), make([]byte, 64)...)
	id := common.BigToHash(big.NewInt(9))
	r := &types.Receipt{BlockNumber: big.NewInt(5), Logs: []*types.Log{
		{Address: common.Address{9}, Topics: []common.Hash{topic, id, {}}, Data: data},
		{Address: vault, Topics: []common.Hash{topic, id, {}}, Data: data}}}
	d, err := depositOf(r, vault, topic)
	if err != nil || d.ID != 9 || d.Amount != 77 || d.Block != 5 {
		t.Fatalf("%+v %v", d, err)
	}
	r.Logs = r.Logs[:1]
	if _, err := depositOf(r, vault, topic); err == nil {
		t.Fatal("another contract's log was taken")
	}
}
