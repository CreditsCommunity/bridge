package loops

import (
	"context"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// floodedChain is a history in which strangers' rows, as many as they like, lie above those of the test.
type floodedChain struct {
	credits.Chain
	flood int64
	below []credits.ContractTx
}

func (c *floodedChain) ContractTxs(_ context.Context, _ [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	var out []credits.ContractTx
	for i := offset; i < offset+limit && i < c.flood+int64(len(c.below)); i++ {
		if i >= c.flood {
			out = append(out, c.below[i-c.flood])
			continue
		}
		out = append(out, credits.ContractTx{ID: credits.TxID{Seq: 1 << 30}, Source: [32]byte{9: 9}, TimeMs: 1 << 50})
	}
	return out, nil
}

func TestStrangersRowsDoNotHideAMint(t *testing.T) {
	id := int64(7)
	c := &floodedChain{flood: historyPages*orderPage + 500, below: []credits.ContractTx{{Kind: credits.KindCall,
		Method: "mint", State: credits.StateSuccess, StateTx: credits.TxID{Seq: 55},
		Params: []*general.Variant{{VLong: &id}}}}}
	e := &Env{Chain: c, Cfg: config.Config{}}
	for step := 0; step < 3; step++ {
		got, err := e.mintBlocks(context.Background(), []uint64{7})
		if err != nil {
			t.Fatal(err)
		}
		if got[7] == 55 {
			return
		}
		c.flood += 100 // more arrive between the steps
	}
	t.Fatal("the mint is never found")
}

func TestStrangersRowsDoNotStopThePauseSearch(t *testing.T) {
	now := int64(1) << 40
	c := &floodedChain{flood: pauseScanPages*wdPage + 500}
	e := &Env{Chain: c, Cfg: config.Config{}}
	if at, err := e.pausedWithin(context.Background(), now); err != nil || at != 0 {
		t.Fatal("a history too long to read is no success known:", at, err)
	}
}
