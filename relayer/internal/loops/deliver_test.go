package loops_test

import (
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// delivered counts the deliverCs calls in Exchange's history, by wallet.
func (x *xcluster) delivered(t *testing.T) (out map[[32]byte]int) {
	t.Helper()
	out = map[[32]byte]int{}
	for off := int64(0); ; off += 100 {
		rows, err := x.W.Chain().ContractTxs(ctx, x.W.Address(cert.TargetExchange), off, 100)
		must(t, err)
		for _, r := range rows {
			if r.Method == "deliverCs" {
				s := r.Params[0].VString
				out[key58(t, *s)]++
			}
		}
		if len(rows) < 100 {
			return out
		}
	}
}

func total(m map[[32]byte]int) (n int) {
	for _, v := range m {
		n += v
	}
	return n
}

// deliver is one refresh and DeliverStep of relayer i.
func (x *xcluster) deliver(t *testing.T, i int) {
	t.Helper()
	e := x.Envs[i]
	e.refresh(t)
	must(t, loops.DeliverStep(ctx, e.L))
}

// claims gives n wallets, from first, a claim of 10 CS by buying from one ask.
func (x *xcluster) claims(t *testing.T, first, n int) [][32]byte {
	t.Helper()
	return x.claimsOf(t, first, n, usd)
}

// claimsOf gives n wallets, from first, a claim of ten times amount from one ask at 0.1: by a buy, or below 1 csUSDC by
// a conversion, since a buy opens no claim below 1 CS.
func (x *xcluster) claimsOf(t *testing.T, first, n int, amount units.CsUSDC) (ws [][32]byte) {
	t.Helper()
	x.sell(t, wallet(1+first), units.CS(n+1)*20*cs, 100_000)
	kind := uint8(0)
	if amount < usd {
		kind = 1
	}
	for i := range n {
		w := wallet(first + i)
		x.relayCredit(t, uint64(first+i)-2000, kind, w, amount, 0)
		ws = append(ws, w)
		x.W.Advance(time.Second)
	}
	return ws
}

// smallClaim is what buys 0.05 CS: a claim that is not worth a delivery before 30 days.
const smallClaim = units.CsUSDC(5_000)

func (x *xcluster) smallClaims(t *testing.T, first, n int) [][32]byte {
	t.Helper()
	return x.claimsOf(t, first, n, smallClaim)
}

// TestDepositorGetsCsDelivered: after the conversion the depositor, who has no CS, gets its claim by deliverCs, once,
// after a random delay of at most 60 s.
func TestDepositorGetsCsDelivered(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.sell(t, wallet(1), 1000*cs, 100_000)
	x.W.Deposit(user(1), 100*usd, 0)
	x.finalize()
	x.run(t, 3)
	x.settle(t)
	for _, e := range x.Envs {
		must(t, loops.CreditStep(ctx, e.L))
	}
	x.pipe(t)
	claim, err := x.W.Exchange(0).CsClaimable(ctx, user(1))
	must(t, err)
	if claim == 0 {
		t.Fatal("no claim")
	}
	// first look: a delay is drawn, nothing is sent
	for i := range 3 {
		x.deliver(t, i)
	}
	if n := total(x.delivered(t)); n != 0 {
		t.Fatal("sent without delay", n)
	}
	x.W.Advance(61 * time.Second)
	x.deliver(t, 0)
	x.deliver(t, 1) // reads again: nothing left to deliver
	x.deliver(t, 2)
	if m := x.delivered(t); m[user(1)] != 1 || total(m) != 1 {
		t.Fatal(m)
	}
	got, err := x.W.Exchange(0).CsClaimable(ctx, user(1))
	must(t, err)
	if got != 0 {
		t.Fatal(got)
	}
}

// TestDepositorWithCsGetsItDelivered: a depositor who has CS of its own gets what the conversion bought all the same.
func TestDepositorWithCsGetsItDelivered(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.sell(t, wallet(1), 1000*cs, 100_000)
	x.W.SetBalance(user(1), cs)
	x.W.Deposit(user(1), 100*usd, 0)
	x.finalize()
	x.run(t, 3)
	x.settle(t)
	for _, e := range x.Envs {
		must(t, loops.CreditStep(ctx, e.L))
	}
	x.pipe(t)
	x.deliver(t, 0) // the delay is drawn
	x.W.Advance(61 * time.Second)
	x.deliver(t, 0)
	got, err := x.W.Exchange(0).CsClaimable(ctx, user(1))
	must(t, err)
	if m := x.delivered(t); m[user(1)] != 1 || total(m) != 1 || got != 0 {
		t.Fatal(m, got)
	}
}

// TestSweepUntouched30DaysAtMost16Oldest: claims below 0.1 CS untouched 30 days, at most 16 a cycle, the oldest first,
// none below 0.001 CS, none younger.
func TestSweepUntouched30DaysAtMost16Oldest(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	old := x.smallClaims(t, 2000, 40)
	// below 0.001 CS: never called
	x.relayCredit(t, 200, 1, wallet(3000), 50, 0)
	if c, err := x.W.Exchange(0).CsClaimable(ctx, wallet(3000)); err != nil || c == 0 || c >= 1000 {
		t.Fatal("no small claim", c, err)
	}
	x.jump(t, 2*dayDur)
	late := x.smallClaims(t, 2100, 1)
	x.jump(t, 28*dayDur+time.Hour) // the first are 30 days old, the late one 28
	x.deliver(t, 0)
	x.W.Advance(61 * time.Second)
	x.deliver(t, 0)
	m := x.delivered(t)
	if total(m) != 16 {
		t.Fatal(total(m))
	}
	for _, w := range old[:16] {
		if m[w] != 1 {
			t.Fatal("not the oldest", m)
		}
	}
	x.W.Advance(61 * time.Second)
	x.deliver(t, 0)
	x.W.Advance(61 * time.Second)
	x.deliver(t, 0)
	x.W.Advance(61 * time.Second)
	x.deliver(t, 0)
	m = x.delivered(t)
	if total(m) != 40 || m[wallet(3000)] != 0 || m[late[0]] != 0 {
		t.Fatal(total(m), m[wallet(3000)], m[late[0]])
	}
}

// TestUndeliverableClaimsDoNotStarve: 16 claims of contracts back off and leave their slots to the honest one.
func TestUndeliverableClaimsDoNotStarve(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	bad := x.claims(t, 2000, 16)
	honest := x.claims(t, 2100, 1)
	for _, w := range bad {
		x.W.MarkContract(w)
	}
	x.jump(t, 31*dayDur)
	x.deliver(t, 0) // delays drawn
	x.W.Advance(61 * time.Second)
	x.deliver(t, 0) // the 16 oldest: all refused
	m := x.delivered(t)
	if total(m) != 16 || m[honest[0]] != 0 {
		t.Fatal(m)
	}
	x.W.Advance(61 * time.Second)
	x.deliver(t, 0)
	m = x.delivered(t)
	if m[honest[0]] != 1 || total(m) != 17 {
		t.Fatal(total(m), m[honest[0]])
	}
	// the refused ones wait 10 minutes, then 1 hour
	x.W.Advance(5 * time.Minute)
	x.deliver(t, 0)
	if total(x.delivered(t)) != 17 {
		t.Fatal("retried too soon")
	}
	x.W.Advance(6 * time.Minute)
	x.deliver(t, 0)
	if total(x.delivered(t)) != 33 {
		t.Fatal("not retried", total(x.delivered(t)))
	}
	x.W.Advance(30 * time.Minute)
	x.deliver(t, 0)
	if total(x.delivered(t)) != 33 {
		t.Fatal("retried before the hour")
	}
}

// TestDeliverMaxFeeAtLeast003: the adapter deliverCs goes through refuses a fee below 0.03 CS.
func TestDeliverMaxFeeAtLeast003(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Fatal("an Exchange adapter that pays less than 0.03 CS")
		}
	}()
	contracts.NewExchange(nil, nil, [32]byte{}, 1)
}

func key58(t *testing.T, s string) (k [32]byte) {
	t.Helper()
	b, err := base58.Decode(s)
	if err != nil || len(b) != 32 {
		t.Fatal("key", s)
	}
	copy(k[:], b)
	return k
}
