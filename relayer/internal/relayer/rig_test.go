// A rig of relayers, each wired by relayer.New over one sim.World.
package relayer_test

import (
	"bytes"
	"context"
	"io"
	"io/fs"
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
}

type node struct {
	i    int
	rig  *rig
	dir  string
	st   *store.Store
	pub  *publish.Publisher
	r    *relayer.Relayer
	logs *syncBuffer
	// change, when set, alters the dependencies before New.
	change func(*relayer.Deps)

	mu    sync.Mutex
	trace []string
	// onStep runs inside the step's goroutine, before the step.
	onStep func(name string)
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// newRig is a world with n relayers, started but not yet recovered.
func newRig(t testing.TB, o sim.Options, n int) *rig {
	t.Helper()
	g := &rig{W: sim.NewWorld(o)}
	for i := range n {
		x := &node{i: i, rig: g, dir: t.TempDir(), logs: &syncBuffer{}}
		g.Nodes = append(g.Nodes, x)
		x.open(t)
		x.start(t)
	}
	t.Cleanup(func() {
		for _, x := range g.Nodes {
			x.r.Close()
			x.st.Close()
		}
	})
	return g
}

func three(t testing.TB) *rig { return newRig(t, sim.Options{Relayers: 3, Founders: 3}, 3) }

func (x *node) storePath() string { return filepath.Join(x.dir, "db", "store.db") }
func (x *node) pubDir() string    { return filepath.Join(x.dir, "pub") }

// tree is the published directory of this bridge.
func (x *node) tree() string {
	bridge := x.rig.W.Bridge()
	return filepath.Join(x.pubDir(), strconv.FormatUint(x.rig.W.ChainID(), 10), base58.Encode(bridge[:]))
}

func (x *node) open(t testing.TB) {
	t.Helper()
	w, id := x.rig.W, x.rig.W.Identities[x.i]
	st, err := store.Open(x.storePath(), store.Identity{ChainID: w.ChainID(), Vault: w.VaultAddress(),
		Registry: w.Bridge(), NodeWallet: id.NodeWallet})
	must(t, err)
	must(t, w.PrimeStore(st, watched))
	pub, err := publish.New(x.pubDir(), w.ChainID(), w.Bridge())
	must(t, err)
	x.st, x.pub = st, pub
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
	c.Publish.PublicURL = ""
	return c
}

func (x *node) deps(t testing.TB) relayer.Deps {
	t.Helper()
	w, id := x.rig.W, x.rig.W.Identities[x.i]
	polygon, err := evm.NewMulti([]evm.Source{w.Source(0), w.Source(1)})
	must(t, err)
	cfg := testConfig(w)
	cfg.Publish.Dir = x.pubDir()
	cfg.Publish.PublicURL = url(x.i)
	peers := clusterPeers{g: x.rig}
	return relayer.Deps{
		DialRemote: func(string) credits.Chain { return w.Chain() },
		Cfg:        cfg, Store: x.st, Pub: x.pub, Peers: peers, Own: peers, Ten: w.Ten(x.i), Chain: w.Chain(),
		Polygon: polygon, Vault: w.VaultReader(), Submitter: w.Submitter(x.i), NodeWallet: id.NodeWallet,
		Signer: id.Signer, Clock: w.Clock, Seed: int64(x.i + 1), Version: "test",
		Log: slog.New(slog.NewJSONHandler(x.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		OnStep: func(name string) {
			x.mu.Lock()
			x.trace = append(x.trace, name)
			f := x.onStep
			x.mu.Unlock()
			if f != nil {
				f(name)
			}
		},
	}
}

func (x *node) start(t testing.TB) {
	t.Helper()
	d := x.deps(t)
	if x.change != nil {
		x.change(&d)
	}
	r, err := relayer.New(d)
	must(t, err)
	x.r = r
}

// restart closes the store and the relayer and starts them again, as a new process does.
func (x *node) restart(t testing.TB) {
	t.Helper()
	x.r.Close()
	must(t, x.st.Close())
	x.rig.W.Restart(x.i)
	x.open(t)
	x.start(t)
}

func (x *node) steps() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return slices.Clone(x.trace)
}

func (x *node) forget() {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.trace = nil
}

func (x *node) setOnStep(f func(string)) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.onStep = f
}

func (x *node) cycle(t testing.TB) {
	t.Helper()
	must(t, x.r.Cycle(ctx))
}

func (x *node) alarm(name string) bool { return slices.Contains(x.r.Alarms(), name) }

// run is n rounds of every relayer's cycle, 61 s apart.
func (g *rig) run(t testing.TB, n int) {
	t.Helper()
	for range n {
		for _, x := range g.Nodes {
			x.cycle(t)
		}
		g.W.Advance(61 * time.Second)
	}
}

// jump moves the time on by d, as if every watch had seen the blocks in between.
func (g *rig) jump(t testing.TB, d time.Duration) {
	t.Helper()
	g.W.Advance(d)
	for _, x := range g.Nodes {
		must(t, g.W.PrimeStore(x.st, watched))
	}
}

func (g *rig) applied(ty cert.Type) (n int) {
	for _, r := range g.W.Relays(ty) {
		if r.Outcome == "applied" {
			n++
		}
	}
	return n
}

// files are the files below dir, by relative path.
func files(t testing.TB, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		out[rel] = string(data)
		return err
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return out
}

var _ io.Writer = (*syncBuffer)(nil)

// ---- peers --------------------------------------------------------------------------------------

// url is the signatureUrl the sim's Registry holds for relayer i.
func url(i int) string { return "https://relayer" + strconv.Itoa(i) + ".example/sig" }

// clusterPeers serves the files of the relayer of a URL.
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
