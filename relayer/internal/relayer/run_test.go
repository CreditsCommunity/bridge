// The three loops run together, as the program runs them, over reads that take time (review of R2, M-4).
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
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

type slowChain struct{ credits.Chain }

func (c slowChain) Sync(ctx context.Context) (credits.SyncInfo, error) {
	time.Sleep(3 * time.Millisecond)
	return c.Chain.Sync(ctx)
}

func (c slowChain) Blocks(ctx context.Context, from int64, n int) ([]credits.Block, error) {
	time.Sleep(5 * time.Millisecond)
	return c.Chain.Blocks(ctx, from, n)
}

type slowPause struct{ contracts.Token }

func (s slowPause) Pause(ctx context.Context) (contracts.PauseState, error) {
	time.Sleep(10 * time.Millisecond)
	return s.Token.Pause(ctx)
}

// running is a world of three relayers whose first runs its three loops by itself, while the others run cycles; the
// time of the world moves on beside them.
type together struct {
	g    *rig
	x    *node
	bad  *atomic.Bool
	stop func()
}

// loopsOf runs prepare with all three relayers in cycles, and then starts the loops of the first.
func loopsOf(t *testing.T, prepare func(g *rig)) *together {
	t.Helper()
	l := &together{g: newRig(t, sim.Options{Relayers: 3, Founders: 3, DailyCap: 2_000_000_000}, 3), bad: &atomic.Bool{}}
	l.x = l.g.Nodes[0]
	if prepare != nil {
		prepare(l.g)
	}
	interval := testConfig(l.g.W).Relayer.CycleInterval.Duration
	l.x.change = func(d *relayer.Deps) {
		d.Chain = slowChain{d.Chain}
		d.GuardTen = d.Ten
		d.GuardTen.Token = slowPause{d.Ten.Token}
		d.Ten.Exchange = switched{Exchange: d.Ten.Exchange, bad: l.bad, slow: slowly(40 * time.Millisecond)}
		d.GuardTen.Exchange = d.Ten.Exchange
		d.Cfg.Polygon.QueuePayments, d.Cfg.Polygon.QueueMinUSDC, d.Cfg.Polygon.MinSubmitterPOL = true, "0.1", "2"
		// the pauses of the loops are short; the limits of the steps are real
		d.After = func(x time.Duration) <-chan time.Time {
			if x <= interval {
				x = 20 * time.Millisecond
			}
			return time.After(x)
		}
	}
	l.x.restart(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- l.x.r.Run(ctx) }()
	l.stop = func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Minute):
			t.Error("the loops do not stop")
		}
		l.stop = func() {}
	}
	t.Cleanup(func() { l.stop() })
	return l
}

func slowly(d time.Duration) *atomic.Pointer[func()] {
	var p atomic.Pointer[func()]
	f := func() { time.Sleep(d) }
	p.Store(&f)
	return &p
}

// until moves the time on, with cycles of the other relayers, until done says so.
func (l *together) until(t *testing.T, what string, done func() bool) {
	t.Helper()
	l.wait(t, what, l.g.Nodes[1:], done)
}

