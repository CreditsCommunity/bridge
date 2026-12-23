package loops_test

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// A coalition certifies payees of its own before the honest lists have their signatures: Rewards keeps the first and
// splits by it. The relayers that signed another list sign none of the epoch's Payout.
func TestFalsePayeesStopThePayout(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	donors(c)
	advanceTo(t, c.W, 0, time.Minute)
	for _, e := range c.Envs[:2] { // the third signs no list of its own
		e.run(t, loops.PayeesStep)
	}
	advanceTo(t, c.W, 1, 20*time.Minute)
	thief := []cert.Payee{{Wallet: [32]byte{31: 66}, WholeCS: 1000}}
	relayRewards(t, c.W, mustFactOf(t)(cert.NewPayees(0, c.W.Identities[0].NodeWallet, thief)), 0, 1)
	sourcesIn(t, c.W, []uint64{100, 100, 79}, allSources...)
	c.pipe(t)
	c.Envs[0].closeAfterDelay(t)
	acc, err := c.W.Rewards(0).Accounting(ctx, 0)
	must(t, err)
	if !acc.Closed {
		t.Fatal(c.Envs[0].L.Alarms)
	}
	deepen(c.W)
	for _, e := range c.Envs {
		e.twice(t, loops.PayoutStep)
		e.run(t, loops.PayoutStep)
	}
	for _, e := range c.Envs[:2] {
		if _, ok := c.signed(t, e.I, cert.Payout, "0:0"); ok || !alarmed(e, loops.AlarmPayeesDiffer) {
			t.Fatal(e.I, ok, e.L.Alarms)
		}
	}
	// with no list of its own it has nothing to compare with: it says so and signs
	e := c.Envs[2]
	if _, ok := c.signed(t, 2, cert.Payout, "0:0"); !ok || !alarmed(e, loops.AlarmPayeesDiffer) {
		t.Fatal(ok, e.L.Alarms)
	}
}
