package relayer_test

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// Fault S3-4, found by stress-load (n=300 mixed, 7 relayers, seed 1, twice): 300 withdrawals stood in Token for 41
// minutes and no relayer signed one. The node's head is read once, at the start of a cycle, and holds for 60 s
// (credits.maxSkewMs). When the watchdog, Deposit and ReportMint take longer than that together, as they do with
// hundreds of deposits under way, Burns, Credits and the archive that come after them find the head too old: they sign
// nothing, in no cycle, and say nothing. Each step keeps its own deadline of 20 s meanwhile.
func TestStressBurnsAreSignedInSlowCycles(t *testing.T) {
	if os.Getenv("STRESS_FAULTS") == "" {
		t.Skip("fault S3-4 is open: STRESS_FAULTS=1 runs it")
	}
	t.Parallel()
	for name, each := range map[string]time.Duration{
		"control: 45 s before the burns": 10 * time.Second,
		"65 s before the burns":          20 * time.Second,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := three(t) // after the mint only the first one runs
			x := g.Nodes[0]
			d := g.W.Deposit(user(1), 100_000_000, 0)
			g.run(t, 8)
			if !g.W.Minted(d) {
				t.Fatal("not minted", x.r.Alarms())
			}
			id, err := g.W.BurnForEvm(user(1), 10_000_000, common.Address{19: 7})
			must(t, err)
			x.setOnStep(func(step string) {
				switch step {
				case "Watchdog":
					g.W.Advance(25 * time.Second)
				case "Deposit", "ReportMint":
					g.W.Advance(each)
				}
			})
			for range 20 {
				x.cycle(t)
				g.W.Advance(2 * time.Second)
				if _, ok, err := x.st.Cert(cert.Burn, strconv.FormatUint(id, 10)); err != nil {
					t.Fatal(err)
				} else if ok {
					return
				}
			}
			t.Fatal("20 cycles, and the withdrawal is not signed; alarms:", x.r.Alarms())
		})
	}
}
