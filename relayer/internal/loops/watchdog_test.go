package loops_test

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// ---- helpers -----------------------------------------------------------------------------------

// watch is one cycle of the watchdog of each relayer of envs.
func watch(t *testing.T, envs ...*env) {
	t.Helper()
	for _, e := range envs {
		token := e.W.Address(cert.TargetToken)
		e.L.Cfg.Contracts.Token = base58.Encode(token[:])
		must(t, e.L.Refresh(ctx))
		must(t, loops.WatchdogStep(ctx, e.L))
	}
}

// judged is two cycles of each relayer, one confirmation depth apart, so that what needs depth is judged.
func (c *cluster) judged(t *testing.T, envs ...*env) {
	t.Helper()
	c.jump(t, 20*time.Second)
	watch(t, envs...)
	c.jump(t, 20*time.Second)
	watch(t, envs...)
}

// turn is another cycle of each relayer two minutes later, when whoever stands late in the pause order has had its
// turn.
func (c *cluster) turn(t *testing.T, envs ...*env) {
	t.Helper()
	c.jump(t, 2*time.Minute)
	watch(t, envs...)
}

// failures are the failure alarms of the last watch of e.
func failures(e *env) (out []string) {
	for _, a := range e.L.Alarms {
		if a == loops.AlarmWatchdogFailure {
			out = append(out, a)
		}
	}
	return out
}

func checksOf(t *testing.T, e *env) (names []string) {
	t.Helper()
	found, _ := loops.RunWatchdog(ctx, e.L)
	for _, f := range found {
		names = append(names, f.Check)
	}
	return names
}

func (e *env) healthyWatch(t *testing.T) {
	t.Helper()
	if !e.L.WatchdogOK || len(failures(e)) != 0 {
		t.Fatalf("not clean: ok=%v alarms=%v checks=%v", e.L.WatchdogOK, e.L.Alarms, checksOf(t, e))
	}
}

func (c *cluster) pauseKind() uint8 { return c.W.PauseState().Kind }

// vaultPaused says whether the vault is paused at a finalized block.
func (c *wdCluster) vaultPaused(t *testing.T) bool {
	t.Helper()
	c.finalize()
	h, err := c.Envs[0].L.Polygon.CommonFinalized(ctx)
	must(t, err)
	paused, _, err := c.W.VaultReader().Paused(ctx, h.Number.Uint64())
	must(t, err)
	return paused
}

type wdCluster = wcluster

// funded is n relayers, a user with 100 csUSDC and a clean watchdog.
func funded(t *testing.T, n int) *wdCluster {
	t.Helper()
	c := newWithdrawals(t, n, 100*usd)
	c.credits(t) // the conversion of the deposit
	c.judged(t, c.Envs...)
	for _, e := range c.Envs {
		e.healthyWatch(t)
	}
	if c.pauseKind() != 0 {
		t.Fatal("paused at the start")
	}
	return c
}

// credits has Exchange apply Token's credits.
func (c *wdCluster) credits(t *testing.T) {
	t.Helper()
	c.deep(t)
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.CreditStep(ctx, e.L))
	}
	c.pipe(t)
	c.pipe(t)
	if cd, err := c.W.Exchange(0).CertDone(ctx, cert.ExchangeCredit, "0"); err != nil || cd.State == "none" {
		t.Fatalf("credit not applied: %+v %v (%s)", cd, err, c.W.LastRefusal())
	}
}

// claim has the vault pay Custody's record id.
func (c *wdCluster) claim(t *testing.T, id uint64) {
	t.Helper()
	w, ok := c.W.Record(id)
	if !ok {
		t.Fatalf("no record %d", id)
	}
	ids := make([]int, len(c.Envs))
	for i := range ids {
		ids[i] = i
	}
	claim := w.Claim()
	if err := c.W.Claim(claim, c.W.SignClaim(claim, ids...)); err != nil {
		t.Fatalf("claim: %v", err)
	}
}

// recorded burns amount and has Custody record it.
func (c *wdCluster) recorded(t *testing.T, amount units.CsUSDC) uint64 {
	t.Helper()
	id := c.burn(t, amount)
	c.deep(t)
	c.burnStep(t)
	c.pipe(t)
	c.pipe(t)
	if _, ok := c.W.Record(id); !ok {
		t.Fatalf("burn %d not recorded (%s)", id, c.W.LastRefusal())
	}
	return id
}

// ---- wrappers ------------------------------------------------------------------------------------

type healthBonds struct {
	contracts.Bonds
	h contracts.BondsHealth
}

func (b healthBonds) Health(context.Context) (contracts.BondsHealth, error) { return b.h, nil }

type wrongGenesis struct{ contracts.Exchange }

func (wrongGenesis) Genesis(context.Context) ([32]byte, bool, error) { return [32]byte{1}, true, nil }

type panicGenesis struct{ contracts.Exchange }

func (panicGenesis) Genesis(context.Context) ([32]byte, bool, error) { panic("boom") }

type noSupply struct{ contracts.Token }

func (noSupply) TotalSupply(context.Context) (units.CsUSDC, error) {
	return 0, errors.New("unreachable")
}

type channelsCustody struct {
	contracts.Custody
	change func([]contracts.ChannelEnd)
}

func (c channelsCustody) Channels(ctx context.Context) ([]contracts.ChannelEnd, error) {
	ends, err := c.Custody.Channels(ctx)
	if err == nil {
		c.change(ends)
	}
	return ends, err
}

type fullRegistry struct {
	contracts.Registry
	n int
}

func (r fullRegistry) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	list, err := r.Registry.Relayers(ctx)
	for i := range r.n {
		list = append(list, contracts.Relayer{ID: uint64(100 + i), NodeWallet: crowdWallet(uint64(100 + i)),
			Status: contracts.RelayerApplied, AppliedAtMs: 1})
	}
	return list, err
}

type replaying struct{ loops.Records }

func (replaying) Get(context.Context, archive.Source, uint64) (archive.Record, error) {
	return archive.Record{}, archive.ErrReplaying
}

type offFlag struct {
	contracts.Token
	at int64
}

func (o offFlag) Flag(context.Context, [32]byte, uint8) (contracts.Flag, error) {
	return contracts.Flag{Seq: 3, On: false, AtMs: o.at}, nil
}

// ---- tests ---------------------------------------------------------------------------------------

