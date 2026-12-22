package loops_test

// The findings of the gate review G4 on the watchdog.

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// logged captures what a relayer logs from now on.
func (e *env) logged() *bytes.Buffer {
	b := &bytes.Buffer{}
	e.L.Log = slog.New(slog.NewTextHandler(b, nil))
	return b
}

// criticalLag says whether a critical relay-lag alarm was logged for the channel.
func criticalLag(log, channel string) bool {
	for _, line := range strings.Split(log, "\n") {
		if strings.Contains(line, "alarm relay-lag") && strings.Contains(line, "critical=true") &&
			strings.Contains(line, "channel="+channel) && strings.Contains(line, "key=") && strings.Contains(line, "age=") {
			return true
		}
	}
	return false
}

type unreadableRelayers struct {
	contracts.Registry
	on *bool
}

func (r unreadableRelayers) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	if *r.on {
		return nil, errors.New("unreadable")
	}
	return r.Registry.Relayers(ctx)
}

// C-1: an application cancelled with its outcome in flight stops nothing, and the outcome is not sent for ever.
func TestOutcomeOfACancelledApplicationIsSuperseded(t *testing.T) {
	t.Parallel()
	c, id := applicant(t)
	for _, e := range c.Envs {
		c.wireAll(e)
	}
	c.jump(t, 8*24*time.Hour)
	f := c.voteYes(t, id)
	c.atDepth(t, c.Envs, loops.AdmissionStep)
	if _, ok := c.Envs[0].signedKey(t, cert.VoteOutcome, f.Key()); !ok {
		t.Fatal("not signed")
	}
	must(t, c.W.Registry(3).CancelApplication(ctx))
	unread := true
	for _, e := range c.Envs {
		e.L.Ten.Registry = unreadableRelayers{e.L.Ten.Registry, &unread}
		e.Ten.Registry = unreadableRelayers{e.Ten.Registry, &unread}
	}
	round := func() {
		c.jump(t, time.Hour)
		for _, e := range c.Envs {
			e.refresh(t)
		}
		c.pipe(t)
	}
	state := func() store.RelayRec {
		rec, _, err := c.Envs[0].Store.RelayState(cert.VoteOutcome, f.Key(), cert.TargetRegistry)
		must(t, err)
		return rec
	}
	round()
	round()
	if state().State == store.RelayFinal {
		t.Fatal("settled on a failed read", state())
	}
	unread = false
	for range 3 {
		round()
	}
	if s := state(); s.State != store.RelayFinal || s.Answer != "superseded" {
		t.Fatalf("%+v", s)
	}
	sent := len(c.W.Relays(cert.VoteOutcome))
	for range 3 {
		c.jump(t, 25*time.Hour)
		round()
	}
	if n := len(c.W.Relays(cert.VoteOutcome)); n != sent {
		t.Fatal("still sent", sent, n)
	}
	e := c.Envs[0]
	watch(t, e)
	if e.alarm(loops.AlarmRelayLag) || c.pauseKind() != 0 || !e.L.WatchdogOK {
		t.Fatalf("%v %v", e.L.Alarms, checksOf(t, e))
	}
}

type activeRelayers struct{ contracts.Registry }

func (r activeRelayers) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	list, err := r.Registry.Relayers(ctx)
	out := slices.Clone(list)
	for i := range out {
		if out[i].Status == contracts.RelayerApplied {
			out[i].Status = contracts.RelayerActive
		}
	}
	return out, err
}

