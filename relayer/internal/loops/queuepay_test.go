// The relayers pay the vault's queue (spec 6.3, 7.10).
package loops_test

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// qc is three relayers that pay the queue, over a vault with a daily cap of 2,000 USDC and 10,000 USDC of users.
// Key 0 alone is whitelisted: a claim it signed has the whitelist majority, one of keys 1 and 2 alone has not and is
// delayed 24 h above 1,000 USDC.
type qc struct {
	*cluster
	// alarmed counts the runs that raised queue-waiting
	alarmed int
}

func newQueueCluster(t *testing.T) *qc {
	t.Helper()
	c := &qc{cluster: newClusterOf(t, sim.Options{Relayers: 3, Founders: 1, DailyCap: 2_000 * usd})}
	for _, e := range c.Envs {
		configureQueue(e)
	}
	c.W.Deposit(user(1), 10_000*usd, 0)
	c.jump(t, time.Minute)
	return c
}

func configureQueue(e *env) {
	e.L.Cfg.Polygon.QueuePayments = true
	e.L.Cfg.Polygon.QueueMinUSDC = "0.1"
	e.L.Cfg.Polygon.MinSubmitterPOL = "2"
}

func recipient(id uint64) common.Address {
	return common.BytesToAddress([]byte{0xee, byte(id >> 8), byte(id)})
}

// claim sends withdrawal id of amount USDC to the vault, with or without the whitelist majority.
func (c *qc) claim(t *testing.T, id uint64, amount units.CsUSDC, majority bool) {
	t.Helper()
	m := eip712.Claim{WithdrawalID: id, To: recipient(id), Amount: big.NewInt(int64(amount * usd))}
	keys := []int{0, 1}
	if !majority {
		keys = []int{1, 2}
	}
	if err := c.W.Claim(m, c.W.SignClaim(m, keys...)); err != nil {
		t.Fatalf("claim %d: %v (%s)", id, err, c.W.LastRefusal())
	}
}

// waiting is a queue of one entry, withdrawal 2 of 600 USDC, behind a paid claim of 1,500.
func (c *qc) waiting(t *testing.T) {
	t.Helper()
	c.claim(t, 1, 1500, true)
	c.claim(t, 2, 600, true)
	if c.W.Paid(2) {
		t.Fatal("not queued")
	}
	c.jump(t, time.Minute)
}

func (c *qc) step(t *testing.T, e *env) {
	t.Helper()
	e.refresh(t)
	must(t, loops.QueuePayStep(ctx, e.L))
	if e.alarm(loops.AlarmQueueWaiting) {
		c.alarmed++
	}
}

