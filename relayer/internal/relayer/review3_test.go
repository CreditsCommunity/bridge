package relayer_test

import (
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// F: a loop sees a replaced block while no verdict stands and a run of the guard has read its head: that run is void.
func TestReviewBlocksGoneWithNoVerdictStanding(t *testing.T) {
	t.Parallel()
	var odd atomic.Int32
	var f atomic.Pointer[func()]
	l := newLane(t, func(d *relayer.Deps) {
		d.Chain = oddChain{d.Chain, &odd, nil}
		d.GuardTen = d.Ten
		d.GuardTen.Token = hookPause{d.Ten.Token, &f}
	})
	l.guard(t)
	first, err := l.x.st.UncertainSeq()
	must(t, err)
	l.x.r.RevokeUnfinished()
	var stored int64
	h := func() { // the guard has read its head
		odd.Store(2)
		l.lane(t)
		odd.Store(0)
		stored, err = l.x.st.UncertainSeq()
		must(t, err)
	}
	f.Store(&h)
	l.guard(t)
	if stored <= first {
		t.Fatal("setup: the lane saw no replaced block", first, stored)
	}
	published := l.x.r.Verdict()
	l.lane(t)
	t.Log("uncertain before", first, "then", stored, "published", published, "after the lane's next reading", l.x.r.Verdict())
	if published {
		t.Fatal("a run whose head was read before the block was replaced left a verdict")
	}
}

// largeClaim has a burn above the delay threshold reach the first relayer's claim, and calls at there, once, after the
// record is written and before the gate is asked.
func largeClaim(t *testing.T, at func(l laneRig)) (l laneRig, id uint64) {
	t.Helper()
	l = newLaneOf(t, 3, nil)
	d := l.g.W.Deposit(user(1), 5_000_000_000, 0)
	l.g.jump(t, 30*time.Second)
	l.g.run(t, 8)
	if !l.g.W.Minted(d) {
		t.Fatal("setup: not minted", l.x.r.Alarms())
	}
	id, err := l.g.W.BurnForEvm(user(1), units.CsUSDC(1_500_000_000), common.Address{19: 7})
	must(t, err)
	var fired atomic.Bool
	l.x.r.OnSign(func() {
		if _, ok, _ := l.x.st.SignedWithdrawal(id); ok && fired.CompareAndSwap(false, true) {
			at(l)
		}
	})
	for range 25 {
		l.guard(t)
		l.slow(t)
		l.lane(t)
		if fired.Load() {
			return l, id
		}
		for _, x := range l.g.Nodes[1:] {
			x.cycle(t)
		}
		l.g.W.Advance(61 * time.Second)
	}
	t.Fatal("setup: never at the claim", l.x.r.Alarms())
	return l, id
}

func (l laneRig) hasClaim(t *testing.T, id uint64) bool {
	t.Helper()
	_, ok, err := l.x.pub.GetClaim(id)
	must(t, err)
	return ok
}

// A: a claim above the threshold, recorded and refused, during a single pause of Token after a restart.
func TestReviewLargeClaimAfterRestartInASinglePause(t *testing.T) {
	t.Parallel()
	l, id := largeClaim(t, func(l laneRig) { l.x.r.RevokeUnfinished() })
	if l.hasClaim(t, id) {
		t.Fatal("setup: signed at once")
	}
	must(t, l.g.W.Token(1).PauseCall(ctx, "test"))
	l.x.restart(t)
	_ = l.x.r.Recover(ctx)
	for range 3 {
		l.guard(t)
		l.slow(t)
		if k := l.g.W.PauseState().Kind; k != 1 {
			t.Fatal("setup: pause", k)
		}
		if l.hasClaim(t, id) {
			t.Fatal("a claim of 1,000 USDC or more signed during a single pause; verdict", l.x.r.Verdict())
		}
		l.g.jump(t, 31*time.Second)
	}
}

// B: Token is paused once after the step began, and the verdict in force says so.
func TestReviewLargeClaimAndANewerVerdictWithASinglePause(t *testing.T) {
	t.Parallel()
	l, id := largeClaim(t, func(l laneRig) {
		must(t, l.g.W.Token(1).PauseCall(ctx, "test"))
		// the call has its outcome some blocks later: a verdict made before that does not know of the pause
		l.g.W.AdvanceCreditsBlocks(10)
		must(t, l.x.r.GuardRun(ctx))
		if k := l.g.W.PauseState().Kind; k != 1 || !l.x.r.Verdict() || !l.x.r.PausedOnce() {
			t.Error("setup: pause", k, "verdict", l.x.r.Verdict())
		}
	})
	if l.hasClaim(t, id) {
		t.Fatal("signed, although the verdict in force shows a single pause")
	}
}

// C: a certificate recorded and refused whose block was replaced: its fact is in no contract. It is not signed once the
// uncertain block is proofDepth behind.
func TestReviewRefusedCertificateOfAReplacedBlock(t *testing.T) {
	t.Parallel()
	l := newLane(t, nil)
	l.guard(t)
	s, err := l.g.W.Chain().Sync(ctx)
	must(t, err)
	fact, err := cert.NewBurn(50, 0, user(1), common.Address{19: 7}, 10_000_000, [32]byte{}, common.Address{})
	must(t, err)
	must(t, l.x.st.RecordFact(store.CertRecord{Type: fact.Type, Key: fact.Key(), Hash: fact.StructHash(l.g.W.Bridge()),
		Seq: s.LastBlock - 12, Targets: 1 << cert.TargetCustody, Fields: fact.FieldsText(), Payload: fact.Payload,
		AtMs: l.g.W.Clock.Now().UnixMilli()}))
	must(t, l.x.st.SetUncertainSeq(s.LastBlock-12)) // what the watch notes when that block has another hash
	l.x.restart(t)
	_ = l.x.r.Recover(ctx)
	l.g.jump(t, 10*time.Minute)
	l.guard(t)
	must(t, l.x.r.Locked(func() error {
		e := l.x.r.ControlEnv()
		n, err := e.Pipe.Resend(e.Bind(ctx), "burns", []string{fact.Key()})
		if n != 0 || err != nil || l.has(t, cert.Burn, 50) {
			t.Error("resend", n, err)
		}
		return nil
	}))
	for n := range 8 {
		l.guard(t)
		l.slow(t)
		if l.has(t, cert.Burn, 50) {
			now, _ := l.g.W.Chain().Sync(ctx)
			t.Fatal("signed in round", n, "at", now.LastBlock-s.LastBlock, "blocks after; Token has no burn 50")
		}
		l.g.jump(t, 50*time.Second)
	}
}

// A certificate recorded without a signature whose block became uncertain is left to its step, which reads the fact
// again: the step signs it when the fact is there; Restore, requeue and resend alone never do.
func TestAStepSignsAnUncertainRecordAgain(t *testing.T) {
	t.Parallel()
	l := newLaneOf(t, 3, nil)
	l.funded(t)
	id, err := l.g.W.BurnForEvm(user(1), 10_000_000, common.Address{19: 7})
	must(t, err)
	key := strconv.FormatUint(id, 10)
	l.g.jump(t, 30*time.Second)
	other := l.g.Nodes[1]
	var rec store.CertRecord
	for range 8 {
		var ok bool
		other.cycle(t)
		rec, ok, err = other.st.Cert(cert.Burn, key)
		must(t, err)
		if ok {
			break
		}
		l.g.W.Advance(61 * time.Second)
	}
	if rec.Key != key || rec.Seq <= 0 {
		t.Fatal("setup: no record", other.r.Alarms())
	}
	rec.Sig = [65]byte{}
	must(t, l.x.st.RecordFact(rec))
	must(t, l.x.st.SetUncertainSeq(rec.Seq))
	l.x.restart(t)
	must(t, l.x.r.Recover(ctx))
	l.g.jump(t, 10*time.Minute)
	l.guard(t)
	must(t, l.x.r.Recover(ctx))
	if l.has(t, cert.Burn, id) {
		t.Fatal("signed by the restart")
	}
	for range 6 {
		l.guard(t)
		l.slow(t)
		l.lane(t)
		if l.has(t, cert.Burn, id) {
			return
		}
		l.g.jump(t, 31*time.Second)
	}
	t.Fatal("the step does not sign it", l.x.r.Alarms())
}