func TestHealthyCycleNoFailure(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	id := c.recorded(t, 10*usd)
	c.judged(t, c.Envs...)
	c.claim(t, id)
	c.finalize()
	c.judged(t, c.Envs...)
	for _, e := range c.Envs {
		e.healthyWatch(t)
		if e.L.Invariant != loops.InvariantHolds {
			t.Fatalf("invariant %d", e.L.Invariant)
		}
		if ok, why := loops.MayUnpauseToken(e.L); !ok {
			t.Fatal(why)
		}
	}
	if c.pauseKind() != 0 || c.vaultPaused(t) {
		t.Fatal("paused")
	}
}

// A claim above the delayed threshold waits in the vault's queue: it matches its record and is still owed.
func TestQueuedClaimIsNoFailure(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 3000*usd)
	id := c.recorded(t, 1500*usd)
	c.claim(t, id)
	c.finalize()
	c.judged(t, c.Envs...)
	c.Envs[0].healthyWatch(t)
}

func TestI1CountsUnrecordedRequests(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.burn(t, 10*usd)
	c.judged(t, c.Envs...)
	e := c.Envs[0]
	e.healthyWatch(t)
	if e.L.Invariant != loops.InvariantHolds {
		t.Fatalf("invariant %d", e.L.Invariant)
	}
	// 5 csUSDC from nothing: without the request in the sum it would still fit
	c.W.ForceMint(user(2), 5*usd)
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "i1") {
		t.Fatal("the request is not counted")
	}
}

func TestI1Broken(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	c.W.ForceMint(user(2), 1)
	c.jump(t, 20*time.Second)
	watch(t, e)
	// seen once, not yet at depth: no pause, no signing
	if e.L.WatchdogOK || c.pauseKind() != 0 || e.L.Invariant != loops.InvariantUnknown {
		t.Fatalf("at once: ok=%v kind=%d inv=%d", e.L.WatchdogOK, c.pauseKind(), e.L.Invariant)
	}
	c.jump(t, 20*time.Second)
	watch(t, e)
	if e.L.WatchdogOK || e.L.Invariant != loops.InvariantViolated || c.pauseKind() != 1 {
		t.Fatalf("ok=%v kind=%d inv=%d alarms=%v", e.L.WatchdogOK, c.pauseKind(), e.L.Invariant, e.L.Alarms)
	}
	found, _ := loops.RunWatchdog(ctx, e.L)
	i := slices.IndexFunc(found, func(f loops.Failure) bool { return f.Check == "i1" })
	if i < 0 || !found[i].Critical {
		t.Fatalf("%+v", found)
	}
}

// falsifiedBurn burns and relays to Custody, signed by signers, a Burn that pays another address.
func (c *wdCluster) falsifiedBurn(t *testing.T, signers ...int) uint64 {
	t.Helper()
	id := c.burn(t, 10*usd)
	b, _, err := c.W.Token(0).Burn(ctx, id)
	must(t, err)
	f, err := cert.NewBurn(id, b.Kind, b.From, common.HexToAddress("0x9999999999999999999999999999999999999999"),
		b.Amount, b.CreditsTo, b.Fallback)
	must(t, err)
	if _, err := c.W.Custody(0).Relay(ctx, c.W.Sign(f, signers...)); err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
	return id
}

func TestBurnRecordDiffers(t *testing.T) {
	t.Parallel()
	c := funded(t, 5)
	c.falsifiedBurn(t, 0, 1, 2)
	e := c.Envs[4]
	c.judged(t, e)
	found, _ := loops.RunWatchdog(ctx, e.L)
	c.turn(t, e)
	i := slices.IndexFunc(found, func(f loops.Failure) bool { return f.Check == "burn-record-differs" })
	if i < 0 || !found[i].Critical || c.pauseKind() == 0 {
		t.Fatalf("%+v kind %d", found, c.pauseKind())
	}
}

func TestUnknownClaim(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	claim := eip712.Claim{WithdrawalID: 7, To: evmUser, Amount: newBig(1_000_000)}
	if err := c.W.Claim(claim, c.W.SignClaim(claim, 0, 1, 2)); err != nil {
		t.Fatal(err)
	}
	c.finalize()
	e := c.Envs[0]
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "unknown-claim") || c.pauseKind() == 0 {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
}

func TestI23(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	if _, err := c.W.ToExchange(user(1), 10*usd, 0); err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
	c.judged(t, c.Envs[0])
	c.Envs[0].healthyWatch(t)
	c.W.ForceShortfall()
	watch(t, c.Envs[0])
	found, _ := loops.RunWatchdog(ctx, c.Envs[0].L)
	i := slices.IndexFunc(found, func(f loops.Failure) bool { return f.Check == "i23" })
	if i < 0 || !found[i].Critical {
		t.Fatalf("%+v", found)
	}
}

func TestShortfallsPauseTokenAndBlockUnpause(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	if _, err := c.W.ToExchange(user(1), 10*usd, 0); err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
	c.W.ForceShortfall()
	e := c.Envs[0]
	c.judged(t, e)
	if c.pauseKind() == 0 {
		t.Fatal("not paused", e.L.Alarms)
	}
	if ok, why := loops.MayUnpauseToken(e.L); ok || why != "shortfalls" {
		t.Fatal(ok, why)
	}
	if !slices.Contains(checksOf(t, e), "shortfalls") {
		t.Fatal(checksOf(t, e))
	}
}

func TestCopyLagAlarmThenPause(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	set := c.rotatedMember(t, 2)
	signed := c.W.Sign(set, 0, 1, 2)
	for _, target := range cert.Targets(set) {
		if target == cert.TargetAttest {
			continue
		}
		if _, err := c.W.Ten(0).Target(target).Relay(ctx, signed); err != nil {
			t.Fatalf("%s: %v (%s)", target, err, c.W.LastRefusal())
		}
	}
	e := c.Envs[0]
	c.judged(t, e)
	c.jump(t, 58*time.Minute)
	watch(t, e)
	if e.alarm(loops.AlarmCopyLag) {
		t.Fatal("alarm at 59 minutes")
	}
	c.jump(t, 2*time.Minute)
	watch(t, e)
	if !e.alarm(loops.AlarmCopyLag) || len(failures(e)) != 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
	c.jump(t, 23*time.Hour)
	watch(t, e)
	if !slices.Contains(checksOf(t, e), "copies") || c.pauseKind() == 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
}

