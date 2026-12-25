package relayer_test

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

// holder is a relayer whose user holds csUSDC, with a burn of it and a deposit waiting.
func (l laneRig) burnAndDeposit(t *testing.T) (burn, deposit uint64) {
	t.Helper()
	l.funded(t)
	burn, err := l.g.W.BurnForEvm(user(1), 10_000_000, common.HexToAddress("0x00000000000000000000000000000000000000a1"))
	must(t, err)
	deposit = l.g.W.Deposit(user(1), 100_000_000, 0)
	l.g.jump(t, 30*time.Second)
	l.archived(t)
	return burn, deposit
}

func (l laneRig) has(t *testing.T, ty cert.Type, id uint64) bool {
	t.Helper()
	rec, ok, err := l.x.st.Cert(ty, strconv.FormatUint(id, 10))
	must(t, err)
	return ok && rec.Sig != ([65]byte{})
}

// said logs what the lane's relayer said of its steps, when the test failed.
func (l laneRig) said(t *testing.T) {
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		for _, line := range strings.Split(l.x.logs.String(), "\n") {
			if strings.Contains(line, "urn") || strings.Contains(line, "Archive") || strings.Contains(line, "not signed") {
				t.Log(line)
			}
		}
	})
}

// archived has the archive take up what was just burned, under a verdict whose head is above it, and lets it get deep.
func (l laneRig) archived(t *testing.T) {
	t.Helper()
	l.guard(t)
	l.slow(t)
	l.g.jump(t, 30*time.Second)
	l.guard(t)
	l.slow(t)
}

// hangGuard starts a run of the guard whose watchdog does not return; end lets the guard give it up.
func (l laneRig) hangGuard(t *testing.T) (end func()) {
	t.Helper()
	l.hang.Store(true)
	done := make(chan error, 1)
	go func() { done <- l.x.r.GuardRun(ctx) }()
	<-l.s.entered
	giveUp := l.waiting()
	return func() {
		giveUp()
		must(t, <-done)
	}
}

// T1: a deposit and a burn go through while a run of the watchdog that lasts 20 s is under way.
func TestTheLaneGoesOnDuringAGuardRun(t *testing.T) {
	t.Parallel()
	l := newLaneOf(t, 3, nil)
	l.said(t)
	burn, deposit := l.burnAndDeposit(t)
	l.guard(t)
	end := l.hangGuard(t)
	l.g.W.Advance(20 * time.Second)
	l.lane(t)
	if !l.has(t, cert.Mint, deposit) || !l.has(t, cert.Burn, burn) {
		t.Fatal("waited for the guard", l.x.r.Alarms())
	}
	end()
}

// T3: a getter of the watchdog fails: the verdict is not complete, and of the two only the Burn is signed.
func TestIncompleteWatchdogLetsOnlyTheBurnThrough(t *testing.T) {
	t.Parallel()
	l := newLaneOf(t, 3, nil)
	l.said(t)
	burn, deposit := l.burnAndDeposit(t)
	l.broken.Store(true)
	l.guard(t)
	before := signedRecords(t, l.x)
	l.lane(t)
	if !l.has(t, cert.Burn, burn) || l.has(t, cert.Mint, deposit) || signedRecords(t, l.x) != before+1 {
		t.Fatal("signed", signedRecords(t, l.x)-before, l.x.r.Alarms())
	}
}

// T5: runs of the guard of 70 s: each verdict is too old when it arrives, nothing is signed, and the third in a row
// raises verdict-late; a quick one starts the signing again.
func TestLateVerdictsSignNothingAndRaiseAnAlarm(t *testing.T) {
	t.Parallel()
	l := newLane(t, nil)
	l.deposits(t, 1)
	before := signedRecords(t, l.x)
	long := func() { l.g.W.Advance(70 * time.Second) }
	l.slowly.Store(&long)
	for n := 1; n <= 3; n++ {
		l.guard(t)
		l.lane(t)
		if signedRecords(t, l.x) != before {
			t.Fatal("signed under a verdict older than 60 s")
		}
		if got := l.x.alarm(relayer.AlarmVerdictLate); got != (n == 3) {
			t.Fatal("alarm after", n, got, l.x.r.Alarms())
		}
	}
	l.slowly.Store(nil)
	l.g.jump(t, time.Second)
	l.guard(t)
	l.lane(t)
	if signedRecords(t, l.x) != before+1 {
		t.Fatal("not started again", l.x.r.Alarms())
	}
}