// run steps envs (all of them by default) every `every`, for `for_`.
func (c *qc) run(t *testing.T, for_, every time.Duration, envs ...*env) {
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

func (c *qc) pays(t *testing.T, n int) []sim.QueueUse {
	t.Helper()
	p := c.W.QueuePays()
	if len(p) != n {
		t.Fatalf("%d queue payments, want %d: %+v (%s)", len(p), n, p, c.W.LastRefusal())
	}
	return p
}

func (c *qc) count(t *testing.T, e *env, n int, sum units.CsUSDC) {
	t.Helper()
	got, total, err := e.L.QueueWaiting()
	must(t, err)
	if got != n || total.Int64() != int64(sum*usd) {
		t.Fatalf("%d waiting of %v, want %d of %d USDC", got, total, n, sum)
	}
}

func TestQueueHeadIsPaidOnceThereIsRoom(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.waiting(t)
	c.run(t, 3*time.Hour, 10*time.Minute)
	c.pays(t, 0)
	if c.alarmed != 0 || len(c.W.QueueSims()) != 0 {
		t.Fatal("tried while the daily window has no room", c.alarmed, c.W.QueueSims())
	}
	c.count(t, c.Envs[0], 1, 600)
	c.jump(t, 23*time.Hour)
	c.run(t, 3*time.Minute, 10*time.Second)
	p := c.pays(t, 1)[0]
	if p.Call.ByIndex || p.Paid != 1 || !c.W.Paid(2) {
		t.Fatalf("%+v", p)
	}
	for _, e := range c.Envs {
		c.count(t, e, 0, 0)
	}
}

func TestQueueLockedHeadTheEntryBehindIsPaidByItsIndex(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.claim(t, 1, 1700, true)
	c.jump(t, 12*time.Hour)
	c.claim(t, 2, 1500, false) // delayed 24 h: index 0
	c.claim(t, 3, 500, true)   // over the daily cap: index 1
	c.jump(t, 13*time.Hour)    // the window is empty, the head still locked
	c.run(t, 3*time.Minute, 10*time.Second)
	p := c.pays(t, 1)[0]
	if !p.Call.ByIndex || p.Call.From != 1 || p.Call.Count != 1 || !c.W.Paid(3) || c.W.Paid(2) {
		t.Fatalf("%+v", p)
	}
	c.count(t, c.Envs[0], 1, 1500)
	c.jump(t, 25*time.Hour)
	c.run(t, 3*time.Minute, 10*time.Second)
	if c.pays(t, 2); !c.W.Paid(2) {
		t.Fatal("the head is not paid")
	}
}

// aside is a queue whose first entry, of a recipient USDC refuses, is set aside by the payment of the second.
func (c *qc) aside(t *testing.T) {
	t.Helper()
	c.claim(t, 1, 1500, true)
	c.claim(t, 2, 600, true)
	c.claim(t, 3, 700, true)
	c.W.SetBlacklisted(recipient(2), true)
	c.jump(t, 25*time.Hour)
	c.run(t, time.Minute, 10*time.Second, c.Envs[0])
	if c.pays(t, 1); !c.W.Paid(3) || c.W.Paid(2) {
		t.Fatal("the entry behind the refused one is not paid")
	}
}

func TestQueueSetAsideEntryIsTriedAtGrowingIntervals(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.aside(t)
	e := c.Envs[0]
	tries := func() (n int) {
		for _, s := range c.W.QueueSims() {
			if s.Call.ByIndex && s.Call.From == 0 {
				n++
			}
		}
		return n
	}
	var at []time.Duration
	const every = 10 * time.Minute
	for gone := time.Duration(0); gone < 160*time.Hour; gone += every {
		before := tries()
		c.step(t, e)
		if tries() > before {
			at = append(at, gone)
		}
		c.jump(t, every)
	}
	if len(at) < 9 || at[0] < 50*time.Minute || at[0] > 90*time.Minute {
		t.Fatalf("tries at %v", at)
	}
	for i := 1; i < len(at); i++ {
		gap, want := at[i]-at[i-1], min(time.Hour<<i, 24*time.Hour)
		if gap < want-every || gap > want+2*every {
			t.Fatalf("gap %d is %v, want %v: %v", i, gap, want, at)
		}
	}
	c.pays(t, 1)
	if c.alarmed != 0 {
		t.Fatal("an alarm for an entry that cannot be paid")
	}
	c.count(t, e, 1, 600)
}

func TestQueueSetAsideEntryRecovers(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.aside(t)
	c.run(t, 3*time.Hour, 10*time.Minute)
	c.pays(t, 1)
	c.W.SetBlacklisted(recipient(2), false)
	c.run(t, 9*time.Hour, 10*time.Minute)
	p := c.pays(t, 2)[1]
	if !p.Call.ByIndex || p.Call.From != 0 || !c.W.Paid(2) {
		t.Fatalf("%+v", p)
	}
	c.count(t, c.Envs[0], 0, 0)
}

func TestQueueNothingWhileUsdcRefuses(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.waiting(t)
	c.W.SetUsdcRefuses(true)
	c.jump(t, 25*time.Hour)
	c.run(t, 2*time.Hour, 5*time.Minute)
	c.pays(t, 0)
	if c.alarmed != 0 {
		t.Fatal("an alarm while USDC refuses every transfer")
	}
	c.W.SetUsdcRefuses(false)
	c.run(t, 3*time.Minute, 10*time.Second)
	c.pays(t, 1)
}

func TestQueueNothingWhileTheVaultIsPaused(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.waiting(t)
	c.W.SetVaultPaused(true)
	c.jump(t, 25*time.Hour)
	c.run(t, 2*time.Hour, 5*time.Minute)
	c.pays(t, 0)
	if n := len(c.W.QueueSims()); n != 0 || c.alarmed != 0 {
		t.Fatalf("%d simulations, %d alarms while paused", n, c.alarmed)
	}
	c.W.SetVaultPaused(false)
	c.run(t, 3*time.Minute, 10*time.Second)
	c.pays(t, 1)
}

func TestQueueTwoRelayersInTheSameMoment(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.waiting(t)
	// each sees it payable while none can pay
	balances := func(wei int64) {
		for _, id := range c.W.Identities {
			c.W.SetPOL(id.Submitter.Address(), big.NewInt(wei))
		}
	}
	balances(1)
	c.jump(t, 25*time.Hour)
	for _, e := range c.Envs {
		c.step(t, e)
	}
	c.pays(t, 0)
	balances(9e18)
	c.jump(t, 10*time.Minute)
	// every relayer's turn has come and each still holds the finalized block of before the payment
	for _, e := range c.Envs {
		e.refresh(t)
	}
	for _, e := range c.Envs {
		must(t, loops.QueuePayStep(ctx, e.L))
	}
	c.run(t, 3*time.Minute, 10*time.Second)
	c.pays(t, 1)
}

func TestQueueTheNextRelayerTakesOverAfterItsDelay(t *testing.T) {
	t.Parallel()
	first := func() int {
		c := newQueueCluster(t)
		c.waiting(t)
		c.jump(t, 25*time.Hour)
		for _, e := range c.Envs {
			c.step(t, e)
		}
		return c.pays(t, 1)[0].Relayer
	}()
	c := newQueueCluster(t)
	c.waiting(t)
	c.W.SetPOL(c.W.Identities[first].Submitter.Address(), big.NewInt(1e18))
	c.jump(t, 25*time.Hour)
	c.run(t, 20*time.Second, 10*time.Second)
	c.pays(t, 0)
	c.run(t, time.Minute, 10*time.Second)
	if p := c.pays(t, 1)[0]; p.Relayer == first {
		t.Fatalf("%+v", p)
	}
}

func TestQueueRestartKeepsWhatItSaw(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.waiting(t)
	e := c.Envs[0]
	c.W.SetPOL(c.W.Identities[0].Submitter.Address(), big.NewInt(1e18))
	c.jump(t, 25*time.Hour)
	c.step(t, e)
	c.jump(t, 61*time.Minute)
	e.start(t)
	configureQueue(e)
	c.step(t, e)
	if c.alarmed != 1 {
		t.Fatal("the hour is counted from the restart")
	}
	c.W.SetPOL(c.W.Identities[0].Submitter.Address(), big.NewInt(5e18))
	c.run(t, 3*time.Minute, 10*time.Second, e)
	e.start(t)
	configureQueue(e)
	c.run(t, 3*time.Minute, 10*time.Second, e)
	c.pays(t, 1)
}

func TestQueueRestartKeepsTheBackoff(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.aside(t)
	e := c.Envs[0]
	c.run(t, 2*time.Hour, 10*time.Minute, e) // one try, the next in 2 h
	n := len(c.W.QueueSims())
	e.start(t)
	configureQueue(e)
	c.run(t, 30*time.Minute, 10*time.Minute, e)
	if got := len(c.W.QueueSims()); got != n {
		t.Fatalf("%d tries right after a restart", got-n)
	}
}

func TestQueueNothingBelowTheBalanceAlarm(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.waiting(t)
	for _, id := range c.W.Identities {
		c.W.SetPOL(id.Submitter.Address(), big.NewInt(19e17)) // 1.9 POL, the alarm is below 2
	}
	c.jump(t, 25*time.Hour)
	c.run(t, 50*time.Minute, 5*time.Minute)
	c.pays(t, 0)
	if c.alarmed != 0 {
		t.Fatal("alarmed before an hour")
	}
	c.run(t, 20*time.Minute, 5*time.Minute)
	if c.alarmed == 0 {
		t.Fatal("no alarm for an entry that has waited more than an hour")
	}
	c.count(t, c.Envs[1], 1, 600)
	for _, id := range c.W.Identities {
		c.W.SetPOL(id.Submitter.Address(), big.NewInt(2e18))
	}
	c.run(t, 3*time.Minute, 10*time.Second)
	c.pays(t, 1)
	c.alarmed = 0
	c.run(t, time.Minute, 10*time.Second)
	if c.alarmed != 0 {
		t.Fatal("the alarm stays after the payment")
	}
}

func TestQueueDustIsLeftToTheButton(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.waiting(t)
	for _, e := range c.Envs {
		e.L.Cfg.Polygon.QueueMinUSDC = "600.000001"
	}
	c.jump(t, 25*time.Hour)
	c.run(t, 2*time.Hour, 5*time.Minute)
	c.pays(t, 0)
	if c.alarmed != 0 || len(c.W.QueueSims()) != 0 {
		t.Fatal(c.alarmed, c.W.QueueSims())
	}
	c.count(t, c.Envs[0], 1, 600)
	for _, e := range c.Envs {
		e.L.Cfg.Polygon.QueueMinUSDC = "600"
	}
	c.run(t, 3*time.Minute, 10*time.Second)
	c.pays(t, 1)
}

func TestQueuePaymentsSwitchedOff(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.waiting(t)
	for _, e := range c.Envs {
		e.L.Cfg.Polygon.QueuePayments = false
	}
	c.jump(t, 25*time.Hour)
	c.run(t, 2*time.Hour, 5*time.Minute)
	c.pays(t, 0)
	// the count is read all the same
	c.count(t, c.Envs[0], 1, 600)
}

// An update that waits for its turn goes first: no queue payment takes a nonce before it.
func TestQueueWaitsForASignedUpdate(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.waiting(t)
	c.approveCap(t)
	c.update(t)
	a := c.Envs[0]
	c.jump(t, 25*time.Hour)
	a.refresh(t)
	must(t, loops.SubmitterStep(ctx, a.L)) // ready: its random delay starts
	c.run(t, 20*time.Second, 10*time.Second, a)
	c.pays(t, 0)
	c.submitRounds(t)
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.SubmitterStep(ctx, e.L))
	}
	c.run(t, 3*time.Minute, 10*time.Second)
	c.pays(t, 1)
}

