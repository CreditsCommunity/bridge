package loops_test

// A call that never left (no connection, the step's time over) costs no wait: it is made again at the next cycle.

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// wire fails a call before it is sent while down; calls counts those that reached the node.
type wire struct {
	down  bool
	calls int
}

func (w *wire) send() error {
	if w.down {
		return credits.ErrUnreachable
	}
	w.calls++
	return nil
}

func TestUnsentAttemptIsNotDelayed(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	e.refresh(t)
	w := &wire{down: true}
	if err := e.L.Attempt("x/1", w.send); err == nil {
		t.Fatal("no error")
	}
	w.down = false
	must(t, e.L.Attempt("x/1", w.send))
	must(t, e.L.Attempt("x/1", w.send)) // sent: now it waits
	if w.calls != 1 {
		t.Fatal(w.calls)
	}
}

type wireRegistry struct {
	heldRecord
	w *wire
}

func (r wireRegistry) UpdateStatus(context.Context, uint64) (string, error) {
	return "Inactive", r.w.send()
}

func TestUnsentUpdateStatusIsNotCounted(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	e.do(t, loops.FlagStep)
	w := &wire{down: true}
	e.L.Ten.Registry = wireRegistry{heldRecord{e.L.Ten.Registry, new([]uint64)}, w}
	e.do(t, loops.FlagStep)
	w.down = false
	e.do(t, loops.FlagStep)
	e.do(t, loops.FlagStep) // once a day
	if w.calls != 1 {
		t.Fatal(w.calls)
	}
}

type wireExchange struct {
	contracts.Exchange
	w *wire
}

func (x wireExchange) DeliverCs(ctx context.Context, to [32]byte) error {
	if err := x.w.send(); err != nil {
		return err
	}
	return x.Exchange.DeliverCs(ctx, to)
}

func TestUnsentDeliveryIsNotDelayed(t *testing.T) {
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
	e := x.Envs[0]
	w := &wire{down: true}
	e.L.Ten.Exchange = wireExchange{e.L.Ten.Exchange, w}
	x.deliver(t, 0) // the delay is drawn
	x.W.Advance(61 * time.Second)
	e.refresh(t)
	if err := loops.DeliverStep(ctx, e.L); err == nil {
		t.Fatal("nothing was tried")
	}
	w.down = false
	x.deliver(t, 0)
	if w.calls != 1 || x.delivered(t)[user(1)] != 1 {
		t.Fatal(w.calls, x.delivered(t))
	}
}

type wireAttest struct {
	attestAPI
	w            *wire
	lost, landed *[]uint64 // the periods
}

func (a wireAttest) Attest(ctx context.Context, period uint64, kind, payload, version string) (string, error) {
	if err := a.w.send(); err != nil {
		*a.lost = append(*a.lost, period)
		return "", err
	}
	*a.landed = append(*a.landed, period)
	return a.attestAPI.Attest(ctx, period, kind, payload, version)
}

func TestUnsentReportIsNotDelayed(t *testing.T) {
	c := attestCluster(t, 4)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	w := &wire{down: true}
	lost, landed := new([]uint64), new([]uint64)
	e.L.Ten.Attest = wireAttest{e.L.Ten.Attest, w, lost, landed}
	e.reports(t, 1)
	w.down = false
	e.reports(t, 1)
	for _, d := range *lost {
		if !slices.Contains(*landed, d) {
			t.Fatalf("day %d waits for a send that never left: lost %v, then sent %v", d, *lost, *landed)
		}
	}
	if len(*lost) == 0 {
		t.Fatal("nothing was tried")
	}
}

func TestUnsentConditionsAreNotDelayed(t *testing.T) {
	for name, lose := range map[string]bool{"unreachable": false, "verdict lost while reading": true} {
		t.Run(name, func(t *testing.T) {
			c := attestCluster(t, 4)
			c.healthy()
			c.atDayTime(t, 10*time.Minute)
			e := c.Envs[0]
			w := &wire{down: !lose}
			e.L.Ten.Attest = wireAttest{e.L.Ten.Attest, w, new([]uint64), new([]uint64)}
			if lose {
				asked := 0
				e.L.Verdict = func() bool { asked++; return asked == 1 }
			}
			e.conditions(t)
			w.down, e.L.Verdict = false, nil
			e.conditions(t)
			if w.calls != 1 {
				t.Fatal(w.calls)
			}
		})
	}
}

type wireTally struct {
	contracts.Tally
	w *wire
}

func (a wireTally) SubmitVoters(ctx context.Context, day uint64, chunk int, payload, version string) (string, error) {
	if err := a.w.send(); err != nil {
		return "", err
	}
	return a.Tally.SubmitVoters(ctx, day, chunk, payload, version)
}

func TestUnsentVotersAreNotDelayed(t *testing.T) {
	c := attestCluster(t, 4)
	c.healthy()
	a := [32]byte{0xaa}
	_, err := c.W.RegisterVoter(a)
	must(t, err)
	c.delegations(a, 400_000, 200_000)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	w := &wire{down: true}
	e.L.Ten.Tally = wireTally{e.L.Ten.Tally, w}
	step := func() {
		t.Helper()
		e.refresh(t)
		must(t, e.L.VotersStep(ctx))
	}
	step()
	w.down = false
	step()
	if w.calls != 1 {
		t.Fatal(w.calls)
	}
}
