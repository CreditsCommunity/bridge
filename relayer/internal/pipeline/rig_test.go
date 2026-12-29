package pipeline_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

var ctx = context.Background()

const usd = units.CsUSDC(1_000_000)

// rig is a world with one pipeline per identity; the peers read each other's published files.
type rig struct {
	t     *testing.T
	w     *sim.World
	nodes []*node
	// cut[i][j]: relayer i cannot fetch from relayer j.
	cut map[[2]int]bool
	// uncertain is the last uncertain block every relayer's watch has seen.
	uncertain int64
}

// head is the node's last block.
func (r *rig) head(context.Context) (int64, error) {
	s, err := r.w.Chain().Sync(ctx)
	return s.LastBlock, err
}

// rigDepth is deep 10 blocks below the head and more than 100 past an uncertain block, as a block watch is.
type rigDepth struct{ r *rig }

func (d rigDepth) SafeToSign(seq int64) bool {
	head, err := d.r.head(ctx)
	return err == nil && head-seq >= 10 && head-d.r.uncertain > 100
}

func (d rigDepth) Uncertain() int64 { return d.r.uncertain }

type node struct {
	r      *rig
	i      int
	dir    string
	p      *pipeline.Pipeline
	st     *store.Store
	pub    *publish.Publisher
	signer *countingSigner
	faults faults.Set
	peers  publish.PeerFetcher
	urls   map[common.Address]string
	// hook changes the adapters this relayer's pipeline uses.
	hook func(contracts.Ten) contracts.Ten
	// formerKey is Deps.FormerKey.
	formerKey func([]cert.Target) bool
	// wrapStore changes the store the pipeline uses.
	wrapStore func(*store.Store) pipeline.Store
	// onDepth is told that the pipeline took the depth.
	onDepth func()
	// decisions is what Gov shows (Deps.Decisions).
	decisions func(context.Context) ([]cert.Fact, error)
	// inFlight and turn are Deps.MaxInFlight and Deps.Turn (0: the turns are not waited for); wallet, when not nil, is Deps.Wallet.
	inFlight int
	turn     time.Duration
	// single has every certificate go in its own call.
	single bool
	wallet pipeline.Wallet
	logs   bytes.Buffer
}

func url(i int) string { return "http://r" + strconv.Itoa(i) }

func newRig(t *testing.T, n, spares int) *rig {
	t.Helper()
	w := sim.NewWorld(sim.Options{Relayers: n, Founders: n, Spares: spares})
	r := &rig{t: t, w: w, cut: map[[2]int]bool{}}
	urls := map[common.Address]string{}
	for i, id := range w.Identities {
		urls[id.Signer.Address()] = url(i)
	}
	for i := range w.Identities {
		nd := &node{r: r, i: i, dir: t.TempDir(), urls: urls, signer: &countingSigner{Signer: w.Identities[i].Signer},
			inFlight: 8}
		nd.peers = &filePeers{r: r, self: i}
		nd.open()
		r.nodes = append(r.nodes, nd)
	}
	return r
}

// open (re)starts the relayer on its directory.
func (n *node) open() {
	n.r.t.Helper()
	w := n.r.w
	if n.st != nil {
		must(n.r.t, n.st.Close())
	}
	id := w.Identities[n.i]
	st, err := store.Open(filepath.Join(n.dir, "db", "store.db"), store.Identity{ChainID: w.ChainID(),
		Vault: w.VaultAddress(), Registry: w.Bridge(), NodeWallet: id.NodeWallet})
	must(n.r.t, err)
	n.st = st
	n.r.t.Cleanup(func() { st.Close() })
	n.pub, err = publish.New(filepath.Join(n.dir, "pub"), w.ChainID(), w.Bridge())
	must(n.r.t, err)
	n.build()
}

