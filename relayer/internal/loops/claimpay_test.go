// The relayers claim a signed withdrawal for its user (spec 7.10).
package loops_test

import (
	"context"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// cc is three relayers that claim for their users. Key 0 alone is a founder, and so alone on the whitelist: a claim
// it signed has the whitelist majority, one of keys 1 and 2 alone is queued above 1,000 USDC.
type cc struct {
	*wcluster
	// alarmed counts the runs that raised claim-waiting
	alarmed int
}

func newClaimCluster(t *testing.T) *cc {
	t.Helper()
	c := &cc{wcluster: &wcluster{cluster: newClusterOf(t, sim.Options{Relayers: 3, Founders: 1})}}
	for _, e := range c.Envs {
		c.arch = append(c.arch, c.wire(e))
		configureClaims(e)
	}
	c.W.Deposit(user(1), 10_000*usd, 0)
	c.finalize()
	c.fund(t)
	return c
}

// fund runs the deposit loops until the user holds csUSDC.
func (c *cc) fund(t *testing.T) {
	t.Helper()
	c.run(t, 4)
	if got, err := c.W.Token(0).BalanceOf(ctx, user(1)); err != nil || got == 0 {
		t.Fatalf("not funded: %v %v", got, err)
	}
}

func configureClaims(e *env) {
	e.L.Cfg.Polygon.ClaimPayments = true
	e.L.Cfg.Polygon.MinSubmitterPOL = "2"
}

// restart is the process started again over the same store.
func (c *cc) restart(t *testing.T, e *env) {
	t.Helper()
	e.start(t)
	c.wire(e)
	configureClaims(e)
}

// withdrawal is a burn of amount to the address to that Custody records and the relayers by (all by default) sign.
func (c *cc) withdrawal(t *testing.T, amount units.CsUSDC, to common.Address, by ...int) uint64 {
	t.Helper()
	id, err := c.W.BurnForEvm(user(1), amount, to)
	if err != nil {
		t.Fatalf("burn: %v (%s)", err, c.W.LastRefusal())
	}
	c.record(t, id)
	c.signBy(t, by...)
	return id
}

func (c *cc) signBy(t *testing.T, by ...int) {
	t.Helper()
	if len(by) == 0 {
		by = []int{0, 1, 2}
	}
	for _, i := range by {
		c.sign(t, c.Envs[i])
	}
}

func (c *cc) step(t *testing.T, e *env) {
	t.Helper()
	e.refresh(t)
	must(t, loops.ClaimPayStep(ctx, e.L))
	if e.alarm(loops.AlarmClaimWaiting) {
		c.alarmed++
	}
}

// run steps envs (all of them by default) every `every`, for `for_`.
func (c *cc) runFor(t *testing.T, for_, every time.Duration, envs ...*env) {
	t.Helper()
	if len(envs) == 0 {
		envs = c.Envs
	}
	for gone := time.Duration(0); gone < for_; gone += every {
		for _, e := range envs {
			c.step(t, e)
		}
		c.jump(t, every)
	}
}

func (c *cc) pays(t *testing.T, n int) []sim.ClaimUse {
	t.Helper()
	p := c.W.ClaimPays()
	if len(p) != n {
		t.Fatalf("%d claims sent, want %d: %+v (%s)", len(p), n, p, c.W.LastRefusal())
	}
	return p
}

func (c *cc) paid(t *testing.T, ids ...uint64) {
	t.Helper()
	for _, id := range ids {
		if !c.W.Paid(id) {
			t.Fatalf("withdrawal %d is not paid: %+v (%s)", id, c.W.ClaimPays(), c.W.LastRefusal())
		}
	}
}

func (c *cc) waitingCount(t *testing.T, e *env, n int) {
	t.Helper()
	got, err := loops.ClaimsWaiting(e.Store)
	must(t, err)
	if got != n {
		t.Fatalf("%d waiting, want %d", got, n)
	}
}

func (c *cc) pol(wei int64, of ...int) {
	if len(of) == 0 {
		of = []int{0, 1, 2}
	}
	for _, i := range of {
		c.W.SetPOL(c.W.Identities[i].Submitter.Address(), big.NewInt(wei))
	}
}

const (
	poor = 1
	rich = 9_000_000_000_000_000_000
)

func TestClaimPayOneRelayerPaysTheUser(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	id := c.withdrawal(t, 200*usd, evmUser)
	c.waitingCount(t, c.Envs[0], 1)
	c.runFor(t, 3*time.Minute, 5*time.Second)
	c.paid(t, id)
	if p := c.pays(t, 1)[0]; p.Queued || p.Sigs < 2 {
		t.Fatalf("%+v", p)
	}
	for _, e := range c.Envs {
		c.waitingCount(t, e, 0)
	}
}

func TestClaimPayNothingWithoutTheThreshold(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	id := c.withdrawal(t, 200*usd, evmUser, 1)
	c.runFor(t, 3*time.Minute, 5*time.Second)
	c.pays(t, 0)
	if sims := c.W.ClaimSims(); len(sims) != 0 {
		t.Fatalf("simulated below the threshold: %+v", sims)
	}
	c.signBy(t, 2)
	c.runFor(t, 3*time.Minute, 5*time.Second)
	c.paid(t, id)
	c.pays(t, 1)
}

func TestClaimPayTwoRelayersAtTheSameMoment(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	c.withdrawal(t, 200*usd, evmUser)
	c.pol(poor)
	c.runFor(t, 20*time.Second, 10*time.Second)
	c.pays(t, 0)
	c.pol(rich)
	c.jump(t, 10*time.Minute)
	// every relayer's turn has come and each still holds the finalized block of before the payment
	for _, e := range c.Envs {
		e.refresh(t)
	}
	for _, e := range c.Envs {
		must(t, loops.ClaimPayStep(ctx, e.L))
	}
	c.runFor(t, 3*time.Minute, 10*time.Second)
	c.pays(t, 1)
}

func TestClaimPayTheNextRelayerTakesOverAfterItsTurn(t *testing.T) {
	t.Parallel()
	first := func() int {
		c := newClaimCluster(t)
		c.withdrawal(t, 200*usd, evmUser)
		c.runFor(t, 3*time.Minute, 5*time.Second)
		return c.pays(t, 1)[0].Relayer
	}()
	c := newClaimCluster(t)
	id := c.withdrawal(t, 200*usd, evmUser)
	c.pol(poor, first)
	c.runFor(t, 25*time.Second, 5*time.Second)
	c.pays(t, 0)
	c.runFor(t, time.Minute, 5*time.Second)
	if p := c.pays(t, 1)[0]; p.Relayer == first {
		t.Fatalf("%+v", p)
	}
	c.paid(t, id)
}

func TestClaimPayWaitsForTheWhitelistMajority(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	id := c.withdrawal(t, 1500*usd, evmUser, 1, 2)
	c.runFor(t, 90*time.Second, 5*time.Second)
	c.pays(t, 0)
	c.signBy(t, 0)
	c.runFor(t, 90*time.Second, 5*time.Second)
	c.paid(t, id)
	if p := c.pays(t, 1)[0]; p.Queued {
		t.Fatalf("%+v", p)
	}
}

func TestClaimPayGoesAfterTwoMinutesWithoutTheMajority(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	id := c.withdrawal(t, 1500*usd, evmUser, 1, 2)
	c.runFor(t, 115*time.Second, 5*time.Second)
	c.pays(t, 0)
	c.runFor(t, 90*time.Second, 5*time.Second)
	if p := c.pays(t, 1)[0]; !p.Queued || c.W.Paid(id) {
		t.Fatalf("%+v", p)
	}
	for _, e := range c.Envs {
		c.waitingCount(t, e, 0)
	}
}

// A claim the vault pays at once does not wait for anyone.
func TestClaimPaySmallWithoutTheMajorityGoesAtOnce(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	id := c.withdrawal(t, 200*usd, evmUser, 1, 2)
	c.runFor(t, 50*time.Second, 5*time.Second)
	c.paid(t, id)
}

func TestClaimPayAUserWhoClaimedByHandCostsNobody(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	id := c.withdrawal(t, 200*usd, evmUser)
	record, _ := c.W.Record(id)
	must(t, c.W.Claim(record.Claim(), c.W.SignClaim(record.Claim(), 0, 1)))
	c.finalize()
	c.runFor(t, 3*time.Minute, 5*time.Second)
	c.pays(t, 0)
	if n := len(c.W.ClaimSims()); n != 0 {
		t.Fatalf("%d simulations of a claimed withdrawal", n)
	}
	c.waitingCount(t, c.Envs[0], 0)
}

func TestClaimPayNothingUnderTheConditions(t *testing.T) {
	t.Parallel()
	for name, cond := range map[string]struct{ on, off func(*testing.T, *cc) }{
		"paused": {
			func(_ *testing.T, c *cc) { c.W.SetVaultPaused(true) },
			func(_ *testing.T, c *cc) { c.W.SetVaultPaused(false) },
		},
		"low-pol": {
			func(_ *testing.T, c *cc) { c.pol(1_900_000_000_000_000_000) },
			func(_ *testing.T, c *cc) { c.pol(rich) },
		},
		"usdc-refuses": {
			func(_ *testing.T, c *cc) { c.W.SetUsdcRefuses(true) },
			func(_ *testing.T, c *cc) { c.W.SetUsdcRefuses(false) },
		},
		"switched-off": {
			func(_ *testing.T, c *cc) {
				for _, e := range c.Envs {
					e.L.Cfg.Polygon.ClaimPayments = false
				}
			},
			func(_ *testing.T, c *cc) {
				for _, e := range c.Envs {
					e.L.Cfg.Polygon.ClaimPayments = true
				}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newClaimCluster(t)
			id := c.withdrawal(t, 200*usd, evmUser)
			cond.on(t, c)
			c.finalize()
			c.runFor(t, 3*time.Minute, 10*time.Second)
			c.pays(t, 0)
			cond.off(t, c)
			// after the longest wait of a refused claim
			c.runFor(t, 70*time.Minute, time.Minute)
			c.paid(t, id)
			c.pays(t, 1)
		})
	}
}

func TestClaimPayNothingWhileTheWatchdogDoesNotPass(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	c.withdrawal(t, 200*usd, evmUser)
	for range 12 {
		for _, e := range c.Envs {
			e.refresh(t)
			e.L.WatchdogOK = false
			must(t, loops.ClaimPayStep(ctx, e.L))
		}
		c.jump(t, 30*time.Second)
	}
	c.pays(t, 0)
}

// The verdict in force right before the send is asked, and not only the one the step began with.
func TestClaimPayAsksTheVerdictInForce(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	c.withdrawal(t, 200*usd, evmUser)
	for range 8 {
		for _, e := range c.Envs {
			e.refresh(t)
			e.L.Current = func() (*loops.Env, bool) { return nil, false }
			must(t, loops.ClaimPayStep(ctx, e.L))
		}
		c.jump(t, 30*time.Second)
	}
	c.pays(t, 0)
}

func TestClaimPayWaitsForASignedUpdate(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	c.withdrawal(t, 200*usd, evmUser)
	c.approveCap(t)
	c.update(t)
	a := c.Envs[0]
	a.refresh(t)
	must(t, loops.SubmitterStep(ctx, a.L)) // ready: its random delay starts
	c.runFor(t, 20*time.Second, 10*time.Second, a)
	c.pays(t, 0)
	c.submitRounds(t)
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.SubmitterStep(ctx, e.L))
	}
	c.runFor(t, 3*time.Minute, 10*time.Second)
	c.pays(t, 1)
}

