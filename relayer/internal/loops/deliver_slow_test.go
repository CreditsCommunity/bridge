package loops_test

// A DeliverStep whose reads and sends take their time: it is cut after StepLimit, so it takes on no paid call that it
// cannot finish, gives each of its parts a share, and keeps what it has learnt (spec 7.6).

import (
	"cmp"
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	slowRead = 300 * time.Millisecond
	slowSend = 2600 * time.Millisecond
)

// timedStep is relayer 0's DeliverStep with reads and sends that take time on the chain's clock, cut like a step.
type timedStep struct {
	contracts.Exchange
	x     *pressure
	began time.Time
	sends int
	// read are the wallets whose claim was read in this run; failAt makes that read of it fail, as a cut would
	read          [][32]byte
	failAt, reads int
	// claims is what one page of the claims takes, slowRead if none is set
	claims time.Duration
}

func (s *timedStep) take(d time.Duration) error {
	if s.x.W.Clock.Now().Sub(s.began) > loops.StepLimit {
		return context.DeadlineExceeded
	}
	s.x.W.Advance(d)
	return nil
}

func (s *timedStep) Claims(ctx context.Context, from, count int) ([]contracts.Claim, error) {
	if err := s.take(cmp.Or(s.claims, slowRead)); err != nil {
		return nil, err
	}
	return s.Exchange.Claims(ctx, from, count)
}

func (s *timedStep) CertDone(ctx context.Context, ty cert.Type, key string) (contracts.CertDone, error) {
	if err := s.take(slowRead); err != nil {
		return contracts.CertDone{}, err
	}
	return s.Exchange.CertDone(ctx, ty, key)
}

func (s *timedStep) CertsDone(ctx context.Context, ty cert.Type, keys []string) ([]contracts.CertDone, error) {
	if err := s.take(slowRead); err != nil {
		return nil, err
	}
	return s.Exchange.CertsDone(ctx, ty, keys)
}

func (s *timedStep) CsClaimable(ctx context.Context, w [32]byte) (units.CS, error) {
	if s.reads++; s.failAt > 0 && s.reads >= s.failAt {
		return 0, context.DeadlineExceeded
	}
	if err := s.take(slowRead); err != nil {
		return 0, err
	}
	s.read = append(s.read, w)
	return s.Exchange.CsClaimable(ctx, w)
}

func (s *timedStep) DeliverCs(ctx context.Context, w [32]byte) error {
	if err := s.take(slowSend); err != nil {
		return err
	}
	s.sends++
	return s.Exchange.DeliverCs(ctx, w)
}

// slowBalance is a chain whose balance reads take their time too.
type slowBalance struct {
	credits.Chain
	s *timedStep
}

func (c slowBalance) Balance(ctx context.Context, w [32]byte) (units.CS, error) {
	if err := c.s.take(slowRead); err != nil {
		return 0, err
	}
	return c.Chain.Balance(ctx, w)
}

// slow puts the slow adapters in relayer 0.
func (x *pressure) slow(t *testing.T) *timedStep {
	t.Helper()
	e := x.Envs[0]
	s := &timedStep{Exchange: e.L.Ten.Exchange, x: x}
	e.L.Ten.Exchange = s
	real := e.L.Chain
	e.L.Chain = slowBalance{real, s}
	return s
}

// run is one DeliverStep; it says what it sent and fails the test if it ran past StepLimit and a send.
func (s *timedStep) run(t *testing.T) (sent int) {
	t.Helper()
	e := s.x.Envs[0]
	e.refresh(t)
	s.began, s.sends, s.reads, s.read = s.x.W.Clock.Now(), 0, 0, nil
	err := loops.DeliverStep(ctx, e.L)
	if s.failAt == 0 && err != nil {
		t.Fatal("the step was cut:", err)
	}
	if took := s.x.W.Clock.Now().Sub(s.began); took > loops.StepLimit {
		t.Fatal("the step took", took)
	}
	s.x.W.Advance(5 * time.Second)
	return s.sends
}

// queued gives n depositors a claim by a conversion and the JSON of their queue entries, with the turn given (0 none).
func (x *pressure) queued(t *testing.T, first, n int, turn int64) (entries []string) {
	t.Helper()
	for i := range n {
		w := wallet(first + i)
		credit, got := x.convert(t, w)
		if got == 0 {
			t.Fatal("no claim")
		}
		entries = append(entries, entry(w, credit, turn))
	}
	return entries
}

func entry(w [32]byte, credit uint64, turn int64) string {
	return `"` + base58.Encode(w[:]) + `":{"Credit":` + strconv.FormatUint(credit, 10) + `,"NotBeforeMs":` +
		strconv.FormatInt(turn, 10) + `}`
}

func (x *pressure) queue(t *testing.T, entries []string) {
	t.Helper()
	x.queueAt(t, 0, entries)
}

