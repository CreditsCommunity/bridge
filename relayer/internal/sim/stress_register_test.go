package sim_test

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// Token's register() does nothing (docs/spec.md, "register() is a no-op"; token/Outer.java has an empty body): it takes no
// hourly snapshot and no buyback slot. The simulated one runs the lazy work, so the tests of SliceStep, which sends
// register() for that work, pass and the real bridge stands: on the real contracts Token stayed at the snapshot of one
// hour through 28 calls of register() in the four hours after it, and no replayed withdrawal was ever confirmed
// (stress run 51700604217).
func TestStressRegisterDoesNothingAsInTheContract(t *testing.T) {
	for _, c := range []struct {
		name  string
		call  func(*testing.T, *sim.World)
		moves bool
		fault bool
	}{
		// control: a call that runs the lazy work takes the snapshot of the new hour
		{name: "a VaultView relay", moves: true, call: func(t *testing.T, w *sim.World) {
			relay(t, w, w.Token(0), fact(cert.NewVaultView(uint64(w.NowMs()/3_600_000), cert.VaultValues{})), seq(5))
		}},
		{name: "register", fault: true, call: func(t *testing.T, w *sim.World) { must(t, w.Token(0).Register(ctx)) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.fault && os.Getenv("STRESS_FAULTS") == "" {
				t.Skip("fault S3-5 is open: STRESS_FAULTS=1 runs it")
			}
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
			moved := !slices.Equal(periods(), hours) || slot() != epoch
			if moved != c.moves {
				t.Fatalf("snapshots %v, then %v; slot %d, then %d", hours, periods(), epoch.Slot, slot().Slot)
			}
		})
	}
}
