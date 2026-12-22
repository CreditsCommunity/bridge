package loops_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const dayMs = 86_400_000

// bandParams is Gov's getBandParams as the tests set it.
type bandParams struct{ p contracts.BandParams }

type govParams struct {
	contracts.Gov
	b *bandParams
}

func (g govParams) BandParams(context.Context) (contracts.BandParams, error) { return g.b.p, nil }

// bandCluster is a cluster on its first day, which is the genesis day, with Gov's parameters in the test's hands.
type bandCluster struct {
	*xcluster
	gov   *bandParams
	start uint64 // the genesis day
}

func initialParams() contracts.BandParams {
	return contracts.BandParams{BandDown: contracts.BandParam{Value: 50_000},
		BandUp: contracts.BandParam{Value: 200_000}, BandMinTrade: contracts.BandParam{Value: 100_000_000},
		BandIdleDays: contracts.BandParam{Value: 3}}
}

func newBand(t *testing.T) *bandCluster {
	t.Helper()
	x := newExchange(t, 3)
	b := &bandCluster{xcluster: x, gov: &bandParams{initialParams()}, start: uint64(x.W.NowMs() / dayMs)}
	for _, e := range x.Envs {
		e.L.Ten.Gov = govParams{e.L.Ten.Gov, b.gov}
	}
	for i := range 3 {
		b.step(t, i)
	}
	return b
}

func (b *bandCluster) step(t *testing.T, i int) {
	t.Helper()
	e := b.Envs[i]
	e.refresh(t)
	must(t, loops.BandStep(ctx, e.L))
}

// to moves the time to d days after the genesis day, at into that day.
func (b *bandCluster) to(t *testing.T, d uint64, at time.Duration) {
	t.Helper()
	target := int64(b.start+d)*dayMs + at.Milliseconds()
	b.jump(t, time.Duration(target-b.W.NowMs())*time.Millisecond)
}

func (b *bandCluster) signedBand(t *testing.T, i int, d uint64) (f cert.Fact, ok bool) {
	t.Helper()
	return b.Envs[i].signed(t, cert.BandDay, b.start+d)
}

// fields is day, ref, floor, ceil of a signed BandDay.
func fields(t *testing.T, f cert.Fact) (v [4]uint64) {
	t.Helper()
	for i, s := range f.Fields[len(f.Fields)-4:] {
		n, err := strconv.ParseUint(s, 10, 64)
		must(t, err)
		v[i] = n
	}
	return v
}

// buy puts one credit of amount into Exchange, which buys from the book.
func (b *bandCluster) buy(t *testing.T, id uint64, amount units.CsUSDC) {
	t.Helper()
	b.relayCredit(t, id, 0, wallet(int(100+id)), amount, 0)
}

func (b *bandCluster) ask(t *testing.T, seller int, price units.Price) uint64 {
	t.Helper()
	return b.sell(t, wallet(seller), 20_000*cs, price)
}

// TestBandDayOncePerDayForYesterday: the fills of a day are in the BandDay two midnights later, read with two paid
// reads and signed once; a majority relays it to Exchange.
func TestBandDayOncePerDayForYesterday(t *testing.T) {
	t.Parallel()
	b := newBand(t)
	b.ask(t, 1, 110_000)
	b.buy(t, 0, 111*usd)
	b.to(t, 1, time.Hour)
	for i := range 3 {
		b.step(t, i) // yesterday is the genesis day, which the held band is of
	}
	if _, ok := b.signedBand(t, 0, 0); ok {
		t.Fatal("signed for the held day")
	}
	b.to(t, 2, time.Hour)
	for i := range 3 {
		b.Envs[i].refresh(t)
		before := b.W.TimedReads(i)
		must(t, loops.BandStep(ctx, b.Envs[i].L))
		if n := b.W.TimedReads(i) - before; n != 2 {
			t.Fatal("paid reads", n)
		}
		b.step(t, i)
		b.step(t, i)
		if n := b.W.TimedReads(i) - before; n > 2 {
			t.Fatal("paid again", n)
		}
		f, ok := b.signedBand(t, i, 1)
		if !ok {
			t.Fatal("not signed", i)
		}
		if v := fields(t, f); v != [4]uint64{b.start + 1, 110_000, 104_500, 132_000} {
			t.Fatal(v)
		}
		if b.Envs[i].cursor(t, store.CurBandDay) != b.start+1 {
			t.Fatal("cursor")
		}
	}
	b.pipe(t)
	ref, floor, ceil := b.W.Band()
	if ref != 110_000 || floor != 104_500 || ceil != 132_000 || len(b.W.Relays(cert.BandDay)) != 1 {
		t.Fatal(ref, floor, ceil, b.W.Relays(cert.BandDay))
	}
}