func TestUnbondedOrUnboundPausesAtOnce(t *testing.T) {
	t.Parallel()
	w := [32]byte{9}
	t.Run("unbonded", func(t *testing.T) {
		c := funded(t, 3)
		e := c.Envs[0]
		e.L.Ten.Bonds = healthBonds{e.L.Ten.Bonds, contracts.BondsHealth{Unbonded: [][32]byte{w}}}
		watch(t, e)
		if c.pauseKind() == 0 || e.L.WatchdogOK {
			t.Fatalf("%v", e.L.Alarms)
		}
	})
	t.Run("one unbound key alarms only", func(t *testing.T) {
		c := funded(t, 3)
		e := c.Envs[0]
		e.L.Ten.Bonds = healthBonds{e.L.Ten.Bonds, contracts.BondsHealth{UnboundKeys: [][32]byte{w}}}
		watch(t, e)
		if !e.alarm(loops.AlarmUnboundKeys) || c.pauseKind() != 0 || !e.L.WatchdogOK {
			t.Fatalf("%v", e.L.Alarms)
		}
	})
	t.Run("T unbound keys pause", func(t *testing.T) {
		c := funded(t, 3)
		e := c.Envs[0]
		e.L.Ten.Bonds = healthBonds{e.L.Ten.Bonds, contracts.BondsHealth{UnboundKeys: [][32]byte{w, {8}, {7}}}}
		watch(t, e)
		if c.pauseKind() == 0 || e.L.WatchdogOK {
			t.Fatalf("%v", e.L.Alarms)
		}
	})
}

func TestRecordsSLA(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	id := c.burn(t, 10*usd)
	e := c.Envs[0]
	c.judged(t, e)
	c.jump(t, 61*time.Minute)
	watch(t, e)
	if !e.alarm(loops.AlarmRelayLag) || len(failures(e)) != 0 || !e.L.WatchdogOK {
		t.Fatalf("%v", e.L.Alarms)
	}
	report, err := loops.AlignmentReport(ctx, e.L)
	must(t, err)
	i := slices.IndexFunc(report, func(a loops.Alignment) bool { return a.Channel == "burns" })
	if i < 0 || !slices.Contains(report[i].Missing, strconv.FormatUint(id, 10)) || report[i].Lag != 1 ||
		report[i].OldestMissingMs == 0 {
		t.Fatalf("%+v", report)
	}
	c.jump(t, 23*time.Hour)
	log := e.logged()
	watch(t, e)
	if !criticalLag(log.String(), "burns") || len(failures(e)) != 0 || c.pauseKind() != 0 || !e.L.WatchdogOK {
		t.Fatalf("%v", e.L.Alarms)
	}
}

func TestFinalAnswerCountsAsDelivered(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	id := strconv.FormatUint(c.burn(t, 10*usd), 10)
	e := c.Envs[0]
	must(t, e.Store.SetRelayState(cert.Burn, id, cert.TargetCustody, store.RelayRec{State: store.RelayFinal,
		Answer: "done"}))
	c.judged(t, e)
	c.jump(t, 25*time.Hour)
	watch(t, e)
	if e.alarm(loops.AlarmRelayLag) || c.pauseKind() != 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
	keys, err := loops.MissingKeys(ctx, e.L, "burns")
	must(t, err)
	if slices.Contains(keys, id) {
		t.Fatal(keys)
	}
}

func TestGenesisMismatch(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	e.L.Ten.Exchange = wrongGenesis{e.L.Ten.Exchange}
	watch(t, e)
	found, _ := loops.RunWatchdog(ctx, e.L)
	i := slices.IndexFunc(found, func(f loops.Failure) bool { return f.Check == "genesis" })
	if i < 0 || !found[i].Critical || c.pauseKind() == 0 {
		t.Fatalf("%+v", found)
	}
}

func TestFailurePausesTokenAndVaultOnce(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	c.W.ForceMint(user(2), 1)
	c.judged(t, e)
	p := c.W.PauseState()
	if p.Kind != 1 || p.By != e.L.Self.NodeWallet {
		t.Fatalf("%+v %v", p, e.L.Alarms)
	}
	if !c.vaultPaused(t) {
		t.Fatal("the vault is not paused", e.L.Alarms)
	}
	head := e.L.Finalized
	_, deadline, _, ok, err := e.Store.PauseSig(e.L.Self.Signer, 1)
	must(t, err)
	if !ok || deadline > head.Time+3600 || deadline <= head.Time-3600 {
		t.Fatalf("deadline %d at %d", deadline, head.Time)
	}
	c.judged(t, e)
	if again := c.W.PauseState(); again != p {
		t.Fatalf("paused again: %+v", again)
	}
	if _, _, _, ok, err := e.Store.PauseSig(e.L.Self.Signer, 2); err != nil || ok {
		t.Fatal("a second signature", err)
	}
	files := evidence(t, e)
	if len(files) != 1 || files[0].Check != "i1" {
		t.Fatalf("%+v", files)
	}
}

func TestEscalateOnlyCritical(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	a, b := c.Envs[0], c.Envs[1]
	for _, e := range []*env{a, b} {
		c.jump(t, time.Minute) // the node shows the other's call
		e.L.Ten.Bonds = healthBonds{e.L.Ten.Bonds, contracts.BondsHealth{Unbonded: [][32]byte{{9}}}}
		watch(t, e)
	}
	if c.pauseKind() != 1 {
		t.Fatalf("%+v", c.W.PauseState())
	}
	c.W.ForceMint(user(2), 1)
	c.judged(t, b)
	c.turn(t, b)
	if c.pauseKind() != 2 {
		t.Fatalf("%+v %v", c.W.PauseState(), b.L.Alarms)
	}
}

func TestPauseLimitSevenDaysPerNodeWallet(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	c.W.ForceMint(user(2), 1)
	c.judged(t, e)
	if c.pauseKind() != 1 {
		t.Fatal(e.L.Alarms)
	}
	c.finalize()
	c.unpause(t)
	c.jump(t, 6*24*time.Hour)
	c.judged(t, e)
	if c.pauseKind() != 0 || e.L.WatchdogOK {
		t.Fatalf("%+v %v", c.W.PauseState(), e.L.Alarms)
	}
	if _, _, _, ok, err := e.Store.PauseSig(e.L.Self.Signer, 2); err != nil || ok {
		t.Fatal("a second vault signature", err)
	}
	// a store that lost the date still finds the call in Token's history
	must(t, e.Store.SetCursor("lastPause.token", 0))
	c.judged(t, e)
	if c.pauseKind() != 0 || e.alarm("pause-refused") {
		t.Fatalf("%v", e.L.Alarms)
	}
}

