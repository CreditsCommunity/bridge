package loops_test

// Each pause has its own time (review G7 I-1): neither a hung node, a hung RPC nor checks that used the whole cycle
// keep the other one back.

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// shortLimits keeps the limits asked for and lets none last over half a second.
type shortLimits struct {
	mu    sync.Mutex
	asked []time.Duration
}

func (l *shortLimits) limit(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	l.mu.Lock()
	l.asked = append(l.asked, d)
	l.mu.Unlock()
	return context.WithTimeout(ctx, min(d, 500*time.Millisecond))
}

func (l *shortLimits) has(d time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.asked, d)
}

// hungToken's PauseCall takes until its context ends; reached says that it was called with a live one.
type hungToken struct {
	contracts.Token
	reached *bool
}

func (h hungToken) PauseCall(ctx context.Context, _ string) error {
	*h.reached = ctx.Err() == nil
	<-ctx.Done()
	return ctx.Err()
}

// liveToken refuses to send on a context that has ended, as a node client does.
type liveToken struct{ contracts.Token }

func (l liveToken) PauseCall(ctx context.Context, reason string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return l.Token.PauseCall(ctx, reason)
}

// liveVault reads nothing on a context that has ended; hung, it reads nothing before it ends.
type liveVault struct {
	evm.VaultReader
	hung bool
}

