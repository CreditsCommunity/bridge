package loops_test

// Each pause has its own time (review G7 I-1): neither a hung node, a hung RPC nor checks that used the whole cycle
// keep the other one back.

import (
	"context"
	"slices"
	"sync"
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
