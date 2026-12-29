//go:build faults && acceptance

package acceptance_test

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// §7.10, BootstrapConditions: with a majority of the applicants keeping theirs back nothing is recorded of anyone,
// so nobody becomes a founder; once released they are.
func TestWithheldBootstrapConditions(t *testing.T) {
	t.Parallel()
	o := options{Options: sim.Options{NoGenesis: true}, noGenesisFile: true, faults: map[int]string{}}
	for _, i := range []int{3, 4, 5, 6} {
		o.faults[i] = "withhold=BootstrapConditions"
	}
	c := newCluster(t, o)
	c.donors()
	c.W.Advance(time.Minute) // the day's first block is deep
	for i := range c.N {
		c.apply(i)
	}
	// each applicant sends its own; Registry takes a value that most of them send
	taken := func() (n int) {
		day := uint64(c.W.NowMs() / 86_400_000)
		for _, d := range []uint64{day - 1, day} {
			got, err := c.W.Registry(0).Bootstrap(ctx, d)
			must(t, err)
			for _, v := range got {
				if v.D != cert.Unknown {
					n++
				}
			}
		}
		return n
	}
	c.run(90) // without the fault they are recorded after some 60 rounds
	if n := taken(); n != 0 {
		t.Fatal("recorded while a majority keeps it back", n)
	}
	for _, x := range c.N {
		x.restartWith("")
	}
	c.until("the conditions are recorded", 90, func() bool { return taken() == len(c.N) })
}
