// The environment of the loop tests: one Env per relayer over one sim.World. Later tasks add what their loops need
// to env and to newCluster.
package loops_test

import (
	"context"
	"math/rand"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

var ctx = context.Background()

// watched is the block hashes a relayer's watch is primed with: more than proofDepth + 2 x confirmations.
const watched = 130

// deployBlock is the Polygon block of the simulated vault's start.
const deployBlock = 50_000_000

// env is one relayer.
type env struct {
	I     int
	W     *sim.World
	Ten   contracts.Ten
	Store *store.Store
	Pub   *publish.Publisher
	// PubDir is the directory Pub writes to.
	PubDir string
	Peers  publish.PeerFetcher
	Pipe   *pipeline.Pipeline
	// purposes, when set, sees what each signature of the env is asked for.
	purposes func(loops.Purpose)
	Rand     *rand.Rand
	// L is the loops' environment over the same parts; Faults and Signer go into both.
	L      *loops.Env
	Faults faults.Set
	urls   map[common.Address]string
	// founders is how many of the identities the configuration names as founders.
	founders int
}

type cluster struct {
	W    *sim.World
	Envs []*env
}

// newCluster is n relayers of set 0, synced, each reading the files the others publish.
func newCluster(t *testing.T, n int) *cluster {
	t.Helper()
	return newClusterOf(t, sim.Options{Relayers: n, Founders: n})
}

// newClusterOf is newCluster of a world with options o; its spare identities run no relayer.
func newClusterOf(t *testing.T, o sim.Options) *cluster {
	t.Helper()
	w := sim.NewWorld(o)
	c := &cluster{W: w}
	urls := map[common.Address]string{}
	for i, id := range w.Identities {
		urls[id.Signer.Address()] = strconv.Itoa(i)
	}
	for i, id := range w.Identities[:o.Relayers] {
		dir := t.TempDir()
		st, err := store.Open(filepath.Join(dir, "db", "store.db"), store.Identity{ChainID: w.ChainID(),
			Vault: w.VaultAddress(), Registry: w.Bridge(), NodeWallet: id.NodeWallet})
		must(t, err)
		t.Cleanup(func() { st.Close() })
		must(t, w.PrimeStore(st, watched))
		pub, err := publish.New(filepath.Join(dir, "pub"), w.ChainID(), w.Bridge())
		must(t, err)
		e := &env{I: i, W: w, Ten: w.Ten(i), Store: st, Pub: pub, PubDir: filepath.Join(dir, "pub"), Peers: clusterPeers{c: c},
			Rand: rand.New(rand.NewSource(int64(i))), urls: urls, founders: o.Relayers}
		e.start(t)
		c.Envs = append(c.Envs, e)
	}
	return c
}

// start makes the relayer's pipeline and loop environment over its store, as a (re)started process does.
func (e *env) start(t *testing.T) {
	t.Helper()
	w, id := e.W, e.W.Identities[e.I]
	e.Pipe = pipeline.New(pipeline.Deps{
		Store: e.Store, Pub: e.Pub, Peers: e.Peers,
		Ten:     func() contracts.Ten { return e.Ten },
		Balance: func(ctx context.Context) (units.CS, error) { return w.Chain().Balance(ctx, id.NodeWallet) },
		Vault:   w.VaultAddress(), ChainID: w.ChainID(), Bridge: w.Bridge(), Signer: noting{id.Signer, e, t},
		Self: id.NodeWallet, Clock: w.Clock, Rand: e.Rand, Faults: e.Faults,
		Cfg: config.RelayerCfg{SubmitDelayMax: config.Duration{Duration: time.Minute},
			PostAfter: config.Duration{Duration: 2 * time.Minute}},
		MemberURLs: func() map[common.Address]string { return e.urls },
		Depth:      func() pipeline.Depth { return e.L.Health },
		Head: func(ctx context.Context) (int64, error) {
			s, err := w.Chain().Sync(ctx)
			return s.LastBlock, err
		},
		Decisions: func(ctx context.Context) ([]cert.Fact, error) { return e.L.Decisions(ctx) },
	})
	polygon, err := evm.NewMulti([]evm.Source{w.Source(0), w.Source(1)})
	must(t, err)
	mint := w.Address(cert.TargetMint)
	var cfg config.Config
	cfg.Credits.Confirmations = 10
	cfg.Polygon.ChainID = w.ChainID()
	cfg.Contracts.Mint = base58.Encode(mint[:])
	bridge := w.Bridge()
	cfg.Contracts.Registry = base58.Encode(bridge[:])
	bonds := w.Address(cert.TargetBonds)
	cfg.Contracts.Bonds = base58.Encode(bonds[:])
	rewards := w.Address(cert.TargetRewards)
	cfg.Contracts.Rewards = base58.Encode(rewards[:])
	cfg.Polygon.ChainID = w.ChainID()
	cfg.Polygon.Vault = w.VaultAddress().Hex()
	cfg.Polygon.VaultDeployBlock = deployBlock
	cfg.Polygon.LogWindow = 5000
	for _, x := range w.Identities[:e.founders] {
		cfg.Relayer.Founders = append(cfg.Relayer.Founders, base58.Encode(x.NodeWallet[:]))
	}
	e.L = &loops.Env{
		Self: loops.SelfInfo{NodeWallet: id.NodeWallet, Signer: id.Signer.Address()},
		Ten:  e.Ten, Chain: w.Chain(), Watch: credits.NewWatch(w.Chain(), e.Store, 10, 100, w.Clock.Now),
		Polygon: polygon, Vault: w.VaultReader(), Submitter: w.Submitter(e.I), Pipe: e.Pipe, Store: e.Store,
		Pub: e.Pub, Peers: e.Peers, Signer: noting{id.Signer, e, t}, Pauser: id.Signer, Clock: w.Clock, Rand: e.Rand, Faults: e.Faults, Cfg: cfg,
		MemberURLs: func() map[common.Address]string { return e.urls },
	}
}

// clusterPeers serves the files of the relayer of a URL.
type clusterPeers struct {
	publish.PeerFetcher
	c *cluster
}

// Open serves the open.json of the relayer of a URL.
func (p clusterPeers) Open(_ context.Context, base string, t cert.Type) ([]publish.OpenSig, error) {
	for _, e := range p.c.Envs {
		if strconv.Itoa(e.I) == base {
			l, ok, err := e.Pub.GetOpen(t)
			if err != nil || !ok {
				return nil, publish.ErrPeerNotFound
			}
			return l, nil
		}
	}
	return nil, publish.ErrPeer
}

func (p clusterPeers) Cert(_ context.Context, base string, t cert.Type, key string) (publish.CertFile, error) {
	i, err := strconv.Atoi(base)
	if err != nil {
		return publish.CertFile{}, publish.ErrBadURL
	}
	f, ok, err := p.c.Envs[i].Pub.GetCert(t, key)
	if err != nil || !ok {
		return publish.CertFile{}, publish.ErrPeerNotFound
	}
	return f, nil
}

func (p clusterPeers) Update(_ context.Context, base, kind string, nonce uint64) (publish.UpdateFile, error) {
	i, err := strconv.Atoi(base)
	if err != nil {
		return publish.UpdateFile{}, publish.ErrBadURL
	}
	f, ok, err := p.c.Envs[i].Pub.GetUpdate(kind, nonce)
	if err != nil || !ok {
		return publish.UpdateFile{}, publish.ErrPeerNotFound
	}
	return f, nil
}

// pipe is one round of every relayer's pipeline: collect, submit, let the random delay pass, submit.
func (c *cluster) pipe(t *testing.T) {
	t.Helper()
	for _, e := range c.Envs {
		must(t, e.Pipe.Collect(ctx))
		must(t, e.Pipe.PostStep(ctx))
		must(t, e.Pipe.SubmitStep(ctx))
	}
	c.W.Advance(61 * time.Second)
	for _, e := range c.Envs {
		must(t, e.Pipe.SubmitStep(ctx))
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestClusterMintsADeposit(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	id := c.W.Deposit([32]byte{31: 1}, 100_000_000, 0)
	for _, e := range c.Envs {
		must(t, e.Pipe.Sign(ctx, pipeline.Item{Fact: c.W.MintFact(id)}))
	}
	c.pipe(t)
	if !c.W.Minted(id) || len(c.W.Relays(cert.Mint)) != 1 {
		t.Fatalf("%+v", c.W.Relays(cert.Mint))
	}
}
