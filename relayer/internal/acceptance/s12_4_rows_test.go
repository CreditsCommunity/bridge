//go:build faults && acceptance

package acceptance_test

import (
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// The rows of the revision 8 table that §12.4 keeps.

func (c *cluster) status(i int) uint8 {
	c.t.Helper()
	all, err := c.W.Registry(0).Relayers(ctx)
	must(c.t, err)
	for _, r := range all {
		if r.NodeWallet == c.W.Identities[i].NodeWallet {
			return r.Status
		}
	}
	c.t.Fatal("no record of relayer", i)
	return 0
}

// A pause without a reason is refused by the others as unfounded: its author goes Inactive and may not pause again
// for seven days.
func TestSpuriousPauseIsUnfounded(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.fund(user(1), 100*usdc)
	c.N[1].restartWith("spurious-pause")
	c.until("paused", 5, c.paused)
	c.N[1].restartWith("")
	c.run(10) // the relayers judge the flag by the pause they saw: they read it every five minutes
	p, err := c.W.Token(0).Pause(ctx)
	must(t, err)
	if p.By != c.N[1].wallet() {
		t.Fatal("not its pause", p)
	}
	for _, k := range []int{0, 2, 3, 4, 5, 6} {
		if c.paused() {
			must(t, c.W.Token(k).ApproveUnpause(ctx, p.Nonce, true))
		}
	}
	if c.paused() {
		t.Fatal("still paused", c.W.LastRefusal())
	}
	// Token raises the flag at its next transaction
	_, err = c.W.ToExchange(user(1), 5*usdc, 0)
	must(t, err)
	c.until("its author is Inactive", 90, func() bool { return c.status(1) == contracts.RelayerInactive })
	for _, i := range []int{0, 2, 3, 4, 5, 6} {
		if c.status(i) != contracts.RelayerActive {
			t.Fatal("another went too", i, c.status(i))
		}
	}
}

// A relayer may make one pause in seven days, whatever the others thought of it.
func TestRepeatedSinglePauseRefused(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	must(t, c.W.Token(1).PauseCall(credits.Pause(ctx), "look"))
	c.run(2)
	p, err := c.W.Token(0).Pause(ctx)
	must(t, err)
	for _, k := range []int{0, 2, 3, 4, 5, 6} {
		if c.paused() {
			must(t, c.W.Token(k).ApproveUnpause(ctx, p.Nonce, false))
		}
	}
	if c.paused() {
		t.Fatal("still paused", c.W.LastRefusal())
	}
	again := func() error { return c.W.Token(1).PauseCall(credits.Pause(ctx), "again") }
	c.jump(6 * 24 * time.Hour)
	c.run(2)
	if err := again(); err == nil || c.paused() || !strings.Contains(c.W.LastRefusal(), "cooldown") {
		t.Fatal("paused again within seven days", err, c.W.LastRefusal())
	}
	c.jump(24*time.Hour + time.Hour)
	c.run(2)
	if err := again(); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
}

// Two pausers make the pause full for 72 hours; then it is a single one again.
func TestTwoPausersFullThenSingle(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: sim.Options{Relayers: 5}})
	c.run(2)
	must(t, c.W.Token(1).PauseCall(credits.Pause(ctx), "one"))
	c.run(1)
	if k := c.W.PauseState().Kind; k != 1 {
		t.Fatal("one pauser", k)
	}
	must(t, c.W.Token(2).PauseCall(credits.Pause(ctx), "two"))
	c.run(1)
	if k := c.W.PauseState().Kind; k != 2 {
		t.Fatal("two pausers", k)
	}
	c.jump(71 * time.Hour)
	if k := c.W.PauseState().Kind; k != 2 {
		t.Fatal("after 71 hours", k)
	}
	c.jump(2 * time.Hour)
	if k := c.W.PauseState().Kind; k != 1 {
		t.Fatal("after 73 hours", k)
	}
}

// A version the members did not admit is refused by Registry.
func TestUnadmittedVersionRefused(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: sim.Options{Spares: 1}})
	c.run(2)
	apply := func() error { return c.applyVersion(7, "9.9.9") }
	if err := apply(); err == nil || !strings.Contains(c.W.LastRefusal(), "version") {
		t.Fatal(err, c.W.LastRefusal())
	}
	c.decideAdmit("9.9.9")
	c.until("admitted", 20, func() bool { return apply() == nil })
}

// A source that lacks a block's logs, or shows them otherwise, holds the mint back: nothing is signed from one source.
func TestRPCGapAndForkedLog(t *testing.T) {
	t.Parallel()
	for name, fault := range map[string]func(block uint64) sim.Fault{
		"gap":    func(b uint64) sim.Fault { return sim.Fault{GapAt: b} },
		"forked": func(b uint64) sim.Fault { return sim.Fault{ForkLogAt: b} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t, options{})
			c.run(2)
			id := c.W.Deposit(user(1), 100*usdc, 0)
			h, err := c.W.Source(0).FinalizedHeader(ctx)
			must(t, err)
			c.W.SourceFault(1, fault(h.Number.Uint64()+3)) // the deposit's block: no time has passed since
			c.run(20)
			if c.W.Minted(id) || c.applied(cert.Mint) != 0 {
				t.Fatal("minted on the word of one source")
			}
			c.W.SourceFault(1, sim.Fault{})
			c.until("credited", 30, func() bool { return c.W.Credited(id) })
		})
	}
}

// A reorg above the finalized block changes nothing: no one signed what was not final, and the deposit is minted once.
func TestPolygonReorgAboveFinalized(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: sim.Options{FinalityLag: 200}})
	c.run(2)
	id := c.W.Deposit(user(1), 100*usdc, 0)
	c.run(3) // three minutes: the block is not final
	if c.W.Minted(id) {
		t.Fatal("minted before the block is final")
	}
	must(t, c.W.PolygonReorg(150))
	c.until("credited", 40, func() bool { return c.W.Credited(id) })
	c.run(5)
	if got := c.balance(user(1)); c.applied(cert.Mint) != 1 || got > 100*usdc || got == 0 {
		t.Fatal("not minted once", c.applied(cert.Mint), got)
	}
}

// Every relayer dies between storing what it signs and sending it; back, each sends that same signature, once.
func TestKilledBetweenStoreAndSend(t *testing.T) {
	t.Parallel()
	die := map[int]string{}
	for i := range 7 {
		die[i] = "crash-after-store=sign-Mint"
	}
	c := newCluster(t, options{faults: die})
	c.run(2)
	id := c.W.Deposit(user(1), 100*usdc, 0)
	c.run(10)
	if c.W.Minted(id) || !c.N[0].alarm("step-panic") {
		t.Fatal(c.W.Minted(id), c.N[0].r.Alarms())
	}
	for _, x := range c.N {
		x.restartWith("")
	}
	c.until("credited", 30, func() bool { return c.W.Credited(id) })
	c.run(5)
	for _, x := range c.N {
		if x.alarm("cert-conflict") {
			t.Fatal("a second signature of another fact")
		}
	}
	if c.applied(cert.Mint) != 1 {
		t.Fatal("applied", c.applied(cert.Mint))
	}
}