func TestMintMismatchFullPauseAndRenewal(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.W.ForceMintConflict(0)
	r1, r2, r3 := c.Envs[0], c.Envs[1], c.Envs[2]
	watch(t, r1)
	if c.pauseKind() != 1 {
		t.Fatalf("%+v %v", c.W.PauseState(), r1.L.Alarms)
	}
	if ok, why := loops.MayUnpauseToken(r1.L); ok || why != "mint-mismatch" {
		t.Fatal(ok, why)
	}
	watch(t, r2)
	c.turn(t, r2)
	p := c.W.PauseState()
	if p.Kind != 2 {
		t.Fatalf("%+v %v", p, r2.L.Alarms)
	}
	// not yet its last hour
	c.jump(t, 70*time.Hour)
	watch(t, r3)
	if c.W.PauseState().FullUntilMs != p.FullUntilMs {
		t.Fatal("renewed early")
	}
	c.jump(t, 75*time.Minute)
	must(t, r3.L.Refresh(ctx))
	must(t, loops.EscalateFull(ctx, r3.L))
	if got := c.W.PauseState(); got.FullUntilMs <= p.FullUntilMs {
		t.Fatalf("%+v was %+v %v", got, p, r3.L.Alarms)
	}
}

func TestSlashWithheldAlarm(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	to := c.W.Identities[0].Submitter.Address()
	claim := eip712.Claim{WithdrawalID: 102, To: to, Amount: newBig(1)}
	id, err := c.W.Custody(0).ProveFalseSignature(ctx, contracts.Proof{ID: 102, To: to, Amount: 1,
		Sig: c.W.SignClaim(claim, 2)[0]})
	if err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
	e := c.Envs[0]
	c.judged(t, e)
	c.jump(t, 61*time.Minute)
	watch(t, e)
	if !e.alarm(loops.AlarmSlashWithheld) || len(failures(e)) != 0 || c.pauseKind() != 0 {
		t.Fatalf("%d %v", id, e.L.Alarms)
	}
}

// fabricated relays to Bonds a FalseClaim of a record Custody never had.
func (c *wdCluster) fabricated(t *testing.T) {
	t.Helper()
	rec := contracts.FalseClaimRec{FalseID: 0, Signer: c.W.Identities[2].Signer.Address(), WithdrawalID: 9,
		ClaimHash: [32]byte{1}, Prover: c.W.Identities[1].NodeWallet, ProvedAt: uint64(c.W.NowMs())}
	if _, err := c.W.Bonds(0).Relay(ctx, c.W.Sign(rec.Fact(), 0, 1)); err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
}

func TestFabricatedSlashPauses(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.fabricated(t)
	e := c.Envs[0]
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "fabricated-slash") || c.pauseKind() == 0 || !c.vaultPaused(t) {
		t.Fatalf("%v", e.L.Alarms)
	}
	if files := evidence(t, e); !slices.ContainsFunc(files, func(f evFile) bool { return f.Check == "fabricated-slash" }) {
		t.Fatalf("%+v", files)
	}
}

// genuine is a slash of relayer 2 with its record in Custody.
func (c *wdCluster) genuine(t *testing.T) contracts.FalseClaimRec {
	t.Helper()
	id := c.slashed(t, 2)
	rec, ok, err := c.W.Custody(0).FalseClaim(ctx, id)
	must(t, err)
	if !ok {
		t.Fatal("no record")
	}
	return rec
}

func TestEvictedGenuineSlashNoAlarm(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	rec := c.genuine(t)
	e := c.Envs[0]
	e.L.Ten.Custody = evictedCustody{e.L.Ten.Custody}
	real := e.L.Records
	e.L.Records = replaying{real}
	c.judged(t, e)
	// an unjudged slash is not judged: no verdict, no failure of its own
	if slices.Contains(checksOf(t, e), "fabricated-slash") || e.L.WatchdogOK || e.alarm(loops.AlarmWatchdogUnreadable) {
		t.Fatalf("waiting: %v", e.L.Alarms)
	}
	e.L.Records = falseClaimArchive{real, rec}
	c.judged(t, e)
	if slices.Contains(checksOf(t, e), "fabricated-slash") {
		t.Fatalf("genuine: %v", e.L.Alarms)
	}
}

func TestEvictedSlashDiffersFromArchive(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	rec := c.genuine(t)
	rec.Signer = c.W.Identities[0].Signer.Address()
	e := c.Envs[0]
	e.L.Ten.Custody = evictedCustody{e.L.Ten.Custody}
	e.L.Records = falseClaimArchive{e.L.Records, rec}
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "fabricated-slash") || c.pauseKind() == 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
}

func TestSignedBurnRemoved(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	f, err := cert.NewBurn(40, 0, user(1), evmUser, usd, [32]byte{}, common.Address{})
	must(t, err)
	must(t, e.Store.RecordCert(cert.Burn, "40", f.StructHash(c.W.Bridge()), [65]byte{1}, e.L.Clock.Now().UnixMilli()))
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "signed-burn-removed") || c.pauseKind() == 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
}

func TestDecisionAgeAlarms(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	for _, e := range c.Envs {
		c.wireAll(e)
	}
	id := c.govern(t, "param", "bridgeFee", "0.06")
	e := c.Envs[0]
	watch(t, e)
	c.jump(t, 10*24*time.Hour)
	watch(t, e)
	if !e.alarm(loops.AlarmDecisionUndelivered) || e.alarm(pipeline.AlarmDecisionExpired) {
		t.Fatalf("%d %v", id, e.L.Alarms)
	}
	c.jump(t, 4*24*time.Hour)
	watch(t, e)
	if !e.alarm(pipeline.AlarmDecisionExpired) || len(failures(e)) != 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
}

