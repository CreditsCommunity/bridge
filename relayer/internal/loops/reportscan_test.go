package loops_test

// A day whose blocks take longer than one step goes on where it was (review G7 I-4).

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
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

// readThenFailing is a later cycle's watchdog failing while a day's chunk is read, before it is sent.
type readThenFailing struct {
	attestAPI
	on      *bool
	verdict *bool
	calls   *int
}

func (a readThenFailing) Attestation(c context.Context, kind string, period uint64, chunk int) (contracts.AttestationState, error) {
	if *a.on {
		*a.verdict = false
	}
	return a.attestAPI.Attestation(c, kind, period, chunk)
}

func (a readThenFailing) Attest(c context.Context, period uint64, kind, payload, version string) (string, error) {
	*a.calls++
	return a.attestAPI.Attest(c, period, kind, payload, version)
}

// The reports run behind the cycle: the verdict is asked right before each call, and a report held back waits no hour.
func TestNoReportOnceTheVerdictIsGone(t *testing.T) {
	c := attestCluster(t, 4)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	on, verdict, calls := true, true, 0
	e.L.Ten.Attest = readThenFailing{e.L.Ten.Attest, &on, &verdict, &calls}
	e.L.Verdict = func() bool { return verdict }
	e.reports(t, 1)
	if calls != 0 {
		t.Fatal("sent with the watchdog failing:", calls)
	}
	on, verdict = false, true
	e.reports(t, 1)
	if calls == 0 {
		t.Fatal("a report held back waits an hour")
	}
}

// A block replaced among those already read makes the day's scan start again, once (re-review G7 N-5).
func TestReportScanStartsAgainAfterABlockReplacement(t *testing.T) {
	c := attestCluster(t, 4)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	var (
		left     int
		end      context.CancelFunc
		read     []int64
		replaced int64
	)
	slow := slowBlocks{e.L.Chain, 5, &left, &end, &read}
	e.L.Chain = slow
	for steps := range 14 {
		e.refresh(t)
		if steps == 1 {
			replaced = read[0] - 100 // among the blocks of the first step, and deep by now
		}
		if steps >= 1 {
			e.L.Health.LastUncertain = replaced
		}
		step, stop := context.WithCancel(ctx)
		left, end = slow.pages, stop
		_ = e.L.ReportsStep(step)
		stop()
		e.W.AdvanceCreditsBlocks(1)
	}
	starts := 0
	for _, from := range read {
		if from == read[0] {
			starts++
		}
	}
	if starts != 2 {
		t.Fatal("the day was begun", starts, "times:", read)
	}
}
