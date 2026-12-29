package loops_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const hourMillis = 3_600_000

// atOffset moves the block time to d after the start of the next hour and returns that hour.
func (c *cluster) atOffset(t *testing.T, d time.Duration) uint64 {
	t.Helper()
	next := c.W.NowMs()/hourMillis + 1
	c.jump(t, time.Duration(next*hourMillis-c.W.NowMs())*time.Millisecond+d)
	return uint64(c.W.NowMs() / hourMillis)
}

func (e *env) vaultView(t *testing.T) {
	t.Helper()
	e.refresh(t)
	must(t, loops.VaultViewStep(ctx, e.L))
}

func (c *cluster) heldViews(t *testing.T) map[string]uint64 {
	t.Helper()
	out := map[string]uint64{}
	for name, read := range map[string]func(context.Context) (cert.VaultValues, uint64, error){
		"token": c.W.Token(0).VaultView, "mint": c.W.Mint(0).VaultView, "bonds": c.W.Bonds(0).VaultView,
	} {
		_, hour, err := read(ctx)
		if err != nil && !errors.Is(err, contracts.ErrNoRecord) {
			t.Fatal(err)
		}
		out[name] = hour
	}
	return out
}

func TestVaultViewOncePerHour(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	h := c.atOffset(t, time.Minute)
	for _, e := range c.Envs {
		e.vaultView(t)
	}
	c.pipe(t)
	for name, got := range c.heldViews(t) {
		if got != h {
			t.Fatalf("%s holds hour %d, want %d (%s)", name, got, h, c.W.LastRefusal())
		}
	}
	relays := len(c.W.Relays(cert.VaultView))
	for _, e := range c.Envs {
		e.vaultView(t)
		if st, ok, err := e.Store.IntentState("vaultview/" + strconv.FormatUint(h, 10)); err != nil || !ok || st != store.IntentDone {
			t.Fatalf("intent %v %v %v", st, ok, err)
		}
	}
	c.pipe(t)
	if got := len(c.W.Relays(cert.VaultView)); got != relays {
		t.Fatalf("relayed again: %d, then %d", relays, got)
	}
}

func TestVaultViewHourFromPolygonHeader(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.atOffset(t, -time.Minute)
	// this deposit is in the hour, after its start
	c.atOffset(t, time.Minute)
	c.W.Deposit(user(2), 100*usd, 0)
	c.W.Advance(30 * time.Second)
	h := uint64(c.W.NowMs() / hourMillis)
	e := c.Envs[0]
	e.L.Clock = &clock.Fake{T: c.W.Clock.Now().Add(10 * time.Minute)}
	e.vaultView(t)
	f, ok := e.signed(t, cert.VaultView, h)
	if !ok {
		t.Fatalf("not signed: %v", e.L.Alarms)
	}
	want, err := cert.NewVaultView(h, cert.VaultValues{UserUsdc: 100 * usd, NextDepositID: 1,
		Cap: 20000 * usd, DailyCap: 4000 * usd})
	must(t, err)
	if f.FieldsText() != want.FieldsText() {
		t.Fatalf("fields %s, want %s", f.FieldsText(), want.FieldsText())
	}
}

// A finalized block that is not yet at the hour's start is no result and no alarm: the next cycle tries again.
func TestVaultViewWaitsForTheFinalizedHour(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	h := c.atOffset(t, 2*time.Second)
	e := c.Envs[0]
	e.vaultView(t)
	if _, ok := e.signed(t, cert.VaultView, h); ok || len(e.L.Alarms) != 0 {
		t.Fatalf("signed %v, alarms %v", ok, e.L.Alarms)
	}
	c.W.Advance(20 * time.Second)
	e.vaultView(t)
	if _, ok := e.signed(t, cert.VaultView, h); !ok {
		t.Fatalf("not signed: %v", e.L.Alarms)
	}
}

func TestVaultViewSkippedWhenSourcesDisagree(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	h := c.atOffset(t, time.Minute)
	e := c.Envs[0]
	e.refresh(t)
	// the block at the start of the hour: the finalized one is at most 30 blocks later
	c.W.SourceFault(1, sim.Fault{HashDisagreeAt: e.L.Finalized.Number.Uint64() - 27})
	err := loops.VaultViewStep(ctx, e.L)
	if !errors.Is(err, evm.ErrDisagree) || !e.alarm(loops.AlarmEvmDisagree) {
		t.Fatalf("%v %v", err, e.L.Alarms)
	}
	if _, ok := e.signed(t, cert.VaultView, h); ok {
		t.Fatal("signed")
	}
	c.W.SourceFault(1, sim.Fault{})
	e.vaultView(t)
	if _, ok := e.signed(t, cert.VaultView, h); !ok {
		t.Fatalf("not signed: %v", e.L.Alarms)
	}
}