func TestClaimPayARefusedClaimBacksOffAndHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	bad, good := common.Address{19: 0xbb}, common.Address{19: 0x99}
	c.W.SetBlacklisted(bad, true)
	first := c.withdrawal(t, 100*usd, bad)
	second := c.withdrawal(t, 100*usd, good)
	a := c.Envs[0]
	c.runFor(t, 4*time.Hour, time.Minute, a)
	c.paid(t, second)
	c.pays(t, 1)
	n := 0
	for _, s := range c.W.ClaimSims() {
		if s.ID == first {
			n++
		}
	}
	if n < 5 || n > 14 {
		t.Fatalf("%d simulations of the refused claim in 4 hours", n)
	}
	if c.alarmed != 0 {
		t.Fatal("an alarm for a claim that cannot be paid")
	}
	c.W.SetBlacklisted(bad, false)
	c.runFor(t, 70*time.Minute, time.Minute, a)
	c.paid(t, first)
}

// stubPayer sends nothing: it says err, and counts.
type stubPayer struct {
	evm.Submitter
	sent *int
	err  error
}

func (s stubPayer) SimulateClaim(ctx context.Context, u evm.SignedUpdate) (bool, error) {
	return s.Submitter.(evm.ClaimPayer).SimulateClaim(ctx, u)
}

