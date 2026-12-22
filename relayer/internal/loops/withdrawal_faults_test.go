//go:build faults

package loops_test

import "testing"

func TestFalseClaimFault(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 100*usd)
	e := c.faulty(t, 0, "false-claim")
	c.record(t, c.burn(t, 10*usd))
	c.sign(t, e)
	ids, err := e.Pub.ClaimIndex()
	must(t, err)
	var false_ []uint64
	for _, id := range ids {
		if id >= 65 {
			false_ = append(false_, id)
		}
	}
	if !e.claimed(t, 0) || len(false_) == 0 {
		t.Fatalf("index %v", ids)
	}
	f, _, err := e.Pub.GetClaim(false_[0])
	must(t, err)
	if f.To != e.W.Identities[0].Signer.Address().Hex() {
		t.Fatalf("%+v", f)
	}
	if _, ok, err := e.Store.SignedWithdrawal(false_[0]); err != nil || ok {
		t.Fatal("recorded as honest", err)
	}
}