// TestBandDayUsesGovernedThresholdAndDelay: the sums of the governed bandMinTrade are used, and a risk-raising
// change counts only 7 days after its execution.
func TestBandDayUsesGovernedThresholdAndDelay(t *testing.T) {
	t.Parallel()
	b := newBand(t)
	b.gov.p.BandMinTrade = contracts.BandParam{Value: 1_000_000_000}
	a := b.ask(t, 1, 110_000)
	b.buy(t, 0, 111*usd)
	must(t, b.W.CancelAsk(wallet(1), a))
	b.ask(t, 2, 115_000)
	b.buy(t, 1, 1100*usd)
	b.to(t, 2, time.Hour)
	b.step(t, 0)
	f, ok := b.signedBand(t, 0, 1)
	if !ok || fields(t, f)[1] != 115_000 {
		t.Fatal(ok, f.Fields)
	}
	for ago, ceilPct := range map[int64]uint64{6: 120, 7: 140} {
		b := newBand(t)
		// the certified day is 9 days after the genesis, so T0 is its start
		t0 := int64(b.start+9) * dayMs
		b.gov.p.BandUp = contracts.BandParam{Value: 400_000, ExecutedAtMs: t0 - ago*dayMs}
		b.to(t, 10, time.Hour)
		b.step(t, 0)
		f, ok := b.signedBand(t, 0, 9)
		if !ok {
			t.Fatal(ago, b.Envs[0].L.Alarms)
		}
		if v := fields(t, f); v[3] != v[1]*ceilPct/100 {
			t.Fatal(ago, v)
		}
	}
}

// TestBandDayIdleDecayAndNeutralWhileBlocked: after 3 idle days the reference falls by bandDown a day; with Gov's
// block flag set by T0 the day is neutral.
func TestBandDayIdleDecayAndNeutralWhileBlocked(t *testing.T) {
	t.Parallel()
	for day, want := range map[uint64]uint64{3: 100_000, 4: 95_000, 5: 90_250} {
		b := newBand(t)
		b.ask(t, 1, 110_000)
		b.buy(t, 0, 111*usd) // the last qualifying day is the genesis day
		b.to(t, day+1, time.Hour)
		b.step(t, 0)
		f, ok := b.signedBand(t, 0, day)
		if !ok || fields(t, f)[1] != want {
			t.Fatal(day, ok, f.Fields)
		}
	}
	b := newBand(t)
	d, err := cert.NewDecision(cert.DecisionValues{ProposalID: 1, Kind: 9, Seq: 1, ExecutedAt: uint64(b.W.NowMs()),
		Targets: []cert.Target{cert.TargetToken, cert.TargetRegistry, cert.TargetAttest, cert.TargetTally,
			cert.TargetBonds, cert.TargetMint, cert.TargetRewards}}, "", "")
	must(t, err)
	if _, err := b.W.Mint(0).Relay(ctx, b.W.Sign(d, 0, 1, 2)); err != nil {
		t.Fatal(err, b.W.LastRefusal())
	}
	b.to(t, 6, time.Hour)
	b.step(t, 0)
	f, ok := b.signedBand(t, 0, 5)
	if !ok || fields(t, f) != [4]uint64{b.start + 5, 100_000, 95_000, 120_000} {
		t.Fatal(ok, f.Fields)
	}
}

// lyingSums is an Exchange whose day sums give a price of 0.3, above twice the held reference.
type lyingSums struct{ contracts.Exchange }

func (l lyingSums) BandDay(ctx context.Context, day uint64) (contracts.BandDaySums, error) {
	s, err := l.Exchange.BandDay(ctx, day)
	for i := range s.ByThreshold {
		s.ByThreshold[i].CS, s.ByThreshold[i].Usdc = 1000*cs, 300*usd
	}
	return s, err
}

// TestBandDayOutsideRatchetNotSigned: a band outside Exchange's ratchet is an alarm and is not signed.
func TestBandDayOutsideRatchetNotSigned(t *testing.T) {
	t.Parallel()
	b := newBand(t)
	e := b.Envs[0]
	e.L.Ten.Exchange = lyingSums{e.L.Ten.Exchange}
	b.to(t, 2, time.Hour)
	for range 2 {
		b.step(t, 0)
		if !e.alarm("band-ratchet") {
			t.Fatal(e.L.Alarms)
		}
	}
	if _, ok := b.signedBand(t, 0, 1); ok {
		t.Fatal("signed")
	}
}