// queueAt writes the depositors into the book of relayer i.
func (x *pressure) queueAt(t *testing.T, i int, entries []string) {
	t.Helper()
	raw := `{"Depositors":{`
	for j, e := range entries {
		if j > 0 {
			raw += ","
		}
		raw += e
	}
	raw += `}}`
	book := map[string]json.RawMessage{}
	if old, ok, err := x.Envs[i].Store.Report("deliveries"); err != nil {
		t.Fatal(err)
	} else if ok {
		must(t, json.Unmarshal(old, &book))
	}
	var add map[string]json.RawMessage
	must(t, json.Unmarshal([]byte(raw), &add))
	book["Depositors"] = add["Depositors"]
	all, err := json.Marshal(book)
	must(t, err)
	must(t, x.Envs[i].Store.PutReport("deliveries", all))
}

func (x *pressure) withoutTurn(t *testing.T) (n int) {
	t.Helper()
	for _, d := range x.book(t, 0).Depositors {
		if d.NotBeforeMs == 0 {
			n++
		}
	}
	return n
}

func allDelivered(t *testing.T, n int) {
	t.Helper()
	x := newPressure(t, 3)
	x.queue(t, x.queued(t, 2000, n, 0))
	x.jump(t, time.Minute)
	s := x.slow(t)
	runs := 0
	for ; x.claimCount(t) > 0 || len(x.book(t, 0).Depositors) > 0; runs++ {
		if runs > n*2/3 {
			t.Fatal("claims left", x.claimCount(t), "queued", len(x.book(t, 0).Depositors), "runs", runs)
		}
		x.Envs[0].refresh(t)
		waiting := false
		for _, d := range x.book(t, 0).Depositors {
			waiting = waiting || d.NotBeforeMs != 0 && d.NotBeforeMs <= x.Envs[0].L.View.NowMs
		}
		if sent := s.run(t); sent == 0 && waiting {
			t.Fatal("a run that sent nothing", runs, x.claimCount(t))
		}
		if runs == 0 && x.withoutTurn(t) != 0 {
			t.Fatal("without turn after a run", x.withoutTurn(t))
		}
	}
	t.Log(n, "depositors in", runs, "runs")
	if m := x.delivered(t); total(m) != n {
		t.Fatal("calls", total(m))
	}
}

// TestSlowReadsStillDeliver200Depositors: every run sends, and all are delivered in a bounded number of runs.
func TestSlowReadsStillDeliver200Depositors(t *testing.T) {
	t.Parallel()
	allDelivered(t, 200)
}

// TestSlowReadsStillDeliver400Depositors is the same with more than the queue keeps.
func TestSlowReadsStillDeliver400Depositors(t *testing.T) {
	t.Parallel()
	allDelivered(t, 400)
}

// TestDueDepositorsLeaveTimeForTheOthers: 100 depositors are due, 20 have no turn yet and 20 claims are 30 days old.
// One run sends for the due ones, gives turns and sends a swept claim.
func TestDueDepositorsLeaveTimeForTheOthers(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	old := x.fill(t, 3000, 20, 0)
	x.W.Advance(31 * dayDur)
	entries := append(x.queued(t, 2000, 100, 1), x.queued(t, 2500, 20, 0)...)
	x.queue(t, entries)
	x.jump(t, time.Minute)
	for range 2 { // the swept claims' turns are drawn, and pass
		x.deliver(t, 1)
	}
	x.Envs[0].refresh(t)
	s := x.slow(t)
	s.run(t)
	x.W.Advance(3 * time.Minute)
	s.run(t)
	m, sweptSent := x.delivered(t), 0
	for _, w := range old {
		sweptSent += m[w]
	}
	if n := x.withoutTurn(t); n > 10 || sweptSent == 0 || total(m)-sweptSent == 0 {
		t.Fatal("without turn", n, "swept sent", sweptSent, "depositors sent", total(m)-sweptSent)
	}
}

// TestUnappliedCreditsHoldNobodysTurn: 100 depositors whose credit is not applied are read a few a run, and the next
// run goes on after the last read: the others get their turns, and the swept claims go.
func TestUnappliedCreditsHoldNobodysTurn(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	old := x.fill(t, 3000, 5, 0)
	x.W.Advance(31 * dayDur)
	entries := x.queued(t, 2000, 20, 0)
	for i := range 100 {
		entries = append(entries, entry(wallet(5000+i), uint64(1_000_000+i), 0))
	}
	x.queue(t, entries)
	x.jump(t, time.Minute)
	s := x.slow(t)
	for range 8 {
		s.run(t)
		x.W.Advance(3 * time.Minute)
	}
	m := x.delivered(t)
	for _, w := range old {
		if m[w] != 1 {
			t.Fatal("swept claim not sent")
		}
	}
	for i := range 20 {
		if m[wallet(2000+i)] != 1 {
			t.Fatal("depositor not sent", i)
		}
	}
}

