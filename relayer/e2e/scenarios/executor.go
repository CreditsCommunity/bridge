// What a wave of a stress suite says of the executor of the harness node: its runs, and one getter at the wave's start
// and end.

package scenarios

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
)

// executorReadings is how many times each of the four getters is read for its mean.
const executorReadings = 11

// executorPoint is the executor at the start or the end of a wave.
type executorPoint struct {
	Count    harness.ExecutorCount `json:"count"`
	GetterMs map[string]float64    `json:"getterMs"`
}

// executorStart reads the getters, then counts: the wave's runs hold none of these. executorEnd counts first. nil:
// there is no harness node, or it did not answer.
func (s *stress) executorStart(ctx context.Context) *executorPoint {
	ms, err := s.meanGetterMs(ctx, executorReadings)
	if err != nil {
		s.e.Logf("stress: the getters at the start: %v", err)
	}
	c, err := s.e.CountExecutor(ctx)
	if err != nil {
		s.e.Logf("stress: the executor's runs: %v", err)
		return nil
	}
	return &executorPoint{c, ms}
}

func (s *stress) executorEnd(ctx context.Context, fact map[string]any, start *executorPoint, fresh bool, name string) {
	if start == nil {
		return
	}
	c, err := s.e.CountExecutor(ctx)
	if err != nil {
		s.e.Logf("stress: the executor's runs: %v", err)
		return
	}
	ms, err := s.meanGetterMs(ctx, executorReadings)
	if err != nil {
		s.e.Logf("stress: the getters at the end: %v", err)
	}
	fact["executor"] = map[string]any{"fresh": fresh, "start": start, "end": executorPoint{c, ms}}
	s.e.Summarise("== " + name + ", the executor\n" + executorText(fresh, start.Count, c, start.GetterMs, ms))
}

func executorText(fresh bool, a, b harness.ExecutorCount, startMs, endMs map[string]float64) string {
	yes := map[bool]string{false: "no", true: "yes"}[fresh]
	mean := func(ms map[string]float64) string {
		if len(ms) == 0 {
			return "not measured"
		}
		sum := 0.0
		for _, v := range ms {
			sum += v
		}
		return fmt.Sprintf("mean %.1f ms", sum/float64(len(ms)))
	}
	var each []string
	names := make([]string, 0, len(startMs))
	for name := range startMs {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if v, ok := endMs[name]; ok {
			each = append(each, fmt.Sprintf("%s %.1f to %.1f", name, startMs[name], v))
		}
	}
	over := 0.0
	if n := b.Gets - a.Gets; n > 0 {
		over = (b.GetSeconds - a.GetSeconds) * 1000 / float64(n)
	}
	return fmt.Sprintf("executor (a fresh executor per wave: %s): %d runs in the wave; its process had run %d at the "+
		"wave's start and %d at its end\n"+
		"one getter: %s at the start, %s at the end (%s); over the wave %d getters, mean %.1f ms in the executor\n",
		yes, b.Runs-a.Runs, a.RunsSinceStart, b.RunsSinceStart, mean(startMs), mean(endMs), strings.Join(each, ", "),
		b.Gets-a.Gets, over)
}