// build makes the pipeline anew from the node's parts.
func (n *node) build() {
	w := n.r.w
	id := w.Identities[n.i]
	var st pipeline.Store = n.st
	if n.wrapStore != nil {
		st = n.wrapStore(n.st)
	}
	n.p = pipeline.New(pipeline.Deps{
		Store: st, Pub: n.pub, Peers: n.peers,
		Posts: &publish.PostScan{Chain: w.Chain(), Registry: w.Address(cert.TargetRegistry)},
		Ten: func() contracts.Ten {
			ten := w.Ten(n.i)
			if n.hook != nil {
				ten = n.hook(ten)
			}
			return ten
		},
		Balance: func(ctx context.Context) (units.CS, error) { return w.Chain().Balance(ctx, id.NodeWallet) },
		Vault:   w.VaultAddress(), ChainID: w.ChainID(), Bridge: w.Bridge(), Signer: n.signer, Self: id.NodeWallet,
		Clock: w.Clock, Rand: rand.New(rand.NewSource(1)), Faults: n.faults,
		Log: slog.New(slog.NewTextHandler(&n.logs, nil)),
		Cfg: config.RelayerCfg{SubmitDelayMax: config.Duration{Duration: time.Minute},
			PostAfter: config.Duration{Duration: 2 * time.Minute}},
		MemberURLs: func() map[common.Address]string { return n.urls },
		Decisions:  n.decisions,
		Depth: func() pipeline.Depth {
			if n.onDepth != nil {
				n.onDepth()
			}
			return rigDepth{n.r}
		},
		Head:        n.r.head,
		MaxInFlight: n.inFlight, Turn: n.turn, Wallet: n.wallet,
		FormerKey: func(t []cert.Target) bool { return n.formerKey != nil && n.formerKey(t) },
	})
	if n.single {
		pipeline.Single(n.p)
	}
}

type countingSigner struct {
	pipeline.Signer
	n int
}

func (s *countingSigner) SignDigest(d [32]byte) ([65]byte, error) {
	s.n++
	return s.Signer.SignDigest(d)
}

// filePeers serves what the other relayers published.
type filePeers struct {
	publish.PeerFetcher
	r    *rig
	self int
}

func (p *filePeers) Cert(_ context.Context, base string, t cert.Type, key string) (publish.CertFile, error) {
	for j, n := range p.r.nodes {
		if url(j) != base {
			continue
		}
		if p.r.cut[[2]int{p.self, j}] || n.faults.Has(faults.NoHTTPS) {
			return publish.CertFile{}, publish.ErrPeer
		}
		f, ok, err := n.pub.GetCert(t, key)
		if err != nil || !ok {
			return publish.CertFile{}, publish.ErrPeerNotFound
		}
		return f, nil
	}
	return publish.CertFile{}, publish.ErrPeer
}

// Open serves the open.json of the other relayer, as Cert serves its files.
func (p *filePeers) Open(_ context.Context, base string, t cert.Type) ([]publish.OpenSig, error) {
	for j, n := range p.r.nodes {
		if url(j) != base {
			continue
		}
		if p.r.cut[[2]int{p.self, j}] || n.faults.Has(faults.NoHTTPS) {
			return nil, publish.ErrPeer
		}
		l, ok, err := n.pub.GetOpen(t)
		if err != nil || !ok {
			return nil, publish.ErrPeerNotFound
		}
		return l, nil
	}
	return nil, publish.ErrPeer
}

// post is identity from's post on Registry.
func (r *rig) post(from int, t cert.Type, key string, sig [65]byte) {
	r.t.Helper()
	must(r.t, r.w.Registry(from).Post(ctx, t, key, sig))
	r.w.AdvanceCreditsBlocks(1) // a post counts once its state row is on the chain
}

// posts counts the post calls of Registry's history.
func (r *rig) posts() (n int) {
	r.t.Helper()
	for offset := int64(0); ; offset += 100 {
		rows, err := r.w.Chain().ContractTxs(ctx, r.w.Address(cert.TargetRegistry), offset, 100)
		must(r.t, err)
		for _, x := range rows {
			if x.Kind == credits.KindCall && x.Method == "post" {
				n++
			}
		}
		if len(rows) < 100 {
			return n
		}
	}
}

// hooked wraps one contract: what relay or certDone answer instead of the sim.
type hooks struct {
	relay    func(ctx context.Context, s cert.Signed) (contracts.RelayResult, error)
	certDone func(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error)
	slots    func() (uint64, uint64, error)
}

type custodyHook struct {
	contracts.Custody
	hooks
}

