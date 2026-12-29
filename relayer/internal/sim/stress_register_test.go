package sim_test

import (
	"slices"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// Token's register() runs the lazy work of its first call of an hour, as in the contract (token/Outer.java): the hourly
// snapshot and the buyback slot. While it did nothing there, the simulated one hid that the real bridge stood still after
// an outage with more than 512 burns (S3-5, stress run 51700604217).
func TestStressRegisterRunsTheHourlyWork(t *testing.T) {
	for _, c := range []struct {
		name string
		call func(*testing.T, *sim.World)
	}{
		// control: a call that runs the lazy work takes the snapshot of the new hour
		{name: "a VaultView relay", call: func(t *testing.T, w *sim.World) {
			relay(t, w, w.Token(0), fact(cert.NewVaultView(uint64(w.NowMs()/3_600_000), cert.VaultValues{})), seq(5))
		}},
		{name: "register", call: func(t *testing.T, w *sim.World) { must(t, w.Token(0).Register(ctx)) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := world(7, 0)
			periods := func() (out []uint64) {
				l, err := w.Token(0).Snapshot(ctx)
				must(t, err)
				for _, s := range l {
					out = append(out, s.Period)
				}
				return out
			}
			slot := func() contracts.TokenEpoch {
				e, err := w.Token(0).Epoch(ctx)
				must(t, err)
				return e
			}
			w.Advance(2 * time.Hour)
			hours, epoch := periods(), slot()
			c.call(t, w)
			if slices.Equal(periods(), hours) || slot() == epoch {
				t.Fatalf("snapshots %v, then %v; slot %d, then %d", hours, periods(), epoch.Slot, slot().Slot)
			}
		})
	}
}
