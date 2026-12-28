package credits

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// History tells the CS that moved: only a transfer and what a contract sent fund a wallet; a delegation, its release
// and a call do not. Every row of the page is given, with the count the node keeps of all of them.
func TestWalletHistory(t *testing.T) {
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	at := time.UnixMilli(1_790_000_000_000)
	row := func(kind api.TransactionType, id int64, cs int64) *api.SealedTransaction {
		r := histRow(stranger, id, 100-id, at)
		r.Trxn.Type, r.Trxn.Amount = kind, &general.Amount{Integral: int32(cs), Fraction: 500_000_000_000_000_000}
		return r
	}
	paged(h, []*api.SealedTransaction{
		row(api.TransactionType_TT_Transfer, 1, 7),
		row(api.TransactionType_TT_ContractEmitted, 2, 3),
		row(api.TransactionType_TT_Delegation, 3, 100),
		row(api.TransactionType_TT_Release, 4, 100),
		row(api.TransactionType_TT_RevokeDelegation, 5, 100),
		row(api.TransactionType_TT_ContractCall, 6, 100),
	})
	got, err := n.History(ctx, key.Public(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != 6 || len(got.Rows) != 6 {
		t.Fatalf("%d of %d rows", len(got.Rows), got.Total)
	}
	for i, want := range []struct{ funds, emitted bool }{{true, false}, {true, true}, {}, {}, {}, {}} {
		if r := got.Rows[i]; r.Funds != want.funds || r.Emitted != want.emitted {
			t.Errorf("row %d: funds %v emitted %v", i, r.Funds, r.Emitted)
		}
	}
	first := got.Rows[0]
	if first.Source != stranger || first.Target != contract || first.Amount != 7_500_000 || first.TimeMs != at.UnixMilli() ||
		first.ID != (TxID{Seq: 99}) {
		t.Errorf("%+v", first)
	}
	// a page past the end is empty and still counts
	if got, err = n.History(ctx, key.Public(), 6, 100); err != nil || len(got.Rows) != 0 || got.Total != 6 {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := n.History(ctx, key.Public(), 0, 101); err == nil {
		t.Error("a page over the node's limit is asked")
	}
}
