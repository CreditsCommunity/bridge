//go:build faults && acceptance

package acceptance_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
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
	c.run(1) // one cycle of every relayer while the pause stands: each notes the episode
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

// A relayer whose digests differ in three of the last 24 hours goes Inactive; the others stay.
func TestDigestDivergenceMakesInactive(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{faults: map[int]string{1: "divergent-digest"}})
	c.backed()
	c.run(2)
	c.live(2)
	if c.status(1) != contracts.RelayerActive {
		t.Fatal("after two hours", c.status(1))
	}
	c.live(8)
	// Attest raises the flag at its next transaction, and the relayers read flags every five minutes
	c.until("Inactive", 30, func() bool { return c.status(1) == contracts.RelayerInactive })
	for _, i := range []int{0, 2, 3, 4, 5, 6} {
		if c.status(i) != contracts.RelayerActive {
			t.Fatal("another went too", i, c.status(i))
		}
	}
}

// An application nobody votes on is rejected when its 14 days are over.
func TestLowTurnoutApplicationRejected(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: sim.Options{Spares: 1}})
	c.run(2)
	c.apply(7)
	c.jump(13 * 24 * time.Hour)
	c.run(5)
	if s := c.status(7); s != contracts.RelayerApplied {
		t.Fatal("decided before its time", s)
	}
	c.jump(24*time.Hour + time.Hour)
	c.until("Rejected", 30, func() bool { return c.status(7) == contracts.RelayerRejected })
}

// pace is n steps of four hours, each five minutes after a fourth hour of the UTC day: so one step a day falls in the
// first hour, when conditions are read. The genesis is inside a day, so steps counted from it would miss that hour.
func (c *cluster) pace(n int) {
	c.t.Helper()
	const every, past = int64(4 * 3_600_000), int64(5 * 60_000)
	for range n {
		now := c.W.NowMs()
		next := ((now-past)/every+1)*every + past
		c.jump(time.Duration(next-now) * time.Millisecond)
		c.step()
	}
}

// A relayer whose delegations fall short for 30 days goes Inactive, and comes back once they are there again.
func TestConditionsFailedThirtyDays(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.backed()
	c.run(2)
	c.pace(6 * 3)
	c.W.SetDelegations(c.N[1].wallet(), nil)
	c.pace(6 * 25)
	if s := c.status(1); s != contracts.RelayerActive {
		t.Fatal("before 30 days", s)
	}
	c.pace(6 * 10)
	if s := c.status(1); s != contracts.RelayerInactive {
		t.Fatal("after 35 days", s, c.W.Flags(c.N[1].wallet()))
	}
	for _, i := range []int{0, 2, 3, 4, 5, 6} {
		if c.status(i) != contracts.RelayerActive {
			t.Fatal("another went too", i, c.status(i))
		}
	}
	c.backed()
	for range 6 * 10 {
		if c.status(1) == contracts.RelayerActive {
			return
		}
		c.pace(1)
	}
	t.Fatal("not back after ten days", c.status(1), c.W.Flags(c.N[1].wallet()))
}

// block has the members decide the end of the vault and waits until the vault takes it.
func (c *cluster) block() {
	c.t.Helper()
	id := c.proposed("block", "")
	c.do(0, control.Op{Kind: "execute", ID: id})
}

func (c *cluster) vaultValues() cert.VaultValues {
	c.t.Helper()
	n, _ := c.finalBlock()
	v, err := c.W.VaultReader().Values(ctx, n)
	must(c.t, err)
	return v
}