// wait is until with the cycles of others only.
func (l *together) wait(t *testing.T, what string, others []*node, done func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Minute); !done(); {
		if time.Now().After(end) {
			t.Fatal("never:", what, l.x.r.Alarms(), l.g.Nodes[1].r.Alarms())
		}
		l.g.W.Advance(time.Second)
		for _, x := range others {
			x.cycle(t)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (l *together) revocations() (out []string) {
	for _, s := range strings.Split(l.x.logs.String(), "\n") {
		if strings.Contains(s, "the verdict is revoked") {
			out = append(out, s)
		}
	}
	return out
}

func (l *together) signedClaim(t *testing.T, id uint64) bool {
	t.Helper()
	_, ok, err := l.x.pub.GetClaim(id)
	must(t, err)
	return ok
}

// pay sends withdrawal id to the vault, with the signatures of two of the set.
func pay(t *testing.T, g *rig, id uint64) {
	t.Helper()
	w, ok := g.W.Record(id)
	if !ok {
		t.Fatal("no record", id)
	}
	c := w.Claim()
	must(t, g.W.Claim(c, g.W.SignClaim(c, 0, 1)))
}

// A deposit, a withdrawal, a queued claim and a conversion all complete, and nothing revokes a verdict.
func TestTheThreeLoopsTogether(t *testing.T) {
	t.Parallel()
	to := common.Address{19: 7}
	var queued uint64
	l := loopsOf(t, func(g *rig) {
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
		queued = ids[1]
		if g.W.Paid(queued) {
			t.Fatal("not queued")
		}
		g.jump(t, 25*time.Hour)
	})
	deposit := l.g.W.Deposit(user(1), 100_000_000, 0)
	withdrawal, err := l.g.W.BurnForEvm(user(1), 10_000_000, to)
	must(t, err)
	l.g.W.SetBalance(user(2), 10_000_000_000)
	_, err = l.g.W.Ask(user(2), 10_000_000_000, 100_000) // 10,000 CS at 0.1
	must(t, err)
	_, err = l.g.W.ToExchange(user(1), 20_000_000, 200_000)
	must(t, err)
	l.until(t, "the deposit minted", func() bool { return l.g.W.Minted(deposit) })
	l.until(t, "the withdrawal signed", func() bool { return l.signedClaim(t, withdrawal) })
	pay(t, l.g, withdrawal)
	l.until(t, "the queued claim paid", func() bool { return l.g.W.Paid(queued) })
	l.until(t, "the conversion applied", func() bool { return l.g.applied(cert.ExchangeCredit) > 0 })
	l.stop()
	if r := l.revocations(); len(r) > 0 {
		t.Fatal(len(r), "revocations:", r[0])
	}
}

// The watchdog starts to fail while the loops run: after its first failure only what may be signed then is.
func TestTheThreeLoopsAndAFailingWatchdog(t *testing.T) {
	t.Parallel()
	to := common.Address{19: 7}
	l := loopsOf(t, func(g *rig) {
		g.W.Deposit(user(1), 1_000_000_000, 0)
		g.jump(t, 30*time.Second)
		g.run(t, 8)
	})
	first := l.g.W.Deposit(user(1), 100_000_000, 0)
	l.until(t, "a deposit minted", func() bool { return l.g.W.Minted(first) })
	l.until(t, "a verdict", l.x.r.Verdict)
	// made just before the watchdog turns, so that neither is deep before it has failed; a paused Token takes no more
	second := l.g.W.Deposit(user(1), 100_000_000, 0)
	burn, err := l.g.W.BurnForEvm(user(1), 10_000_000, to)
	must(t, err)
	// from here on the others stand still: their two signatures would take the burn to Custody, and then the first has
	// nothing left to certify
	l.bad.Store(true)
	l.wait(t, "the failure", nil, func() bool { return !l.x.r.Verdict() })
	// all signed up to here was signed before the failure or is allowed; the verdict is gone and the next one fails
	signed := func() map[string]bool {
		out := map[string]bool{}
		recs, err := l.x.st.CertsAfter(0, 10_000)
		must(t, err)
		for _, r := range recs {
			if r.Sig != ([65]byte{}) {
				out[r.Type.Name()+"/"+r.Key] = true
			}
		}
		return out
	}
	before := signed()
	// the Burn is allowed, and says that the lane still runs
	l.wait(t, "the burn certified", nil, func() bool {
		return before["Burn/"+strconv.FormatUint(burn, 10)] || signed()["Burn/"+strconv.FormatUint(burn, 10)]
	})
	for range 60 {
		l.g.W.Advance(time.Second)
		time.Sleep(20 * time.Millisecond)
	}
	l.stop()
	for k := range signed() {
		if ty, _, _ := strings.Cut(k, "/"); !before[k] && ty != cert.Burn.Name() && ty != cert.SignerSet.Name() {
			t.Error("signed after the failure:", k)
		}
	}
	if signed()["Mint/"+strconv.FormatUint(second, 10)] {
		t.Error("the deposit made after the failure was signed")
	}
	if l.signedClaim(t, burn) {
		t.Error("a claim was signed after the failure")
	}
}
