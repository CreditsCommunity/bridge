package loops

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// getMint does not show that a mismatch was resolved: the successful relay of the conflict decision in Mint's history
// does. A credits.Scanner reads it, once back to its start and then only what is new, a few pages a cycle.

const (
	// kindConflict is the Decision kind that resolves a mint mismatch.
	kindConflict  = "11"
	conflictPages = 20
	historyReport = "mintHistory"
)

// maxUnsure bounds the stored relays of unknown outcome: anyone can send them, the newest are kept.
const maxUnsure = 16

// mintHistory is stored as one, so that the position never passes what was not kept.
type mintHistory struct {
	Position credits.Position `json:"position"`
	// Resolved are the ids whose conflict a successful, deep relay ended, with the block of its state.
	Resolved map[uint64]int64 `json:"ends"`
	// Unsure are the ids of relays whose outcome was never seen, with the block of the call. They are no end of a
	// conflict: they close nothing, and only let a report be sent again if Mint's own state allows.
	Unsure map[uint64]int64 `json:"unsure"`
}

// scanConflicts goes on with the history. recent are the ids whose resolution has succeeded and is not deep yet.
// complete is false while there are rows left to read. Whatever the error, h holds everything known.
func (e *Env) scanConflicts(ctx context.Context) (h mintHistory, recent map[uint64]bool, complete bool, err error) {
	raw, ok, err := e.Store.Report(historyReport)
	if err != nil {
		return h, nil, false, fmt.Errorf("loops: %w", err)
	}
	if ok {
		if err := json.Unmarshal(raw, &h); err != nil {
			return mintHistory{}, nil, false, fmt.Errorf("loops: history of Mint: %w", errors.Join(store.ErrCorrupt, err))
		}
	}
	if h.Resolved == nil {
		h.Resolved = map[uint64]int64{}
	}
	if h.Unsure == nil {
		h.Unsure = map[uint64]int64{}
	}
	deep, _ := e.deepSeq()
	e.history.History, e.history.Contract, e.history.MaxPages = e.Chain, e.mintAddress(), conflictPages
	e.history.Want = func(r credits.ContractTx) bool { _, ok := conflictOf(r); return ok }
	got, err := e.history.Scan(ctx, h.Position, deep)
	recent = map[uint64]bool{}
	for _, r := range got.Pending {
		if id, ok := conflictOf(r); ok && r.Succeeded() {
			recent[id] = true
		}
	}
	if err != nil {
		return h, recent, false, fmt.Errorf("loops: history of Mint: %w", err)
	}
	if !got.Complete {
		return h, recent, false, nil
	}
	for _, c := range got.Calls {
		id, _ := conflictOf(c.ContractTx)
		if c.Known {
			h.Resolved[id] = c.StateTx.Seq
		} else {
			h.Unsure[id] = c.ID.Seq
		}
	}
	for len(h.Unsure) > maxUnsure {
		var oldest uint64
		first := true
		for id, at := range h.Unsure {
			if first || cmp.Or(cmp.Compare(at, h.Unsure[oldest]), cmp.Compare(id, oldest)) < 0 {
				oldest, first = id, false
			}
		}
		delete(h.Unsure, oldest)
	}
	h.Position = got.Position
	data, err := json.Marshal(h)
	if err == nil {
		err = e.Store.PutReport(historyReport, data)
	}
	return h, recent, err == nil, err
}

// conflictOf is the deposit id of a relay of a conflict decision, whatever its outcome.
func conflictOf(r credits.ContractTx) (uint64, bool) {
	if r.Kind != credits.KindCall || r.Method != "relay" || len(r.Params) < 3 {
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
