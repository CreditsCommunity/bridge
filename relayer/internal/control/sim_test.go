package control_test

// A rig of relayers wired by relayer.New over one sim.World, with the control service of the first.

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

var ctx = context.Background()

const (
	watched     = 130
	deployBlock = 50_000_000
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type rig struct {
	W     *sim.World
	Nodes []*node
	S     operator // of node 0
}

type node struct {
	i    int
	rig  *rig
	dir  string
	st   *store.Store
	pub  *publish.Publisher
	r    *relayer.Relayer
	keys string

	mu     sync.Mutex
	onStep func(string)
	holder *fakeHolder
	// version is the running build's hash, "test" when empty; ten alters the contracts the relayer reads
	version string
	ten     func(contracts.Ten) contracts.Ten
}

func url(i int) string { return "https://relayer" + strconv.Itoa(i) + ".example/sig" }

type clusterPeers struct{ g *rig }

func (p clusterPeers) pub(base string) (*publish.Publisher, error) {
	for _, x := range p.g.Nodes {
		if url(x.i) == base {
			return x.pub, nil
		}
	}
	return nil, publish.ErrPeerNotFound
}

func found[T any](v T, ok bool, err error) (T, error) {
	if err == nil && !ok {
		err = publish.ErrPeerNotFound
	}
	return v, err
}

func (p clusterPeers) Cert(_ context.Context, base string, t cert.Type, key string) (publish.CertFile, error) {
	pub, err := p.pub(base)
	if err != nil {
		return publish.CertFile{}, err
	}
	return found(pub.GetCert(t, key))
}

func (p clusterPeers) Open(_ context.Context, base string, t cert.Type) ([]publish.OpenSig, error) {
	pub, err := p.pub(base)
	if err != nil {
		return nil, err
	}
	return found(pub.GetOpen(t))
}

func (p clusterPeers) Claim(_ context.Context, base string, id uint64) (publish.ClaimFile, error) {
	pub, err := p.pub(base)
	if err != nil {
		return publish.ClaimFile{}, err
	}
	return found(pub.GetClaim(id))
}

func (p clusterPeers) ClaimIndex(_ context.Context, base string) ([]uint64, error) {
	pub, err := p.pub(base)
	if err != nil {
		return nil, err
	}
	return pub.ClaimIndex()
}

func (p clusterPeers) Archive(_ context.Context, base, source string, id uint64) (publish.ArchiveFile, error) {
	pub, err := p.pub(base)
	if err != nil {
		return publish.ArchiveFile{}, err
	}
	return found(pub.GetArchive(source, id))
}

func (p clusterPeers) Update(_ context.Context, base, kind string, nonce uint64) (publish.UpdateFile, error) {
	pub, err := p.pub(base)
	if err != nil {
		return publish.UpdateFile{}, err
	}
	return found(pub.GetUpdate(kind, nonce))
}

func testConfig(w *sim.World) config.Config {
	var c config.Config
	key := func(t cert.Target) string { a := w.Address(t); return base58.Encode(a[:]) }
	bridge := w.Bridge()
	c.Contracts = config.ContractsCfg{Registry: base58.Encode(bridge[:]), Bonds: key(cert.TargetBonds),
		Token: key(cert.TargetToken), Mint: key(cert.TargetMint), Custody: key(cert.TargetCustody),
		Exchange: key(cert.TargetExchange), Attest: key(cert.TargetAttest), Tally: key(cert.TargetTally),
		Rewards: key(cert.TargetRewards), Gov: key(cert.TargetGov)}
	c.Credits = config.CreditsCfg{Confirmations: 10, MaxFeeCS: "0.1", MinBalanceCS: "20"}
	c.Polygon = config.PolygonCfg{ChainID: w.ChainID(), Vault: w.VaultAddress().Hex(), VaultDeployBlock: deployBlock,
		LogWindow: 5000, MinSubmitterPOL: "2"}
	d := func(v time.Duration) config.Duration { return config.Duration{Duration: v} }
	c.Relayer = config.RelayerCfg{CycleInterval: d(2 * time.Second), FullNodeMinAge: 1000000,
		SubmitDelayMax: d(time.Minute), UpdateDelayMax: d(2 * time.Minute), PostAfter: d(2 * time.Minute),
		RelayLagAlarm: d(time.Hour), RelayLagPause: d(24 * time.Hour), CopyLagAlarm: d(time.Hour),
		CopyLagPause: d(24 * time.Hour), ChannelLagAlarm: 64, TimedReadsPerDay: 500, DecisionAgeAlarm: d(240 * time.Hour)}
	return c
}

func (x *node) start(t testing.TB) {
	t.Helper()
	w, id := x.rig.W, x.rig.W.Identities[x.i]
	st, err := store.Open(filepath.Join(x.dir, "db", "store.db"), store.Identity{ChainID: w.ChainID(),
		Vault: w.VaultAddress(), Registry: w.Bridge(), NodeWallet: id.NodeWallet})
	must(t, err)
	must(t, w.PrimeStore(st, watched))
	pub, err := publish.New(filepath.Join(x.dir, "pub"), w.ChainID(), w.Bridge())
	must(t, err)
	x.st, x.pub = st, pub
	x.holder = &fakeHolder{now: w.Clock.Now}
	polygon, err := evm.NewMulti([]evm.Source{w.Source(0), w.Source(1)})
	must(t, err)
	cfg := testConfig(w)
	cfg.Publish.Dir = filepath.Join(x.dir, "pub")
	cfg.Publish.PublicURL = url(x.i)
	x.keys = filepath.Join(x.dir, "keys")
	must(t, os.MkdirAll(x.keys, 0o700))
	cfg.Keys = config.KeysCfg{Dir: x.keys, NodeDataDir: t.TempDir(), InsecureSameUser: true}
	peers := clusterPeers{g: x.rig}
	ten := w.Ten(x.i)
	if x.ten != nil {
		ten = x.ten(ten)
	}
	x.r, err = relayer.New(relayer.Deps{
		DialRemote: func(string) credits.Chain { return w.Chain() },
		Cfg:        cfg, Store: st, Pub: pub, Peers: peers, Own: peers, Ten: ten, Chain: w.Chain(),
		Polygon: polygon, Vault: w.VaultReader(), Submitter: w.Submitter(x.i), NodeWallet: id.NodeWallet,
		Signer: id.Signer, Clock: w.Clock, Seed: int64(x.i + 1), Version: cmp.Or(x.version, "test"), Wallet: x.holder,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnStep: func(name string) {
			x.mu.Lock()
			f := x.onStep
			x.mu.Unlock()
			if f != nil {
				f(name)
			}
		},
	})
	must(t, err)
	t.Cleanup(func() { x.r.Close(); x.st.Close() })
}

func (x *node) setOnStep(f func(string)) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.onStep = f
}