// The outcome of an application that Registry holds as something else than Applied is superseded too.
func TestOutcomeOfAnApplicationNoLongerAppliedIsSuperseded(t *testing.T) {
	t.Parallel()
	c, id := applicant(t)
	for _, e := range c.Envs {
		c.wireAll(e)
	}
	c.jump(t, 8*24*time.Hour)
	f := c.voteYes(t, id)
	for _, e := range c.Envs {
		e.Ten.Registry = activeRelayers{e.Ten.Registry}
	}
	c.atDepth(t, c.Envs, loops.AdmissionStep)
	if _, ok := c.Envs[0].signedKey(t, cert.VoteOutcome, f.Key()); !ok {
		t.Fatal("not signed")
	}
	for range 4 {
		c.jump(t, time.Hour)
		for _, e := range c.Envs {
			e.refresh(t)
		}
		c.pipe(t)
	}
	rec, _, err := c.Envs[0].Store.RelayState(cert.VoteOutcome, f.Key(), cert.TargetRegistry)
	must(t, err)
	if rec.State != store.RelayFinal || rec.Answer != "superseded" || len(c.W.Relays(cert.VoteOutcome)) != 0 {
		t.Fatalf("%+v %d", rec, len(c.W.Relays(cert.VoteOutcome)))
	}
}

// I-1: after an outage of every relayer longer than the pause SLA, what waited is signed.
func TestOutageOfAllRelayersEnds(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 100*usd)
	c.jump(t, 30*time.Hour)
	for range 4 {
		c.archive(t)
		for _, x := range c.Envs {
			watch(t, x)
			must(t, loops.CreditStep(ctx, x.L))
		}
		c.pipe(t)
		c.jump(t, time.Hour)
	}
	cd, err := c.W.Exchange(0).CertDone(ctx, cert.ExchangeCredit, "0")
	must(t, err)
	if cd.State == "none" || c.pauseKind() != 0 {
		t.Fatalf("%+v pause %d %v", cd, c.pauseKind(), c.Envs[0].L.Alarms)
	}
}

// I-2: an order in flight when one relayer pauses Token does not stop the others nor the vault.
func TestOrderInFlightAtAPauseStopsNothingMore(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.W.Deposit(user(2), 10*usd, 0)
	c.finalize()
	for _, x := range c.Envs {
		x.refresh(t)
		must(t, loops.DepositStep(ctx, x.L))
	}
	c.pipe(t)
	e := c.Envs[0]
	watch(t, e) // sees the order, undelivered
	c.jump(t, 20*time.Second)
	must(t, c.W.Token(2).PauseCall(ctx, "x"))
	log := e.logged()
	for range 26 {
		c.jump(t, time.Hour)
		watch(t, e)
	}
	if c.vaultPaused(t) || !e.L.WatchdogOK || !criticalLag(log.String(), "mintOrders") {
		t.Fatalf("vault %v ok %v %v", c.vaultPaused(t), e.L.WatchdogOK, e.L.Alarms)
	}
}

type stuckSource struct {
	evm.Source
	h     *types.Header
	stuck *bool
}

func (s stuckSource) FinalizedHeader(ctx context.Context) (*types.Header, error) {
	if *s.stuck {
		return s.h, nil
	}
	return s.Source.FinalizedHeader(ctx)
}

// lag makes one of the relayer's two Polygon sources stay where it is until the returned switch is cleared.
func (c *wdCluster) lag(t *testing.T, e *env) *bool {
	t.Helper()
	h, err := c.W.Source(0).FinalizedHeader(ctx)
	must(t, err)
	stuck := true
	m, err := evm.NewMulti([]evm.Source{stuckSource{c.W.Source(0), h, &stuck}, c.W.Source(1)})
	must(t, err)
	e.L.Polygon = m
	return &stuck
}

// I-3: a source that stays behind while a deposit is minted pauses nothing; it ends in watchdog-blind.
func TestLaggingPolygonSourceDoesNotPause(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	stuck := c.lag(t, e)
	c.W.Deposit(user(2), 10*usd, 0)
	c.finalize()
	for range 3 {
		for _, x := range c.Envs[1:] {
			x.cycle(t)
		}
		c.pipe(t)
	}
	// a mint the source may only not have shown yet holds nothing back for a few minutes
	for range 3 {
		c.jump(t, 20*time.Second)
		watch(t, e)
		if c.pauseKind() != 0 || c.vaultPaused(t) || !e.L.WatchdogOK {
			t.Fatalf("%d %v %v", c.pauseKind(), e.L.WatchdogOK, e.L.Alarms)
		}
	}
	c.jump(t, 6*time.Minute)
	watch(t, e)
	if c.pauseKind() != 0 || e.L.WatchdogOK {
		t.Fatalf("%d %v %v", c.pauseKind(), e.L.WatchdogOK, e.L.Alarms)
	}
	c.jump(t, 61*time.Minute)
	watch(t, e)
	if c.pauseKind() != 0 || !e.alarm(loops.AlarmWatchdogBlind) {
		t.Fatalf("%d %v", c.pauseKind(), e.L.Alarms)
	}
	*stuck = false
	c.judged(t, e)
	e.healthyWatch(t)
}