func TestApplicationsFullAlarm(t *testing.T) {
	t.Parallel()
	for _, n := range []int{8, 7} {
		c := funded(t, 3)
		e := c.Envs[0]
		e.L.Ten.Registry = fullRegistry{e.L.Ten.Registry, n}
		watch(t, e)
		if e.alarm(loops.AlarmApplicationsFull) {
			t.Fatal("at once")
		}
		c.jump(t, 24*time.Hour+time.Minute)
		watch(t, e)
		if e.alarm(loops.AlarmApplicationsFull) != (n == 8) || len(failures(e)) != 0 || c.pauseKind() != 0 {
			t.Fatalf("%d %v", n, e.L.Alarms)
		}
	}
}

func TestFlagOffUnrelayedAlarm(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	e.L.Ten.Token = offFlag{e.L.Ten.Token, c.W.NowMs()}
	c.jump(t, 24*24*time.Hour)
	watch(t, e)
	if e.alarm(loops.AlarmFlagOffUnrelayed) {
		t.Fatal("at 24 days")
	}
	c.jump(t, 24*time.Hour+time.Minute)
	watch(t, e)
	if !e.alarm(loops.AlarmFlagOffUnrelayed) || len(failures(e)) != 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
}

// longRegistry is a Registry of n relayers more, the last one of wallet last.
type longRegistry struct {
	contracts.Registry
	n    int
	last [32]byte
}

func (r longRegistry) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	list, err := r.Registry.Relayers(ctx)
	for i := range r.n {
		w := [32]byte{0xee, byte(i >> 8), byte(i)}
		if i == r.n-1 {
			w = r.last
		}
		list = append(list, contracts.Relayer{ID: uint64(1000 + i), NodeWallet: w})
	}
	return list, err
}

// flagReads counts the readings of Token's flags; the one of off is an old off flag, all others were never set.
type flagReads struct {
	contracts.Token
	off  [32]byte
	atMs int64
	n    *atomic.Int64
}

func (f flagReads) Flag(_ context.Context, n [32]byte, _ uint8) (contracts.Flag, error) {
	f.n.Add(1)
	if n == f.off {
		return contracts.Flag{Seq: 1, AtMs: f.atMs}, nil
	}
	return contracts.Flag{}, nil
}

// With many relayers the check of the flags reads a few in each run and goes on from there, and what it found is said
// in every run until it is seen settled (epoch 52126256443: it began anew each time and never came to the end).
func TestFlagCheckGoesOnWhereItStopped(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	last := [32]byte{0xef, 1}
	var reads atomic.Int64
	e.L.Ten.Registry = longRegistry{e.L.Ten.Registry, 40, last}
	f := flagReads{e.L.Ten.Token, last, c.W.NowMs(), &reads}
	e.L.Ten.Token = f
	c.jump(t, 25*24*time.Hour+time.Minute)
	runs := 0
	for ; runs < 15 && !e.alarm(loops.AlarmFlagOffUnrelayed); runs++ {
		before := reads.Load()
		watch(t, e)
		if n := reads.Load() - before; n > 20 {
			t.Fatalf("%d flags of Token read in one run", n)
		}
	}
	if runs < 2 || runs == 15 {
		t.Fatalf("said after %d runs", runs)
	}
	for range 12 {
		watch(t, e)
		if !e.alarm(loops.AlarmFlagOffUnrelayed) {
			t.Fatal("not said in a run that read others")
		}
	}
	f.off = [32]byte{}
	e.L.Ten.Token = f
	for range 15 {
		watch(t, e)
	}
	if e.alarm(loops.AlarmFlagOffUnrelayed) {
		t.Fatal("still said once settled")
	}
}

func TestStopsSigningExceptBurnSetAndLowering(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	c.W.ForceMint(user(2), 1)
	c.judged(t, e)
	for _, ty := range []cert.Type{cert.Mint, cert.ExchangeCredit, cert.Payout} {
		if e.L.CanSign(ty, false) {
			t.Fatal(ty)
		}
	}
	if !e.L.CanSign(cert.Burn, false) || !e.L.CanSign(cert.SignerSet, false) || !e.L.CanSign(cert.Decision, true) ||
		e.L.CanSign(cert.Decision, false) {
		t.Fatal("exceptions")
	}
}

func TestPeriodsFollowBlockTimeNotWallClock(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	c.W.ForceMint(user(2), 1)
	c.jump(t, 20*time.Second)
	watch(t, e)
	c.jump(t, 20*time.Second)
	e.L.Clock = ahead{e.L.Clock, 10 * time.Minute}
	watch(t, e)
	_, deadline, _, ok, err := e.Store.PauseSig(e.L.Self.Signer, 1)
	must(t, err)
	if !ok || deadline > e.L.Finalized.Time+3600 || deadline <= e.L.Finalized.Time {
		t.Fatalf("%d %v", deadline, e.L.Finalized.Time)
	}
	files := evidence(t, e)
	if len(files) != 1 || files[0].AtMs != e.L.Health.HeadTimeMs {
		t.Fatalf("%+v head %d", files, e.L.Health.HeadTimeMs)
	}
}

func TestSignPause(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	now := e.L.Finalized.Time
	for _, deadline := range []uint64{now, now + 3601} {
		if _, err := loops.SignPause(e.L, 1, deadline); err == nil {
			t.Fatal("signed", deadline)
		}
	}
	sig, err := loops.SignPause(e.L, 1, now+3600)
	must(t, err)
	if sig == ([65]byte{}) {
		t.Fatal("no signature")
	}
}

// ---- channels --------------------------------------------------------------------------------

func TestChannelMismatchAtEqualCountersAlarmsNoPause(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.recorded(t, 10*usd)
	c.judged(t, c.Envs[0])
	c.Envs[0].healthyWatch(t)
	c.W.CorruptChannel("burns")
	e := c.Envs[0]
	watch(t, e)
	if !e.alarm(loops.AlarmChannelMismatch) || len(failures(e)) != 0 || !e.L.WatchdogOK || c.pauseKind() != 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
	if files := evidence(t, e); len(files) != 1 || files[0].Check != loops.AlarmChannelMismatch {
		t.Fatalf("%+v", files)
	}
}

