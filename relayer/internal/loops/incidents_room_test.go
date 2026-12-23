package loops

import "testing"

// Accepted entries stay in the lists for good: they must not take the room of a new one.
func TestAcceptedEntriesDoNotFillAList(t *testing.T) {
	list, accepted := map[uint64]string{}, map[uint64]bool{}
	for id := range uint64(wdBad) {
		keep(list, id, "x", accepted)
		accepted[id] = true
	}
	keep(list, 100, "new", accepted)
	if list[100] != "new" {
		t.Fatal("a new finding was lost")
	}
	for id := range uint64(2 * wdBad) {
		keep(list, 200+id, "y", accepted)
	}
	if len(list) != 2*wdBad {
		t.Fatal(len(list))
	}
	keep(list, 100, "changed", accepted)
	if list[100] != "changed" {
		t.Fatal("a full list kept an old value")
	}
}
