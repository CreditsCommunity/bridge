package relayer

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// The archive's alarms are raised from several lanes at once: their lines are bounded all together, a critical one is
// still written.
func TestRaisedAlarmLinesAreBounded(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	w := sim.NewWorld(sim.Options{Relayers: 3, Founders: 3})
	r := &Relayer{log: slog.New(slog.NewJSONHandler(&out, nil)), d: Deps{Clock: w.Clock},
		raised: map[string]time.Time{}}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 500 {
				r.raise("archive-gap", false, "burns 1 to 2")
			}
		}()
	}
	wg.Wait()
	r.raise("archive-gap", true, "the critical one")
	r.raise("archive-gap", true, "the second critical one")
	s := out.String()
	if strings.Count(s, `"msg":"alarm archive-gap"`) != 21 || !strings.Contains(s, "the critical one") {
		t.Fatal(strings.Count(s, `"msg":"alarm archive-gap"`))
	}
	if _, ok := r.raised["archive-gap"]; !ok {
		t.Fatal("not raised")
	}
}
