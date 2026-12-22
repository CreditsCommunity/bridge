package loops

import (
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

// resolution is a conflict decision relayed to Mint. Known: it succeeded, deep, at block Seq. Otherwise its outcome
// was never seen: it closes nothing, and counts as an end of the conflict (a report sent again only costs its fee).
type resolution struct {
	Seq   int64 `json:"seq"`
	Known bool  `json:"known"`
}

// mintHistory is stored as one, so that the position never passes what was not kept.
type mintHistory struct {
	Position credits.Position      `json:"position"`
	Resolved map[uint64]resolution `json:"resolved"`
}

// conflicts is what the history says of conflicts: resolved by deposit id, and recent the ids whose resolution has
// succeeded and is not deep yet. complete is false while there are rows left to read. Whatever the error, resolved
// holds everything known.
func (e *Env) scanConflicts(ctx context.Context) (resolved map[uint64]resolution, recent map[uint64]bool,
	complete bool, err error) {
	var h mintHistory
	raw, ok, err := e.Store.Report(historyReport)
	if err != nil {
		return nil, nil, false, fmt.Errorf("loops: %w", err)
	}
	if ok {
		if err := json.Unmarshal(raw, &h); err != nil {
			return nil, nil, false, fmt.Errorf("loops: history of Mint: %w", errors.Join(store.ErrCorrupt, err))
		}
	}
	if h.Resolved == nil {
		h.Resolved = map[uint64]resolution{}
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
		return h.Resolved, recent, false, fmt.Errorf("loops: history of Mint: %w", err)
	}
	if !got.Complete {
		return h.Resolved, recent, false, nil
	}
	for _, c := range got.Calls {
		id, _ := conflictOf(c.ContractTx)
		seq := c.ID.Seq
		if c.Known {
			seq = c.StateTx.Seq
		}
		h.Resolved[id] = resolution{seq, c.Known || h.Resolved[id].Known}
	}
	h.Position = got.Position
	data, err := json.Marshal(h)
	if err == nil {
		err = e.Store.PutReport(historyReport, data)
	}
	return h.Resolved, recent, err == nil, err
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
