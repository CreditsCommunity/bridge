package credits

import (
	"context"
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Movement is one row of a wallet's history.
type Movement struct {
	ID             TxID
	Source, Target [32]byte
	Amount         units.CS
	TimeMs         int64
	// Funds is a row that moved Amount to the spendable CS of Target: a transfer, or what a contract sent (Emitted).
	// A delegation, its end and a call do not.
	Funds, Emitted bool
}

// WalletHistory is a page of a wallet's history, newest first, and the count of all of it as the node has it. A node that
// no longer stores the older blocks gives fewer rows than it counts.
type WalletHistory struct {
	Rows  []Movement
	Total int64
}

// History reads the transactions a wallet sent or received, skipping the newest offset; limit is 1 to 100. A
// transfer the network refused is in no block, so none of the rows of a transfer has failed.
func (n *Node) History(ctx context.Context, wallet [32]byte, offset, limit int64) (WalletHistory, error) {
	if offset < 0 || limit <= 0 || limit > maxPage {
		return WalletHistory{}, fmt.Errorf("credits: transactions from offset %d, limit %d", offset, limit)
	}
	var r *api.TransactionsGetResult_
	err := n.query(ctx, func(c *api.APIClient) (err error) {
		r, err = c.TransactionsGet(context.Background(), wallet[:], offset, limit)
		return err
	})
	if err != nil {
		return WalletHistory{}, err
	}
	if err := checkStatus(r.Status); err != nil {
		return WalletHistory{}, err
	}
	if int64(len(r.Transactions)) > limit || r.TotalTrxnsCount < 0 {
		return WalletHistory{}, badResponse("%d transactions of %d, %d asked", len(r.Transactions), r.TotalTrxnsCount, limit)
	}
	out := WalletHistory{Rows: make([]Movement, 0, len(r.Transactions)), Total: int64(r.TotalTrxnsCount)}
	for _, s := range r.Transactions {
		t, err := toContractTx(s)
		if err != nil {
			return WalletHistory{}, err
		}
		m := Movement{ID: t.ID, Source: t.Source, Target: t.Target, TimeMs: t.TimeMs}
		if amount, err := toCS(s.Trxn.Amount); err == nil {
			m.Amount = amount
			m.Emitted = s.Trxn.Type == api.TransactionType_TT_ContractEmitted
			m.Funds = m.Emitted || s.Trxn.Type == api.TransactionType_TT_Transfer
		}
		out.Rows = append(out.Rows, m)
	}
	return out, nil
}
