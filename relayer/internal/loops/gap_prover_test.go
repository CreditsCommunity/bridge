package loops_test

import (
	"context"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// gapRecords is an archive with a gap: it counts what it is asked.
type gapRecords struct{ asked *int }

func (g gapRecords) Get(context.Context, archive.Source, uint64) (archive.Record, error) {
	*g.asked++
	return archive.Record{}, archive.ErrArchiveGap
}

func (gapRecords) AwaitsSnapshot(archive.Source) bool { return false }

// Claims of one bucket need the same records: once they cannot be had, a step does not ask again for each claim. What
// does not need them is proven all the same.
func TestProverAsksOnceForABucketWithAGap(t *testing.T) {
	t.Parallel()
	c := newProverWith(t, 3, 8000*usd)
	c.many(t, 600)
	for _, id := range []uint64{3, 4, 5, 600} {
		c.serve(t, 1, claimOf(id, 2*int64(usd)))
	}
	e := c.Envs[0]
	asked := 0
	e.L.Records = gapRecords{&asked}
	for range 2 {
		e.refresh(t)
		_ = loops.ProverStep(ctx, e.L) // the gap is its error
	}
	if !e.alarm(archive.AlarmArchiveGap) {
		t.Fatal(e.L.Alarms)
	}
	// once a step
	if asked < 1 || asked > 2 {
		t.Fatal("asked", asked, "times")
	}
}
