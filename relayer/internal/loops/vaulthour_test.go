package loops_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/period"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// keptStates is how many blocks behind the finalized one a provider without older states answers for.
const keptStates = 128

// recentOnly is the vault read through a provider that keeps only the states of the newest blocks.
type recentOnly struct {
	evm.VaultReader
	w *sim.World
}

func (v recentOnly) Values(ctx context.Context, block uint64) (cert.VaultValues, error) {
	h, err := v.w.Source(0).FinalizedHeader(ctx)
	if err != nil {
		return cert.VaultValues{}, err
	}
	if block+keptStates < h.Number.Uint64() {
		return cert.VaultValues{}, fmt.Errorf("%w: call: %w", evm.ErrUnavailable, evm.ErrNoState)
	}
	return v.VaultReader.Values(ctx, block)
}

func (e *env) forgetsStates() { e.L.Vault = recentOnly{e.W.VaultReader(), e.W} }

func (e *env) hourStep(t *testing.T) {
	t.Helper()
	e.refresh(t)
	must(t, loops.VaultHourStep(ctx, e.L))
}

// keptHoursOf is what the store holds of the vault at the start of hours.
func (e *env) keptHoursOf(t *testing.T) map[string]map[string]any {
	t.Helper()
	raw, ok, err := e.Store.Report("vault-hours")
	must(t, err)
	out := map[string]map[string]any{}
	if ok {
		must(t, json.Unmarshal(raw, &out))
	}
	return out
}

// A relayer whose provider keeps only recent states signs its views and digests and checks the held ones, and its
// digests are those of a relayer that reads the old state directly.
func TestHourlyReadsNeedNoOldStates(t *testing.T) {
	t.Parallel()
	c := funded(t, 5)
	archive, silent := c.Envs[0], c.Envs[3]
	wrap := func() {
		for _, e := range c.Envs[1:] {
			e.forgetsStates()
		}
	}
	wrap()
	var last uint64
	for n := range 4 {
		hour := c.atOffset(t, 30*time.Second)
		// after the hour began: the vault at the hour's start is not the vault of now
		c.W.Deposit(user(byte(10+n)), 100*usd, 0)
		c.finalize()
		for _, e := range c.Envs[1:] {
			e.hourStep(t)
		}
		if n == 2 {
			for _, e := range c.Envs[1:] {
				e.start(t) // restart: what was kept is in the store
			}
			wrap()
		}
		for _, e := range c.Envs {
			if e != silent { // a relayer that signs no view keeps the hour all the same
				e.vaultView(t)
			}
		}
		c.pipe(t)
		c.deep(t)
		c.jump(t, 10*time.Minute) // far past what the provider keeps
		if got := c.heldViews(t)["token"]; got != hour {
			t.Fatalf("hour %d: the held view is of %d", hour, got)
		}
		c.judged(t, c.Envs...)
		for i, e := range c.Envs {
			if e.alarm(loops.AlarmHeldViewDiffers) || e.alarm(loops.AlarmWatchdogUnreadable) ||
				e.alarm(loops.AlarmVaultHourUnread) {
				t.Fatalf("hour %d, relayer %d: %v", hour, i, e.L.Alarms)
			}
		}
		if last != 0 {
			for _, e := range c.Envs {
				e.digest(t)
			}
			want := archive.digestFile(t, hour-1)
			for i, e := range c.Envs[1:] {
				if got := e.digestFile(t, hour-1); got.Digest != want.Digest {
					t.Fatalf("hour %d, relayer %d: %v, archive %v", hour-1, i+1, got.Values, want.Values)
				}
			}
		}
		last = hour
		if len(c.Envs[1].keptHoursOf(t)) > 4 {
			t.Fatal("not bounded", c.Envs[1].keptHoursOf(t))
		}
	}
}

func TestKeptHoursAreBounded(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	e.forgetsStates()
	var hour uint64
	for range 9 {
		hour = c.atOffset(t, 30*time.Second)
		e.hourStep(t)
		e.hourStep(t)
	}
	kept := e.keptHoursOf(t)
	if _, ok := kept[strconv.FormatUint(hour, 10)]; !ok || len(kept) != 4 {
		t.Fatal(hour, kept)
	}
}

