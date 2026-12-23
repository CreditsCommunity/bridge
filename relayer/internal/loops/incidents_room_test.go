package loops

import "testing"

// A finding that does not fit its list is never dropped silently: the check keeps a mark of it.
func TestAFullListKeepsAMark(t *testing.T) {
	var l wdLedger
	l.init()
	for id := range uint64(wdBad) {
		keep(&l, "burn-record-differs", l.BadBurns, id, id, "x")
	}
	if len(l.Overflow) != 0 {
		t.Fatal(l.Overflow)
	}
	keep(&l, "burn-record-differs", l.BadBurns, 3, 3, "changed")
	for _, id := range []uint64{40, 41, 40} {
		keep(&l, "burn-record-differs", l.BadBurns, id, id, "new")
	}
	m := l.Overflow["burn-record-differs"]
	if len(l.BadBurns) != wdBad || l.BadBurns[3] != "changed" || m.First != 40 || len(m.IDs) != 2 {
		t.Fatalf("%d %+v", len(l.BadBurns), m)
	}
	// room made later does not clear the mark
	delete(l.BadBurns, 0)
	keep(&l, "burn-record-differs", l.BadBurns, 50, 50, "new")
	if _, ok := l.Overflow["burn-record-differs"]; !ok {
		t.Fatal("the mark is gone")
	}
}