func TestChannelLagAlarmAndAccAtDifferentCounters(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	for _, lag := range []struct {
		by    uint64
		alarm bool
	}{{1, false}, {64, false}, {65, true}} {
		e := c.Envs[0]
		was := e.L.Ten.Custody
		e.L.Ten.Custody = channelsCustody{was, func(ends []contracts.ChannelEnd) {
			for i := range ends {
				if ends[i].Channel == "burns" {
					ends[i].Counter, ends[i].Acc = 100-lag.by, [32]byte{1}
				}
			}
		}}
		was2 := e.L.Ten.Token
		e.L.Ten.Token = channelsOf{was2, "burns", 100}
		watch(t, e)
		if e.alarm(loops.AlarmChannelLag) != lag.alarm || e.alarm(loops.AlarmChannelMismatch) || c.pauseKind() != 0 {
			t.Fatalf("lag %d: %v", lag.by, e.L.Alarms)
		}
		e.L.Ten.Custody, e.L.Ten.Token = was, was2
	}
}

type channelsOf struct {
	contracts.Token
	name  string
	count uint64
}

func (c channelsOf) Channels(ctx context.Context) ([]contracts.ChannelEnd, error) {
	ends, err := c.Token.Channels(ctx)
	for i := range ends {
		if ends[i].Channel == c.name {
			ends[i].Counter = c.count
		}
	}
	return ends, err
}

// ---- independence and outsiders ------------------------------------------------------------------

func TestUnreadableIsNoFailure(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	e.L.Ten.Token = noSupply{e.L.Ten.Token}
	c.judged(t, e)
	if e.L.WatchdogOK || e.L.Invariant != loops.InvariantUnknown || len(failures(e)) != 0 || c.pauseKind() != 0 ||
		!e.alarm(loops.AlarmWatchdogUnreadable) || e.alarm(loops.AlarmWatchdogBlind) {
		t.Fatalf("%v", e.L.Alarms)
	}
	c.jump(t, time.Hour)
	watch(t, e)
	if !e.alarm(loops.AlarmWatchdogBlind) || c.pauseKind() != 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
}

func TestPanickingCheckHidesNothing(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	e.L.Ten.Exchange = panicGenesis{e.L.Ten.Exchange}
	e.L.Ten.Bonds = healthBonds{e.L.Ten.Bonds, contracts.BondsHealth{Unbonded: [][32]byte{{9}}}}
	watch(t, e)
	if c.pauseKind() == 0 || e.L.WatchdogOK {
		t.Fatalf("%v", e.L.Alarms)
	}
}

// What anyone can do for little: many small burns, a claim nobody signed, a deposit no certificate takes.
func TestOutsiderInputsNeitherPauseNorBlind(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 3000*usd)
	for range 130 {
		c.burn(t, 5*usd+50_000)
	}
	claim := eip712.Claim{WithdrawalID: 3, To: evmUser, Amount: newBig(1)}
	if err := c.W.Claim(claim, [][65]byte{{1}}); err == nil {
		t.Fatal("an unsigned claim passed")
	}
	c.W.DepositOld(user(3), 5*usd, 1<<63)
	c.finalize()
	e := c.Envs[0]
	c.judged(t, e)
	e.healthyWatch(t)
	if c.pauseKind() != 0 {
		t.Fatal("paused")
	}
}

// ---- small things ---------------------------------------------------------------------------

type ahead struct {
	clock.Clock
	by time.Duration
}

func (a ahead) Now() time.Time { return a.Clock.Now().Add(a.by) }

type evFile = publish.Evidence

// evidence is every evidence file e has published.
func evidence(t *testing.T, e *env) (out []evFile) {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(e.PubDir, "*", "*", "evidence", "*.json"))
	must(t, err)
	for _, n := range names {
		data, err := os.ReadFile(n)
		must(t, err)
		var f evFile
		must(t, json.Unmarshal(data, &f))
		out = append(out, f)
	}
	return out
}

func newBig(v int64) *big.Int { return big.NewInt(v) }

// wireAll gives e the archive, without withdrawals.
func (c *cluster) wireAll(e *env) { (&wcluster{cluster: c}).wire(e) }

// ---- what cannot be read holds no pause back ------------------------------------------------------

type downSource struct{ evm.Source }

func (downSource) FinalizedHeader(context.Context) (*types.Header, error) {
	return nil, errors.New("down")
}

// countedPauses counts the pauses sent, and refuses the first refuse of them.
type countedPauses struct {
	contracts.Token
	sent   *int
	refuse int
}

func (c countedPauses) PauseCall(ctx context.Context, reason string) error {
	*c.sent++
	if *c.sent <= c.refuse {
		return contracts.ErrRefused
	}
	return c.Token.PauseCall(ctx, reason)
}

type failingHistory struct{ credits.Chain }

func (failingHistory) ContractTxs(context.Context, [32]byte, int64, int64) ([]credits.ContractTx, error) {
	return nil, errors.New("no history")
}

// endless is a history that anyone has made longer than is read.
type endless struct {
	credits.Chain
	now int64
}

func (h endless) ContractTxs(context.Context, [32]byte, int64, int64) ([]credits.ContractTx, error) {
	rows := make([]credits.ContractTx, 100)
	for i := range rows {
		rows[i].TimeMs = h.now
	}
	return rows, nil
}

func TestPauseWhenRefreshFailsAndPolygonIsDown(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.W.ForceMintConflict(0)
	e := c.Envs[0]
	down, err := evm.NewMulti([]evm.Source{downSource{c.W.Source(0)}, downSource{c.W.Source(1)}})
	must(t, err)
	e.L.Polygon = down
	if err := e.L.Refresh(ctx); err == nil {
		t.Fatal("refreshed")
	}
	_ = loops.WatchdogStep(ctx, e.L) // the vault's pause fails, and says so
	if c.pauseKind() != 1 {
		t.Fatalf("%v", e.L.Alarms)
	}
}

func TestRefusedPauseSentAgainAfterBackoff(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	sent := 0
	e.L.Ten.Token = countedPauses{e.L.Ten.Token, &sent, 1}
	e.L.Ten.Bonds = healthBonds{e.L.Ten.Bonds, contracts.BondsHealth{Unbonded: [][32]byte{{9}}}}
	e.L.Chain = failingHistory{e.L.Chain}
	must(t, e.L.Refresh(ctx))
	if err := loops.WatchdogStep(ctx, e.L); err == nil || sent != 1 {
		t.Fatal(sent, err)
	}
	c.jump(t, time.Minute)
	watch(t, e)
	if sent != 1 {
		t.Fatal("no backoff", sent)
	}
	c.jump(t, 10*time.Minute)
	watch(t, e)
	if sent != 2 || c.pauseKind() != 1 {
		t.Fatal(sent, e.L.Alarms)
	}
}

