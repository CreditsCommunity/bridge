package attest

import (
	"context"
	"errors"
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

// ErrNotOver: the day is not over at the head given.
var ErrNotOver = errors.New("attest: the day is not over")

// DayScan is how far the blocks of a UTC day have been read, from its last block down: what a caller keeps to go on
// with, after its time is up or a restart. The zero value is a scan not begun.
type DayScan struct {
	First, Next int64      // the day's first block and the next one to read; 0 and 0 before the first call
	Wallets     [][32]byte // seen so far, sorted; at most one more than a report holds
}

// Read goes on reading the blocks of UTC day `day` up to head until every one is read, and gives the report. keep is
// called after each page. The day must be over: a block up to head is of a later day. A block the node does not give
// makes it an error, never a shorter list; a day with more wallets than a report holds (128) ends with 129 of them,
// which ParticipationChunks refuses.
func (s *DayScan) Read(ctx context.Context, c credits.Chain, day uint32, head int64, keep func() error) (Report, error) {
	if s.First == 0 {
		first, err := FirstBlockAtOrAfter(ctx, c, int64(day)*dayMs, head)
		if err != nil {
			return Report{}, err
		}
		end, err := FirstBlockAtOrAfter(ctx, c, int64(day+1)*dayMs, head)
		if err != nil {
			return Report{}, err
		}
		if end > head {
			return Report{}, fmt.Errorf("%w: day %d at block %d", ErrNotOver, day, head)
		}
		s.First, s.Next = first, end-1
	}
	seen := map[[32]byte]bool{}
	for _, w := range s.Wallets {
		seen[w] = true
	}
	for s.Next >= s.First && len(seen) <= maxReport {
		next := s.Next
		blocks, err := c.Blocks(ctx, next, int(min(blockPage, next-s.First+1)))
		if err != nil {
			return Report{}, fmt.Errorf("attest: blocks from %d: %w", next, err)
		}
		if len(blocks) == 0 {
			return Report{}, fmt.Errorf("attest: no block %d: %w", next, credits.ErrNotFound)
		}
		for _, b := range blocks {
			if next < s.First {
				break
			}
			if b.Seq != next {
				return Report{}, fmt.Errorf("attest: block %d missing: %w", next, credits.ErrNotFound)
			}
			for _, w := range b.RealTrustedWallets() {
				if len(seen) <= maxReport {
					seen[w] = true
				}
			}
			next--
		}
		s.Next = next // a page counts when all of it did
		s.Wallets = sorted(seen)
		if err := keep(); err != nil {
			return Report{}, err
		}
	}
	wallets := sorted(seen)
	return Report{Day: day, Wallets: wallets, ListHash: listHash(wallets)}, nil
}

func sorted(set map[[32]byte]bool) [][32]byte {
	wallets := make([][32]byte, 0, len(set))
	for w := range set {
		wallets = append(wallets, w)
	}
	slices.SortFunc(wallets, compareKeys)
	return wallets
}

// ComputeDay is DayScan's read of a whole day at once.
func ComputeDay(ctx context.Context, c credits.Chain, day uint32, head int64) (Report, error) {
	var s DayScan
	return s.Read(ctx, c, day, head, func() error { return nil })
}