// A block with deposits still in flight: all of them are below blockedDepositId and are minted, with no fee.
func TestBlockWithDepositsInFlight(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	// in flight: made before the block and not minted when it arrives
	for _, i := range []int{3, 4, 5, 6} {
		c.N[i].restartWith("withhold=Mint")
	}
	var ids []uint64
	for i := range byte(5) {
		ids = append(ids, c.W.Deposit(user(1+i), 100*usdc, 0))
	}
	c.block()
	c.until("blocked", 30, func() bool { return c.vaultValues().WithdrawOnly })
	if v := c.vaultValues(); v.BlockedDepositID <= ids[4] {
		t.Fatal("a deposit is at or above the limit", v.BlockedDepositID, ids)
	}
	c.hour() // the members certify a view of the blocked vault
	for _, id := range ids {
		if c.W.Minted(id) {
			t.Fatal("not in flight", id)
		}
	}
	for _, x := range c.N {
		x.restartWith("")
	}
	for _, id := range ids {
		c.until("minted", 30, func() bool { return c.W.Minted(id) })
	}
	c.run(10)
	for i := range byte(5) {
		if got := c.balance(user(1 + i)); got != 100*usdc {
			t.Fatal("not the whole deposit", i, got)
		}
	}
	if _, err := c.W.TryDeposit(user(9), 100*usdc, 0); err == nil {
		t.Fatal("a deposit was taken after the block")
	}
}

// After a block and a vote for a new bridge, users move their own funds. Relayers hold the claims until
// migrationTime, before which the vault pays the fallback at once; a claim the new vault has not had 30 days after
// the vault first saw it goes to the fallback.
func TestMigrationClaimsHeldThenFallback(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	c.fund(user(1), 100*usdc)
	c.fund(user(2), 4_010*usdc) // 3,989.95 after the fee: with the first claim above the daily cap of 4,000, its claim is queued
	c.block()
	c.until("blocked", 30, func() bool { return c.vaultValues().WithdrawOnly })
	c.hour()
	next := common.HexToAddress("0x00000000000000000000000000000000000000aa")
	c.W.SetCode(next, true)
	bridge := [32]byte{31: 5}
	id := c.proposedWith("migration", base58.Encode(bridge[:]), next.Hex())
	c.do(0, control.Op{Kind: "execute", ID: id})
	at := func() uint64 {
		n, _ := c.finalBlock()
		v, err := c.W.VaultReader().MigrationTime(ctx, n)
		must(t, err)
		return v
	}
	c.until("the vault has the migration", 30, func() bool { return at() != 0 })
	// Token opens migrate seven days after the decision arrives
	c.jump(7*24*time.Hour + time.Hour)
	c.run(5)
	// the members set the migration on the vault again: its time starts over, so claims are made before it
	head, _ := c.finalBlock()
	nonce, err := c.W.VaultReader().Nonce(ctx, 5, head)
	must(t, err)
	must(t, c.vaultSend("migration", eip712.Migration{Nonce: nonce + 1, Target: next}, 0, 1, 2, 3, 4, 5, 6))
	small, err := c.W.Migrate(user(1), 50*usdc, user(1), evmUser(1))
	must(t, err)
	large, err := c.W.Migrate(user(2), 3_980*usdc, user(2), evmUser(2))
	must(t, err)
	c.until("claims signed", 30, func() bool { return len(c.claimFiles(small)) >= 4 && len(c.claimFiles(large)) >= 4 })
	c.run(30)
	if c.W.Paid(small) || c.W.Paid(large) {
		t.Fatal("sent before migrationTime, which pays the fallback")
	}
	c.jump(7*24*time.Hour + time.Hour)
	c.until("sent to the vault from migrationTime", 60, func() bool { return c.W.Paid(small) })
	if _, now := c.finalBlock(); now < at() {
		t.Fatal("paid before migrationTime", now, at())
	}
	c.until("the large claim is queued", 60, func() bool {
		n, _ := c.finalBlock()
		events, err := c.W.VaultReader().ClaimEvents(ctx, 0, n)
		must(t, err)
		return slices.ContainsFunc(events, func(e evm.ClaimEvent) bool { return e.ID == large && e.Queued })
	})
	c.jump(31 * 24 * time.Hour)
	c.run(3)
	must(t, c.W.ExecuteQueued(4))
	n, _ := c.finalBlock()
	events, err := c.W.VaultReader().ClaimEvents(ctx, 0, n)
	must(t, err)
	to := map[uint64]common.Address{}
	for _, e := range events {
		if !e.Queued {
			to[e.ID] = e.Paid
		}
	}
	if to[small] != next {
		t.Fatal("the claim sent in time went to", to[small])
	}
	if to[large] != evmUser(2) {
		t.Fatal("the claim left 30 days went to", to[large])
	}
}