// A real loss still pauses once the lagging source has caught up.
func TestRealLossPausesOnceTheSourceCatchesUp(t *testing.T) {
	t.Parallel()
	c, e := changed(t, true, func(id uint64, r contracts.MintRecord) contracts.MintRecord {
		if id == 1 {
			return contracts.MintRecord{ID: 1, Status: 1, Hash: [32]byte{1}}
		}
		return r
	})
	stuck := c.lag(t, e)
	for range 3 {
		c.jump(t, 20*time.Second)
		watch(t, e)
	}
	if c.pauseKind() != 0 {
		t.Fatal("paused on a source that lags")
	}
	*stuck = false
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "mint-beyond-deposits") || c.pauseKind() == 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
}

// The vault's lag of copies is judged only at a finalized block newer than the node time it was first seen.
func TestLaggingPolygonSourceVaultCopyDoesNotPause(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	stuck := c.lag(t, e)
	set := c.W.SignerSetFact(1, []int{0, 1, 2}, false)
	signed := c.W.Sign(set, 0, 1, 2)
	for _, target := range cert.Targets(set) { // every copy but the vault's
		if _, err := c.W.Ten(0).Target(target).Relay(ctx, signed); err != nil {
			t.Fatalf("%s: %v (%s)", target, err, c.W.LastRefusal())
		}
	}
	c.judged(t, e)
	c.jump(t, 25*time.Hour)
	watch(t, e)
	if c.pauseKind() != 0 || e.L.WatchdogOK || !e.alarm(loops.AlarmCopyLag) {
		t.Fatalf("%d %v", c.pauseKind(), e.L.Alarms)
	}
	*stuck = false
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "copies") || c.pauseKind() == 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
}

type unreadableWallets struct{ contracts.Bonds }

func (unreadableWallets) WalletRows(context.Context) (uint64, uint64, error) {
	return 0, 0, errors.New("unreadable")
}

// M-1: a check that only alarms does not stop signing when it cannot be read.
func TestAlarmOnlyChecksDoNotStopSigning(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	on := true
	e.L.Ten.Registry = unreadableRelayers{e.L.Ten.Registry, &on}
	e.L.Ten.Bonds = unreadableWallets{e.L.Ten.Bonds}
	watch(t, e)
	if !e.L.WatchdogOK || !e.alarm(loops.AlarmWatchdogUnreadable) {
		t.Fatalf("%v %v", e.L.WatchdogOK, e.L.Alarms)
	}
}

// drive is one turn of the Exchange loops and the pipeline, the source records made deep first.
func (c *wdCluster) drive(t *testing.T) {
	t.Helper()
	c.deep(t)
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.CreditStep(ctx, e.L))
		must(t, loops.DebitStep(ctx, e.L))
	}
	c.pipe(t)
}

