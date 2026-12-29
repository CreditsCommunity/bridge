package loops_test

import (
	"bytes"
	"context"
	"errors"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/ethereum/go-ethereum/common"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
)

// noting is a test env's key, which holds every step of every test to what the relayer's gate asks (spec 7.5): while
// the watchdog of the env has not passed, only what says what it is for, or lowers risk, is signed.
type noting struct {
	pipeline.Signer
	e *env
	t *testing.T
}

func (n noting) failed() bool { return n.e.L != nil && !n.e.L.WatchdogOK }

// SignDigest is a request that says nothing.
func (n noting) SignDigest(d [32]byte) ([65]byte, error) {
	if n.failed() {
		n.t.Error("signed under a watchdog that did not pass, without saying what for")
	}
	return n.Signer.SignDigest(d)
}

// For implements loops.PurposeSigner.
func (n noting) For(p loops.Purpose) loops.Signer {
	if n.e.purposes != nil {
		n.e.purposes(p)
	}
	if p == loops.ForNothing || p == loops.ForClaim && n.failed() {
		if n.failed() {
			n.t.Error("purpose", p, "under a watchdog that did not pass")
		}
	}
	return n.Signer
}

// Bind implements pipeline.Binder.
func (n noting) Bind(ctx context.Context, ty cert.Type) pipeline.Signer {
	lowering := pipeline.Lowering(ctx)
	switch {
	case ty == cert.FalseClaim && !lowering:
		n.t.Error("FalseClaim signed without saying it lowers risk")
	// the other types are asked for by the steps only as CanSign allows; a test signs them itself as it likes
	case n.failed() && (ty == cert.Decision || ty == cert.Slashed) && !lowering:
		n.t.Error(ty.Name(), "signed under a watchdog that did not pass, without saying it lowers risk")
	}
	return n.Signer
}

// The step of the vault's claim, and the writing again of a claim file, say that they sign a claim.
func TestAClaimIsAskedForAsAClaim(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	a := c.Envs[0]
	var asked []loops.Purpose
	a.purposes = func(p loops.Purpose) { asked = append(asked, p) }
	id := c.burn(t, 200*usd)
	c.record(t, id)
	c.sign(t, a)
	if len(asked) != 1 || asked[0] != loops.ForClaim {
		t.Fatal("the step asked for", asked)
	}
	asked = nil
	bridge := c.W.Bridge()
	must(t, os.Remove(filepath.Join(a.PubDir, strconv.FormatUint(c.W.ChainID(), 10), base58.Encode(bridge[:]), "claims",
		strconv.FormatUint(id, 10)+".json")))
	a.refresh(t)
	must(t, a.L.Republish(ctx, id))
	if len(asked) != 1 || asked[0] != loops.ForClaim {
		t.Fatal("Republish asked for", asked)
	}
}

// A raise of the cap and a migration let USDC leave the vault: they are asked for as such; a cut as lowering, gas
// parameters as neither (spec 7.5).
func TestWhatAVaultMessageIsAskedForAs(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		govern func(t *testing.T, c *cluster)
		want   loops.Purpose
	}{
		"a raise of the cap": {func(t *testing.T, c *cluster) {
			v := c.vaultValues(t)
			c.govern(t, "cap", "", capValue(v.Cap/2, v.DailyCap/2))
			c.update(t)
			c.submitRounds(t)
			v = c.vaultValues(t)
			c.govern(t, "cap", "", capValue(v.Cap+v.Cap/10, v.DailyCap))
		}, loops.ForRelease},
		"a cut of the cap": {func(t *testing.T, c *cluster) {
			v := c.vaultValues(t)
			c.govern(t, "cap", "", capValue(v.Cap/2, v.DailyCap/2))
		}, loops.ForLowering},
		"a migration": {func(t *testing.T, c *cluster) {
			c.govern(t, "block", "", "")
			c.decide(t)
			c.jump(t, time.Minute)
			c.applyActions(t)
			target := common.HexToAddress("0xaa")
			c.W.SetCode(target, true)
			key := [32]byte{31: 5}
			c.govern(t, "migration", base58.Encode(key[:]), target.Hex())
		}, loops.ForRelease},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cl := newCluster(t, 3)
			cl.fund()
			c.govern(t, cl)
			cl.W.AdvanceCreditsBlocks(40)
			e := cl.Envs[0]
			e.refresh(t)
			var asked []loops.Purpose
			e.purposes = func(p loops.Purpose) { asked = append(asked, p) }
			must(t, loops.UpdatesStep(ctx, e.L))
			if !slices.Contains(asked, c.want) {
				t.Fatal("asked", asked, e.L.Alarms)
			}
		})
	}
}