// An hour the relayer was down for is read as before; refused, it is said once and no step fails of it, but the held
// view of it stays unchecked, which the watchdog says.
func TestMissedHourIsSaidOnce(t *testing.T) {
	t.Parallel()
	c := funded(t, 5)
	others, e := c.Envs[:4], c.Envs[4]
	missed := c.atOffset(t, 30*time.Second)
	for _, o := range others {
		o.vaultView(t)
	}
	c.pipe(t)
	c.deep(t)
	c.atOffset(t, 10*time.Minute) // up again, past what the provider keeps of this hour too
	var log bytes.Buffer
	said := func(hour uint64) int {
		n := 0
		for _, line := range strings.Split(log.String(), "\n") {
			if strings.Contains(line, loops.AlarmVaultHourUnread) && strings.Contains(line, fmt.Sprintf("hour=%d ", hour)) {
				n++
			}
		}
		return n
	}
	restart := func() {
		e.start(t)
		e.forgetsStates()
		e.L.Log = slog.New(slog.NewTextHandler(&log, nil))
	}
	restart()
	for n := range 4 {
		if n == 3 {
			restart()
		}
		e.hourStep(t)
		e.vaultView(t)
		e.digest(t)
		c.judged(t, e)
		if !e.alarm(loops.AlarmWatchdogUnreadable) || e.alarm(loops.AlarmHeldViewDiffers) {
			t.Fatal(e.L.Alarms)
		}
	}
	if said(missed) != 1 || said(missed+1) != 1 || !strings.Contains(log.String(), "older states") {
		t.Fatal(said(missed), said(missed+1), log.String())
	}
	if _, ok, err := e.Pub.GetDigest(missed); err != nil || ok {
		t.Fatal("a digest without the vault", ok, err)
	}
	// the next hour is kept in time again, and its digest is made
	next := c.atOffset(t, 30*time.Second)
	e.hourStep(t)
	c.atOffset(t, 10*time.Minute)
	e.digest(t)
	e.digestFile(t, next)
}

func TestKeptHourWhoseBlockChanged(t *testing.T) {
	t.Parallel()
	c := funded(t, 5)
	e, other := c.Envs[0], c.Envs[1]
	hour := c.atOffset(t, 30*time.Second)
	e.hourStep(t)
	kept := e.keptHoursOf(t)
	k, ok := kept[strconv.FormatUint(hour, 10)]
	if !ok {
		t.Fatal("not kept", kept)
	}
	k["hash"] = "0x" + strings.Repeat("ab", 32)
	k["values"].(map[string]any)["UserUsdc"] = 1
	raw, err := json.Marshal(kept)
	must(t, err)
	must(t, e.Store.PutReport("vault-hours", raw))
	c.atOffset(t, time.Minute)
	e.digest(t)
	if !e.alarm(loops.AlarmVaultHourChanged) {
		t.Fatal(e.L.Alarms)
	}
	other.digest(t)
	if a, b := e.digestFile(t, hour), other.digestFile(t, hour); a.Digest != b.Digest {
		t.Fatal(a.Values, b.Values)
	}
}

// Nothing is kept of a block the sources disagree on.
func TestHourIsNotKeptFromDisagreeingSources(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	hour := c.atOffset(t, 30*time.Second)
	e.refresh(t)
	h, err := e.L.Polygon.HeaderAtOrBefore(ctx, uint64(period.HourStartMs(hour)/1000), e.L.Finalized)
	must(t, err)
	c.W.SourceFault(1, sim.Fault{HashDisagreeAt: h.Number.Uint64()})
	if err := loops.VaultHourStep(ctx, e.L); !errors.Is(err, evm.ErrDisagree) || !e.alarm(loops.AlarmEvmDisagree) {
		t.Fatal(err, e.L.Alarms)
	}
	if got := e.keptHoursOf(t); len(got) != 0 {
		t.Fatal(got)
	}
	c.W.SourceFault(1, sim.Fault{})
	e.hourStep(t)
	if got := e.keptHoursOf(t); len(got) != 1 {
		t.Fatal(got)
	}
}

// refusesOnce is a source one of whose backends has not the state yet, or no longer: the next read finds it.
type refusesOnce struct {
	evm.VaultReader
	refused *bool
}

func (v refusesOnce) Values(ctx context.Context, block uint64) (cert.VaultValues, error) {
	if !*v.refused {
		*v.refused = true
		return cert.VaultValues{}, fmt.Errorf("%w: call: %w", evm.ErrUnavailable, evm.ErrNoState)
	}
	return v.VaultReader.Values(ctx, block)
}

// A read refused as the hour begins is made again.
func TestRefusedReadIsMadeAgainEarlyInTheHour(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	hour := c.atOffset(t, 30*time.Second)
	e.L.Vault = refusesOnce{e.W.VaultReader(), new(bool)}
	e.hourStep(t)
	e.hourStep(t)
	if k := e.keptHoursOf(t)[strconv.FormatUint(hour, 10)]; k == nil || k["unread"] != nil {
		t.Fatal(k)
	}
}

