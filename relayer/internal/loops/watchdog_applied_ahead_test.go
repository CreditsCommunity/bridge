package loops_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// tapRegistry answers Registry's set: an older one while stale holds it, none while broken.
type tapRegistry struct {
	contracts.Registry
	stale  *contracts.CopySet
	broken bool
	// then is run after the answer to read number at of this run
	reads, at int
	then      func()
}

func (x *tapRegistry) CopySet(ctx context.Context, nonce int64) (contracts.CopySet, error) {
	x.reads++
	if x.reads == x.at {
		defer x.then()
	}
	switch {
	case x.broken:
		return contracts.CopySet{}, errors.New("the node does not answer")
	case x.stale != nil && nonce == -1:
		return *x.stale, nil
	}
	return x.Registry.CopySet(ctx, nonce)
}

// setWorld is a world of three members with a spare identity, relayer 2 watching with a tap on Registry and on the reads.
func setWorld(t *testing.T) (*cluster, *env, *tapRegistry, *tap) {
	t.Helper()
	c := newClusterOf(t, sim.Options{Relayers: 3, Founders: 3, Spares: 1})
	c.jump(t, time.Hour)
	c.view(t, cert.VaultValues{}, c.W.Mint(0))
	e := c.Envs[2]
	watch(t, e)
	reg := &tapRegistry{Registry: e.L.Ten.Registry}
	e.L.Ten.Registry = reg
	tp := &tap{}
	tp.install(e)
	return c, e, reg, tp
}

// relayTo relays set f, signed by the members 0 and 2, to each contract.
func (c *cluster) relayTo(t *testing.T, f cert.Fact, to ...cert.Target) {
	t.Helper()
	s := c.W.Sign(f, 0, 2)
	for _, target := range to {
		if _, err := c.W.Ten(0).Target(target).Relay(ctx, s); err != nil {
			t.Fatalf("relay to %s: %v (%s)", target, err, c.W.LastRefusal())
		}
	}
}

// recorded rotates member 1's key, which makes Registry record set 1, and returns that set.
func (c *cluster) recorded(t *testing.T) cert.Fact {
	t.Helper()
	c.rotate(t, 1, newKey(t))
	rec, ok, err := c.W.Registry(0).SignerSetRecord(ctx, -1)
	must(t, err)
	if !ok || rec.Nonce != 1 {
		t.Fatalf("%+v", rec)
	}
	f, err := cert.NewSignerSet(rec.Nonce, rec.Members, rec.FreezeFounders)
	must(t, err)
	return f
}

var judgedCopies = []cert.Target{cert.TargetToken, cert.TargetExchange, cert.TargetMint, cert.TargetRewards}

// alone is one run of the watchdog alone, depth blocks later.
func (c *cluster) alone(t *testing.T, e *env) (found []loops.Failure, err error) {
	t.Helper()
	// the tap is the watchdog's: the rest of the relayer reads Registry as it is
	reg := e.L.Ten.Registry.(*tapRegistry)
	stale, broken := reg.stale, reg.broken
	reg.stale, reg.broken = nil, false
	c.jump(t, time.Minute)
	must(t, e.L.Refresh(ctx))
	reg.stale, reg.broken, reg.reads = stale, broken, 0
	return loops.RunWatchdog(ctx, e.L)
}

// setsFailure are the words of applied-differs about sets, by name.
func setsFailure(found []loops.Failure) map[string]string {
	out := map[string]string{}
	for _, f := range found {
		if f.Check != "applied-differs" {
			continue
		}
		for k, v := range f.Details {
			if strings.HasPrefix(k, "sets") {
				out[k] = v
			}
		}
	}
	return out
}

func setsOpen(err error) bool { return err != nil && strings.Contains(err.Error(), "sets") }

// Token alone takes a set nobody else has: a nonce Registry never made. It fails within the first hour.
func TestSetAheadOfRegistry(t *testing.T) {
	t.Parallel()
	c, e, _, _ := setWorld(t)
	c.relayTo(t, c.W.SignerSetFact(1, []int{0, 2, 3}, false), cert.TargetToken)
	found, err := c.alone(t, e)
	if len(setsFailure(found)) != 0 || !setsOpen(err) {
		t.Fatal("seen once:", found, err)
	}
	c.jump(t, time.Hour)
	found, _ = c.alone(t, e)
	got := setsFailure(found)
	words := got["sets ahead Token"]
	if len(got) != 1 || !strings.Contains(words, "nonce 1") || !strings.Contains(words, "Registry's 0") ||
		!strings.Contains(words, "members ") {
		t.Fatal(found, got)
	}
}

// Two contracts hold the same set ahead: each is named, and they do not differ from one another.
func TestSetAheadAtTwoContracts(t *testing.T) {
	t.Parallel()
	c, e, _, _ := setWorld(t)
	c.relayTo(t, c.W.SignerSetFact(1, []int{0, 2, 3}, false), cert.TargetToken, cert.TargetExchange)
	c.alone(t, e)
	found, _ := c.alone(t, e)
	got := setsFailure(found)
	if len(got) != 2 || got["sets ahead Token"] == "" || got["sets ahead Exchange"] != got["sets ahead Token"] {
		t.Fatal(found, got)
	}
}

