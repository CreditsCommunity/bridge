//go:build faults && acceptance

package acceptance_test

import "testing"

// A withdrawal reaches the user's address with nobody claiming: the relayers claim it, one of them pays.
func TestTheRelayersClaimForTheUser(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: simOptions(7, 3, 20_000), claimPayments: true})
	for i := range 7 {
		must(t, c.W.SetSubmitter(i))
	}
	c.run(2)
	deposit := c.fund(user(1), 50*usdc)
	c.until("the deposit credited", 30, func() bool { return c.W.Credited(deposit) })
	id, err := c.W.BurnForEvm(user(1), 10*usdc, evmUser(1))
	must(t, err)
	c.until("claimed by a relayer", 30, func() bool { return c.W.Paid(id) })
	c.run(10)
	if got := c.W.ClaimPays(); len(got) != 1 || got[0].ID != id || got[0].Queued {
		t.Fatalf("claims sent: %+v", got)
	}
}
