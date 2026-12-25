package loops_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// laggingMint is Mint on a node that takes a while for each getter, with 256 minted ids.
type laggingMint struct {
	mintTen
	each time.Duration
	top  *uint64
}

func (s laggingMint) Window(ctx context.Context) (contracts.Window, error) {
	w, err := s.mintTen.Window(ctx)
	w.MintedBelow, w.MintedAbove = 256, 256
	return w, err
}

func (s laggingMint) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	select {
	case <-ctx.Done():
		return contracts.MintRecord{}, ctx.Err()
	case <-time.After(s.each):
	}
	*s.top = max(*s.top, id)
	return contracts.MintRecord{ID: id}, nil
}

// Fault S3-2, found by stress-load (n=100, 7 relayers): FlagStep reads the last 256 Mint records in one pass, one after
// the other, and keeps nothing of a pass its deadline (20 s) cut. On a node that needs more than 78 ms a record it
// never ends: from then on this relayer signs no flag and no status update, and each run begins at the first record.
func TestStressFlagStepGetsOnOnASlowNode(t *testing.T) {
	if os.Getenv("STRESS_FAULTS") == "" {
		t.Skip("fault S3-2 is open: STRESS_FAULTS=1 runs it")
	}
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	var top uint64
	// a hundredth of the real times: 0.2 s for a pass of 256 records at 1 ms
	e.L.Ten.Mint = laggingMint{e.L.Ten.Mint, time.Millisecond, &top}
	for range 10 {
		c.W.Advance(5 * time.Minute)
		must(t, c.W.PrimeStore(e.Store, 200))
		e.refresh(t)
		short, cancel := context.WithTimeout(ctx, loops.StepLimit/100)
		err := loops.FlagStep(short, e.L)
		cancel()
		if err == nil {
			return
		}
	}
	t.Fatalf("ten runs, none ended; the last record ever read is %d of 255", top)
}