// refusedRange is a funded cluster whose first debit range Token refused for a shortfall of one unit, the pause of
// relayer 0 on it, and a voidShortfall of the range passed and held by Token.
func refusedRange(t *testing.T) *wdCluster {
	t.Helper()
	c := funded(t, 3)
	_, err := c.W.ToExchange(user(1), 10*usd, 0)
	must(t, err)
	c.W.ForceShortfall()
	for range 4 {
		c.drive(t)
	}
	s, err := c.W.Token(0).Shortfalls(ctx)
	must(t, err)
	if s.Count != 1 {
		t.Fatalf("%+v (%s)", s, c.W.LastRefusal())
	}
	c.judged(t, c.Envs[0])
	if c.pauseKind() == 0 {
		t.Fatal("not paused", c.Envs[0].L.Alarms)
	}
	ds, err := c.W.Exchange(0).DebitsFrom(ctx, 0, 64)
	must(t, err)
	var ids []string
	for _, d := range ds {
		ids = append(ids, strconv.FormatUint(d.ID, 10))
	}
	id := c.govern(t, "voidShortfall", "", strings.Join(ids, ","))
	c.decide(t)
	c.decide(t)
	if got := c.W.Relays(cert.Decision); len(got) == 0 {
		t.Fatal("decision", id, "not relayed", c.W.LastRefusal())
	}
	return c
}

func mayUnpause(t *testing.T, e *env, want bool) {
	t.Helper()
	if ok, why := loops.MayUnpauseToken(e.L); ok != want {
		t.Fatalf("may unpause %v (%s), alarms %v, checks %v", ok, why, e.L.Alarms, checksOf(t, e))
	}
}

// openFailure says whether the run found the shortfall or i23.
func openFailure(t *testing.T, e *env) bool {
	got := checksOf(t, e)
	return slices.Contains(got, "shortfalls") || slices.Contains(got, "i23")
}

