//go:build faults && acceptance

// The scenarios of spec §12.4. Seven relayers unless stated: T 4, majority 4, U 5.
package acceptance_test

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// "T − 1 relayers offline: nothing minted, recorded or paid; resumes on return."
func TestTMinus1Offline(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	c.fund(user(1), 100*usdc)

	c.stop(3, 4, 5, 6) // T 4: three run
	deposit := c.W.Deposit(user(2), 50*usdc, 0)
	withdrawal, err := c.W.BurnForEvm(user(1), 10*usdc, evmUser(1))
	must(t, err)
	c.run(30)
	if c.W.Minted(deposit) || c.W.Credited(deposit) || c.balance(user(2)) != 0 {
		t.Fatal("minted by three relayers", c.W.Relays(cert.Mint))
	}
	if _, ok := c.W.Record(withdrawal); ok {
		t.Fatal("recorded by three relayers", c.W.Relays(cert.Burn))
	}
	if err := c.pay(withdrawal); err == nil || c.W.Paid(withdrawal) {
		t.Fatal("paid by three relayers")
	}

	c.start(3, 4, 5, 6)
	c.until("all applied", 40, func() bool {
		_, recorded := c.W.Record(withdrawal)
		return c.W.Credited(deposit) && recorded && len(c.claimFiles(withdrawal)) >= 4
	})
	// 50 less the bridge fee (0.05) and the conversion's budget (2 %, at least 1), of which what bought nothing returns
	if b := c.balance(user(2)); !c.W.Minted(deposit) || b < 48*usdc+950_000 || b > 50*usdc {
		t.Fatal("the deposit is not the user's", c.balance(user(2)))
	}
	must(t, c.pay(withdrawal))
	if !c.W.Paid(withdrawal) {
		t.Fatal("not paid", c.W.LastRefusal())
	}
}

// pauseFull is PauseState.Kind of a full pause (two distinct pausers).
const pauseFull = 2

// "One relayer signs a false claim: anyone proves it in Custody, also while Token is paused; the honest majority relays
// FalseClaim; Bonds slashes; Registry and Gov follow by Slashed."
func TestOneFalseClaimSlashed(t *testing.T) {
	t.Parallel()
	const liar = 6
	c := newCluster(t, options{faults: map[int]string{liar: "false-claim=collude"}})

	// the false claim is published first; then two relayers pause Token in full, and only then the others look
	for range 4 {
		c.N[liar].cycle()
		c.W.Advance(round)
	}
	ids, err := c.N[liar].pub.ClaimIndex()
	must(t, err)
	if len(ids) != 1 {
		c.dump()
		t.Fatalf("the liar publishes claims %v, one expected", ids)
	}
	must(t, c.W.Token(0).PauseCall(ctx, "acceptance"))
	must(t, c.W.Token(1).PauseCall(ctx, "acceptance"))
	if p := c.W.PauseState(); p.Kind != pauseFull {
		t.Fatalf("Token is not paused in full: %+v", p)
	}

	liarWallet, liarSigner := c.N[liar].wallet(), c.N[liar].signer()
	c.until("slashed in Bonds and followed by Registry and Gov", 40, func() bool {
		return c.W.Slashed(liarWallet) && len(c.appliedTo(cert.Slashed, cert.TargetRegistry)) > 0 &&
			len(c.appliedTo(cert.Slashed, cert.TargetGov)) > 0
	})
	if p := c.W.PauseState(); p.Kind != pauseFull {
		t.Fatalf("the pause is over, the proof was not made under it: %+v", p)
	}
	rec, ok, err := c.W.Custody(0).FalseClaimOf(ctx, liarSigner)
	must(t, err)
	if !ok {
		t.Fatal("no false claim in Custody for the liar", rec)
	}
	proof, ok, err := c.W.Custody(0).FalseClaim(ctx, rec)
	must(t, err)
	if !ok || proof.FalseID != rec || proof.Signer != liarSigner {
		t.Fatalf("false claim %d: %+v", rec, proof)
	}
	relayed := c.appliedTo(cert.FalseClaim, cert.TargetBonds)
	if len(relayed) != 1 || relayed[0] == liar {
		t.Fatalf("FalseClaim applied by %v: %+v", relayed, c.W.Relays(cert.FalseClaim))
	}
	if got := c.W.Status(liar); got != "Slashed" {
		t.Fatalf("Registry holds the liar as %q", got)
	}
	for _, x := range c.N[:liar] {
		if c.W.Slashed(x.wallet()) || c.W.Status(x.i) != "Active" {
			t.Fatalf("honest relayer %d: slashed or %s", x.i, c.W.Status(x.i))
		}
	}
}