func TestPauseSentWhenHistoryIsTooLong(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	e.L.Ten.Bonds = healthBonds{e.L.Ten.Bonds, contracts.BondsHealth{Unbonded: [][32]byte{{9}}}}
	e.L.Chain = endless{e.L.Chain, c.W.NowMs()}
	watch(t, e)
	if c.pauseKind() != 1 {
		t.Fatalf("%v", e.L.Alarms)
	}
}

func TestCorruptStateStopsNoPause(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	must(t, e.Store.PutReport("watchdog/state", []byte("{")))
	e.L.Ten.Bonds = healthBonds{e.L.Ten.Bonds, contracts.BondsHealth{Unbonded: [][32]byte{{9}}}}
	watch(t, e)
	if c.pauseKind() != 1 || e.L.WatchdogOK {
		t.Fatalf("%v", e.L.Alarms)
	}
}

type oneShortfall struct{ contracts.Token }

func (oneShortfall) Shortfalls(context.Context) (contracts.Shortfalls, error) {
	return contracts.Shortfalls{Count: 1}, nil
}

func (oneShortfall) Accounts(context.Context) (contracts.Accounts, error) {
	return contracts.Accounts{}, errors.New("unreachable")
}

func TestCountedShortfallPausesWhenAccountsUnreadable(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	e.L.Ten.Token = oneShortfall{e.L.Ten.Token}
	watch(t, e)
	if ok, why := loops.MayUnpauseToken(e.L); c.pauseKind() != 1 || ok || why != "shortfalls" {
		t.Fatal(why, e.L.Alarms)
	}
}

func TestMayUnpauseIsOfTheLastRunOnly(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	if ok, why := loops.MayUnpauseToken(e.L); !ok {
		t.Fatal(why)
	}
	must(t, e.L.Refresh(ctx))
	if ok, _ := loops.MayUnpauseToken(e.L); ok {
		t.Fatal("answers from the run before the refresh")
	}
	watch(t, e)
	e.L.Ten.Token = unreadableToken{e.L.Ten.Token}
	_ = loops.WatchdogStep(ctx, e.L)
	if ok, why := loops.MayUnpauseToken(e.L); ok || !strings.HasPrefix(why, "unknown") {
		t.Fatal(why)
	}
}

type unreadableToken struct{ contracts.Token }

func (unreadableToken) Shortfalls(context.Context) (contracts.Shortfalls, error) {
	return contracts.Shortfalls{}, errors.New("unreachable")
}

// ---- what was signed ---------------------------------------------------------------------------

// A burn removed long ago is found among many newer ones, over more than one run, and stays found.
func TestSignedWalkReachesTheOldestAndKeepsIt(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	now := e.L.Clock.Now().UnixMilli()
	record := func(id uint64, f cert.Fact, at int64) {
		must(t, e.Store.RecordCert(cert.Burn, strconv.FormatUint(id, 10), f.StructHash(c.W.Bridge()), [65]byte{1}, at))
	}
	gone, err := cert.NewBurn(5000, 0, user(1), evmUser, usd, [32]byte{}, common.Address{})
	must(t, err)
	record(5000, gone, now-int64(time.Hour/time.Millisecond))
	for range 15 {
		c.burn(t, 5*usd+50_000)
	}
	for id := range uint64(15) {
		b, ok, err := c.W.Token(0).Burn(ctx, id)
		must(t, err)
		if !ok {
			t.Fatal("no burn", id)
		}
		record(id, b.Fact(), now+int64(id))
	}
	e.L.SetSignedPerRun(5)
	found := func() bool { return slices.Contains(checksOf(t, e), "signed-burn-removed") }
	c.jump(t, 20*time.Second)
	for range 4 {
		watch(t, e)
		c.jump(t, 20*time.Second)
	}
	for range 4 {
		watch(t, e)
		if !found() || e.L.WatchdogOK {
			t.Fatalf("%v", e.L.Alarms)
		}
		c.jump(t, 20*time.Second)
	}
}

// ---- mints that cannot be judged -----------------------------------------------------------------

type wdMint = contracts.Mint

type noOrders struct{ wdMint }

func (noOrders) Order(context.Context, uint64) (o contracts.OrderRecord, ok bool, err error) {
	return o, false, nil
}

type evictedMint struct{ wdMint }

func (m evictedMint) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	r, err := m.wdMint.MintRecord(ctx, id)
	if r.Status == 1 {
		r = contracts.MintRecord{ID: id, Status: 2}
	}
	return r, err
}

func TestMintWithoutDepositEventIsNotJudged(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	must(t, e.Store.PutReport("watchdog/ledger", []byte(`{"depositBlock":999999999999}`)))
	watch(t, e)
	if e.L.WatchdogOK || len(failures(e)) != 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
	watch(t, e) // the logs are read again
	e.healthyWatch(t)
}

func TestEvictedMintRecords(t *testing.T) {
	t.Parallel()
	fresh := func(t *testing.T) (*wdCluster, *env) {
		c := funded(t, 3)
		e := c.Envs[0]
		must(t, e.Store.PutReport("watchdog/ledger", []byte(`{}`)))
		e.L.Ten.Mint = evictedMint{e.L.Ten.Mint}
		return c, e
	}
	t.Run("archive not complete", func(t *testing.T) {
		_, e := fresh(t)
		watch(t, e)
		if e.alarm(loops.AlarmMintUnverified) || e.L.WatchdogOK || len(failures(e)) != 0 {
			t.Fatalf("%v", e.L.Alarms)
		}
	})
	// a mint of this ledger's time is compared with the order Mint still holds
	t.Run("no archived record, the order held", func(t *testing.T) {
		_, e := fresh(t)
		must(t, e.Store.SetCursor("nextMintToReport", 1))
		watch(t, e)
		if e.alarm(loops.AlarmMintUnverified) || !e.L.WatchdogOK {
			t.Fatalf("%v", e.L.Alarms)
		}
	})
	t.Run("no archived record of a mint before the ledger", func(t *testing.T) {
		_, e := fresh(t)
		must(t, e.Store.PutReport("watchdog/ledger", []byte(`{"mintSince":1}`)))
		e.L.Ten.Mint = noOrders{e.L.Ten.Mint.(wdMint)}
		must(t, e.Store.SetCursor("nextMintToReport", 1))
		watch(t, e)
		if !e.alarm(loops.AlarmMintUnverified) || !e.L.WatchdogOK {
			t.Fatalf("%v", e.L.Alarms)
		}
	})
	t.Run("unreadable record", func(t *testing.T) {
		_, e := fresh(t)
		must(t, e.Store.PutRecord("mints", 0, []byte("{"), 0, true))
		watch(t, e)
		watch(t, e)
		if e.L.WatchdogOK || e.alarm(loops.AlarmMintUnverified) || len(failures(e)) != 0 {
			t.Fatalf("%v", e.L.Alarms)
		}
	})
	t.Run("another hash", func(t *testing.T) {
		c, e := fresh(t)
		must(t, e.Store.PutRecord("mints", 0, []byte(`{"ID":0,"Status":1,"Hash":[1`+strings.Repeat(",0", 31)+`]}`),
			0, true))
		c.judged(t, e)
		if !slices.Contains(checksOf(t, e), "mint-hash") || c.pauseKind() == 0 {
			t.Fatalf("%v", e.L.Alarms)
		}
	})
}