// A claim that a single pause holds back is asked for as one, one of 1,000 USDC or more; and during such a pause its
// writing again is refused, so that it is tried later, while a small one is written.
func TestADelayedClaimInASinglePause(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 5000*usd)
	a := c.Envs[0]
	var asked []loops.Purpose
	a.purposes = func(p loops.Purpose) { asked = append(asked, p) }
	large, small := c.burn(t, 1500*usd), c.burn(t, 200*usd)
	c.record(t, large, small)
	c.sign(t, a)
	if !slices.Equal(asked, []loops.Purpose{loops.ForDelayedClaim, loops.ForClaim}) {
		t.Fatal("asked for", asked)
	}
	c.removeClaim(t, a, large)
	c.removeClaim(t, a, small)
	must(t, c.W.Token(1).PauseCall(ctx, "x"))
	c.W.AdvanceCreditsBlocks(10)
	a.refresh(t)
	if err := a.L.Republish(ctx, large); !errors.Is(err, loops.ErrRefused) || c.hasClaim(t, a, large) {
		t.Fatal("the large claim during a single pause:", err)
	}
	must(t, a.L.Republish(ctx, small))
	if !c.hasClaim(t, a, small) {
		t.Fatal("the small claim is not written")
	}
}

// A claim is not written again over a block that was replaced: one the step has not gone past is left to it, which
// makes it from Custody's record; one it will not come to again, and one Custody does not hold, raise an alarm.
func TestRepublishLeavesAClaimOfAReplacedBlock(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	a := c.Envs[0]
	done, waiting := c.burn(t, 200*usd), c.burn(t, 100*usd)
	c.record(t, done)
	c.sign(t, a)
	c.removeClaim(t, a, done)
	signed, _, err := a.Store.SignedWithdrawal(done)
	must(t, err)
	// recorded and not published, over a block with another hash
	c.record(t, waiting)
	w, ok, err := c.W.Custody(0).Withdrawal(ctx, waiting)
	must(t, err)
	if !ok {
		t.Fatal("no record", waiting)
	}
	must(t, a.Store.RecordWithdrawal(store.Signed{ID: waiting, ClaimHash: w.Hash, Seq: signed.Seq,
		BlockHash: bytes.Repeat([]byte{1}, 32)}))
	a.refresh(t)
	a.L.Alarms = nil
	must(t, a.L.Republish(ctx, waiting))
	if c.hasClaim(t, a, waiting) || a.alarm(loops.AlarmCertConflict) {
		t.Fatal("left to the step", a.L.Alarms)
	}
	c.sign(t, a)
	if !c.hasClaim(t, a, waiting) {
		t.Fatal("the step does not make it", a.L.Alarms)
	}
	// while its block is as it was, the published one is written again
	must(t, a.L.Republish(ctx, done))
	if !c.hasClaim(t, a, done) {
		t.Fatal("not written over the block as it was", a.L.Alarms)
	}
	c.removeClaim(t, a, done)

	// the block of the published one is replaced
	c.W.ReplaceCreditsBlock(signed.Seq)
	a.refresh(t)
	a.L.Alarms = nil
	if err := a.L.Republish(ctx, done); !errors.Is(err, loops.ErrRefused) || c.hasClaim(t, a, done) ||
		a.alarm(loops.AlarmCertConflict) {
		t.Fatal("while nothing is safe to sign from it:", err, a.L.Alarms)
	}
	c.jump(t, 10*time.Minute) // far past proofDepth, every block watched
	a.refresh(t)
	a.L.Alarms = nil
	must(t, a.L.Republish(ctx, done))
	if c.hasClaim(t, a, done) || !a.alarm(loops.AlarmCertConflict) {
		t.Fatal("no alarm", a.L.Alarms)
	}

	// one that Custody does not hold
	other := c.burn(t, 100*usd)
	b, ok, err := c.W.Token(0).Burn(ctx, other)
	must(t, err)
	if !ok {
		t.Fatal("no request", other)
	}
	claim := eip712.Claim{WithdrawalID: other, Kind: b.Kind, To: b.To, Amount: big.NewInt(int64(b.Amount)),
		CreditsTo: b.CreditsTo, Fallback: b.Fallback}
	c.jump(t, time.Minute)
	a.refresh(t)
	must(t, a.Store.RecordWithdrawal(store.Signed{ID: other, ClaimHash: eip712.HashStruct(claim), Seq: signed.Seq + 1,
		BlockHash: bytes.Repeat([]byte{1}, 32)}))
	a.L.Alarms = nil
	must(t, a.L.Republish(ctx, other))
	if c.hasClaim(t, a, other) || !a.alarm(loops.AlarmCertConflict) {
		t.Fatal("no alarm", a.L.Alarms)
	}
}

func (c *wcluster) claimPath(a *env, id uint64) string {
	bridge := c.W.Bridge()
	return filepath.Join(a.PubDir, strconv.FormatUint(c.W.ChainID(), 10), base58.Encode(bridge[:]), "claims",
		strconv.FormatUint(id, 10)+".json")
}

func (c *wcluster) removeClaim(t *testing.T, a *env, id uint64) {
	t.Helper()
	must(t, os.Remove(c.claimPath(a, id)))
}

func (c *wcluster) hasClaim(t *testing.T, a *env, id uint64) bool {
	t.Helper()
	_, ok, err := a.Pub.GetClaim(id)
	must(t, err)
	return ok
}
