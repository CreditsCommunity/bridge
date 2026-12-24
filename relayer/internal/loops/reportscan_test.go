package loops_test

// A day whose blocks take longer than one step goes on where it was (review G7 I-4).

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// slowBlocks gives pages pages of blocks a step; the next one ends the step.
type slowBlocks struct {
	credits.Chain
	pages int
	left  *int
	end   *context.CancelFunc
	read  *[]int64 // the block each page started from
}

func (s slowBlocks) Blocks(c context.Context, from int64, limit int) ([]credits.Block, error) {
	if *s.left == 0 {
		(*s.end)()
	}
	if err := c.Err(); err != nil {
		return nil, err
	}
	*s.left--
	*s.read = append(*s.read, from)
	return s.Chain.Blocks(c, from, limit)
}

func TestReportOfADayLongerThanAStep(t *testing.T) {
	c := attestCluster(t, 4)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	yesterday := c.today() - 1
	var (
		left int
		end  context.CancelFunc
		read []int64
	)
	slow := slowBlocks{e.L.Chain, 5, &left, &end, &read}
	e.L.Chain = slow
	sent := func() (n int) {
		periods, _ := c.attestCalls(t, 0, "participation")
		for _, d := range periods {
			if d == yesterday {
				n++
			}
		}
		return n
	}
	// a day is 2,880 blocks, 29 pages: 6 steps of 5
	steps := 0
	for ; sent() == 0 && steps < 8; steps++ {
		e.refresh(t)
		// a step is a new one each time: what it keeps is in the store
		step, stop := context.WithCancel(ctx)
		left, end = slow.pages, stop
		_ = e.L.ReportsStep(step)
		stop()
		e.W.AdvanceCreditsBlocks(1)
	}
	if sent() != 1 || steps < 6 {
		t.Fatal("reports of yesterday:", sent(), "after steps:", steps)
	}
	_, payloads := c.attestCalls(t, 0, "participation")
	for _, id := range c.W.Identities {
		if !slices.ContainsFunc(payloads, func(p string) bool {
			return strings.Contains(p, base58Of(id.NodeWallet))
		}) {
			t.Fatal("wallet missing:", payloads)
		}
	}
	// yesterday's pages were read once each
	first := read[0]
	n := 0
	for _, from := range read[:29] {
		if from == first {
			n++
		}
	}
	if n != 1 || !slices.IsSortedFunc(read[:29], func(a, b int64) int { return int(b - a) }) {
		t.Fatal("read again:", read[:29])
	}
}
