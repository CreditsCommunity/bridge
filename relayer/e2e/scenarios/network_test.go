package scenarios

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
)

// The network suite starts where a user does and ends by comparing the nodes.
func TestNetworkSuiteEndsOnOneState(t *testing.T) {
	list, err := Suite("network", &harness.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if list[0].Name != "genesis" || list[len(list)-1].Name != "one-state-on-every-node" {
		t.Fatal(list[0].Name, list[len(list)-1].Name)
	}
}

// What the report says of a node that was stopped and came back: how long it was away.
func TestRestartSeen(t *testing.T) {
	t0 := time.Unix(1000, 0)
	for name, c := range map[string]struct {
		events []harness.NodeEvent
		away   time.Duration
		back   bool
	}{
		"nothing": {nil, 0, false},
		"down":    {[]harness.NodeEvent{{At: t0, Up: false}}, 0, false},
		"back":    {[]harness.NodeEvent{{At: t0, Up: false}, {At: t0.Add(40 * time.Second), Up: true}}, 40 * time.Second, true},
	} {
		away, back := restartSeen(c.events)
		if away != c.away || back != c.back {
			t.Fatal(name, away, back)
		}
	}
}
