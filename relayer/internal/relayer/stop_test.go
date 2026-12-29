// A relayer that is stopped: what its cut steps find is not an alarm. A source that fails while it runs still is.
package relayer_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// cutGenesis fails to answer once down is set, as a source does whose call was cancelled.
type cutGenesis struct {
	contracts.Exchange
	down *atomic.Bool
}

func (c cutGenesis) Genesis(ctx context.Context) ([32]byte, bool, error) {
	if c.down.Load() {
		return [32]byte{}, false, errors.New("context canceled")
	}
	return c.Exchange.Genesis(ctx)
}

// stopRig is one recovered relayer whose Exchange stops answering when down is set.
func stopRig(t *testing.T) (*node, *atomic.Bool) {
	g := newRig(t, sim.Options{}, 1)
	x, down := g.Nodes[0], &atomic.Bool{}
	x.change = func(d *relayer.Deps) { d.Ten.Exchange = cutGenesis{d.Ten.Exchange, down} }
	x.restart(t)
	must(t, x.r.Recover(ctx))
	plain(t, x)
	return x, down
}

// cycleStopped runs one cycle whose context is cancelled, and the source of down with it, when step starts.
func cycleStopped(t *testing.T, x *node, step string, down *atomic.Bool) (logged string) {
	t.Helper()
	run, stop := context.WithCancel(ctx)
	defer stop()
	x.setOnStep(func(name string) {
		if name == step {
			down.Store(true)
			stop()
			// the step goes on after the cycle has stopped waiting for it, as a step cut mid-call does
			time.Sleep(50 * time.Millisecond)
		}
	})
	x.forget()
	before := len(x.logs.String())
	if err := x.r.Cycle(run); !errors.Is(err, context.Canceled) {
		t.Fatal("the cycle was not stopped", err)
	}
	x.r.Close() // every step has ended
	return x.logs.String()[before:]
}

func TestSourceThatFailsStillAlarms(t *testing.T) {
	t.Parallel()
	x, down := stopRig(t)
	down.Store(true)
	before := len(x.logs.String())
	plain(t, x)
	if !strings.Contains(x.logs.String()[before:], "alarm watchdog-unreadable") || !x.alarm("watchdog-unreadable") {
		t.Fatal(x.r.Alarms())
	}
}

func TestStepCutByTheStopRaisesNoAlarm(t *testing.T) {
	t.Parallel()
	x, down := stopRig(t)
	had := x.r.Alarms()
	logged := cycleStopped(t, x, "Watchdog", down)
	for _, line := range strings.Split(logged, "\n") {
		// an alarm that stood before the stop (this rig has no genesis file) is said again by Refresh; none is new
		if i := strings.Index(line, `"alarm `); i >= 0 {
			name, _, _ := strings.Cut(line[i+len(`"alarm `):], `"`)
			if !slices.Contains(had, name) {
				t.Fatal(line)
			}
		}
	}
	if !slices.Equal(x.r.Alarms(), had) {
		t.Fatal("the alarms changed", had, x.r.Alarms())
	}
}

func TestNoStepStartsAfterTheStop(t *testing.T) {
	t.Parallel()
	x, down := stopRig(t)
	cycleStopped(t, x, "Refresh", down)
	if got := x.steps(); !slices.Equal(got, []string{"Refresh"}) {
		t.Fatal(got)
	}
}

func TestStepStillRunningAtTheStopIsNotHung(t *testing.T) {
	t.Parallel()
	x, _ := stopRig(t)
	run, stop := context.WithCancel(ctx)
	defer stop()
	s := newStuck(t)
	x.setOnStep(func(name string) {
		if name == "Sets" {
			stop()
			s.block()
		}
	})
	if err := x.r.Cycle(run); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if x.alarm("step-hung") {
		t.Fatal(x.r.Alarms())
	}
	st, _, err := x.pub.GetStatus()
	must(t, err)
	if slices.Contains(st.Alarms, "step-hung") {
		t.Fatal("status", st.Alarms)
	}
}

// A check that the stop cut has not been blind since then: after the restart its hour starts at the first real failure.
func TestStopDoesNotStartACheckBlindness(t *testing.T) {
	t.Parallel()
	x, down := stopRig(t)
	cycleStopped(t, x, "Watchdog", down)
	x.rig.jump(t, 3*time.Hour)
	x.restart(t)
	down.Store(true)
	plain(t, x)
	if !x.alarm("watchdog-unreadable") || x.alarm("watchdog-blind") {
		t.Fatal(x.r.Alarms())
	}
}