// With fewer than two founders in the set for 30 days, a majority of all signers may set the whitelist, after seven
// days more.
func TestFoundersBelowTwoWhitelistFallback(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: sim.Options{Founders: 2}})
	c.run(2)
	signers := func() int {
		n, _ := c.finalBlock()
		_, set, err := c.W.VaultReader().Signers(ctx, n)
		must(t, err)
		return len(set)
	}
	c.do(0, control.Op{Kind: "leave"})
	c.until("the vault has the set without the founder", 60, func() bool { return signers() == 6 })
	list := []common.Address{c.N[3].signer()}
	set := func() error {
		n, _ := c.finalBlock()
		nonce, err := c.W.VaultReader().Nonce(ctx, 1, n)
		must(t, err)
		return c.vaultSend("whitelist", eip712.Whitelist{Nonce: nonce + 1, Whitelist: list}, 2, 3, 4, 5)
	}
	whitelist := func() []common.Address {
		n, _ := c.finalBlock()
		got, err := c.W.VaultReader().Whitelist(ctx, n)
		must(t, err)
		return got
	}
	c.jump(29 * 24 * time.Hour)
	c.refused(set(), "NotEnoughSignatures")
	c.jump(2 * 24 * time.Hour)
	if err := set(); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
	if slices.Equal(whitelist(), list) {
		t.Fatal("in force at once")
	}
	c.jump(7*24*time.Hour + time.Hour)
	c.W.Deposit(user(1), 100*usdc, 0) // the vault takes a pending list up at its next transaction
	c.run(2)
	if got := whitelist(); !slices.Equal(got, list) {
		t.Fatal("not in force", got)
	}
}

// §7.10 and item 34, BandDay: with a majority keeping it back the band is held, without decay. A majority that
// certifies a false one moves it as far as the ratchet lets a day go, and no further.
func TestBandDayWithheldAndMajorityWithinRatchet(t *testing.T) {
	t.Parallel()
	bad := span(3, 7)
	held := map[int]string{}
	for _, i := range bad {
		held[i] = "withhold=BandDay"
	}
	c := newCluster(t, options{faults: held})
	ref := func() units.Price {
		m, err := c.W.Exchange(0).Market(ctx)
		must(t, err)
		return m.Ref
	}
	c.run(2)
	start := ref()
	for range 40 { // past the idle days, after which an honest band decays
		c.jump(24 * time.Hour)
		c.run(3)
	}
	if ref() != start || c.applied(cert.BandDay) != 0 {
		t.Fatal("moved while withheld", start, ref(), c.applied(cert.BandDay))
	}
	for _, i := range bad {
		c.N[i].restartWith("false-cert=BandDay")
	}
	c.jump(24 * time.Hour)
	c.until("the colluders' band day", 30, func() bool { return c.applied(cert.BandDay) > 0 })
	got := ref()
	if got <= start {
		t.Fatal("not moved up", start, got)
	}
	for _, i := range bad {
		c.N[i].restartWith("")
	}
	day := uint64(c.W.NowMs()/86_400_000) + 1
	c.jump(24 * time.Hour)
	// a day lets the reference double at most; two days, four times
	far, err := cert.NewBandDay(day, got*5, got*4, got*10)
	must(t, err)
	_, err = c.W.Exchange(3).Relay(ctx, c.W.Sign(far, bad...))
	c.refused(err, "cap")
}
