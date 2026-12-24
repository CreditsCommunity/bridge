package scenarios

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
)

func TestReportPassesOnlyWhenEveryScenarioDid(t *testing.T) {
	ok := func(context.Context) (string, error) { return "fine", nil }
	bad := func(context.Context) (string, error) { return "", errors.New("no coins") }
	panics := func(context.Context) (string, error) { panic("boom") }
	for name, c := range map[string]struct {
		list   []Scenario
		passed bool
	}{
		"all":    {[]Scenario{{"a", ok}, {"b", ok}}, true},
		"one":    {[]Scenario{{"a", ok}, {"b", bad}}, false},
		"panics": {[]Scenario{{"a", panics}}, false},
		"none":   {nil, false},
	} {
		r := Run(context.Background(), "smoke", c.list)
		if r.Passed != c.passed || len(r.Scenarios) != len(c.list) {
			t.Fatal(name, r)
		}
		data, err := json.Marshal(r)
		if err != nil || !strings.Contains(string(data), `"passed":`) {
			t.Fatal(name, string(data), err)
		}
	}
}

// A scenario after a failed one is not run: it would stand on a state that is not there.
func TestReportSkipsAfterAFailure(t *testing.T) {
	ran := false
	r := Run(context.Background(), "smoke", []Scenario{
		{"a", func(context.Context) (string, error) { return "", errors.New("x") }},
		{"b", func(context.Context) (string, error) { ran = true; return "", nil }},
	})
	if ran || r.Scenarios[1].Passed || r.Scenarios[1].Details != "not run" {
		t.Fatal(r)
	}
}

func TestOnlyKnownSuites(t *testing.T) {
	for _, s := range []string{"nope"} {
		if _, err := Suite(s, nil); err == nil {
			t.Fatal(s, "has no scenarios yet")
		}
	}
	for _, s := range []string{"smoke", "attacks", "attacks-coalition", "attacks-burn", "attacks-credit",
		"attacks-debits", "recovery", "network", "network-faults", "network-coalition", "network-smoke"} {
		if list, err := Suite(s, &harness.Env{}); err != nil || len(list) == 0 {
			t.Fatal(s, err)
		}
	}
}
