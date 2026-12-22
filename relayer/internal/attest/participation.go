package attest

import (
	"context"
	"fmt"
	"slices"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

const (
	dayMs     = 86_400_000
	blockPage = 100
)

// Report is the wallets that took part, as real trusted nodes, in the consensus of a block of a UTC day.
type Report struct {
	Day      uint32
	Wallets  [][32]byte // sorted
	ListHash [32]byte
}

// FirstBlockAtOrAfter is the first block of time ms or later; head+1 when no block up to head is.
func FirstBlockAtOrAfter(ctx context.Context, c credits.Chain, ms, head int64) (int64, error) {
	low, high := int64(1), head+1
	for low < high {
		mid := low + (high-low)/2
		b, err := c.Block(ctx, mid)
		if err != nil {
			return 0, fmt.Errorf("attest: block %d: %w", mid, err)
		}
		if b.TimeMs >= ms {
			high = mid
		} else {
			low = mid + 1
		}
	}
	return low, nil
}

// ComputeDay reads every block of UTC day `day` up to head and unites their real trusted wallets. The day must be
// over: a block up to head is of a later day. A block the node does not give makes it an error, never a shorter list.
func ComputeDay(ctx context.Context, c credits.Chain, day uint32, head int64) (Report, error) {
	first, err := FirstBlockAtOrAfter(ctx, c, int64(day)*dayMs, head)
	if err != nil {
		return Report{}, err
	}
	end, err := FirstBlockAtOrAfter(ctx, c, int64(day+1)*dayMs, head)
	if err != nil {
		return Report{}, err
	}
	if end > head {
		return Report{}, fmt.Errorf("attest: day %d is not over at block %d", day, head)
	}
	seen := map[[32]byte]bool{}
	for next := end - 1; next >= first; {
		blocks, err := c.Blocks(ctx, next, int(min(blockPage, next-first+1)))
		if err != nil {
			return Report{}, fmt.Errorf("attest: blocks from %d: %w", next, err)
		}
		if len(blocks) == 0 {
			return Report{}, fmt.Errorf("attest: no block %d: %w", next, credits.ErrNotFound)
		}
		for _, b := range blocks {
			if next < first {
				break
			}
			if b.Seq != next {
				return Report{}, fmt.Errorf("attest: block %d missing: %w", next, credits.ErrNotFound)
			}
			for _, w := range b.RealTrustedWallets() {
				seen[w] = true
			}
			next--
		}
	}
	wallets := make([][32]byte, 0, len(seen))
	for w := range seen {
		wallets = append(wallets, w)
	}
	slices.SortFunc(wallets, compareKeys)
	return Report{Day: day, Wallets: wallets, ListHash: listHash(wallets)}, nil
}
