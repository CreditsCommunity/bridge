package relayer_test

import (
	"context"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
	"github.com/ethereum/go-ethereum/common"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// A Decision that raises risk, recorded and refused, is not signed after a restart while the watchdog fails: nothing
// that signs stored records again says that it lowers risk.
func TestRefusedDecisionAfterRestart(t *testing.T) {
	t.Parallel()
	for name, fails := range map[string]bool{"the watchdog fails": true, "it passes": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLaneOf(t, 1, nil)
			const reserve = 12
			f, err := cert.NewDecision(cert.DecisionValues{ProposalID: 7, Kind: reserve, Seq: 1, ExecutedAt: 1,
				Targets: []cert.Target{cert.TargetBonds}}, "k", "v")
			must(t, err)
			must(t, l.x.st.RecordFact(store.CertRecord{Type: f.Type, Key: f.Key(), Hash: f.StructHash(l.g.W.Bridge()),
				Seq: 1, Targets: 1 << cert.TargetBonds, Fields: f.FieldsText(), Payload: f.Payload,
				AtMs: l.g.W.Clock.Now().UnixMilli()}))
			l.bad.Store(fails)
			l.x.restart(t)
			_ = l.x.r.Recover(ctx)
			for range 3 {
				l.guard(t)
				l.slow(t)
				l.g.jump(t, 31*time.Second)
			}
			rec, ok, err := l.x.st.Cert(f.Type, f.Key())
			must(t, err)
			if signed := ok && rec.Sig != ([65]byte{}); signed == fails {
				t.Fatal("signed", signed, l.x.r.Alarms())
			}
		})
	}
}

// What a restart left unsigned is signed while a run of the guard is under way: the depth and the health are of
// requeue's own reading.
func TestRequeueDuringAGuardRun(t *testing.T) {
	t.Parallel()
	l := newLane(t, nil)
	d := l.g.W.Deposit(user(1), 100_000_000, 0)
	l.g.jump(t, 30*time.Second)
	l.guard(t)
	var once atomic.Bool
	l.x.r.OnSign(func() {
		if once.CompareAndSwap(false, true) {
			panic("crash")
		}
	})
	l.lane(t)
	l.x.restart(t)
	must(t, l.x.r.Recover(ctx)) // before the first run of the guard, as the program does it
	if l.has(t, cert.Mint, d) {
		t.Fatal("signed with no verdict")
	}
	l.guard(t)
	l.g.W.Advance(31 * time.Second)
	end := l.hangGuard(t)
	l.slow(t)
	if !l.has(t, cert.Mint, d) {
		t.Fatal("not queued and signed during the guard's run", l.x.r.Alarms())
	}
	end()
}

// The same as TestRecoverRepublishesMissingFiles in the order of the program: the restart checks before the first run
// of the guard; the files come back after it.
func TestRecoverBeforeTheGuardRepublishesLater(t *testing.T) {
	t.Parallel()
	g := three(t)
	id, d := claimed(t, g)
	x := g.Nodes[1]
	n := strconv.FormatUint(id, 10)
	gone := []string{"claims/" + n + ".json", "withdrawals/" + n + ".json", "certs/Mint/" + strconv.FormatUint(d, 10) + ".json", "certs/Burn/" + n + ".json"}
	before := files(t, x.tree())
	for _, p := range gone {
		must(t, os.Remove(filepath.Join(x.tree(), p)))
	}
	x.restart(t)
	must(t, x.r.Recover(ctx))
	for range 3 {
		must(t, x.r.GuardRun(ctx))
		must(t, x.r.SlowRun(ctx))
		g.jump(t, 31*time.Second)
	}
	after := files(t, x.tree())
	for _, p := range gone {
		if after[p] != before[p] {
			t.Errorf("%s: %q, was %q", p, after[p], before[p])
		}
	}
}

