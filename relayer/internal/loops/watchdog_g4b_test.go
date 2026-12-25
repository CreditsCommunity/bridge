package loops_test

// The findings of the second reading of the G4 fixes.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

type behindSource struct {
	evm.Source
	h **types.Header
}

func (s behindSource) FinalizedHeader(context.Context) (*types.Header, error) { return *s.h, nil }

// cycleOnce is one watchdog cycle of a relayer that may have paused already: a pause it cannot send again is no matter.
func cycleOnce(t *testing.T, e *env) {
	t.Helper()
	token := e.W.Address(cert.TargetToken)
	e.L.Cfg.Contracts.Token = base58.Encode(token[:])
	must(t, e.L.Refresh(ctx))
	if err := loops.WatchdogStep(ctx, e.L); err != nil {
		t.Log(err)
	}
}

// behind gives the relayer a second source that is always one round behind, and returns the round: a deposit, its
// mint by the others, and two watchdog cycles of the relayer.
func (c *wdCluster) behind(t *testing.T, e *env) func() {
	t.Helper()
	round, _ := c.lagging(t, e)
	return round
}

// lagging is behind, with a way to let the source catch up.
func (c *wdCluster) lagging(t *testing.T, e *env) (round, catchUp func()) {
	t.Helper()
	h, err := c.W.Source(0).FinalizedHeader(ctx)
	must(t, err)
	m, err := evm.NewMulti([]evm.Source{behindSource{c.W.Source(0), &h}, c.W.Source(1)})
	must(t, err)
	e.L.Polygon = m
	catchUp = func() {
		t.Helper()
		c.finalize()
		latest, err := c.W.Source(0).FinalizedHeader(ctx)
		must(t, err)
		h = latest
	}
	return func() {
		t.Helper()
		before, err := c.W.Source(0).FinalizedHeader(ctx)
		must(t, err)
		h = before // it holds every deposit but this round's
		c.W.Deposit(user(2), 10*usd, 0)
		c.finalize()
		for range 3 {
			for _, x := range c.Envs[1:] {
				x.cycle(t)
			}
			c.pipe(t)
		}
		c.jump(t, 40*time.Second)
		cycleOnce(t, e)
		c.jump(t, 20*time.Second)
		cycleOnce(t, e)
	}, catchUp
}

// falseMint shows relayer e a mint of a deposit id that the vault never had.
func falseMint(e *env, id uint64, on *bool) {
	e.L.Ten.Mint = changedMint{e.L.Ten.Mint, func(x uint64, r contracts.MintRecord) contracts.MintRecord {
		if x == id && *on {
			return contracts.MintRecord{ID: id, Status: 1, Hash: [32]byte{1}}
		}
		return r
	}, true, id + 1}
}

// N-1: a source that lags by a round, with a deposit every round, pauses nothing and stops no signing.
func TestSteadilyLaggingSourceDoesNotPause(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	round := c.behind(t, e)
	for i := range 100 {
		round()
		if c.pauseKind() != 0 || !e.L.WatchdogOK {
			t.Fatalf("round %d: pause %d ok %v %v %v", i, c.pauseKind(), e.L.WatchdogOK, e.L.Alarms, checksOf(t, e))
		}
	}
}

func TestSteadilyLaggingSourceStillSeesAFalseMint(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	on := false
	falseMint(e, 200, &on)
	round := c.behind(t, e)
	for range 3 {
		round()
	}
	e.healthyWatch(t)
	on = true
	for range 2 { // one finalized block after its time, and a confirmation depth
		if c.pauseKind() == 0 {
			round()
		}
	}
	found, _ := loops.RunWatchdog(ctx, e.L)
	i := slices.IndexFunc(found, func(f loops.Failure) bool { return f.Check == "mint-beyond-deposits" })
	if i < 0 || found[i].Details["depositIds"] != "200" || c.pauseKind() == 0 {
		t.Fatalf("%+v pause %d %v", found, c.pauseKind(), e.L.Alarms)
	}
}

