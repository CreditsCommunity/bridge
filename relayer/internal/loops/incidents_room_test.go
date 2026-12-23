package loops

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
)

// A finding that does not fit its list is never dropped silently: it is held until it is at depth, then the check
// keeps a mark of it, until a block at or below it is replaced.
func TestAFullListHoldsThenMarks(t *testing.T) {
	var cfg config.Config
	cfg.Credits.Confirmations = 10
	r := &wdRun{e: &Env{Cfg: cfg}}
	r.l.init()
	r.s.Aged = map[string]map[uint64]aged{}
	r.h.Head = 100
	for id := range uint64(wdBad) {
		keep(r, "burn-record-differs", r.l.BadBurns, id, id, "x")
	}
	if keep(r, "burn-record-differs", r.l.BadBurns, 3, 3, "changed") || len(r.l.Overflow) != 0 {
		t.Fatal(r.l.Overflow)
	}
	if !keep(r, "burn-record-differs", r.l.BadBurns, 40, 40, "new") || len(r.l.Overflow) != 0 {
		t.Fatal("a shallow finding was marked or passed", r.l.Overflow)
	}
	r.h.Head = 110
	if keep(r, "burn-record-differs", r.l.BadBurns, 40, 40, "new") {
		t.Fatal("still held at depth")
	}
	for _, id := range []uint64{41, 40} {
		keep(r, "burn-record-differs", r.l.BadBurns, id, id, "new")
	}
	m := r.l.Overflow["burn-record-differs"]
	if len(r.l.BadBurns) != wdBad || r.l.BadBurns[3] != "changed" || m.First != 40 || m.Head != 100 || len(m.IDs) != 2 {
		t.Fatalf("%d %+v", len(r.l.BadBurns), m)
	}
	// room made later does not clear the mark, nor a replaced block above it
	delete(r.l.BadBurns, 0)
	r.h.Head, r.h.LastUncertain = 120, 115
	r.dropReplaced()
	if _, ok := r.l.Overflow["burn-record-differs"]; !ok {
		t.Fatal("the mark is gone")
	}
	o := r.l.Overflow["burn-record-differs"]
	o.Uncertain, o.Head = 0, 200
	r.l.Overflow["burn-record-differs"] = o
	r.dropReplaced()
	if len(r.l.Overflow) != 0 || !r.l.Recheck.Burns[40] || !r.l.Recheck.Burns[41] {
		t.Fatal(r.l.Overflow, r.l.Recheck)
	}
}