type countedQueue struct {
	evm.VaultReader
	entries *int
}

func (v countedQueue) QueueRange(ctx context.Context, from uint64, n int, block uint64) ([]evm.QueuedClaim, uint64,
	error) {
	out, tail, err := v.VaultReader.QueueRange(ctx, from, n, block)
	*v.entries += len(out)
	return out, tail, err
}

// A long queue is read in bounded parts, and the place is kept.
func TestQueueIsReadInBoundedParts(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.claim(t, 1, 2000, true)
	for id := uint64(2); id < 202; id++ {
		c.claim(t, id, 10, true)
	}
	c.jump(t, time.Minute)
	e := c.Envs[0]
	read := 0
	for run := range 8 {
		if run == 3 {
			e.start(t)
			configureQueue(e)
		}
		e.L.Vault = countedQueue{c.W.VaultReader(), &read}
		before := read
		c.step(t, e)
		if got := read - before; got > 80 {
			t.Fatalf("run %d read %d entries", run, got)
		}
		c.jump(t, 10*time.Second)
	}
	c.count(t, e, 200, 2000)
}

// Nothing leaves the vault while the watchdog of the cycle has not passed: the queued claim may be what it found.
func TestQueueNothingWhileTheWatchdogDoesNotPass(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.waiting(t)
	c.jump(t, 25*time.Hour)
	for range 12 {
		for _, e := range c.Envs {
			e.refresh(t)
			e.L.WatchdogOK = false
			must(t, loops.QueuePayStep(ctx, e.L))
		}
		c.jump(t, 30*time.Second)
	}
	c.pays(t, 0)
	c.count(t, c.Envs[0], 1, 600)
}

// unmined is a submitter whose queue payments are not mined.
type unmined struct {
	evm.Submitter
	sent *int
}

func (u unmined) SimulateQueued(ctx context.Context, call evm.QueueCall) (uint64, error) {
	return u.Submitter.(evm.QueuePayer).SimulateQueued(ctx, call)
}

func (u unmined) SubmitQueued(context.Context, evm.QueueCall) (common.Hash, error) {
	*u.sent++
	return common.Hash{1}, nil
}

func TestQueuePaymentIsNotSentAgainAtOnce(t *testing.T) {
	t.Parallel()
	c := newQueueCluster(t)
	c.waiting(t)
	e := c.Envs[0]
	sent := 0
	e.L.Submitter = unmined{e.L.Submitter, &sent}
	c.jump(t, 25*time.Hour)
	c.run(t, 90*time.Second, 10*time.Second, e)
	if sent != 1 {
		t.Fatalf("sent %d times in 90 s", sent)
	}
	c.run(t, 3*time.Minute, 10*time.Second, e)
	if sent < 2 {
		t.Fatal("not sent again")
	}
}