// T6, T9: a guard that cannot read revokes; a lane that cannot read signs nothing in that run.
func TestAFailedReadingSignsNothing(t *testing.T) {
	t.Parallel()
	for _, who := range []string{"guard", "lane"} {
		t.Run(who, func(t *testing.T) {
			t.Parallel()
			var odd atomic.Int32
			l := newLane(t, func(d *relayer.Deps) { d.Chain = oddChain{d.Chain, &odd, nil} })
			l.deposits(t, 1)
			l.guard(t)
			before := signedRecords(t, l.x)
			odd.Store(3)
			if who == "guard" {
				l.guard(t)
				odd.Store(0)
				if l.x.r.Verdict() {
					t.Fatal("the verdict stands")
				}
			}
			l.lane(t)
			if n := signedRecords(t, l.x); n != before {
				t.Fatal("signed", n-before)
			}
			odd.Store(0)
			l.guard(t)
			l.lane(t)
			if signedRecords(t, l.x) != before+1 {
				t.Fatal("not started again", l.x.r.Alarms())
			}
		})
	}
}

// T8: the node stops: after 60 s nothing is signed, whatever the guard reads.
func TestAStoppedNodeSignsNothing(t *testing.T) {
	t.Parallel()
	var odd atomic.Int32
	var at atomic.Pointer[credits.SyncInfo]
	l := newLane(t, func(d *relayer.Deps) { d.Chain = oddChain{d.Chain, &odd, &at} })
	l.deposits(t, 1)
	odd.Store(4)
	l.guard(t)
	l.g.W.Advance(61 * time.Second)
	before := signedRecords(t, l.x)
	l.guard(t)
	l.lane(t)
	if n := signedRecords(t, l.x); n != before {
		t.Fatal("signed with a stopped node", n-before)
	}
}

// wall is a clock whose wall time can be set, with a monotonic reading that cannot.
type wall struct {
	clock.Clock
	set   *atomic.Int64
	start time.Time
}

func (w wall) Now() time.Time      { return w.Clock.Now().Add(time.Duration(w.set.Load())) }
func (w wall) Mono() time.Duration { return w.Clock.Now().Sub(w.start) }

// T10: the age of a verdict is measured by the monotonic clock: setting the wall clock back does not keep it young.
func TestClockSetBackDoesNotKeepAVerdictYoung(t *testing.T) {
	t.Parallel()
	var set atomic.Int64
	l := newLane(t, func(d *relayer.Deps) { d.Clock = wall{d.Clock, &set, d.Clock.Now()} })
	l.deposits(t, 1)
	l.guard(t)
	before := signedRecords(t, l.x)
	l.g.W.Advance(61 * time.Second)
	set.Store(int64(-30 * time.Second)) // by the wall clock the verdict is 31 s old
	l.lane(t)
	if n := signedRecords(t, l.x); n != before {
		t.Fatal("signed under an old verdict", n-before)
	}
}

// T11: after a restart nothing is signed before the guard's first run has finished and the restart checks have passed.
func TestNothingIsSignedBeforeTheGuardAndTheRestartChecks(t *testing.T) {
	t.Parallel()
	l := newLane(t, nil)
	l.deposits(t, 1)
	l.x.restart(t)
	before := signedRecords(t, l.x)
	l.lane(t)
	if signedRecords(t, l.x) != before || l.x.r.Verdict() {
		t.Fatal("signed or vouched before the guard")
	}
	l.guard(t)
	l.lane(t)
	if signedRecords(t, l.x) != before {
		t.Fatal("signed before the restart checks")
	}
	l.slow(t)
	l.lane(t)
	if signedRecords(t, l.x) != before+1 {
		t.Fatal("nothing after them", l.x.r.Alarms())
	}
}

