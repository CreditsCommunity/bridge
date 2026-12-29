package loops

import (
	"strconv"
	"testing"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// Mint clears the flag in the first call after a mark leaves the 7 days: its first sighting is then still inside.
func TestOrphanVerdictAtTheEdges(t *testing.T) {
	const week, at = int64(weekDays * dayMillis), int64(100 * dayMillis)
	node := [32]byte{7}
	book := func(first MarkSpan, since int64) *factBook {
		b := &factBook{Marks: map[string]MarkSpan{}, MarksSince: since, MarksAt: at}
		for i, m := range []MarkSpan{first, {at - 5000, at - 4000}, {at - 5000, at - 4000}, {at - 5000, at - 4000}} {
			b.Marks[strconv.Itoa(i)+":"+base58.Encode(node[:])] = m
		}
		return b
	}
	edge, inside := MarkSpan{at - week - 1000, at - week + 1000}, MarkSpan{at - 9000, at - 8000}
	gone, watched, late := MarkSpan{at - week - 9000, at - week - 8000}, at-2*week, at-week/2
	for name, c := range map[string]struct {
		mark  MarkSpan
		since int64
		on    bool
		want  verdict
	}{
		"off at the edge":             {edge, watched, false, agrees},
		"off after a gap":             {edge, late, false, agrees},
		"off, mark gone":              {gone, watched, false, agrees},
		"off, four marks inside":      {inside, watched, false, contradicts},
		"on at the edge":              {edge, watched, true, notAtHand},
		"on, mark gone":               {gone, watched, true, contradicts},
		"on, mark gone, after a gap":  {gone, late, true, notAtHand},
		"on, four marks inside":       {inside, watched, true, agrees},
		"on, four marks, after a gap": {inside, late, true, agrees},
	} {
		if got, _ := orphanVerdict(book(c.mark, c.since), true, node, contracts.Flag{On: c.on, AtMs: at}); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
