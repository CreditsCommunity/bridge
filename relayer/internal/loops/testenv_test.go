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

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

var ctx = context.Background()

// watched is the block hashes a relayer's watch is primed with: more than proofDepth + 2 x confirmations.
const watched = 130

// env is one relayer.
type env struct {
	I     int
	W     *sim.World
	Ten   contracts.Ten
	Store *store.Store
	Pub   *publish.Publisher
	Peers publish.PeerFetcher
	Pipe  *pipeline.Pipeline
	Rand  *rand.Rand
}

type cluster struct {
	W    *sim.World
	Envs []*env
}

// newCluster is n relayers of set 0, synced, each reading the files the others publish.
func newCluster(t *testing.T, n int) *cluster {
	t.Helper()
	w := sim.NewWorld(sim.Options{Relayers: n, Founders: n})
	c := &cluster{W: w}
	urls := map[common.Address]string{}
	for i, id := range w.Identities {
		urls[id.Signer.Address()] = strconv.Itoa(i)
	}
	for i, id := range w.Identities {
		dir := t.TempDir()
		st, err := store.Open(filepath.Join(dir, "db", "store.db"), store.Identity{ChainID: w.ChainID(),
			Vault: w.VaultAddress(), Registry: w.Bridge(), NodeWallet: id.NodeWallet})
		must(t, err)
		t.Cleanup(func() { st.Close() })
		must(t, w.PrimeStore(st, watched))
		pub, err := publish.New(filepath.Join(dir, "pub"), w.ChainID(), w.Bridge())
		must(t, err)
		e := &env{I: i, W: w, Ten: w.Ten(i), Store: st, Pub: pub, Peers: clusterPeers{c: c},
			Rand: rand.New(rand.NewSource(int64(i)))}
		e.Pipe = pipeline.New(pipeline.Deps{
			Store: st, Pub: pub, Peers: e.Peers,
			Ten:     func() contracts.Ten { return e.Ten },
			Balance: func(ctx context.Context) (units.CS, error) { return w.Chain().Balance(ctx, id.NodeWallet) },
			Vault:   w.VaultAddress(), ChainID: w.ChainID(), Bridge: w.Bridge(), Signer: id.Signer,
			Self: id.NodeWallet, Clock: w.Clock, Rand: e.Rand,
			Cfg: config.RelayerCfg{SubmitDelayMax: config.Duration{Duration: time.Minute},
				PostAfter: config.Duration{Duration: 2 * time.Minute}},
			MemberURLs: func() map[common.Address]string { return urls },
		})
		c.Envs = append(c.Envs, e)
	}
	return c
}

// clusterPeers serves the files of the relayer of a URL.
type clusterPeers struct {
	publish.PeerFetcher
	c *cluster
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