func (s stubPayer) SubmitClaimPayment(context.Context, evm.SignedUpdate) (common.Hash, error) {
	*s.sent++
	return common.Hash{1}, s.err
}

func TestClaimPayEightOnTheWayAtOnce(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	var ids []uint64
	for range 20 {
		ids = append(ids, c.withdrawal(t, 20*usd, evmUser))
	}
	a := c.Envs[0]
	real, sent := a.L.Submitter, 0
	a.L.Submitter = stubPayer{real, &sent, nil}
	// nothing can be sent for 100 s, in which every turn comes: then far more than 8 are ready at once
	c.pol(poor)
	c.step(t, a)
	c.jump(t, 100*time.Second)
	c.pol(rich)
	c.step(t, a)
	if sent != 8 {
		t.Fatalf("%d claims on the way, want 8", sent)
	}
	a.L.Submitter = real
	c.runFor(t, 5*time.Minute, 5*time.Second)
	c.paid(t, ids...)
	c.pays(t, 20)
}

func TestClaimPaySendUnknownIsNotSentAgainAtOnce(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	c.withdrawal(t, 200*usd, evmUser)
	a := c.Envs[0]
	sent := 0
	a.L.Submitter = stubPayer{a.L.Submitter, &sent, evm.ErrSendUnknown}
	c.runFor(t, 90*time.Second, 5*time.Second, a)
	if sent != 1 {
		t.Fatalf("sent %d times in 90 s", sent)
	}
	c.restart(t, a)
	a.L.Submitter = stubPayer{a.L.Submitter, &sent, evm.ErrSendUnknown}
	c.runFor(t, 20*time.Second, 5*time.Second, a)
	if sent != 1 {
		t.Fatal("sent again right after a restart")
	}
	c.runFor(t, 3*time.Minute, 5*time.Second, a)
	if sent < 2 {
		t.Fatal("not sent again")
	}
}

