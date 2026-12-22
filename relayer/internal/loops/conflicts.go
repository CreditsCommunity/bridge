package loops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// getMint does not show that a mismatch was resolved: the successful relay of the conflict decision in Mint's history
// does. The history is scanned once back to its start and then only what is new, a few pages a cycle.

const (
	// kindConflict is the Decision kind that resolves a mint mismatch.
	kindConflict  = "11"
	conflictPages = 20
	historyReport = "mintHistory"
)

// mintHistory is how far the scan is, and what it found.
type mintHistory struct {
	// Floor: every block up to it is scanned. A pass in progress reads from the newest row back to Floor; Offset is
	// where it goes on and Top the Floor it gives when complete.
	Floor  int64 `json:"floor"`
	Top    int64 `json:"top"`
	Offset int64 `json:"offset"`
	// Resolved are the deposit ids whose conflict a decision resolved, with the block of that state.
	Resolved map[uint64]int64 `json:"resolved"`
}

// scanConflicts goes on with the scan. Whatever the error, the history returned holds everything known; complete is
// false while a pass has rows left.
func (e *Env) scanConflicts(ctx context.Context) (h mintHistory, complete bool, err error) {
	raw, ok, err := e.Store.Report(historyReport)
	if err != nil {
		return h, false, fmt.Errorf("loops: %w", err)
	}
	if ok {
		if err := json.Unmarshal(raw, &h); err != nil {
			return mintHistory{}, false, fmt.Errorf("loops: history of Mint: %w", errors.Join(store.ErrCorrupt, err))
		}
	}
	if h.Resolved == nil {
		h.Resolved = map[uint64]int64{}
	}
	if h.Offset == 0 {
		h.Top, _ = e.deepSeq()
		// what is above the floor is read again: a replaced block takes its decision away
		maps.DeleteFunc(h.Resolved, func(_ uint64, seq int64) bool { return seq > h.Floor })
	}
	for page := 0; page < conflictPages && !complete && err == nil; page++ {
		var rows []credits.ContractTx
		if rows, err = e.Chain.ContractTxs(ctx, e.mintAddress(), h.Offset, orderPage); err != nil {
			err = fmt.Errorf("loops: history of Mint: %w", err)
			break
		}
		complete = len(rows) < orderPage
		for _, r := range rows {
			if r.ID.Seq <= h.Floor {
				complete = true
				break
			}
			if r.State == credits.StatePending && r.ID.Seq <= h.Top {
				h.Top = r.ID.Seq - 1 // its outcome is still to come
			}
			if id, ok := conflictOf(r); ok {
				h.Resolved[id] = r.StateTx.Seq
			}
		}
		h.Offset += int64(len(rows)) // new rows push the older ones on: some are read twice, none missed
	}
	if complete {
		h.Floor, h.Offset = max(h.Floor, h.Top), 0
	}
	data, merr := json.Marshal(h)
	if merr == nil {
		merr = e.Store.PutReport(historyReport, data)
	}
	return h, complete, errors.Join(err, merr)
}

// conflictOf is the deposit id of a successful relay of a conflict decision.
func conflictOf(r credits.ContractTx) (uint64, bool) {
	if r.Method != "relay" || !r.Succeeded() || len(r.Params) < 3 {
		return 0, false
	}
	text := func(i int) string {
		if r.Params[i] == nil || r.Params[i].VString == nil {
			return ""
		}
		return *r.Params[i].VString
	}
	fields := strings.Split(text(1), "|")
	if text(0) != cert.Decision.Name() || len(fields) < 2 || fields[1] != kindConflict {
		return 0, false
	}
	key, _, _ := strings.Cut(text(2), "|")
	id, err := strconv.ParseUint(key, 10, 64)
	return id, err == nil
}
