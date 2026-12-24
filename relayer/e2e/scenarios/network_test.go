package scenarios

import (
	"slices"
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

// The members read a peer's claim index once an hour. The false claim of one has to be the first claim its signer
// publishes, or its proof waits for the next hour: nothing that records a withdrawal runs before it.
func TestFalseClaimOfOneRunsBeforeAnyClaim(t *testing.T) {
	list, err := Suite("network-false-claim", &harness.Env{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range list {
		names = append(names, s.Name)
	}
	want := []string{"genesis", "deposit-and-conversion", "false-claim-of-one", "facts", "one-state-on-every-node"}
	if !slices.Equal(names, want) {
		t.Fatal(names)
	}
	faults, err := Suite("network-faults", &harness.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(faults, func(s Scenario) bool { return s.Name == "false-claim-of-one" }) {
		t.Fatal("false-claim-of-one runs after post-alone's withdrawal")
	}
}

// Whether a deposit was made, or credited, while the node was away.
func TestAwayAt(t *testing.T) {
	t0 := time.Unix(1000, 0)
	events := []harness.NodeEvent{{At: t0, Up: false}, {At: t0.Add(40 * time.Second), Up: true}}
	for after, want := range map[time.Duration]bool{-time.Second: false, time.Second: true, time.Minute: false} {
		if got := awayAt(events, t0.Add(after)); got != want {
			t.Fatal(after, got)
		}
	}
}
