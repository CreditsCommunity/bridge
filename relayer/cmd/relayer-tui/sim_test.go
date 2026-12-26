package main

// The interface against a relayer on the simulated chains, through the real socket and control.Client.

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// alone are the peers of a relayer that reaches none.
type alone struct{}

func (alone) Cert(context.Context, string, cert.Type, string) (publish.CertFile, error) {
	return publish.CertFile{}, publish.ErrPeerNotFound
}
func (alone) Open(context.Context, string, cert.Type) ([]publish.OpenSig, error) {
	return nil, publish.ErrPeerNotFound
}
func (alone) Claim(context.Context, string, uint64) (publish.ClaimFile, error) {
	return publish.ClaimFile{}, publish.ErrPeerNotFound
}
func (alone) ClaimIndex(context.Context, string) ([]uint64, error) {
	return nil, publish.ErrPeerNotFound
}
func (alone) Archive(context.Context, string, string, uint64) (publish.ArchiveFile, error) {
	return publish.ArchiveFile{}, publish.ErrPeerNotFound
}
func (alone) Update(context.Context, string, string, uint64) (publish.UpdateFile, error) {
	return publish.UpdateFile{}, publish.ErrPeerNotFound
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// guarded runs the guard before a command, as it has run within seconds in a running relayer: the simulated clock
// jumps further than a verdict lasts.
type guarded struct {
	*control.Service
	r *relayer.Relayer
}

func (g guarded) Prepare(ctx context.Context, op control.Op) (control.Plan, error) {
	if err := g.r.GuardRun(ctx); err != nil {
		return control.Plan{}, err
	}
	return g.Service.Prepare(ctx, op)
}

func (g guarded) Execute(ctx context.Context, id string, sig []byte) (control.Result, error) {
	if err := g.r.GuardRun(ctx); err != nil {
		return control.Result{}, err
	}
	return g.Service.Execute(ctx, id, sig)
}

// simulated is the first founder of a world of three, run twice.
func simulated(t *testing.T) (*sim.World, *relayer.Relayer) {
	t.Helper()
	w := sim.NewWorld(sim.Options{Relayers: 3, Founders: 3})
	id, dir := w.Identities[0], t.TempDir()
	st, err := store.Open(filepath.Join(dir, "db", "store.db"), store.Identity{ChainID: w.ChainID(),
		Vault: w.VaultAddress(), Registry: w.Bridge(), NodeWallet: id.NodeWallet})
	must(t, err)
	must(t, w.PrimeStore(st, 130))
	pub, err := publish.New(filepath.Join(dir, "pub"), w.ChainID(), w.Bridge())
	must(t, err)
	polygon, err := evm.NewMulti([]evm.Source{w.Source(0), w.Source(1)})
	must(t, err)
	var cfg config.Config
	key := func(t cert.Target) string { a := w.Address(t); return base58.Encode(a[:]) }
	bridge := w.Bridge()
	cfg.Contracts = config.ContractsCfg{Registry: base58.Encode(bridge[:]), Bonds: key(cert.TargetBonds),
		Token: key(cert.TargetToken), Mint: key(cert.TargetMint), Custody: key(cert.TargetCustody),
		Exchange: key(cert.TargetExchange), Attest: key(cert.TargetAttest), Tally: key(cert.TargetTally),
		Rewards: key(cert.TargetRewards), Gov: key(cert.TargetGov)}
	cfg.Credits = config.CreditsCfg{Confirmations: 10, MaxFeeCS: "0.1", MinBalanceCS: "20"}
	cfg.Polygon = config.PolygonCfg{ChainID: w.ChainID(), Vault: w.VaultAddress().Hex(), VaultDeployBlock: 50_000_000,
		LogWindow: 5000, MinSubmitterPOL: "2"}
	d := func(v time.Duration) config.Duration { return config.Duration{Duration: v} }
	cfg.Relayer = config.RelayerCfg{CycleInterval: d(2 * time.Second), FullNodeMinAge: 1000000,
		SubmitDelayMax: d(time.Minute), UpdateDelayMax: d(2 * time.Minute), PostAfter: d(2 * time.Minute),
		RelayLagAlarm: d(time.Hour), RelayLagPause: d(24 * time.Hour), CopyLagAlarm: d(time.Hour),
		CopyLagPause: d(24 * time.Hour), ChannelLagAlarm: 64, TimedReadsPerDay: 500, DecisionAgeAlarm: d(240 * time.Hour)}
	cfg.Publish.Dir, cfg.Publish.PublicURL = filepath.Join(dir, "pub"), "https://relayer0.example/sig"
	keys := filepath.Join(dir, "keys")
	must(t, os.MkdirAll(keys, 0o700))
	cfg.Keys = config.KeysCfg{Dir: keys, NodeDataDir: t.TempDir(), InsecureSameUser: true}
	r, err := relayer.New(relayer.Deps{
		DialRemote: func(string) credits.Chain { return w.Chain() },
		Cfg:        cfg, Store: st, Pub: pub, Peers: alone{}, Own: alone{}, Ten: w.Ten(0), Chain: w.Chain(),
		Polygon: polygon, Vault: w.VaultReader(), Submitter: w.Submitter(0), NodeWallet: id.NodeWallet,
		Signer: id.Signer, Clock: w.Clock, Seed: 1, Version: "test",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	must(t, err)
	t.Cleanup(func() { r.Close(); st.Close() })
	for range 2 {
		must(t, r.Cycle(context.Background()))
		w.Advance(61 * time.Second)
	}
	return w, r
}

func TestPauseOnTheSimulatedRelayerThroughTheSocket(t *testing.T) {
	w, r := simulated(t)
	// a short path: a socket address has a limit
	dir, err := os.MkdirTemp("", "s")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket, secret := filepath.Join(dir, "control", "ctl.sock"), filepath.Join(dir, "ctl.secret")
	server, err := control.NewServer(socket, guarded{control.NewService(r, control.Options{}), r}, os.Getuid(), secret)
	must(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		must(t, <-done)
	})

	x := &harness{t: t, now: w.Clock.Now()}
	x.a = newApp(&link{socket: socket, secret: secret}, options{now: func() time.Time { return x.now }, typedDir: dir})
	x.send(sizeOf(80, 24))
	x.run(x.a.Init())
	x.has("Home", "relayer ", "Active")
	x.seen("Token pause: none")
	x.press("pgup", "pgup", "pgup", "ctrl+p")
	// the watchdog finds nothing: the reason is asked
	x.has("Reason")
	x.typ("test of the pause")
	x.press("ctrl+s")
	x.seen("Token.pause(operator)", "vault.pause()")
	for range 10 {
		x.press("pgdown")
	}
	x.yes()
	x.seen("Token.pause: sent")
	x.press("enter", "esc")
	for range 3 {
		w.Advance(61 * time.Second)
		must(t, r.Cycle(context.Background()))
	}
	x.now = w.Clock.Now()
	x.advance(31 * time.Second)
	if !strings.Contains(x.all(), "Token pause: single") {
		t.Fatal("Token is not paused:", x.all())
	}
}