type claimedReads struct {
	evm.VaultReader
	read *[]uint64
}

func (v claimedReads) Claimed(ctx context.Context, id, block uint64) (bool, error) {
	*v.read = append(*v.read, id)
	return v.VaultReader.Claimed(ctx, id, block)
}

func TestClaimPayReadsInBoundedPartsAndKeepsItsPlace(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	var ids []uint64
	for range 40 {
		ids = append(ids, c.withdrawal(t, 20*usd, evmUser, 0))
	}
	a := c.Envs[0]
	seen := map[uint64]bool{}
	for run := range 3 {
		if run == 1 {
			c.restart(t, a)
		}
		var read []uint64
		a.refresh(t)
		a.L.Vault = claimedReads{c.W.VaultReader(), &read}
		must(t, loops.ClaimPayStep(ctx, a.L))
		if len(read) > 16 {
			t.Fatalf("run %d read %d", run, len(read))
		}
		for _, id := range read {
			seen[id] = true
		}
		c.jump(t, 5*time.Second)
	}
	for _, id := range ids {
		if !seen[id] {
			t.Fatalf("withdrawal %d was not read in three runs", id)
		}
	}
}

func TestClaimPayWaitingAlarm(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	c.withdrawal(t, 200*usd, evmUser)
	c.pol(1_900_000_000_000_000_000)
	c.runFor(t, 50*time.Minute, 5*time.Minute)
	if c.alarmed != 0 {
		t.Fatal("alarmed before an hour")
	}
	c.runFor(t, 20*time.Minute, 5*time.Minute)
	if c.alarmed == 0 {
		t.Fatal("no alarm for a withdrawal that has waited more than an hour")
	}
	c.pol(rich)
	c.runFor(t, 3*time.Minute, 10*time.Second)
	c.pays(t, 1)
	c.alarmed = 0
	c.runFor(t, time.Minute, 10*time.Second)
	if c.alarmed != 0 {
		t.Fatal("the alarm stays after the payment")
	}
}

func TestClaimPayNoAlarmWhilePaused(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	c.withdrawal(t, 200*usd, evmUser)
	c.pol(1_900_000_000_000_000_000)
	c.runFor(t, 30*time.Minute, 5*time.Minute)
	c.W.SetVaultPaused(true)
	c.runFor(t, 2*time.Hour, 5*time.Minute)
	if c.alarmed != 0 {
		t.Fatal("an alarm while the vault is paused")
	}
}

// Kind 1 claims are the migration step's.
func TestClaimPayLeavesMigrationClaims(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	c.migrate(t)
	for _, e := range c.Envs {
		configureClaims(e)
		c.sign(t, e)
	}
	c.jump(t, 8*24*time.Hour)
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.ClaimPayStep(ctx, e.L))
	}
	if p := c.W.ClaimPays(); len(p) != 0 || !slices.Equal(c.W.ClaimSims(), nil) {
		t.Fatalf("%+v", p)
	}
}