// An hour kept from below the deploy block, the configuration having changed, is judged as a direct read.
func TestKeptHourBeforeTheDeployBlock(t *testing.T) {
	t.Parallel()
	c := funded(t, 5)
	e := c.Envs[0]
	hour := c.atOffset(t, 30*time.Second)
	e.hourStep(t)
	k, ok := e.keptHoursOf(t)[strconv.FormatUint(hour, 10)]
	if !ok {
		t.Fatal("not kept")
	}
	c.atOffset(t, time.Minute)
	e.L.Cfg.Polygon.VaultDeployBlock = uint64(k["block"].(float64)) + 1
	e.digest(t)
	if _, ok, err := e.Pub.GetDigest(hour); err != nil || ok {
		t.Fatal("a digest of an hour before the vault", ok, err)
	}
}

// refusedWhileKept is a provider that refuses a state another step of the relayer has just read and kept.
type refusedWhileKept struct {
	evm.VaultReader
	meanwhile func()
}

func (v *refusedWhileKept) Values(ctx context.Context, block uint64) (cert.VaultValues, error) {
	if f := v.meanwhile; f != nil {
		v.meanwhile = nil
		f()
		return cert.VaultValues{}, fmt.Errorf("%w: call: %w", evm.ErrUnavailable, evm.ErrNoState)
	}
	return v.VaultReader.Values(ctx, block)
}

func TestRefusedReadDoesNotWipeWhatAnotherKept(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	hour := c.atOffset(t, 30*time.Second)
	other := *e
	other.start(t)
	e.L.Vault = &refusedWhileKept{e.W.VaultReader(), func() { other.hourStep(t) }}
	e.vaultView(t)
	if k := e.keptHoursOf(t)[strconv.FormatUint(hour, 10)]; k == nil || k["unread"] != nil {
		t.Fatal("wiped", k)
	}
	if e.alarm(loops.AlarmVaultHourUnread) {
		t.Fatal(e.L.Alarms)
	}
	if _, ok := e.signed(t, cert.VaultView, hour); !ok {
		t.Fatal("the values kept meanwhile are not used", e.L.Alarms)
	}
}

// Values of a block the chain no longer has do not stand against the mark.
func TestRefusedReadReplacesAKeptBlockThatIsGone(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	hour := c.atOffset(t, 30*time.Second)
	e.hourStep(t)
	kept := e.keptHoursOf(t)
	k, ok := kept[strconv.FormatUint(hour, 10)]
	if !ok {
		t.Fatal("not kept", kept)
	}
	k["hash"] = "0x" + strings.Repeat("ab", 32)
	raw, err := json.Marshal(kept)
	must(t, err)
	must(t, e.Store.PutReport("vault-hours", raw))
	c.atOffset(t, 10*time.Minute)
	e.forgetsStates()
	e.digest(t)
	if k := e.keptHoursOf(t)[strconv.FormatUint(hour, 10)]; k == nil || k["unread"] != true ||
		!e.alarm(loops.AlarmVaultHourChanged) || !e.alarm(loops.AlarmVaultHourUnread) {
		t.Fatal(k, e.L.Alarms)
	}
}

type countedHeaders struct {
	evm.Source
	n *atomic.Int64
}

func (s countedHeaders) HeaderByNumber(ctx context.Context, n *big.Int) (*types.Header, error) {
	s.n.Add(1)
	return s.Source.HeaderByNumber(ctx, n)
}

// An hour that began before the vault was deployed has nothing to keep: the step looks for its block once.
func TestHourBeforeTheVaultIsLookedForOnce(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	c.atOffset(t, 30*time.Second)
	n := &atomic.Int64{}
	polygon, err := evm.NewMulti([]evm.Source{countedHeaders{e.W.Source(0), n}, countedHeaders{e.W.Source(1), n}})
	must(t, err)
	e.L.Polygon = polygon
	e.refresh(t)
	e.L.Cfg.Polygon.VaultDeployBlock = e.L.Finalized.Number.Uint64() + 1
	must(t, loops.VaultHourStep(ctx, e.L))
	if n.Load() == 0 {
		t.Fatal("not looked for")
	}
	n.Store(0)
	e.refresh(t)
	n.Store(0)
	must(t, loops.VaultHourStep(ctx, e.L))
	if got := n.Load(); got != 0 {
		t.Fatal("looked for again", got)
	}
}
