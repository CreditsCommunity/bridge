package relayer_test

import (
	"context"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

// threeQualified is Registry holding the four conditions true of the three oldest applicants only.
type threeQualified struct{ contracts.Registry }

func (r threeQualified) Bootstrap(ctx context.Context, _ uint64) ([]cert.BootEntry, error) {
	list, err := r.Relayers(ctx)
	var out []cert.BootEntry
	for i, x := range list {
		e := cert.BootEntry{RelayerID: x.ID, D: cert.True, T: cert.True, F: cert.True, B: cert.True}
		if i > 2 {
			e.T = cert.False
		}
		out = append(out, e)
	}
	return out, err
}

// In the first wave, ctl status and ctl pending say whom activateBootstrap waits for, with the alarm.
func TestFirstWaveControlSaysWhomTheActivationWaitsFor(t *testing.T) {
	t.Parallel()
	g := firstWaveRigOf(t, 4)
	x := g.Nodes[0]
	founded := x.change
	x.change = func(d *relayer.Deps) {
		founded(d)
		d.Ten.Registry = threeQualified{d.Ten.Registry}
	}
	x.restart(t)
	x.cycle(t)
	x.cycle(t)
	svc := control.NewService(x.r, control.Options{})
	s, err := svc.Status(ctx)
	must(t, err)
	p, err := svc.Pending(ctx)
	must(t, err)
	if s.Bootstrap == nil || p.Bootstrap == nil || len(p.Bootstrap.Applicants) != 1 || p.Bootstrap.NoList || len(s.Alarms) == 0 {
		t.Fatalf("status %+v %v, pending %+v\n%s", s.Bootstrap, s.Alarms, p.Bootstrap, x.logs.String())
	}
}