func (v liveVault) PauseNonce(ctx context.Context, signer common.Address, block uint64) (uint64, error) {
	if v.hung {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return v.VaultReader.PauseNonce(ctx, signer, block)
}

var criticalFailure = []loops.Failure{{Check: "x", Critical: true}}

// pastItsTurn has e see the need of a pause for long, so that whatever its rank it pauses at once.
func (e *env) pastItsTurn(t *testing.T) {
	t.Helper()
	now := uint64(e.L.Clock.Now().UnixMilli())
	for _, chain := range []string{"pauseTurn.token", "pauseTurn.vault"} {
		must(t, e.Store.SetCursor(chain+".first", now-uint64(5*time.Minute/time.Millisecond)))
		must(t, e.Store.SetCursor(chain+".seen", now))
	}
}

// pausable is a relayer about to pause, with limits of its own.
func pausable(t *testing.T) (*wdCluster, *env, *shortLimits) {
	t.Helper()
	c := funded(t, 3)
	e := c.Envs[0]
	e.refresh(t)
	e.pastItsTurn(t)
	l := &shortLimits{}
	e.L.Limit = l.limit
	return c, e, l
}

func TestAHungNodeHoldsNoVaultPause(t *testing.T) {
	t.Parallel()
	c, e, _ := pausable(t)
	reached := false
	e.L.Ten.Token = hungToken{e.L.Ten.Token, &reached}
	cycle, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	if err := loops.PauseFor(cycle, e.L, criticalFailure); err == nil {
		t.Fatal("no error of the hung pause")
	}
	if !reached || !c.vaultPaused(t) {
		t.Fatal("Token reached:", reached, "vault paused:", c.vaultPaused(t))
	}
}

func TestAHungRPCHoldsNoTokenPause(t *testing.T) {
	t.Parallel()
	c, e, l := pausable(t)
	e.L.Ten.Token = liveToken{e.L.Ten.Token}
	e.L.Vault = liveVault{e.L.Vault, true}
	cycle, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	_ = loops.PauseFor(cycle, e.L, criticalFailure)
	if c.pauseKind() != 1 {
		t.Fatal("Token is not paused", e.L.Alarms)
	}
	if !l.has(15 * time.Second) {
		t.Fatal("the vault's pause has no limit of 15 s:", l.asked)
	}
}

func TestPausesGoOutAfterChecksThatUsedTheCycle(t *testing.T) {
	t.Parallel()
	c, e, _ := pausable(t)
	e.L.Ten.Token = liveToken{e.L.Ten.Token}
	e.L.Vault = liveVault{VaultReader: e.L.Vault}
	spent, stop := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer stop()
	must(t, loops.PauseFor(spent, e.L, criticalFailure))
	if c.pauseKind() != 1 || !c.vaultPaused(t) {
		t.Fatal("Token:", c.pauseKind(), "vault:", c.vaultPaused(t), e.L.Alarms)
	}
}

func TestAStopEndsBothPauses(t *testing.T) {
	t.Parallel()
	c, e, _ := pausable(t)
	e.L.Ten.Token = liveToken{e.L.Ten.Token}
	e.L.Vault = liveVault{VaultReader: e.L.Vault}
	stopped, stop := context.WithCancel(ctx)
	stop()
	_ = loops.PauseFor(stopped, e.L, criticalFailure)
	if c.pauseKind() != 0 || c.vaultPaused(t) {
		t.Fatal("sent after a stop")
	}
}

// EscalateFull's pause of Token has its own time too: the step's is shorter than the pause's parts.
func TestEscalateFullPauseOutlivesTheStep(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.W.ForceMintConflict(0)
	e := c.Envs[0]
	e.refresh(t)
	e.pastItsTurn(t)
	alive := false
	e.L.Ten.Token = lateToken{e.L.Ten.Token, &alive}
	step, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	must(t, loops.EscalateFull(step, e.L))
	if !alive {
		t.Fatal("the pause was cut with the step")
	}
}

type lateToken struct {
	contracts.Token
	alive *bool
}

func (s lateToken) PauseCall(c context.Context, reason string) error {
	time.Sleep(400 * time.Millisecond)
	if err := c.Err(); err != nil {
		return err
	}
	*s.alive = true
	return s.Token.PauseCall(c, reason)
}

type orderedRegistry struct {
	contracts.Registry
	log *[]string
}

func (r orderedRegistry) Versions(c context.Context) ([]string, error) {
	*r.log = append(*r.log, "versions")
	return r.Registry.Versions(c)
}

type orderedToken struct {
	contracts.Token
	log *[]string
}

func (o orderedToken) PauseCall(c context.Context, reason string) error {
	*o.log = append(*o.log, "pause")
	return o.Token.PauseCall(c, reason)
}

// The alarm-only read of the admitted versions comes after the checks and their pauses, within 5 s.
func TestTheBuildIsReadAfterThePause(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	e.pastItsTurn(t)
	var log []string
	e.L.Version = "0.1.0"
	e.L.Ten.Registry = orderedRegistry{e.L.Ten.Registry, &log}
	e.L.Ten.Token = orderedToken{e.L.Ten.Token, &log}
	e.L.Ten.Bonds = healthBonds{e.L.Ten.Bonds, contracts.BondsHealth{Unbonded: [][32]byte{{9}}}}
	l := &shortLimits{}
	e.L.Limit = l.limit
	watch(t, e)
	if i, j := slices.Index(log, "pause"), slices.Index(log, "versions"); i < 0 || j < i {
		t.Fatal(log)
	}
	if !l.has(5 * time.Second) {
		t.Fatal(l.asked)
	}
}

// ---- the send has its own time, long enough for a slow source ---------------------------------------

// slow answers after d, or not at all once ctx ends; d below 0 is a dead source.
func slow(ctx context.Context, d time.Duration) error {
	if d < 0 {
		<-ctx.Done()
		return ctx.Err()
	}
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// slowVault answers every read of the vault that a pause makes after d.
type slowVault struct {
	evm.VaultReader
	d time.Duration
}

func (v slowVault) Paused(c context.Context, block uint64) (bool, bool, error) {
	if err := slow(c, v.d); err != nil {
		return false, false, err
	}
	return v.VaultReader.Paused(c, block)
}

func (v slowVault) PauseNonce(c context.Context, s common.Address, block uint64) (uint64, error) {
	if err := slow(c, v.d); err != nil {
		return 0, err
	}
	return v.VaultReader.PauseNonce(c, s, block)
}

func (v slowVault) Signers(c context.Context, block uint64) (uint64, []common.Address, error) {
	if err := slow(c, v.d); err != nil {
		return 0, nil, err
	}
	return v.VaultReader.Signers(c, block)
}

func (v slowVault) LastPauseByNodeWallet(c context.Context, w [32]byte, block uint64) (uint64, error) {
	if err := slow(c, v.d); err != nil {
		return 0, err
	}
	return v.VaultReader.LastPauseByNodeWallet(c, w, block)
}

func (v slowVault) PauseBannedUntil(c context.Context, w [32]byte, block uint64) (uint64, error) {
	if err := slow(c, v.d); err != nil {
		return 0, err
	}
	return v.VaultReader.PauseBannedUntil(c, w, block)
}

func (v slowVault) EpisodePausers(c context.Context, block uint64) ([][32]byte, error) {
	if err := slow(c, v.d); err != nil {
		return nil, err
	}
	return v.VaultReader.EpisodePausers(c, block)
}

// slowSubmitter's lane needs two answers, each after d: its nonce, then the send.
type slowSubmitter struct {
	evm.Submitter
	d    time.Duration
	sent *atomic.Int32
	// under, when not nil, is closed as the first send starts
	under chan struct{}
}

func (s slowSubmitter) SubmitPause(c context.Context, u evm.SignedUpdate) ([]evm.PauseLane, common.Hash, error) {
	if s.sent.Add(1) == 1 && s.under != nil {
		close(s.under)
	}
	for range 2 {
		if err := slow(c, s.d); err != nil {
			return nil, common.Hash{}, err
		}
	}
	h, err := s.Submitter.Submit(c, u)
	return nil, h, err
}

func (s slowSubmitter) RefreshPauseState(context.Context) (bool, error) { return false, nil }

func TestThePauseLandsThroughASlowSource(t *testing.T) {
	t.Parallel()
	c, e, _ := pausable(t)
	e.L.Limit = nil // the real limits
	sent := &atomic.Int32{}
	e.L.Vault = slowVault{e.L.Vault, 8 * time.Second}
	e.L.Submitter = slowSubmitter{e.L.Submitter, 8 * time.Second, sent, nil}
	cycle, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	must(t, loops.PauseFor(cycle, e.L, criticalFailure))
	if sent.Load() != 1 || !c.vaultPaused(t) {
		t.Fatal("sent:", sent.Load(), e.L.Alarms)
	}
}

// timedToken notes when its pause was sent.
type timedToken struct {
	contracts.Token
	at *time.Time
}

func (s timedToken) PauseCall(c context.Context, reason string) error {
	*s.at = time.Now()
	return s.Token.PauseCall(c, reason)
}

func TestADeadRPCHoldsTokensPauseNoLongerThanTheFirstPart(t *testing.T) {
	t.Parallel()
	c, e, _ := pausable(t)
	e.L.Limit = nil
	var at time.Time
	e.L.Ten.Token = timedToken{e.L.Ten.Token, &at}
	e.L.Vault = slowVault{e.L.Vault, -1}
	start := time.Now()
	err := loops.PauseFor(ctx, e.L, criticalFailure)
	if err == nil || at.IsZero() || at.Sub(start) > 17*time.Second || c.pauseKind() != 1 {
		t.Fatal("Token after", at.Sub(start), err)
	}
	if !slices.Contains(e.L.Alarms, loops.AlarmPauseBlind) {
		t.Fatal(e.L.Alarms)
	}
}

func TestADeadNodeAndASlowPolygonStillPauseTheVault(t *testing.T) {
	t.Parallel()
	c, e, _ := pausable(t)
	// Token's time alone is cut, to end the test
	e.L.Limit = func(c context.Context, d time.Duration) (context.Context, context.CancelFunc) {
		if d >= 2*time.Minute {
			d = 30 * time.Second
		}
		return context.WithTimeout(c, d)
	}
	reached := false
	e.L.Ten.Token = hungToken{e.L.Ten.Token, &reached}
	sent := &atomic.Int32{}
	e.L.Vault = slowVault{e.L.Vault, 4 * time.Second}
	e.L.Submitter = slowSubmitter{e.L.Submitter, 8 * time.Second, sent, nil}
	start := time.Now()
	_ = loops.PauseFor(ctx, e.L, criticalFailure)
	if !reached || sent.Load() != 1 || !c.vaultPaused(t) {
		t.Fatal("Token reached:", reached, "sent:", sent.Load(), e.L.Alarms)
	}
	// side by side, not one after the other
	if took := time.Since(start); took > 45*time.Second {
		t.Fatal("took", took)
	}
}

func TestNoSecondSendOfTheVaultsPause(t *testing.T) {
	t.Parallel()
	_, e, _ := pausable(t)
	sent, under := &atomic.Int32{}, make(chan struct{})
	e.L.Submitter = slowSubmitter{e.L.Submitter, 2 * time.Second, sent, under}
	e.L.Limit = nil
	// the second run, of another Env of the same relayer
	other := *e.L
	other.Sends = &loops.PauseSends{}
	e.L.Sends = other.Sends
	first := make(chan error, 1)
	go func() { first <- loops.PauseStep(ctx, e.L, true) }()
	<-under
	if err := loops.PauseStep(ctx, &other, true); !errors.Is(err, loops.ErrPauseUnderWay) {
		t.Fatal(err)
	}
	must(t, <-first)
	if sent.Load() != 1 {
		t.Fatal("sends:", sent.Load())
	}
}

func TestAStopEndsTheSendUnderWay(t *testing.T) {
	t.Parallel()
	c, e, _ := pausable(t)
	e.L.Limit = nil
	sent, under := &atomic.Int32{}, make(chan struct{})
	e.L.Submitter = slowSubmitter{e.L.Submitter, time.Hour, sent, under}
	run, stop := context.WithCancel(ctx)
	e.L.Run = run
	done := make(chan error, 1)
	go func() { done <- loops.PauseFor(ctx, e.L, criticalFailure) }()
	<-under
	stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the send goes on after the stop")
	}
	if c.vaultPaused(t) {
		t.Fatal("paused")
	}
}

// onceFailing is a submitter whose first send takes until release is closed and then fails.
type onceFailing struct {
	evm.Submitter
	sent           *atomic.Int32
	under, release chan struct{}
}

func (s onceFailing) SubmitPause(c context.Context, u evm.SignedUpdate) ([]evm.PauseLane, common.Hash, error) {
	if s.sent.Add(1) == 1 {
		close(s.under)
		<-s.release
		return nil, common.Hash{}, errors.New("no source took it")
	}
	h, err := s.Submitter.Submit(c, u)
	return nil, h, err
}

func (s onceFailing) RefreshPauseState(context.Context) (bool, error) { return false, nil }

// While a send is under way no second one starts: the watchdog and Repause take that as it is, others are told. Once
// it is over, a pause that did not land is signed and sent again.
func TestASendUnderWayIsSaidAndLosesNoPause(t *testing.T) {
	t.Parallel()
	c, e, _ := pausable(t)
	e.L.Limit = nil
	s := onceFailing{e.L.Submitter, &atomic.Int32{}, make(chan struct{}), make(chan struct{})}
	e.L.Submitter, e.L.Sends = s, &loops.PauseSends{}
	other := *e.L
	first := make(chan error, 1)
	go func() { first <- loops.PauseStep(ctx, e.L, true) }()
	<-s.under
	if err := loops.PauseStep(ctx, &other, true); !errors.Is(err, loops.ErrPauseUnderWay) {
		t.Fatal(err)
	}
	other.Ten.Token = liveToken{other.Ten.Token}
	must(t, loops.PauseFor(ctx, &other, criticalFailure))
	must(t, loops.Repause(ctx, &other))
	close(s.release)
	if err := <-first; err == nil {
		t.Fatal("the failed send")
	}
	must(t, loops.PauseStep(ctx, e.L, true))
	if s.sent.Load() != 2 || !c.vaultPaused(t) {
		t.Fatal("sends:", s.sent.Load())
	}
}