// TestBandDayMissingDayKeepsBand: without a certificate for a day Exchange keeps its band, and the next day is
// computed from the held one.
func TestBandDayMissingDayKeepsBand(t *testing.T) {
	t.Parallel()
	b := newBand(t)
	b.to(t, 3, time.Hour) // nobody signed day 1
	if ref, _, _ := b.W.Band(); ref != 100_000 {
		t.Fatal(ref)
	}
	for i := range 3 {
		b.step(t, i)
	}
	f, ok := b.signedBand(t, 0, 2)
	if !ok || fields(t, f)[1] != 90_250 {
		t.Fatal(ok, f.Fields)
	}
	b.pipe(t)
	if ref, _, _ := b.W.Band(); ref != 90_250 {
		t.Fatal(ref)
	}
}

// TestBandDayInputsAtT0SameForAll: relayers that read at different times of the day, with Gov changed meanwhile,
// sign the same struct.
func TestBandDayInputsAtT0SameForAll(t *testing.T) {
	t.Parallel()
	b := newBand(t)
	b.ask(t, 1, 110_000)
	b.buy(t, 0, 111*usd)
	b.to(t, 2, time.Minute)
	b.step(t, 0)
	b.gov.p.BandDown = contracts.BandParam{Value: 10_000, ExecutedAtMs: b.W.NowMs()}
	b.gov.p.BandUp = contracts.BandParam{Value: 900_000, ExecutedAtMs: b.W.NowMs()}
	b.to(t, 2, 12*time.Hour)
	b.step(t, 1)
	b.to(t, 2, 23*time.Hour)
	b.step(t, 2)
	want, ok := b.signedBand(t, 0, 1)
	if !ok {
		t.Fatal("not signed")
	}
	for i := 1; i < 3; i++ {
		f, ok := b.signedBand(t, i, 1)
		if !ok || f.FieldsText() != want.FieldsText() {
			t.Fatal(i, ok, f.Fields, want.Fields)
		}
	}
}

// TestBandDayWaitsForTodaysStartDeep: until the start of today is deep, a BandDay of the day before may still be on
// its way to Exchange: nothing is paid for or signed.
func TestBandDayWaitsForTodaysStartDeep(t *testing.T) {
	t.Parallel()
	b := newBand(t)
	b.to(t, 2, 5*time.Second)
	e := b.Envs[0]
	e.refresh(t)
	before := b.W.TimedReads(0)
	must(t, loops.BandStep(ctx, e.L))
	if _, ok := b.signedBand(t, 0, 1); ok || b.W.TimedReads(0) != before {
		t.Fatal("read or signed too early", ok)
	}
	b.to(t, 2, time.Minute)
	b.step(t, 0)
	if _, ok := b.signedBand(t, 0, 1); !ok {
		t.Fatal("not signed")
	}
}

// lateBand is Exchange as a relayer sees it when a peer's BandDay lands between its reads: CertDone answers "none" the
// first time, and the held band is already the peer's.
type lateBand struct {
	contracts.Exchange
	asked  *int
	landed bool
}

func (l lateBand) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	if t != cert.BandDay {
		return l.Exchange.CertDone(ctx, t, key)
	}
	*l.asked++
	if *l.asked > 1 && l.landed {
		return contracts.CertDone{State: "applied"}, nil
	}
	return contracts.CertDone{State: "none"}, nil
}

func (l lateBand) Market(ctx context.Context) (contracts.Market, error) {
	m, err := l.Exchange.Market(ctx)
	m.Day += 1000 // the band of this day, or a later one, is held: nothing to compute from it
	return m, err
}

// TestBandRatchetAlarmAsksCertDoneAgain: a peer's BandDay between the two reads is no false alarm; with none, it is one.
func TestBandRatchetAlarmAsksCertDoneAgain(t *testing.T) {
	t.Parallel()
	for _, landed := range []bool{true, false} {
		b := newBand(t)
		b.to(t, 2, time.Hour)
		asked := 0
		e := b.Envs[0]
		e.L.Ten.Exchange = lateBand{e.L.Ten.Exchange, &asked, landed}
		b.step(t, 0)
		if got := e.alarm(loops.AlarmBandRatchet); got == landed {
			t.Fatalf("landed %v: alarm %v", landed, got)
		}
	}
}