// `ctl resend` of certificates stored without a signature signs under the gate, and one refused does not end the
// others.
func TestResendSignsUnderTheGate(t *testing.T) {
	t.Parallel()
	l := newLane(t, nil)
	ids := []uint64{l.g.W.Deposit(user(1), 100_000_000, 0), l.g.W.Deposit(user(1), 100_000_000, 0)}
	l.g.jump(t, 30*time.Second)
	var keys []string
	for _, id := range ids {
		f := l.g.W.MintFact(id)
		keys = append(keys, f.Key())
		must(t, l.x.st.RecordFact(store.CertRecord{Type: f.Type, Key: f.Key(), Hash: f.StructHash(l.g.W.Bridge()),
			Seq: 1, Targets: 1 << cert.TargetMint, Fields: f.FieldsText(), Payload: f.Payload,
			AtMs: l.g.W.Clock.Now().UnixMilli()}))
	}
	l.x.restart(t)
	must(t, l.x.r.Recover(ctx))
	l.guard(t)
	var asked atomic.Int32
	l.x.r.OnSign(func() { asked.Add(1) })
	resend := func(age time.Duration) (n int, err error) {
		must(t, l.x.r.Locked(func() error {
			e := l.x.r.ControlEnv()
			l.g.W.Advance(age)
			n, err = e.Pipe.Resend(e.Bind(context.Background()), "mints", keys)
			return nil
		}))
		return n, err
	}
	// a verdict that has run out refuses each, and each is still tried
	if n, err := resend(61 * time.Second); n != 0 || err == nil || asked.Load() != 2 {
		t.Fatal("queued", n, "asked", asked.Load(), err)
	}
	l.guard(t)
	if n, err := resend(0); n != 2 || err != nil {
		t.Fatal("queued", n, err)
	}
	for _, id := range ids {
		if !l.has(t, cert.Mint, id) {
			t.Fatal("not signed", id)
		}
	}
}

// An operator's command signs while the guard publishes a newer verdict: nothing is revoked by it (M-3, I-1).
func TestOperatorSignsAcrossAGuardRun(t *testing.T) {
	t.Parallel()
	var f atomic.Pointer[func()]
	l := newLane(t, func(d *relayer.Deps) { d.Chain = hookChain{d.Chain, &f} })
	l.guard(t)
	// not under Locked, which the run of the guard would wait for: the publication is what matters
	func() {
		e := l.x.r.ControlEnv()
		h := func() {
			l.g.W.Advance(5 * time.Second)
			must(t, l.x.r.GuardRun(ctx))
		}
		f.Store(&h)
		if _, err := e.Signer.SignDigest([32]byte{1}); err != nil {
			t.Error("refused", err)
		}
	}()
	if !l.x.r.Verdict() {
		t.Fatal("a healthy verdict was revoked")
	}
}

// T12, the first wave: the lane has no step, nothing is signed by it, and no verdict passes.
func TestFirstWaveLaneSignsNothing(t *testing.T) {
	t.Parallel()
	g := firstWaveRig(t)
	x := g.Nodes[0]
	must(t, x.r.GuardRun(ctx))
	x.forget()
	before := signedRecords(t, x)
	must(t, x.r.LaneRun(ctx))
	if n := signedRecords(t, x) - before; n != 0 || len(x.steps()) != 0 || x.r.Verdict() {
		t.Fatal("signed", n, "steps", x.steps(), "verdict", x.r.Verdict())
	}
}

// T12, watch-only: no verdict is published, the lane runs no step and nothing is signed.
func TestWatchOnlyLaneSignsNothing(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Spares: 1}, 4)
	x := g.Nodes[3]
	g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	must(t, x.r.GuardRun(ctx))
	x.forget()
	must(t, x.r.LaneRun(ctx))
	if x.r.InForce() || x.r.Verdict() || signedRecords(t, x) != 0 || len(x.steps()) != 0 {
		t.Fatal("in force", x.r.InForce(), "signed", signedRecords(t, x), "steps", x.steps(), x.r.Alarms())
	}
}

