package scenarios

import (
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
)

func TestTheExecutorOfAWaveInTheSummary(t *testing.T) {
	a := harness.ExecutorCount{Runs: 1000, Gets: 800, GetSeconds: 8, RunsSinceStart: 1000}
	b := harness.ExecutorCount{Runs: 5000, Gets: 3800, GetSeconds: 158, RunsSinceStart: 5000}
	text := executorText(false, a, b, map[string]float64{"Mint.MintRecord": 10, "Bonds.Bond": 20},
		map[string]float64{"Mint.MintRecord": 90, "Bonds.Bond": 30})
	for _, want := range []string{"4000 runs in the wave", "1000 at the wave's start", "5000 at its end",
		"15.0 ms at the start", "60.0 ms at the end", "3000 getters", "50.0 ms", "Mint.MintRecord 10.0 to 90.0",
		"a fresh executor per wave: no"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
	if text := executorText(true, a, b, nil, nil); !strings.Contains(text, "a fresh executor per wave: yes") ||
		!strings.Contains(text, "not measured") {
		t.Error(text)
	}
}
