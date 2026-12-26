package loops_test

// Task R3 of spec 9.19: a mint carries every signature, so that few are reported, and deliverCs goes by turns.

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

func (c *cluster) allReports(t *testing.T) (n int) {
	t.Helper()
	for i := range c.Envs {
		n += c.calls("reportMintSigs", i) + c.calls("reportMany", i)
	}
	return n
}

// Seven relayers and twenty mints: the signatures go with the mints as far as a call has room, and the rest is reported
// in at most one transaction a relayer.
func TestFewReportsWhenMintsCarryAllSignatures(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	var ids []uint64
	for i := range 20 {
		ids = append(ids, c.W.Deposit(user(byte(i+1)), 100*usd, 0))
	}
	c.finalize()
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.DepositStep(ctx, e.L))
	}
	c.pipe(t)
	for _, id := range ids {
		if !c.W.Minted(id) {
			t.Fatal("not minted", id)
		}
	}
	c.jump(t, time.Minute)
	for _, e := range c.Envs {
		report(t, e)
		report(t, e)
	}
	if n := c.allReports(t); n > 7 {
		t.Fatal(n, "reports")
	}
}

// A report is made once the mint's mask is read at depth, not before.
func TestReportOnlyOfADeepMint(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.DepositStep(ctx, e.L))
	}
	c.mintDirect(t, 0, 0, 1) // without the third one's signature
	report(t, c.Envs[2])
	if n := c.reports(t, 2); n != 0 {
		t.Fatal("reported before the mint is deep", n)
	}
	c.W.AdvanceCreditsBlocks(deepBlocks)
	report(t, c.Envs[2])
	if n := c.reports(t, 2); n != 1 {
		t.Fatal(n)
	}
}

// pendingDeliveries is a chain where a deliverCs takes effect a while after it is sent, as on a real node: until then
// the claim is still shown. Every call is paid.
type pendingDeliveries struct {
	contracts.Exchange
	q *deliveryQueue
}

type deliveryQueue struct {
	calls []pendingCall
	made  int
	nowMs func() int64
}

type pendingCall struct {
	at int64
	w  [32]byte
}

func (p pendingDeliveries) DeliverCs(_ context.Context, w [32]byte) error {
	p.q.made++
	p.q.calls = append(p.q.calls, pendingCall{p.q.nowMs() + 10_000, w})
	return nil
}

// land applies what is due; a second delivery of one claim is refused by Exchange and changes nothing.
func (q *deliveryQueue) land(x *xcluster) {
	q.calls = slices.DeleteFunc(q.calls, func(c pendingCall) bool {
		if c.at > q.nowMs() {
			return false
		}
		_ = x.W.Exchange(0).DeliverCs(ctx, c.w)
		return true
	})
}

func deliveringCluster(t *testing.T, n, claims int) (*xcluster, *deliveryQueue, [][32]byte) {
	t.Helper()
	x := newExchange(t, n)
	ws := x.claims(t, 2000, claims)
	q := &deliveryQueue{nowMs: x.W.NowMs}
	for _, e := range x.Envs {
		e.L.Cfg.Credits.SubmitTurn.Duration = 15 * time.Second
		e.L.Ten.Exchange = pendingDeliveries{e.L.Ten.Exchange, q}
	}
	x.jump(t, 31*dayDur)
	return x, q, ws
}

// ticks runs the relayers ids every 3 s for d.
func (x *xcluster) ticks(t *testing.T, q *deliveryQueue, d time.Duration, ids ...int) {
	t.Helper()
	for range int(d / (3 * time.Second)) {
		for _, i := range ids {
			x.deliver(t, i)
		}
		x.W.Advance(3 * time.Second)
		q.land(x)
	}
}

func (x *xcluster) claimed(t *testing.T, ws [][32]byte) (left units.CS) {
	t.Helper()
	for _, w := range ws {
		c, err := x.W.Exchange(0).CsClaimable(ctx, w)
		must(t, err)
		left += c
	}
	return left
}

// Twenty claims and seven relayers: one pays for each.
func TestDeliveriesByTurns(t *testing.T) {
	t.Parallel()
	x, q, ws := deliveringCluster(t, 7, 20)
	x.ticks(t, q, 4*time.Minute, 0, 1, 2, 3, 4, 5, 6)
	if left := x.claimed(t, ws); left != 0 {
		t.Fatal("left", left)
	}
	if q.made > 22 {
		t.Fatal(q.made, "calls")
	}
	t.Log(q.made, "calls")
}

// The first in turn is down: the next one delivers, one turn later.
func TestSecondInTurnDelivers(t *testing.T) {
	t.Parallel()
	x, q, ws := deliveringCluster(t, 3, 1)
	x.Envs[0].refresh(t)
	members := x.Envs[0].L.View.Copies
	claim := x.claimOf(t, ws[0])
	var order [3]int
	for i, e := range x.Envs {
		order[pipeline.Distance(members[cert.TargetExchange].Members, e.L.Self.Signer, cert.ExchangeCredit,
			key58of(ws[0])+":"+claim, cert.TargetExchange, 0)] = i
	}
	x.ticks(t, q, 12*time.Second, order[1], order[2])
	if q.made != 0 {
		t.Fatal("sent before its turn", q.made)
	}
	// it sends one turn after the first look, and the call takes its 10 s
	x.ticks(t, q, 24*time.Second, order[1], order[2])
	if q.made != 1 || x.claimed(t, ws) != 0 {
		t.Fatal(q.made, x.claimed(t, ws))
	}
	x.ticks(t, q, time.Minute, order[0], order[1], order[2])
	if q.made != 1 {
		t.Fatal(q.made)
	}
}

// claimOf is the claim's own time, the second part of the sweep's turn key.
func (x *xcluster) claimOf(t *testing.T, w [32]byte) string {
	t.Helper()
	l, err := x.W.Exchange(0).Claims(ctx, 0, 100)
	must(t, err)
	for _, c := range l {
		if c.Wallet == w {
			return strconv.FormatInt(c.UntouchedSinceMs, 10)
		}
	}
	t.Fatal("no claim")
	return ""
}

func key58of(w [32]byte) string { return base58.Encode(w[:]) }
