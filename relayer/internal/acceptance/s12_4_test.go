//go:build faults && acceptance

// The scenarios of spec §12.4. Seven relayers unless stated: T 4, majority 4, U 5.
package acceptance_test

import (
	"testing"
	"time"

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
	c.publishFirst(liar)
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

// A genuine slash does not stop the bridge: the slashed member is certified out of the set and mints go on (the
// watchdog's rule for Bonds' copy, spec 7.5).
func TestSlashedMemberLeavesTheSet(t *testing.T) {
	t.Parallel()
	const liar = 6
	c := newCluster(t, options{faults: map[int]string{liar: "false-claim=collude"}})
	c.publishFirst(liar)
	left := func() bool {
		if p := c.W.PauseState(); p.Kind != 0 {
			c.dump()
			t.Fatalf("Token is paused: %+v", p)
		}
		return c.W.Status(liar) == "Slashed" && len(c.appliedTo(cert.Slashed, cert.TargetGov)) > 0 &&
			c.W.CopyNonce(cert.TargetBonds) > 0 && c.W.CopyNonce(cert.TargetToken) > 0 &&
			c.W.CopyNonce(cert.TargetMint) > 0
	}
	c.until("out of the set of Registry, Bonds, Token and Mint", 60, left)
	c.run(3)
	if !c.W.Slashed(c.N[liar].wallet()) {
		t.Fatal("not slashed")
	}
	c.fund(user(1), 100*usdc)
	if p := c.W.PauseState(); p.Kind != 0 {
		t.Fatalf("Token is paused: %+v", p)
	}
	for _, x := range c.N[:liar] {
		if x.alarm("watchdog-failure") || x.alarm("slashed-member-in-set") {
			t.Fatalf("relayer %d: %v", x.i, x.r.Alarms())
		}
	}
}

// Four members of seven (T 4) slashed at once: the bridge pauses, Slashed is certified all the same, the set shrinks
// and the failure ends. A FalseClaim of the fourth needs its victim's own signature, which its software never gives:
// the four are slashed by hand, with every key.
func TestTSlashedAtOnceLeaveTheSet(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	for _, i := range []int{3, 4, 5, 6} {
		c.slashByHand(i)
	}
	c.until("paused", 10, func() bool { return c.W.PauseState().Kind != 0 })
	c.until("four slashed members out of the set", 80, func() bool {
		return len(c.appliedTo(cert.Slashed, cert.TargetRegistry)) == 4 && c.W.CopyNonce(cert.TargetBonds) > 0 &&
			c.W.CopyNonce(cert.TargetToken) > 0
	})
	c.until("the failure over", 20, func() bool {
		return !c.N[0].alarm("watchdog-failure") && !c.N[1].alarm("watchdog-failure") &&
			!c.N[2].alarm("watchdog-failure")
	})
}

// Slashed withheld: after 24 hours the slashed member still in the set pauses the bridge; released, it leaves.
func TestSlashedWithheldPausesAfterADay(t *testing.T) {
	t.Parallel()
	const liar = 6
	c := newCluster(t, options{faults: map[int]string{0: "withhold=Slashed", 1: "withhold=Slashed",
		2: "withhold=Slashed", 3: "withhold=Slashed", liar: "false-claim=collude"}})
	c.publishFirst(liar)
	c.until("slashed in Bonds", 40, func() bool { return c.W.Slashed(c.N[liar].wallet()) })
	c.run(10)
	if p := c.W.PauseState(); p.Kind != 0 || len(c.appliedTo(cert.Slashed, cert.TargetRegistry)) != 0 ||
		!c.N[4].alarm("slashed-member-in-set") {
		t.Fatalf("pause %+v, alarms %v", p, c.N[4].r.Alarms())
	}
	c.jump(24 * time.Hour)
	c.until("paused", 20, func() bool { return c.W.PauseState().Kind != 0 })
	for _, i := range []int{0, 1, 2, 3} {
		c.N[i].restartWith("")
	}
	c.until("certified and out of Bonds' copy", 60, func() bool {
		return c.W.Status(liar) == "Slashed" && c.W.CopyNonce(cert.TargetBonds) > 0
	})
}