// ---- channels known by this relayer's certificates -----------------------------------------------

func TestSignedRecordNeverDeliveredLags(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	must(t, e.Store.RecordFact(store.CertRecord{Type: cert.Slashed, Key: "7", Hash: [32]byte{1},
		AtMs: e.L.Clock.Now().UnixMilli(), Targets: 1 << cert.TargetRegistry}))
	must(t, e.Store.SetCertSig(cert.Slashed, "7", [32]byte{1}, [65]byte{1}))
	watch(t, e)
	c.jump(t, 61*time.Minute)
	watch(t, e)
	if !e.alarm(loops.AlarmRelayLag) {
		t.Fatalf("%v", e.L.Alarms)
	}
	c.jump(t, 23*time.Hour)
	log := e.logged()
	watch(t, e)
	if !criticalLag(log.String(), "slashes") || len(failures(e)) != 0 || c.pauseKind() != 0 || !e.L.WatchdogOK {
		t.Fatalf("%v", e.L.Alarms)
	}
}

// ---- mints, orders and the queue ------------------------------------------------------------------

type changedMint struct {
	wdMint
	record func(uint64, contracts.MintRecord) contracts.MintRecord
	orders bool
	top    uint64 // one past the highest id it makes up a record for: a mint raises Mint's above
}

func (m changedMint) Window(ctx context.Context) (contracts.Window, error) {
	w, err := m.wdMint.Window(ctx)
	w.MintedAbove = max(w.MintedAbove, m.top)
	return w, err
}

func (m changedMint) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	r, err := m.wdMint.MintRecord(ctx, id)
	return m.record(id, r), err
}

func (m changedMint) Order(ctx context.Context, id uint64) (contracts.OrderRecord, bool, error) {
	if !m.orders {
		return contracts.OrderRecord{}, false, nil
	}
	return m.wdMint.Order(ctx, id)
}

// changed is a funded cluster whose first relayer reads Mint through record, from a clean ledger.
func changed(t *testing.T, orders bool, record func(uint64, contracts.MintRecord) contracts.MintRecord) (*wdCluster,
	*env) {
	t.Helper()
	c := funded(t, 3)
	e := c.Envs[0]
	must(t, e.Store.PutReport("watchdog/ledger", []byte(`{}`)))
	e.L.Ten.Mint = changedMint{e.L.Ten.Mint, record, orders, 2}
	return c, e
}

func (c *wdCluster) pausedFor(t *testing.T, e *env, check string) {
	t.Helper()
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), check) || c.pauseKind() == 0 {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
}

func TestMintBeyondDeposits(t *testing.T) {
	t.Parallel()
	c, e := changed(t, true, func(id uint64, r contracts.MintRecord) contracts.MintRecord {
		if id == 1 {
			return contracts.MintRecord{ID: 1, Status: 1, Hash: [32]byte{1}}
		}
		return r
	})
	c.pausedFor(t, e, "mint-beyond-deposits")
}

func TestMintHashDiffers(t *testing.T) {
	t.Parallel()
	c, e := changed(t, true, func(id uint64, r contracts.MintRecord) contracts.MintRecord {
		if r.Status == 1 {
			r.Hash = [32]byte{1}
		}
		return r
	})
	c.pausedFor(t, e, "mint-hash")
}

func TestOrderDiffers(t *testing.T) {
	t.Parallel()
	// Token applied the order of deposit 0, and Mint holds neither it nor a mint
	c, e := changed(t, false, func(id uint64, r contracts.MintRecord) contracts.MintRecord {
		return contracts.MintRecord{ID: id}
	})
	c.pausedFor(t, e, "order-differs")
}

type strangeQueue struct{ evm.VaultReader }

func (q strangeQueue) QueueRange(_ context.Context, from uint64, _ int, _ uint64) ([]evm.QueuedClaim, uint64,
	error) {
	if from > 0 {
		return nil, 1, nil
	}
	return []evm.QueuedClaim{{ID: 40, To: evmUser, Amount: newBig(1)}}, 1, nil
}

func TestQueuedClaimWithoutRecord(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	e.L.Vault = strangeQueue{e.L.Vault}
	c.pausedFor(t, e, "queue")
}

// Review F3-5: the hour of watchdog-blind is counted on this relayer's clock. Counted in the node's time, a node that
// is down or whose head stands still never reached it: the watchdog was blind in silence for as long as the outage.
func TestBlindIsCountedWhileTheNodeStandsStill(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	e.L.Ten.Token = noSupply{e.L.Ten.Token}
	own := &clock.Fake{T: c.W.Clock.Now()} // the world's clock is the node's time
	e.L.Clock = own
	c.judged(t, e)
	if !e.alarm(loops.AlarmWatchdogUnreadable) || e.alarm(loops.AlarmWatchdogBlind) {
		t.Fatalf("%v", e.L.Alarms)
	}
	// an hour passes here, and the node makes no block
	own.Advance(time.Hour)
	_ = e.L.Refresh(ctx)
	_ = loops.WatchdogStep(ctx, e.L)
	if !e.alarm(loops.AlarmWatchdogBlind) {
		t.Fatalf("an hour without a completed check and no watchdog-blind: %v", e.L.Alarms)
	}
}