// T12: a closed relayer runs no lane and holds no verdict.
func TestAClosedRelayerHasNoVerdict(t *testing.T) {
	t.Parallel()
	l := newLane(t, nil)
	l.deposits(t, 1)
	l.guard(t)
	before := signedRecords(t, l.x)
	entered, release := pauseAt(l.x.r, 1)
	done := make(chan error, 1)
	go func() { done <- l.x.r.LaneRun(ctx) }()
	<-entered
	closed := make(chan struct{})
	go func() { defer close(closed); l.x.r.Close() }()
	for n := 0; l.x.r.Verdict(); n++ {
		if n == 5000 {
			close(release)
			t.Fatal("the verdict stands at Close")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	<-done
	<-closed
	if n := signedRecords(t, l.x); n != before {
		t.Fatal("signed by a closing relayer", n-before)
	}
	if err := l.x.r.LaneRun(ctx); err == nil {
		t.Fatal("a lane ran after Close")
	}
}

// T13: an operator's command waits for the step each loop is running, and signs through the gate.
func TestOperatorCommandWaitsAndSignsThroughTheGate(t *testing.T) {
	t.Parallel()
	l := newLane(t, nil)
	l.deposits(t, 1)
	sign := func() (err error) {
		must(t, l.x.r.Locked(func() error {
			_, err = l.x.r.ControlEnv().Signer.SignDigest([32]byte{1})
			return nil
		}))
		return err
	}
	if sign() == nil {
		t.Fatal("signed before any verdict")
	}
	l.guard(t)
	entered, release := pauseAt(l.x.r, 1)
	done, locked := make(chan error, 1), make(chan struct{})
	go func() { done <- l.x.r.LaneRun(ctx) }()
	<-entered
	go func() {
		defer close(locked)
		_ = l.x.r.Locked(func() error { return nil })
	}()
	select {
	case <-locked:
		t.Fatal("ran beside a step of the lane")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	<-locked
	must(t, <-done)
	l.x.r.OnSign(nil)
	if err := sign(); err != nil {
		t.Fatal(err)
	}
	l.g.jump(t, 61*time.Second)
	if sign() == nil {
		t.Fatal("signed under an old verdict")
	}
}

// T14: a crash between the record and its signature: the next run signs that hash.
func TestCrashBetweenRecordAndSignature(t *testing.T) {
	t.Parallel()
	l := newLane(t, nil)
	deposit := l.g.W.Deposit(user(1), 100_000_000, 0)
	l.g.jump(t, 30*time.Second)
	l.guard(t)
	var once atomic.Bool
	l.x.r.OnSign(func() {
		if once.CompareAndSwap(false, true) {
			panic("crash")
		}
	})
	l.lane(t)
	rec, ok, err := l.x.st.Cert(cert.Mint, strconv.FormatUint(deposit, 10))
	must(t, err)
	if !ok || rec.Sig != ([65]byte{}) {
		t.Fatal("no record without its signature", ok)
	}
	l.x.restart(t)
	must(t, l.x.r.Recover(ctx))
	l.guard(t)
	l.slow(t)
	l.lane(t)
	after, _, err := l.x.st.Cert(cert.Mint, strconv.FormatUint(deposit, 10))
	must(t, err)
	if after.Hash != rec.Hash || after.Sig == ([65]byte{}) {
		t.Fatal("another hash, or none signed", after.Hash != rec.Hash)
	}
}

// The same without a restart: a signature the gate refused leaves the record, and a later run signs that hash.
func TestARefusedSignatureIsMadeByALaterRun(t *testing.T) {
	t.Parallel()
	l := newLane(t, nil)
	deposit := l.g.W.Deposit(user(1), 100_000_000, 0)
	l.g.jump(t, 30*time.Second)
	l.guard(t)
	var once atomic.Bool
	l.x.r.OnSign(func() {
		if once.CompareAndSwap(false, true) {
			l.g.W.Advance(61 * time.Second) // the verdict runs out between the record and its signature
		}
	})
	l.lane(t)
	rec, ok, err := l.x.st.Cert(cert.Mint, strconv.FormatUint(deposit, 10))
	must(t, err)
	if !ok || rec.Sig != ([65]byte{}) {
		t.Fatal("no record without its signature", ok)
	}
	l.guard(t)
	l.lane(t)
	after, _, err := l.x.st.Cert(cert.Mint, strconv.FormatUint(deposit, 10))
	must(t, err)
	if after.Hash != rec.Hash || after.Sig == ([65]byte{}) {
		t.Fatal("another hash, or none signed", after.Hash != rec.Hash)
	}
}

// hungPause does not send the pause until the test ends.
type hungPause struct {
	contracts.Token
	s *stuck
}

func (h hungPause) PauseCall(ctx context.Context, reason string) error {
	h.s.block()
	return h.Token.PauseCall(ctx, reason)
}

// The verdict goes at the first failure, not when the run of the watchdog ends.
func TestTheFirstFailureDropsTheVerdict(t *testing.T) {
	t.Parallel()
	s := newStuck(t)
	l := newLane(t, func(d *relayer.Deps) {
		d.GuardTen = d.Ten
		d.GuardTen.Token = hungPause{d.Ten.Token, s}
	})
	l.deposits(t, 1)
	l.guard(t)
	l.bad.Store(true)
	done := make(chan error, 1)
	go func() { done <- l.x.r.GuardRun(ctx) }()
	<-s.entered
	giveUp := l.waiting()
	before := signedRecords(t, l.x)
	l.lane(t)
	if n := signedRecords(t, l.x); n != before {
		t.Fatal("signed after the watchdog found a failure", n-before)
	}
	giveUp()
	must(t, <-done)
}

// A lane whose reading is above the verdict's head signs no Credits fact above that head.
func TestTheLaneVouchesForNothingAboveTheVerdictsHead(t *testing.T) {
	t.Parallel()
	l := newLaneOf(t, 3, nil)
	l.said(t)
	l.funded(t)
	l.guard(t)
	burn, err := l.g.W.BurnForEvm(user(1), 10_000_000, common.HexToAddress("0x00000000000000000000000000000000000000a1"))
	must(t, err)
	// long enough for the burn to be deep under a newer head, short enough for the verdict
	for range 2 {
		l.g.jump(t, 20*time.Second)
		l.slow(t)
		l.lane(t)
	}
	if l.has(t, cert.Burn, burn) {
		t.Fatal("signed a burn above the verdict's head")
	}
	l.archived(t)
	l.guard(t)
	l.lane(t)
	if !l.has(t, cert.Burn, burn) {
		t.Fatal("not signed under the next verdict", l.x.r.Alarms())
	}
}

// noRecord is Registry without the record of anybody once gone is set.
type noRecord struct {
	contracts.Registry
	gone *atomic.Bool
}

func (n noRecord) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	if n.gone.Load() {
		return nil, nil
	}
	return n.Registry.Relayers(ctx)
}

// T12: a relayer that is no member any more holds no verdict, and its lane signs nothing.
func TestARelayerThatLosesItsRecordHasNoVerdict(t *testing.T) {
	t.Parallel()
	var gone atomic.Bool
	l := newLane(t, func(d *relayer.Deps) {
		d.Ten.Registry = noRecord{d.Ten.Registry, &gone}
		d.GuardTen = d.Ten
	})
	l.deposits(t, 1)
	l.guard(t)
	gone.Store(true)
	before := signedRecords(t, l.x)
	l.guard(t)
	if l.x.r.Verdict() {
		t.Fatal("the verdict stands")
	}
	l.lane(t)
	if n := signedRecords(t, l.x); n != before {
		t.Fatal("signed", n-before)
	}
}

// As T4b, for the queue payment and the migration claim: with the guard itself stuck nothing revokes, and after 60 s
// no verdict is in force for them either. (Each step sends nothing then: loops, TestQueuePaymentAsksTheVerdictInForce
// and TestMigrationClaimAsksTheVerdictInForce.)
func TestNoVerdictInForceForASendAfterSixtySeconds(t *testing.T) {
	t.Parallel()
	l := newLane(t, nil)
	l.guard(t)
	end := l.hangGuard(t)
	if !l.x.r.InForce() {
		t.Fatal("no verdict in force during a run of the guard")
	}
	l.g.W.Advance(61 * time.Second)
	if l.x.r.InForce() {
		t.Fatal("still in force after 60 s")
	}
	end()
}