func (c custodyHook) Relay(ctx context.Context, s cert.Signed) (contracts.RelayResult, error) {
	if c.relay != nil {
		return c.relay(ctx, s)
	}
	return c.Custody.Relay(ctx, s)
}

func (c custodyHook) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	if c.certDone != nil {
		return c.certDone(ctx, t, key)
	}
	return c.Custody.CertDone(ctx, t, key)
}

type exchangeHook struct {
	contracts.Exchange
	hooks
}

func (c exchangeHook) ClaimSlots(ctx context.Context) (uint64, uint64, error) {
	if c.slots != nil {
		return c.slots()
	}
	return c.Exchange.ClaimSlots(ctx)
}

func (c exchangeHook) Relay(ctx context.Context, s cert.Signed) (contracts.RelayResult, error) {
	return c.relay(ctx, s)
}

func (c exchangeHook) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	return c.certDone(ctx, t, key)
}

type tokenHook struct {
	contracts.Token
	hooks
}

func (c tokenHook) Relay(ctx context.Context, s cert.Signed) (contracts.RelayResult, error) {
	if c.relay != nil {
		return c.relay(ctx, s)
	}
	return c.Token.Relay(ctx, s)
}

func refused() error {
	return &contracts.CallError{NodeCode: 1, NodeMessage: "call to contract failed"}
}

// ---- helpers

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func seq(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

func user(n byte) [32]byte { return [32]byte{0: 0xee, 31: n} }

// burns makes a mint and n burns and returns their certificates, ids 0..n-1.
func (r *rig) burns(n int) []cert.Fact {
	r.t.Helper()
	w := r.w
	signers := seq(len(w.Identities)/2 + 1)
	id := w.Deposit(user(1), 1000*usd, 0)
	s := w.Sign(w.MintFact(id), signers...)
	must(r.t, w.Mint(0).Mint(ctx, s.Fact, s.Sigs))
	o, ok, err := w.Mint(0).Order(ctx, id)
	must(r.t, err)
	if !ok {
		r.t.Fatal("no order")
	}
	_, err = w.Token(0).Relay(ctx, w.Sign(o.Fact(), signers...))
	must(r.t, err)
	var out []cert.Fact
	for range n {
		bid, err := w.BurnForEvm(user(1), 10*usd, common.HexToAddress("0x2222222222222222222222222222222222222222"))
		must(r.t, err)
		b, ok, err := w.Token(0).Burn(ctx, bid)
		must(r.t, err)
		if !ok {
			r.t.Fatal("no burn")
		}
		out = append(out, b.Fact())
	}
	return out
}

func burnItem(f cert.Fact) pipeline.Item {
	return pipeline.Item{Fact: f, Targets: []cert.Target{cert.TargetCustody}, Strict: true}
}

// sign makes the relayers ids sign it.
func (r *rig) sign(it pipeline.Item, ids ...int) {
	r.t.Helper()
	for _, i := range ids {
		must(r.t, r.nodes[i].p.Sign(ctx, it))
	}
}

func (n *node) collect() {
	n.r.t.Helper()
	must(n.r.t, n.p.Collect(ctx))
}

// submit runs SubmitStep; an unknown outcome is reported by it and is not a failure here.
func (n *node) submit() {
	n.r.t.Helper()
	if err := n.p.SubmitStep(ctx); !errors.Is(err, credits.ErrOutcomeUnknown) {
		must(n.r.t, err)
	}
}

// run submits, lets the random delay pass and submits again.
func (n *node) run() {
	n.r.t.Helper()
	n.submit()
	n.r.w.Advance(61 * time.Second)
	n.submit()
}

func (n *node) state(t cert.Type, key string, target cert.Target) store.RelayRec {
	n.r.t.Helper()
	rec, _, err := n.st.RelayState(t, key, target)
	must(n.r.t, err)
	return rec
}

func (n *node) alarm(name string) bool { return slices.Contains(n.p.Alarms(), name) }

func (r *rig) relays(t cert.Type) int { return len(r.w.Relays(t)) }

// failStore fails the write of a record.
type failStore struct{ *store.Store }

func (failStore) RecordFact(store.CertRecord) error { return errors.New("disk full") }

func describe(r contracts.RelayResult, err error) string { return fmt.Sprintf("%+v %v", r, err) }