// TestACutRunIsNotReadAgain: what a run that was cut learnt is kept, and the next does not read it again.
func TestACutRunIsNotReadAgain(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	entries := x.queued(t, 2000, 10, 0)
	for i := range 30 { // their claims are gone: applied credits of wallets with none
		credit, _ := x.convert(t, wallet(5000+i))
		x.deliverByAnother(t, wallet(5000+i))
		entries = append(entries, entry(wallet(5000+i), credit, 1))
	}
	x.queue(t, entries)
	x.jump(t, time.Minute)
	s := x.slow(t)
	s.failAt = 9
	s.run(t)
	first := map[[32]byte]bool{}
	for _, k := range s.read {
		first[k] = true
	}
	if len(first) != 8 || x.withoutTurn(t) != 0 {
		t.Fatal("read", len(first), "without turn", x.withoutTurn(t))
	}
	s.run(t)
	for _, k := range s.read {
		if first[k] {
			t.Fatal("read again", k)
		}
	}
	if len(s.read) != 8 {
		t.Fatal("read", len(s.read))
	}
}

func (x *pressure) deliverByAnother(t *testing.T, w [32]byte) {
	t.Helper()
	must(t, x.W.Exchange(1).DeliverCs(ctx, w))
}

// TestASlowReadingOfTheClaimsStarvesNoPart: the claims alone take the shares of the depositors, and still each part
// takes on one.
func TestASlowReadingOfTheClaimsStarvesNoPart(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	old := x.fill(t, 3000, 3, 0)
	x.W.Advance(31 * dayDur)
	x.deliver(t, 0) // the turns of the old claims are drawn
	x.jump(t, 3*time.Minute)
	credit, _ := x.convert(t, wallet(2700))
	x.deliverByAnother(t, wallet(2700))
	entries := append(x.queued(t, 2100, 2, 1), x.queued(t, 2600, 2, 0)...)
	x.queue(t, append(entries, entry(wallet(2700), credit, 1)))
	x.jump(t, time.Minute)
	s := x.slow(t)
	s.claims = 13 * time.Second
	before := x.delivered(t)
	s.run(t)
	m, swept := x.delivered(t), 0
	for _, w := range old {
		swept += m[w] - before[w]
	}
	// one of each: the two others without a turn are looked at next time
	if due := m[wallet(2100)] + m[wallet(2101)]; due == 0 || x.withoutTurn(t) > 1 || swept == 0 {
		t.Fatal("due sent", due, "without turn", x.withoutTurn(t), "swept sent", swept)
	}
	if _, ok := x.book(t, 0).Depositors[base58.Encode(walletBytes(2700))]; ok {
		t.Fatal("the claim already taken is still queued")
	}
}

// TestManyClaimsAlreadyTakenDoNotCutTheStep: 100 depositors whose claim another delivered, with a turn drawn or
// not, are looked at over runs.
func TestManyClaimsAlreadyTakenDoNotCutTheStep(t *testing.T) {
	t.Parallel()
	for name, turn := range map[string]int64{"a turn": 1, "no turn": 0} {
		t.Run(name, func(t *testing.T) { alreadyTaken(t, turn) })
	}
}

func alreadyTaken(t *testing.T, turn int64) {
	t.Helper()
	x := newPressure(t, 3)
	var entries []string
	for i := range 100 {
		credit, _ := x.convert(t, wallet(5000+i))
		x.deliverByAnother(t, wallet(5000+i))
		entries = append(entries, entry(wallet(5000+i), credit, turn))
	}
	x.queue(t, entries)
	x.jump(t, time.Minute)
	s := x.slow(t)
	for range 4 {
		s.run(t)
	}
	if n := len(x.book(t, 0).Depositors); n != 0 {
		t.Fatal("left", n)
	}
}

// TestManyOldClaimsDoNotCutTheStep: the sweep takes on no send it has no time for.
func TestManyOldClaimsDoNotCutTheStep(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	x.fill(t, 3000, 40, 0)
	x.W.Advance(31 * dayDur)
	x.deliver(t, 0) // the turns are drawn
	x.jump(t, 5*time.Minute)
	s := x.slow(t)
	if sent := s.run(t); sent < 3 || sent > 6 {
		t.Fatal("sent", sent)
	}
}

func walletBytes(i int) []byte {
	w := wallet(i)
	return w[:]
}

// TestAThousandQueuedDepositorsDoNotCutTheStep: 768 with a claim and 256 whose credit is not applied.
func TestAThousandQueuedDepositorsDoNotCutTheStep(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	entries := x.queued(t, 2000, 768, 0)
	for i := range 256 {
		entries = append(entries, entry(wallet(5000+i), uint64(1_000_000+i), 0))
	}
	x.queue(t, entries)
	x.jump(t, time.Minute)
	s := x.slow(t)
	sent := 0
	for range 6 {
		began := time.Now()
		sent += s.run(t)
		t.Log("a step's own work took", time.Since(began))
	}
	if sent < 12 || x.withoutTurn(t) != 256 || len(x.book(t, 0).Depositors) < 1000 {
		t.Fatal("sent", sent, "without turn", x.withoutTurn(t), "queued", len(x.book(t, 0).Depositors))
	}
}
