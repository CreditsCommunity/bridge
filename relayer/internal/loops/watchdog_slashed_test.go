package loops_test

import (
	"context"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// A genuine slash leaves the member in Bonds' copy, listed unbonded, until Registry applies Slashed and the set
// changes: the pause rules must not keep Slashed from being signed.

// watched is the watchdog and then SlashedStep of each relayer, twice, one confirmation depth apart.
func (c *cluster) slashedAtDepth(t *testing.T, envs []*env) {
	t.Helper()
	for range 2 {
		c.jump(t, 20*time.Second)
		for _, e := range envs {
			watch(t, e)
			must(t, loops.SlashedStep(ctx, e.L))
		}
	}
}

// slashedByAll is slashed with a FalseClaim that every relayer signs.
func (c *cluster) slashedByAll(t *testing.T, of int) {
	t.Helper()
	claim := eip712.Claim{WithdrawalID: uint64(100 + of), To: c.W.Identities[0].Submitter.Address(), Amount: big.NewInt(1)}
	id, err := c.W.Custody(0).ProveFalseSignature(ctx, contracts.Proof{ID: claim.WithdrawalID, To: claim.To, Amount: 1,
		Sig: c.W.SignClaim(claim, of)[0]})
	must(t, err)
	rec, _, err := c.W.Custody(0).FalseClaim(ctx, id)
	must(t, err)
	c.relayFalseClaim(t, rec.Fact(), -1)
}

// slashIDOf is the slash of relayer of's bond.
func (c *cluster) slashIDOf(t *testing.T, of int) uint64 {
	t.Helper()
	b, ok, err := c.W.Bonds(0).Bond(ctx, c.W.Identities[of].NodeWallet)
	must(t, err)
	if !ok || b.SlashID < 0 {
		t.Fatalf("relayer %d is not slashed: %+v", of, b)
	}
	return uint64(b.SlashID)
}

func signedSlashed(t *testing.T, e *env, id uint64) bool {
	t.Helper()
	_, ok := e.signed(t, cert.Slashed, id)
	return ok
}

func TestGenuineSlashedMemberDoesNotPause(t *testing.T) {
	t.Parallel()
	c := funded(t, 7)
	c.slashed(t, 2)
	id := c.slashIDOf(t, 2)
	e := c.Envs[0]
	c.judged(t, e)
	e.healthyWatch(t)
	if c.pauseKind() != 0 || c.vaultPaused(t) || !e.alarm(loops.AlarmSlashedMemberInSet) {
		t.Fatalf("kind %d %v", c.pauseKind(), e.L.Alarms)
	}
	c.slashedAtDepth(t, c.Envs[:1])
	if !signedSlashed(t, e, id) {
		t.Fatal("Slashed not signed", e.L.Alarms)
	}
}

// Still in the set after 24 hours: it pauses, and Slashed is signed all the same.
func TestSlashedMemberStillInSetAfterADayPauses(t *testing.T) {
	t.Parallel()
	c := funded(t, 7)
	c.slashed(t, 2)
	id := c.slashIDOf(t, 2)
	e := c.Envs[0]
	c.judged(t, e)
	c.jump(t, 24*time.Hour+time.Minute)
	c.finalize()
	c.judged(t, e)
	c.jump(t, 2*time.Minute) // not critical: in its turn, at most 2 minutes on
	c.finalize()
	c.judged(t, e)
	if e.L.WatchdogOK || !slices.Contains(checksOf(t, e), "unbonded") || c.pauseKind() == 0 {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
	c.slashedAtDepth(t, c.Envs[:1])
	if e.L.WatchdogOK || !signedSlashed(t, e, id) {
		t.Fatal("Slashed not signed under an unbonded failure", e.L.Alarms)
	}
}

// T slashed members with nothing at stake could sign anything: it pauses at once, and Slashed is signed.
func TestTSlashedMembersPauseAndAreStillCertified(t *testing.T) {
	t.Parallel()
	c := funded(t, 3) // T 2
	c.slashed(t, 1)
	c.slashedByAll(t, 2) // relayer 1's key no longer counts in Bonds
	ids := []uint64{c.slashIDOf(t, 1), c.slashIDOf(t, 2)}
	e := c.Envs[0]
	c.judged(t, e)
	if e.L.WatchdogOK || !slices.Contains(checksOf(t, e), "unbonded") || c.pauseKind() == 0 {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
	c.slashedAtDepth(t, c.Envs[:1])
	for _, id := range ids {
		if !signedSlashed(t, e, id) {
			t.Fatal("Slashed not signed", id, e.L.Alarms)
		}
	}
}

func TestFabricatedSlashedNeverSigned(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.fabricated(t)
	id := c.slashIDOf(t, 2)
	e := c.Envs[0]
	c.judged(t, e)
	if names := checksOf(t, e); !slices.Contains(names, "fabricated-slash") || !slices.Contains(names, "unbonded") {
		t.Fatalf("%v", names)
	}
	c.slashedAtDepth(t, c.Envs[:1])
	if signedSlashed(t, e, id) {
		t.Fatal("signed the Slashed of a fabricated slash")
	}
}

// A falsified Burn record can make a true claim look false: with any other failure Slashed is not signed.
func TestSlashedNotSignedWithAnotherFailure(t *testing.T) {
	t.Parallel()
	c := funded(t, 7)
	wrong := c.falsifiedBurn(t, 0, 1, 2, 3)
	c.slashed(t, 2)
	id := c.slashIDOf(t, 2)
	e := c.Envs[0]
	c.judged(t, e)
	if names := checksOf(t, e); !slices.Contains(names, "burn-record-differs") {
		t.Fatalf("burn %d: %v", wrong, names)
	}
	c.slashedAtDepth(t, c.Envs[:1])
	if e.L.WatchdogOK || signedSlashed(t, e, id) {
		t.Fatal("signed under another failure", e.L.Alarms)
	}
}

// A slash that cannot be matched yet neither pauses nor lets Slashed be signed.
func TestUnjudgedSlashWaits(t *testing.T) {
	t.Parallel()
	c := funded(t, 7)
	c.slashed(t, 2)
	id := c.slashIDOf(t, 2)
	e := c.Envs[0]
	e.L.Ten.Custody = evictedCustody{e.L.Ten.Custody}
	e.L.Records = replaying{e.L.Records}
	c.judged(t, e)
	if e.L.WatchdogOK || slices.Contains(checksOf(t, e), "unbonded") || c.pauseKind() != 0 {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
	c.slashedAtDepth(t, c.Envs[:1])
	if signedSlashed(t, e, id) {
		t.Fatal("signed an unjudged slash")
	}
}

// oneEvicted is a Custody that no longer has the record of false claim id.
type oneEvicted struct {
	contracts.Custody
	id uint64
}

func (o oneEvicted) FalseClaim(ctx context.Context, id uint64) (contracts.FalseClaimRec, bool, error) {
	if id == o.id {
		return contracts.FalseClaimRec{}, false, nil
	}
	return o.Custody.FalseClaim(ctx, id)
}

// Matched and unmatched slashes count together against T: a slash that cannot be judged yet does not hold the pause
// back.
func TestTSlashedPauseWithOneUnmatched(t *testing.T) {
	t.Parallel()
	c := funded(t, 3) // T 2
	c.slashed(t, 1)
	c.slashedByAll(t, 2)
	s, ok, err := c.W.Bonds(0).Slash(ctx, c.slashIDOf(t, 2))
	must(t, err)
	if !ok || s.FalseID < 0 {
		t.Fatal("no slash", s)
	}
	e := c.Envs[0]
	e.L.Ten.Custody = oneEvicted{e.L.Ten.Custody, uint64(s.FalseID)}
	e.L.Records = replaying{e.L.Records}
	c.judged(t, e)
	if e.L.WatchdogOK || !slices.Contains(checksOf(t, e), "unbonded") || c.pauseKind() == 0 {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
}