func newRig(t testing.TB, o sim.Options, n int, alter ...func(*node)) *rig {
	t.Helper()
	g := &rig{W: sim.NewWorld(o)}
	for i := range n {
		x := &node{i: i, rig: g, dir: t.TempDir()}
		for _, f := range alter {
			f(x)
		}
		g.Nodes = append(g.Nodes, x)
		x.start(t)
	}
	g.S = newOperator(g.Nodes[0])
	return g
}

// three is a world of three founders, run until each has passed its restart checks and read its values.
func three(t testing.TB) *rig {
	t.Helper()
	g := newRig(t, sim.Options{Relayers: 3, Founders: 3}, 3)
	g.run(t, 2)
	return g
}

func (g *rig) run(t testing.TB, n int) {
	t.Helper()
	for range n {
		for _, x := range g.Nodes {
			must(t, x.r.Cycle(ctx))
		}
		g.W.Advance(61 * time.Second)
	}
}

func (g *rig) jump(t testing.TB, d time.Duration) {
	t.Helper()
	g.W.Advance(d)
	for _, x := range g.Nodes {
		must(t, g.W.PrimeStore(x.st, watched))
	}
}

// sent counts the calls that change something, on every contract.
func (g *rig) sent(t testing.TB) (n int) {
	t.Helper()
	for target := cert.TargetToken; target <= cert.TargetRewards; target++ {
		rows, err := g.W.Chain().ContractTxs(ctx, g.W.Address(target), 0, 100)
		must(t, err)
		for _, r := range rows {
			if !strings.HasPrefix(r.Method, "get") {
				n++
			}
		}
	}
	return n
}

func (g *rig) prepare(t testing.TB, op control.Op) control.Plan {
	t.Helper()
	p, err := g.S.Prepare(ctx, op)
	must(t, err)
	return p
}

// do prepares and executes op.
func (g *rig) do(t testing.TB, op control.Op) control.Result {
	t.Helper()
	r, err := g.S.Execute(ctx, g.prepare(t, op).ID, nil)
	must(t, err)
	return r
}

func (g *rig) wallet(t testing.TB, p control.Plan, i int) []byte {
	t.Helper()
	sig, err := g.W.Identities[i].Wallet.SignDigest(typedDigest(t, p.TypedData))
	must(t, err)
	if want := g.W.Identities[i].Wallet.Address().Hex(); p.ExpectedSigner != want {
		t.Fatalf("expected signer %s, want %s", p.ExpectedSigner, want)
	}
	return sig[:]
}

func calls(p control.Plan) (out []string) {
	for _, c := range p.Calls {
		out = append(out, c.Contract+"."+c.Method)
	}
	return out
}

func wants(t testing.TB, p control.Plan, want ...string) {
	t.Helper()
	if !slices.Equal(calls(p), want) {
		t.Fatalf("calls %v, want %v", calls(p), want)
	}
}

func warned(p control.Plan, part string) bool {
	return slices.ContainsFunc(p.Warnings, func(w string) bool { return strings.Contains(w, part) })
}

func marshal(t testing.TB, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	must(t, err)
	return string(b)
}

// operator is the service as an operator of a running relayer meets it: the guard has run within the last seconds,
// while the simulated clock of these tests jumps by more than a verdict lasts between a cycle and a command.
type operator struct {
	*control.Service
	x *node
}

func newOperator(x *node) operator { return operator{control.NewService(x.r, control.Options{}), x} }

func (o operator) Prepare(ctx context.Context, op control.Op) (control.Plan, error) {
	if err := o.x.r.GuardRun(ctx); err != nil {
		return control.Plan{}, err
	}
	return o.Service.Prepare(ctx, op)
}

func (o operator) Execute(ctx context.Context, id string, sig []byte) (control.Result, error) {
	if err := o.x.r.GuardRun(ctx); err != nil {
		return control.Result{}, err
	}
	return o.Service.Execute(ctx, id, sig)
}