// The head that the guard's own reading finds gone back ends the verdict before it, not the one of the run that read
// it (review of R2, I-2).
func TestTheGuardsOwnReadingDoesNotVoidItsRun(t *testing.T) {
	t.Parallel()
	var odd atomic.Int32
	l := newLane(t, func(d *relayer.Deps) { d.Chain = oddChain{d.Chain, &odd, nil} })
	l.guard(t)
	odd.Store(1) // a lower head
	l.guard(t)
	if !l.x.r.Verdict() {
		t.Fatal("no verdict from the run that saw the head go back", l.x.r.Alarms())
	}
}

// midStep runs hook between the simulation of a queue payment and its sending, as the guard does beside a step.
type midStep struct {
	evm.Submitter
	payer evm.QueuePayer
	hook  *atomic.Pointer[func()]
}

func (m midStep) SimulateQueued(ctx context.Context, call evm.QueueCall) (uint64, error) {
	paid, err := m.payer.SimulateQueued(ctx, call)
	if f := m.hook.Load(); f != nil && paid > 0 {
		(*f)()
	}
	return paid, err
}

func (m midStep) SubmitQueued(ctx context.Context, call evm.QueueCall) (common.Hash, error) {
	return m.payer.SubmitQueued(ctx, call)
}

// A verdict dropped in the middle of a step, although one that passes came after it, stops the step's payment; an
// ordinary newer verdict does not (spec 7.5).
func TestAPaymentAndAVerdictThatBrokeInMidStep(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Relayers: 3, Founders: 3, DailyCap: 2_000_000_000}, 3)
	to := common.Address{19: 7}
	g.W.Deposit(user(1), 10_000_000_000, 0)
	g.jump(t, 30*time.Second)
	g.run(t, 8)
	var ids []uint64
	for _, amount := range []units.CsUSDC{1_500_000_000, 600_000_000} {
		id, err := g.W.BurnForEvm(user(1), amount, to)
		must(t, err)
		ids = append(ids, id)
	}
	g.jump(t, 30*time.Second)
	g.run(t, 8)
	pay(t, g, ids[0])
	pay(t, g, ids[1]) // over the day's cap: queued
	queued := ids[1]
	if g.W.Paid(queued) {
		t.Fatal("not queued")
	}
	g.jump(t, 25*time.Hour)
	x := g.Nodes[0]
	var odd atomic.Int32
	var hook atomic.Pointer[func()]
	x.change = func(d *relayer.Deps) {
		d.Chain = oddChain{d.Chain, &odd, nil}
		d.Submitter = midStep{d.Submitter, d.Submitter.(evm.QueuePayer), &hook}
		d.Cfg.Polygon.QueuePayments, d.Cfg.Polygon.QueueMinUSDC, d.Cfg.Polygon.MinSubmitterPOL = true, "0.1", "2"
	}
	x.restart(t)
	must(t, x.r.Recover(ctx))
	var reached int
	rounds := func(f func()) {
		hook.Store(&f)
		for range 10 {
			if g.W.Paid(queued) {
				return
			}
			must(t, x.r.GuardRun(ctx))
			must(t, x.r.LaneRun(ctx))
			must(t, x.r.SlowRun(ctx))
			x.r.Settle()
			g.jump(t, 31*time.Second)
		}
	}
	rounds(func() {
		reached++
		odd.Store(1) // the head went back: the verdict is dropped, and one that passes follows
		must(t, x.r.GuardRun(ctx))
		odd.Store(0)
		must(t, x.r.GuardRun(ctx))
		if !x.r.Verdict() || !x.r.InForceSafe() {
			t.Error("no verdict that passed after the drop", x.r.Alarms())
		}
	})
	if reached == 0 {
		t.Fatal("no payment was about to be sent", x.r.Alarms())
	}
	if g.W.Paid(queued) {
		t.Fatal("sent after a verdict was dropped in mid-step")
	}
	reached = 0
	g.jump(t, time.Hour) // the wait of the entry
	rounds(func() {
		reached++
		must(t, x.r.GuardRun(ctx))
	})
	if reached == 0 || !g.W.Paid(queued) {
		t.Fatal("not sent under an ordinary newer verdict", reached, x.r.Alarms())
	}
}
