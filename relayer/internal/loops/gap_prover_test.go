package loops_test

import (
	"context"
	"testing"
	"time"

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
	for _, id := range []uint64{3, 4, 5} {
		c.serve(t, 1, claimOf(id, 2*int64(usd)))
	}
	c.serve(t, 2, claimOf(599, 2*int64(usd)))
	c.jump(t, 201*time.Second) // the kept record of 599 is past the proof depth
	e := c.Envs[0]
	asked := 0
	e.L.Records = gapRecords{&asked}
	for step := 1; step <= 2; step++ {
		e.refresh(t)
		_ = loops.ProverStep(ctx, e.L) // the gap is its error
		if !e.alarm(archive.AlarmArchiveGap) {
			t.Fatal(e.L.Alarms)
		}
		if asked != step {
			t.Fatal("asked", asked, "times in", step, "steps")
		}
	}
	if _, ok := c.falseOf(t, 2); !ok {
		t.Fatal("the claim of a kept record is not proven", c.W.LastRefusal(), e.L.Alarms)
	}
}
