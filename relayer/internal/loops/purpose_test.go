package loops_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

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