// due takes the refused range to the moment the voidShortfall may apply, Token still paused.
func due(t *testing.T) *wdCluster {
	t.Helper()
	c := refusedRange(t)
	e := c.Envs[0]
	watch(t, e)
	mayUnpause(t, e, false) // held, its 7 days not passed
	c.jump(t, 7*24*time.Hour+time.Hour)
	watch(t, e)
	mayUnpause(t, e, true)
	if openFailure(t, e) || !e.alarm("shortfall-void") {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
	return c
}

func TestShortfallWayOutByVoidShortfall(t *testing.T) {
	t.Parallel()
	c := due(t)
	e := c.Envs[0]
	c.unpause(t)
	c.jump(t, 20*time.Second)
	watch(t, e) // unpaused: the 6 hours start
	mayUnpause(t, e, true)
	if c.pauseKind() != 0 || !e.L.WatchdogOK {
		t.Fatalf("%d %v %v", c.pauseKind(), checksOf(t, e), e.L.Alarms)
	}
	must(t, c.W.Token(0).Register(ctx)) // the decision applies
	watch(t, e)
	mayUnpause(t, e, true)
	for range 3 {
		c.drive(t)
	}
	d, err := c.W.Token(0).Debits(ctx)
	must(t, err)
	if d.Next == 0 {
		t.Fatal("the range has not applied", c.W.LastRefusal())
	}
	c.judged(t, e)
	if openFailure(t, e) || c.pauseKind() != 0 || !e.L.WatchdogOK {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
}

func TestShortfallWayOutEndsAfterSixHours(t *testing.T) {
	t.Parallel()
	c := due(t)
	c.unpause(t)
	c.jump(t, 20*time.Second)
	other := c.Envs[1] // relayer 0 has paused, and may not again for seven days
	watch(t, other)    // each counts from its own first sight
	c.jump(t, 5*time.Hour)
	watch(t, other)
	if c.pauseKind() != 0 || openFailure(t, other) {
		t.Fatalf("within the 6 hours: %v", checksOf(t, other))
	}
	c.jump(t, 2*time.Hour)
	watch(t, other)
	mayUnpause(t, other, false)
	if c.pauseKind() == 0 {
		t.Fatalf("not paused again: %v %v", checksOf(t, other), other.L.Alarms)
	}
}

func TestShortfallGapThatGrowsPausesInTheWayOut(t *testing.T) {
	t.Parallel()
	c := due(t)
	c.unpause(t)
	c.jump(t, 20*time.Second)
	other := c.Envs[1]
	watch(t, other)
	mayUnpause(t, other, true)
	c.W.ForceShortfall()
	watch(t, other)
	if c.pauseKind() == 0 || !slices.Contains(checksOf(t, other), "i23") {
		t.Fatalf("%d %v", c.pauseKind(), checksOf(t, other))
	}
}

type goneSlash struct {
	contracts.Bonds
	on *bool
}

func (b goneSlash) Slash(ctx context.Context, id uint64) (contracts.SlashRec, bool, error) {
	if *b.on {
		return contracts.SlashRec{}, false, nil
	}
	return b.Bonds.Slash(ctx, id)
}

// M-3: a bad slash that Bonds no longer shows stays bad.
func TestBadSlashNotShownStays(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.fabricated(t)
	e := c.Envs[0]
	gone := false
	e.L.Ten.Bonds = goneSlash{e.L.Ten.Bonds, &gone}
	c.judged(t, e)
	gone = true
	watch(t, e)
	watch(t, e)
	if !slices.Contains(checksOf(t, e), "fabricated-slash") {
		t.Fatalf("%v", e.L.Alarms)
	}
}

type otherRecord struct {
	contracts.Custody
	on *bool
}

func (c otherRecord) change(w contracts.Withdrawal) contracts.Withdrawal {
	if *c.on {
		w.To[0] ^= 1
		w.Hash = [32]byte{9}
	}
	return w
}

func (c otherRecord) Withdrawal(ctx context.Context, id uint64) (contracts.Withdrawal, bool, error) {
	w, ok, err := c.Custody.Withdrawal(ctx, id)
	return c.change(w), ok, err
}

func (c otherRecord) WithdrawalsFrom(ctx context.Context, id uint64, n int) ([]contracts.Withdrawal, error) {
	w, err := c.Custody.WithdrawalsFrom(ctx, id, n)
	for i := range w {
		w[i] = c.change(w[i])
	}
	return w, err
}

// M-4: a bad burn record and a claim that did not match are read again.
func TestBadBurnAndClaimAreReadAgain(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	id := c.recorded(t, 10*usd)
	e := c.Envs[0]
	wrong := true
	e.L.Ten.Custody = otherRecord{e.L.Ten.Custody, &wrong}
	c.claim(t, id)
	c.finalize()
	c.jump(t, 20*time.Second)
	watch(t, e) // the record differs from the request, and so does the claim
	var ledger struct {
		BadBurns, BadClaims map[string]any
	}
	e.report(t, "watchdog/ledger", &ledger)
	if len(ledger.BadBurns) != 1 || len(ledger.BadClaims) != 1 {
		t.Fatalf("%+v", ledger)
	}
	wrong = false // the block that held the other record was replaced
	c.judged(t, e)
	ledger.BadBurns, ledger.BadClaims = nil, nil
	e.report(t, "watchdog/ledger", &ledger)
	got := checksOf(t, e)
	if len(ledger.BadBurns) != 0 || len(ledger.BadClaims) != 0 || slices.Contains(got, "burn-record-differs") ||
		slices.Contains(got, "unknown-claim") || slices.Contains(got, "i1") {
		t.Fatalf("%+v %v", ledger, got)
	}
}

// lostPauses answers that its first pause succeeded and makes none: the block was replaced.
type lostPauses struct {
	contracts.Token
	sent *int
}

func (p lostPauses) PauseCall(ctx context.Context, reason string) error {
	if *p.sent++; *p.sent == 1 {
		return nil
	}
	return p.Token.PauseCall(ctx, reason)
}

// M-8: an own pause that Token and the history do not show is sent again.
func TestOwnPauseThatWasLostIsSentAgain(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	sent := 0
	e.L.Ten.Token = lostPauses{e.L.Ten.Token, &sent}
	pause := func() {
		e.refresh(t)
		_ = loops.PauseFor(ctx, e.L, []loops.Failure{{Check: "i23", Critical: true}})
	}
	pause()
	c.jump(t, 11*time.Minute)
	pause()
	if sent != 2 || c.pauseKind() == 0 {
		t.Fatalf("%d sent, pause %d", sent, c.pauseKind())
	}
}
