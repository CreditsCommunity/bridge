package loops_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

var notCriticalFailure = []loops.Failure{{Check: "copies"}}

// left is seven relayers whose set of the ids stay every copy holds and the vault does not yet: the others have left.
func left(t *testing.T, stay ...int) *wcluster {
	t.Helper()
	c := funded(t, 7)
	signed := c.W.Sign(c.W.SignerSetFact(1, stay, false), all7...)
	for _, target := range cert.Targets(signed.Fact) {
		_, err := c.W.Ten(0).Target(target).Relay(ctx, signed)
		must(t, err)
	}
	// Registry is where a set starts: it shows the new one too
	set, err := c.W.Ten(0).Target(cert.TargetToken).CopySet(ctx, -1)
	must(t, err)
	for _, e := range c.Envs {
		e.L.Ten.Registry = registryAt{e.L.Ten.Registry, set}
		e.refresh(t)
		if n := len(e.L.View.Copies[cert.TargetRegistry].Members); n != len(stay) {
			t.Fatal("Registry's set of", n)
		}
	}
	return c
}

// registryAt is Registry showing set as its latest.
type registryAt struct {
	contracts.Registry
	set contracts.CopySet
}

func (r registryAt) CopySet(ctx context.Context, nonce int64) (contracts.CopySet, error) {
	if nonce < 0 || uint64(nonce) == r.set.Nonce {
		return r.set, nil
	}
	return r.Registry.CopySet(ctx, nonce)
}

// together is one cycle in which each relayer of ids finds the failure, before any block shows a pause.
func (c *wcluster) together(t *testing.T, f []loops.Failure, ids ...int) {
	t.Helper()
	for _, i := range ids {
		c.Envs[i].refresh(t)
	}
	for _, i := range ids {
		_ = loops.PauseFor(ctx, c.Envs[i].L, f)
	}
}

// With only the vault behind a leave, its set names a signer no copy does. One relayer pauses, not seven, and not the
// one that left: its pause would hold its own bond.
func TestOnePausesWhenOnlyTheVaultIsBehind(t *testing.T) {
	t.Parallel()
	for leaver := range 7 {
		stay := slicesWithout(all7, leaver)
		c := left(t, stay...)
		c.together(t, notCriticalFailure, all7...)
		if n, _ := c.episode(t); n != 1 {
			t.Fatal("leaver", leaver, "vault pauses:", n)
		}
		c.finalize()
		p, err := c.W.VaultReader().EpisodePausers(ctx, c.finalized(t))
		must(t, err)
		if p[0] == c.W.Identities[leaver].NodeWallet {
			t.Fatal("the leaver paused", leaver)
		}
		if n := c.tokenPauses(t); n != 1 {
			t.Fatal("leaver", leaver, "Token pauses:", n)
		}
	}
}

// The one that left is the only one awake: it pauses the vault once every turn before it has passed, a critical failure
// or not, and never Token, which would refuse it.
func TestTheOneThatLeftPausesTheVaultLast(t *testing.T) {
	t.Parallel()
	for name, f := range map[string][]loops.Failure{"critical": criticalFailure, "not critical": notCriticalFailure} {
		c := left(t, 0, 1, 2, 3, 4, 5)
		e := c.Envs[6]
		for _, d := range []time.Duration{0, 30 * time.Second, 45 * time.Second} {
			c.jump(t, d)
			e.refresh(t)
			must(t, loops.PauseFor(ctx, e.L, f))
			if n, _ := c.episode(t); n != 0 {
				t.Fatal(name, "paused before its turn, after", d)
			}
		}
		c.jump(t, time.Minute)
		e.refresh(t)
		must(t, loops.PauseFor(ctx, e.L, f))
		if n, _ := c.episode(t); n != 1 {
			t.Fatal(name, "not paused after every turn:", n)
		}
		if c.pauseKind() != 0 {
			t.Fatal(name, "sent Token a pause it refuses")
		}
	}
}

// Two signers no copy names: they are left out, the others keep their order.
func TestTwoSignersNoCopyNames(t *testing.T) {
	t.Parallel()
	c := left(t, 0, 1, 2, 3, 4)
	c.together(t, notCriticalFailure, all7...)
	if n, _ := c.episode(t); n != 1 {
		t.Fatal("vault pauses:", n)
	}
}

// With no copy read there is no order, and no pause is lost for want of one.
func TestPauseAtOnceWithNoCopyRead(t *testing.T) {
	t.Parallel()
	c := funded(t, 7)
	e := c.Envs[c.inOrder(all7)[6]]
	e.refresh(t)
	e.L.View.Copies = nil
	must(t, loops.PauseFor(ctx, e.L, notCriticalFailure))
	if n, _ := c.episode(t); n != 1 || c.pauseKind() != 1 {
		t.Fatal("not paused:", n, c.pauseKind())
	}
}

// A pause that was sent says so: the chain, which one, why and in what turn.
func TestPauseSentIsLogged(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	first := c.inOrder([]int{0, 1, 2})[0]
	e := c.Envs[first]
	var out bytes.Buffer
	e.L.Log = slog.New(slog.NewTextHandler(&out, nil))
	e.refresh(t)
	must(t, loops.PauseFor(ctx, e.L, notCriticalFailure))
	for _, want := range []string{"chain=vault nonce=1 reason=watchdog:copies rank=0",
		"chain=token kind=1 reason=watchdog:copies rank=0"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, out.String())
		}
	}
}

func slicesWithout(ids []int, out int) (rest []int) {
	for _, i := range ids {
		if i != out {
			rest = append(rest, i)
		}
	}
	return rest
}