func TestSteadilyLaggingSourceStillSeesALoss(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	round := c.behind(t, e)
	for range 3 {
		round()
		if c.pauseKind() != 0 {
			t.Fatal("paused with no loss", e.L.Alarms)
		}
	}
	c.W.ForceMint(user(2), 1000*usd)
	for range 3 {
		if c.pauseKind() == 0 {
			round()
		}
	}
	if !slices.Contains(checksOf(t, e), "i1") || c.pauseKind() == 0 {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
}

type repeatVault struct {
	evm.VaultReader
	seen  *[]evm.ClaimEvent
	again *bool
}

func (v repeatVault) ClaimEvents(ctx context.Context, from, to uint64) ([]evm.ClaimEvent, error) {
	out, err := v.VaultReader.ClaimEvents(ctx, from, to)
	if *v.again && len(*v.seen) > 0 {
		*v.again = false
		return append(out, (*v.seen)[0]), err
	}
	*v.seen = append(*v.seen, out...)
	return out, err
}

// N-2: a second payment of one claim is unknown-claim, although Custody's record matches it.
func TestSecondPaymentOfAClaim(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	id := c.recorded(t, 10*usd)
	e := c.Envs[0]
	var seen []evm.ClaimEvent
	again := false
	e.L.Vault = repeatVault{e.L.Vault, &seen, &again}
	c.claim(t, id)
	c.finalize()
	c.jump(t, 20*time.Second)
	c.judged(t, e)
	e.healthyWatch(t)
	again = true
	c.finalize()
	c.jump(t, time.Minute)
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "unknown-claim") || c.pauseKind() == 0 {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
}

// secondVoid passes a second voidShortfall of the refused range while the first is pending.
func (c *wdCluster) secondVoid(t *testing.T, ids string) {
	t.Helper()
	c.govern(t, "voidShortfall", "", ids)
	c.decide(t)
	c.decide(t)
}

// N-3: one window and one gap for a range, whatever the decisions.
func TestSecondVoidShortfallOpensNoSecondWindow(t *testing.T) {
	t.Parallel()
	c := refusedRange(t)
	c.secondVoid(t, "0")
	e := c.Envs[1]
	watch(t, c.Envs[0], e)
	c.jump(t, 7*24*time.Hour+time.Hour)
	watch(t, e)
	mayUnpause(t, e, true)
	c.unpause(t)
	c.jump(t, 20*time.Second)
	watch(t, e)
	mayUnpause(t, e, true)
	c.W.ForceShortfall()
	watch(t, e)
	mayUnpause(t, e, false)
	if c.pauseKind() == 0 {
		t.Fatal("not paused", e.L.Alarms)
	}
	for range 3 {
		c.jump(t, time.Minute)
		watch(t, e)
		mayUnpause(t, e, false)
		if !openFailure(t, e) {
			t.Fatalf("%v", e.L.Alarms)
		}
	}
	c.unpause(t)
	c.jump(t, 20*time.Second)
	watch(t, e)
	mayUnpause(t, e, false)
}

// A voidShortfall seen pending for an earlier refused range does not open the next one.
func TestVoidShortfallOfAnEarlierRangeOpensNothing(t *testing.T) {
	t.Parallel()
	x := refusedDebits(t)
	c := &wdCluster{x.cluster, x.arch}
	d, err := x.W.Token(0).Debits(ctx)
	must(t, err)
	// ids 0 to 3: the two of this range and two that will be of the next one
	c.secondVoid(t, "0,1,2,3")
	e := x.Envs[1]
	watch(t, e)  // pending, for this range
	c.turn(t, e) // and its pause, in its turn
	x.unpause(t)
	x.W.RepairShortfall(1)
	x.anyoneRelays(t)
	x.judged(t, e)
	x.debits(t, 2)
	x.W.ForceShortfall()
	x.refused(t, 2)
	next, err := x.W.Token(0).Debits(ctx)
	must(t, err)
	if next.Next <= d.Next || next.Next > 3 {
		t.Fatal("the next range does not meet the ids", d, next)
	}
	watch(t, e)
	c.jump(t, 7*24*time.Hour+time.Hour)
	watch(t, e)
	mayUnpause(t, e, false)
	if !openFailure(t, e) || e.alarm(loops.AlarmShortfallVoid) {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
}

func TestShortfallWindowSurvivesARestart(t *testing.T) {
	t.Parallel()
	c := refusedRange(t)
	e := c.Envs[1]
	watch(t, e)
	c.jump(t, 7*24*time.Hour+time.Hour)
	watch(t, e)
	c.unpause(t)
	c.jump(t, 20*time.Second)
	watch(t, e)
	c.jump(t, 5*time.Hour)
	e.restart()
	watch(t, e)
	mayUnpause(t, e, true)
	c.jump(t, 2*time.Hour)
	e.restart()
	watch(t, e)
	mayUnpause(t, e, false)
	if c.pauseKind() == 0 {
		t.Fatal("not paused", e.L.Alarms)
	}
}

type failingGov struct {
	contracts.Gov
	on *bool
}

func (g failingGov) StateRaw(ctx context.Context) (string, error) {
	if *g.on {
		return "", errors.New("unreadable")
	}
	return g.Gov.StateRaw(ctx)
}

type failingToken struct {
	contracts.Token
	accounts, debits *bool
}

func (x failingToken) Accounts(ctx context.Context) (contracts.Accounts, error) {
	if *x.accounts {
		return contracts.Accounts{}, errors.New("unreadable")
	}
	return x.Token.Accounts(ctx)
}

func (x failingToken) Debits(ctx context.Context) (contracts.DebitsState, error) {
	if *x.debits {
		return contracts.DebitsState{}, errors.New("unreadable")
	}
	return x.Token.Debits(ctx)
}

// N-5: a read that fails in the window keeps the last answer; the check is not complete.
func TestFailedReadInTheWayOutKeepsTheAnswer(t *testing.T) {
	t.Parallel()
	c := refusedRange(t)
	e := c.Envs[1]
	var gov, accounts, debits bool
	e.L.Ten.Gov = failingGov{e.L.Ten.Gov, &gov}
	e.L.Ten.Token = failingToken{e.L.Ten.Token, &accounts, &debits}
	watch(t, e)
	c.jump(t, 7*24*time.Hour+time.Hour)
	watch(t, e)
	c.unpause(t)
	c.jump(t, 20*time.Second)
	watch(t, e)
	mayUnpause(t, e, true)
	for _, on := range []*bool{&gov, &accounts, &debits} {
		*on = true
		c.jump(t, time.Minute)
		watch(t, e)
		if c.pauseKind() != 0 || openFailure(t, e) || e.L.WatchdogOK {
			t.Fatalf("%d %v %v", c.pauseKind(), e.L.WatchdogOK, e.L.Alarms)
		}
		*on = false
	}
	// past the 6 hours a read that fails keeps nothing
	gov = true
	c.jump(t, 7*time.Hour)
	watch(t, e)
	mayUnpause(t, e, false)
	if c.pauseKind() == 0 {
		t.Fatal("not paused", e.L.Alarms)
	}
}

// N-4: with the list of bad slashes full, a further one stays under watch.
func TestBadSlashBeyondTheListStaysWatched(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.fabricated(t)
	e := c.Envs[0]
	bad := map[string]string{}
	for i := range 16 {
		bad[strconv.Itoa(100+i)] = "listed"
	}
	raw, err := json.Marshal(map[string]any{"badSlash": bad})
	must(t, err)
	must(t, e.Store.PutReport("watchdog/ledger", raw))
	cycleOnce(t, e)
	cycleOnce(t, e)
	var ledger struct{ Slashes map[string]bool }
	e.report(t, "watchdog/ledger", &ledger)
	if len(ledger.Slashes) != 1 {
		t.Fatalf("%+v", ledger)
	}
}

type onceGone struct {
	contracts.Registry
	gone *bool
}

func (r onceGone) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	if *r.gone {
		return nil, nil
	}
	return r.Registry.Relayers(ctx)
}

// N-6: an application seen Applied again forgets that it was gone.
func TestApplicationSeenAgainIsNotGone(t *testing.T) {
	t.Parallel()
	c, id := applicant(t)
	for _, e := range c.Envs {
		c.wireAll(e)
	}
	c.jump(t, 8*24*time.Hour)
	f := c.voteYes(t, id)
	gone := true
	e := c.Envs[0]
	e.Ten.Registry = onceGone{e.Ten.Registry, &gone}
	c.atDepth(t, c.Envs, loops.AdmissionStep)
	state := func() store.RelayRec {
		rec, _, err := e.Store.RelayState(cert.VoteOutcome, f.Key(), cert.TargetRegistry)
		must(t, err)
		return rec
	}
	e.refresh(t)
	must(t, e.Pipe.Collect(ctx))
	must(t, e.Pipe.SubmitStep(ctx))
	if state().Answer != "gone" {
		t.Fatalf("%+v", state())
	}
	gone = false
	e.refresh(t)
	must(t, e.Pipe.SubmitStep(ctx))
	// no longer gone, and the certificate goes at once (the first in turn)
	if s := state(); s.State != store.RelayDone || s.Answer != "applied" {
		t.Fatalf("%+v", s)
	}
}

// I1 itself waits for a finalized block later than its first sight: a source that stays behind pauses nothing.
func TestI1IsNotJudgedOnASourceThatStaysBehind(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	stuck := c.lag(t, e)
	c.W.ForceMint(user(2), 1000*usd)
	for range 3 {
		c.jump(t, 20*time.Second)
		watch(t, e)
	}
	if c.pauseKind() != 0 || e.L.WatchdogOK {
		t.Fatalf("%d %v", c.pauseKind(), e.L.Alarms)
	}
	*stuck = false
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "i1") || c.pauseKind() == 0 {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
}

// falseMint has a quorum mint a deposit id the vault never had, and Token apply its order.
func (c *wdCluster) falseMint(t *testing.T, id uint64) {
	t.Helper()
	f, err := cert.NewMint(id, user(2), 500*usd, 1_000_000, [32]byte{1})
	must(t, err)
	if err := c.W.Mint(0).Mint(ctx, f, c.W.Sign(f, 0, 1, 2).Sigs); err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
	order, ok, err := c.W.Mint(0).Order(ctx, id)
	must(t, err)
	if !ok {
		t.Fatal("no order")
	}
	if r, err := c.W.Token(0).Relay(ctx, c.W.Sign(order.Fact(), 0, 1, 2)); err != nil || r.Answer != "applied" {
		t.Fatalf("%+v %v (%s)", r, err, c.W.LastRefusal())
	}
}

// A mint the vault never had, applied by Token: once overdue it counts in full in I1 too.
func TestFalseMintFailsBothChecks(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.falseMint(t, 7)
	c.finalize()
	c.jump(t, 20*time.Second)
	e := c.Envs[0]
	for range 3 {
		cycleOnce(t, e)
		c.jump(t, 20*time.Second)
		c.finalize()
	}
	cycleOnce(t, e)
	got := checksOf(t, e)
	if !slices.Contains(got, "i1") || !slices.Contains(got, "mint-beyond-deposits") || c.pauseKind() == 0 {
		t.Fatalf("%v %v", got, e.L.Alarms)
	}
}

// Under a lag that never ends a relayer stops signing its withdrawals only.
func TestSteadilyLaggingSourceHoldsWithdrawals(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	round, catchUp := c.lagging(t, e)
	for range 5 {
		round()
	}
	id := c.burn(t, 10*usd)
	c.record(t, id)
	withdraw := func() {
		t.Helper()
		for range 2 {
			cycleOnce(t, e)
			must(t, loops.WithdrawalStep(ctx, e.L))
			c.W.AdvanceCreditsBlocks(10)
		}
		cycleOnce(t, e)
		must(t, loops.WithdrawalStep(ctx, e.L))
	}
	withdraw()
	if !e.L.WatchdogOK || c.pauseKind() != 0 || !e.alarm(loops.AlarmWithdrawalsHeld) || e.claimed(t, id) {
		t.Fatalf("ok %v claimed %v %v", e.L.WatchdogOK, e.claimed(t, id), e.L.Alarms)
	}
	other := c.Envs[1]
	c.sign(t, other)
	if !other.claimed(t, id) {
		t.Fatal("a relayer with live sources holds it too")
	}
	catchUp()
	withdraw()
	if !e.claimed(t, id) || e.alarm(loops.AlarmWithdrawalsHeld) {
		t.Fatalf("still held: %v", e.L.Alarms)
	}
}

// The failure flag stays while a suspicion is open.
func TestFailureFlagStaysWhileASuspicionIsOpen(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	round, catchUp := c.lagging(t, e)
	must(t, e.Store.SetFlag("watchdogFailing", true))
	flag := func() bool {
		on, err := e.Store.Flag("watchdogFailing")
		must(t, err)
		return on
	}
	round()
	if !e.L.WatchdogOK || !flag() {
		t.Fatalf("ok %v flag %v", e.L.WatchdogOK, flag())
	}
	catchUp()
	c.judged(t, e)
	if flag() {
		t.Fatal("not cleared", e.L.Alarms)
	}
}

// The time a mint has waited counts from its first sight, also over an uncertain block.
func TestWaitingIsNotGrantedAgain(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	round, _ := c.lagging(t, e)
	round()
	e.healthyWatch(t)
	c.jump(t, 6*time.Minute)
	raw, _, err := e.Store.Report("watchdog/state")
	must(t, err)
	var state map[string]any
	must(t, json.Unmarshal(raw, &state))
	ids, _ := state["aged"].(map[string]any)["mint-beyond-deposits"].(map[string]any)
	if len(ids) == 0 {
		t.Fatal("no suspicion", string(raw))
	}
	for _, a := range ids {
		a.(map[string]any)["head"] = 1 << 50 // as after an uncertain block: the depth counts again
	}
	raw, err = json.Marshal(state)
	must(t, err)
	must(t, e.Store.PutReport("watchdog/state", raw))
	cycleOnce(t, e)
	if e.L.WatchdogOK || c.pauseKind() != 0 {
		t.Fatalf("waiting again: ok %v %v", e.L.WatchdogOK, e.L.Alarms)
	}
}

type movingRefusal struct {
	contracts.Token
	debit *int64
}

func (m movingRefusal) Shortfalls(ctx context.Context) (contracts.Shortfalls, error) {
	s, err := m.Token.Shortfalls(ctx)
	s.DebitID += *m.debit
	return s, err
}

// The refused debit may move inside its range: no new time and no new gap.
func TestRefusedDebitMovingOpensNoSecondWindow(t *testing.T) {
	t.Parallel()
	for name, grow := range map[string]bool{"time": false, "gap": true} {
		t.Run(name, func(t *testing.T) {
			c := refusedRange(t)
			e := c.Envs[1]
			var debit int64
			e.L.Ten.Token = movingRefusal{e.L.Ten.Token, &debit}
			watch(t, e)
			c.jump(t, 7*24*time.Hour+time.Hour)
			watch(t, e)
			c.unpause(t)
			c.jump(t, 20*time.Second)
			watch(t, e)
			mayUnpause(t, e, true)
			c.jump(t, 5*time.Hour)
			debit = 1
			if grow {
				c.W.ForceShortfall()
				watch(t, e)
			} else {
				watch(t, e)
				mayUnpause(t, e, true)
				c.jump(t, 2*time.Hour)
				watch(t, e)
			}
			mayUnpause(t, e, false)
			if c.pauseKind() == 0 {
				t.Fatal("not paused", e.L.Alarms)
			}
		})
	}
}

type noRecord struct {
	wdMint
	id uint64
}

func (m noRecord) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	if id == m.id {
		return contracts.MintRecord{}, errors.New("unreadable")
	}
	return m.wdMint.MintRecord(ctx, id)
}

// An id that the walk of the mints no longer reaches keeps the age I1 knows it by.
func TestFalseMintOutOfTheMintsWalkIsStillFound(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.falseMint(t, 107) // in another page than the unreadable id
	e := c.Envs[0]
	e.L.Ten.Mint = noRecord{e.L.Ten.Mint, 1} // the walk stops before the id
	for range 3 {
		cycleOnce(t, e)
		c.jump(t, 20*time.Second)
		c.finalize()
	}
	cycleOnce(t, e)
	got := checksOf(t, e)
	if !slices.Contains(got, "i1") || !slices.Contains(got, "mint-beyond-deposits") || c.pauseKind() == 0 {
		t.Fatalf("%v %v", got, e.L.Alarms)
	}
}
