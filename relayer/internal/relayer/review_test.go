package relayer_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

// A: claim refused by a failing watchdog, then a restart: is it signed under the failed verdict?
func TestReviewRefusedClaimAfterRestart(t *testing.T) {
	t.Parallel()
	l := newLaneOf(t, 3, nil)
	l.funded(t)
	id, err := l.g.W.BurnForEvm(user(1), 10_000_000, common.Address{19: 7})
	must(t, err)
	var fired atomic.Bool
	l.x.r.OnSign(func() {
		if _, ok, _ := l.x.st.SignedWithdrawal(id); ok && fired.CompareAndSwap(false, true) {
			l.bad.Store(true)
			if err := l.x.r.GuardRun(ctx); err != nil {
				t.Error(err)
			}
		}
	})
	for range 25 {
		l.guard(t)
		l.slow(t)
		l.lane(t)
		for _, x := range l.g.Nodes[1:] {
			x.cycle(t)
		}
		if fired.Load() {
			break
		}
		l.g.W.Advance(61 * time.Second)
	}
	if !fired.Load() {
		t.Fatal("never at the claim", l.x.r.Alarms())
	}
	if _, ok, _ := l.x.pub.GetClaim(id); ok {
		t.Fatal("setup: signed at once")
	}
	l.x.restart(t)
	_ = l.x.r.Recover(ctx)
	for n := range 4 {
		l.guard(t)
		t.Log(n, "verdict ok:", l.x.r.Verdict(), l.x.r.Alarms())
		l.slow(t)
		if _, ok, _ := l.x.pub.GetClaim(id); ok {
			t.Fatal("CLAIM SIGNED while the watchdog fails; Verdict() =", l.x.r.Verdict())
		}
		l.g.jump(t, 31*time.Second)
	}
}

type hookChain struct {
	credits.Chain
	f *atomic.Pointer[func()]
}

func (c hookChain) Sync(ctx context.Context) (credits.SyncInfo, error) {
	s, err := c.Chain.Sync(ctx)
	if f := c.f.Swap(nil); f != nil {
		(*f)()
	}
	return s, err
}

// B: the guard publishes a newer verdict while the lane reads the head.
func TestReviewFalseRevocation(t *testing.T) {
	t.Parallel()
	var f atomic.Pointer[func()]
	l := newLane(t, func(d *relayer.Deps) { d.Chain = hookChain{d.Chain, &f} })
	l.deposits(t, 1)
	l.guard(t)
	before := signedRecords(t, l.x)
	h := func() {
		l.g.W.Advance(5 * time.Second)
		if err := l.x.r.GuardRun(ctx); err != nil {
			t.Error(err)
		}
		if !l.x.r.Verdict() {
			t.Error("setup: no verdict")
		}
	}
	f.Store(&h)
	l.lane(t)
	if !l.x.r.Verdict() {
		for _, s := range strings.Split(l.x.logs.String(), "\n") {
			if strings.Contains(s, "revoked") {
				t.Log(s)
			}
		}
		t.Fatal("a healthy new verdict was revoked; signed", signedRecords(t, l.x)-before)
	}
}

type hookPause struct {
	contracts.Token
	f *atomic.Pointer[func()]
}

func (h hookPause) Pause(ctx context.Context) (contracts.PauseState, error) {
	if f := h.f.Swap(nil); f != nil {
		(*f)()
	}
	return h.Token.Pause(ctx)
}

// C: the lane sees a replaced block while the guard's Refresh is under way, after its reading of the head.
func TestReviewRevocationDuringRefresh(t *testing.T) {
	t.Parallel()
	var odd atomic.Int32
	var f atomic.Pointer[func()]
	l := newLane(t, func(d *relayer.Deps) {
		d.Chain = oddChain{d.Chain, &odd, nil}
		d.GuardTen = d.Ten
		d.GuardTen.Token = hookPause{d.Ten.Token, &f}
	})
	l.deposits(t, 1)
	l.guard(t)
	h := func() {
		odd.Store(2)
		if err := l.x.r.LaneRun(ctx); err != nil {
			t.Error(err)
		}
		odd.Store(0)
		if l.x.r.Verdict() {
			t.Error("setup: not revoked")
		}
	}
	var before int
	var once atomic.Bool
	l.x.setOnStep(func(name string) {
		if name == "MigrationClaims" && once.CompareAndSwap(false, true) {
			f.Store(&h)
			if err := l.x.r.GuardRun(ctx); err != nil {
				t.Error(err)
			}
			t.Log("verdict published by the run the revocation fell in:", l.x.r.Verdict())
			before = signedRecords(t, l.x)
		}
	})
	l.slow(t)
	if n := signedRecords(t, l.x) - before; n != 0 || l.x.r.Verdict() {
		t.Fatal("after the revocation: signed", n, "verdict", l.x.r.Verdict())
	}
}

// D: the health of the verdict in force while the next guard run is under way.
func TestReviewInForceDuringGuardRun(t *testing.T) {
	t.Parallel()
	l := newLane(t, nil)
	l.guard(t)
	if !l.x.r.InForceSafe() {
		t.Fatal("setup")
	}
	end := l.hangGuard(t)
	inForce, safe := l.x.r.InForce(), l.x.r.InForceSafe()
	end()
	if !inForce || !safe {
		t.Fatal("during a guard run: in force", inForce, "mayRelease's health", safe)
	}
}

// E: a verdict newer than the step's at each first signature: the turnover is shorter than the step's reading.
func TestReviewTurnover(t *testing.T) {
	t.Parallel()
	l := newLane(t, nil)
	l.deposits(t, 1)
	l.guard(t)
	before := signedRecords(t, l.x)
	l.x.r.OnSign(func() {
		if err := l.x.r.GuardRun(ctx); err != nil {
			t.Error(err)
		}
	})
	for range 20 {
		l.lane(t)
		if !l.x.r.Verdict() {
			t.Fatal("setup")
		}
		l.g.W.Advance(time.Second)
	}
	if signedRecords(t, l.x) == before {
		t.Fatal("20 lane runs, every verdict passed, nothing signed")
	}
}
