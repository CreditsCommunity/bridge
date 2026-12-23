// The network suite (plan Task 40): the bridge on five real Credits nodes (harness/network.go). The steps of the other
// suites that need no jump of time, then what only real nodes show.

package scenarios

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
)

func networkSuite(e *harness.Env) []Scenario {
	m := &measures{e: e}
	list := userPath(e, "genesis", "ctl", "deposit-and-conversion", "withdrawal")
	smoked := smoke(e)
	for _, name := range []string{"history", "relayers"} {
		list = append(list, smoked[slices.IndexFunc(smoked, func(s Scenario) bool { return s.Name == name })])
	}
	// the watch of the blocks runs from the first scenario on
	first := list[0].Run
	list[0].Run = func(ctx context.Context) (string, error) {
		m.watch(context.WithoutCancel(ctx))
		return first(ctx)
	}
	return append(list,
		Scenario{"refused-calls", m.refused},
		Scenario{"node-restart", m.restart},
		Scenario{"facts", m.facts},
		Scenario{"one-state-on-every-node", m.oneState},
	)
}

// restartSeen is how long the watched node was away, and whether it came back.
func restartSeen(events []harness.NodeEvent) (away time.Duration, back bool) {
	var down time.Time
	for _, ev := range events {
		switch {
		case !ev.Up:
			down = ev.At
		case !down.IsZero():
			return ev.At.Sub(down), true
		}
	}
	return 0, false
}

// restart waits for run.sh to stop its last node and start it again (RESTART_AT), and then has a deposit go through:
// the relayers that use that node and the others go on.
func (m *measures) restart(ctx context.Context) (string, error) {
	var away time.Duration
	err := m.e.Wait(ctx, 25*time.Minute, "the restarted node to be back", func() (bool, error) {
		var back bool
		away, back = restartSeen(m.e.NodeEvents())
		return back, nil
	})
	if err != nil {
		return "", err
	}
	f := &faulty{e: m.e}
	id, user, err := f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	start := time.Now()
	if err := f.credit(ctx, id, user); err != nil {
		return "", err
	}
	m.e.Facts["node_events"] = m.e.NodeEvents()
	return fmt.Sprintf("the node was away %s; deposit %d minted and credited %s after", away.Round(time.Second), id,
		time.Since(start).Round(time.Second)), nil
}

// oneState waits for every node to hold each of the ten contracts with one state.
func (m *measures) oneState(ctx context.Context) (string, error) {
	var out []string
	for _, c := range m.e.Contracts10() {
		h, err := m.e.SameState(ctx, 5*time.Minute, c)
		if err != nil {
			return "", err
		}
		out = append(out, h)
	}
	m.e.Facts["state_hashes"] = out
	return fmt.Sprintf("ten contracts, one state each on %d nodes: %s", m.e.Nodes, strings.Join(out, " ")), nil
}