// A rotation lands, at Registry and at the copies, between the run's reads: nothing is suspected. Before a copy is
// read, or right after Registry last answered.
func TestRotationBetweenTheReads(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"Token.CopySet", "Exchange.CopySet", "after Registry"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			c, e, reg, tp := setWorld(t)
			done := false
			rotate := func() {
				if !done {
					done = true
					c.relayTo(t, c.recorded(t), judgedCopies...)
				}
			}
			if at == "after Registry" {
				c.alone(t, e)
				reg.at, reg.then = reg.reads, rotate
			} else {
				tp.before = func(read string) {
					if read == at {
						rotate()
					}
				}
			}
			found, err := c.alone(t, e)
			if !done {
				t.Fatal("nothing rotated")
			}
			if len(setsFailure(found)) != 0 || setsOpen(err) {
				t.Fatal(found, err)
			}
		})
	}
}

// Copies alike that are not Registry's set at that nonce differ from it.
func TestCopiesUnlikeRegistry(t *testing.T) {
	t.Parallel()
	c, e, _, _ := setWorld(t)
	c.recorded(t)
	c.relayTo(t, c.W.SignerSetFact(1, []int{0, 2, 3}, false), judgedCopies...)
	c.alone(t, e)
	found, _ := c.alone(t, e)
	got := setsFailure(found)
	if len(got) != 1 || !strings.Contains(got["sets 1"], "Registry") {
		t.Fatal(found, got)
	}
}

// Registry's reading lags behind the copies for a run, then not: no failure. A replaced block in between, or a restart,
// changes nothing.
func TestRegistryReadingLags(t *testing.T) {
	t.Parallel()
	for name, disturb := range map[string]func(c *cluster, e *env){
		"then reads":     func(*cluster, *env) {},
		"replaced block": func(c *cluster, e *env) { c.W.ReplaceCreditsBlock(e.L.Health.Head); deepen(c.W) },
		"restart": func(c *cluster, e *env) {
			ten := e.L.Ten
			e.restart()
			e.L.Ten = ten
			watch(t, e)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, e, reg, _ := setWorld(t)
			old, err := c.W.Registry(0).CopySet(ctx, -1)
			must(t, err)
			c.relayTo(t, c.recorded(t), judgedCopies...)
			reg.stale = &old
			found, err := c.alone(t, e)
			if len(setsFailure(found)) != 0 || !setsOpen(err) {
				t.Fatal(found, err)
			}
			disturb(c, e)
			reg = e.L.Ten.Registry.(*tapRegistry)
			reg.stale = nil
			for range 3 {
				found, err = c.alone(t, e)
				if len(setsFailure(found)) != 0 || setsOpen(err) {
					t.Fatal(found, err)
				}
			}
		})
	}
}

// Without Registry's set the run is not complete: never clean, never a failure, and a suspicion is not dropped.
func TestRegistryUnreadable(t *testing.T) {
	t.Parallel()
	c, e, reg, _ := setWorld(t)
	reg.broken = true
	for range 3 {
		if found, err := c.alone(t, e); len(setsFailure(found)) != 0 || !setsOpen(err) {
			t.Fatal(found, err)
		}
	}
	reg.broken = false
	c.relayTo(t, c.W.SignerSetFact(1, []int{0, 2, 3}, false), cert.TargetToken)
	c.alone(t, e)
	reg.broken = true
	if found, err := c.alone(t, e); len(setsFailure(found)) != 0 || !setsOpen(err) {
		t.Fatal("unread, and failed or clean:", found, err)
	}
	reg.broken = false
	if found, err := c.alone(t, e); len(setsFailure(found)) != 1 {
		t.Fatal("the suspicion was dropped:", found, err)
	}
	reg.broken = true
	if found, err := c.alone(t, e); len(setsFailure(found)) != 1 {
		t.Fatal("the failure was dropped:", found, err)
	}
}

// A failure ends with a reading that shows no difference, Registry having made that nonce; a later set ahead fails
// again.
func TestSetAheadAgain(t *testing.T) {
	t.Parallel()
	c, e, _, _ := setWorld(t)
	f := c.recorded(t)
	// ahead of the reading lagging at Registry's nonce 0
	reg := e.L.Ten.Registry.(*tapRegistry)
	reg.stale = &contracts.CopySet{Members: mustOld(t, c)}
	c.relayTo(t, f, judgedCopies...)
	c.alone(t, e)
	if found, _ := c.alone(t, e); len(setsFailure(found)) != 4 {
		t.Fatal(found)
	}
	reg.stale = nil
	if found, err := c.alone(t, e); len(setsFailure(found)) != 0 || setsOpen(err) {
		t.Fatal(found, err)
	}
	c.relayTo(t, c.W.SignerSetFact(2, []int{0, 2, 3}, false), cert.TargetToken)
	c.alone(t, e)
	if found, _ := c.alone(t, e); setsFailure(found)["sets ahead Token"] == "" {
		t.Fatal(found)
	}
}

// mustOld are the members of set 0.
func mustOld(t *testing.T, c *cluster) []cert.Member {
	t.Helper()
	s, ok, err := c.W.Registry(0).SignerSetRecord(ctx, 0)
	must(t, err)
	if !ok {
		t.Fatal("no set 0")
	}
	return s.Members
}

// An answer of Registry with no set proves nothing against a copy past the first: the run is not complete.
func TestRegistryShowsNoSet(t *testing.T) {
	t.Parallel()
	c, e, reg, _ := setWorld(t)
	c.relayTo(t, c.recorded(t), judgedCopies...)
	reg.stale = &contracts.CopySet{}
	for range 3 {
		if found, err := c.alone(t, e); len(setsFailure(found)) != 0 || !setsOpen(err) {
			t.Fatal(found, err)
		}
	}
}
