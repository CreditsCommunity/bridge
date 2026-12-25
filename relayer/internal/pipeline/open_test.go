package pipeline_test

// Many signatures in one file, and a mint sent with every collected signature (spec 9.19, task R3).

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

func openKeys(t *testing.T, n *node, ty cert.Type) (out []string) {
	t.Helper()
	l, _, err := n.pub.GetOpen(ty)
	must(t, err)
	for _, s := range l {
		out = append(out, s.Key)
		f, ok, err := n.pub.GetCert(ty, s.Key)
		must(t, err)
		if !ok || f.Signature != s.Sig || f.StructHash != s.Hash {
			t.Errorf("open.json %s differs from the single file", s.Key)
		}
	}
	return out
}

// countedPeers counts the single files asked of each other peer (relayer 0's own are its check of its URL); change may alter or refuse a peer's open.json.
type countedPeers struct {
	publish.PeerFetcher
	mu     *sync.Mutex
	asked  map[string][]string
	change func(base string, l []publish.OpenSig) ([]publish.OpenSig, error)
}

func (c countedPeers) Cert(ctx context.Context, base string, t cert.Type, key string) (publish.CertFile, error) {
	if base != url(0) {
		c.mu.Lock()
		c.asked[base] = append(c.asked[base], key)
		c.mu.Unlock()
	}
	return c.PeerFetcher.Cert(ctx, base, t, key)
}

func (c countedPeers) Open(ctx context.Context, base string, t cert.Type) ([]publish.OpenSig, error) {
	l, err := c.PeerFetcher.Open(ctx, base, t)
	if err != nil || c.change == nil {
		return l, err
	}
	return c.change(base, l)
}

func (c countedPeers) count() (n int) {
	for _, l := range c.asked {
		n += len(l)
	}
	return n
}

func (n *node) counted() countedPeers {
	c := countedPeers{PeerFetcher: n.peers, mu: &sync.Mutex{}, asked: map[string][]string{}}
	n.peers = c
	n.build()
	return c
}

// open.json holds the signatures of the certificates not yet settled, the newest last, as the single files do.
func TestOpenFileHoldsTheUnsettled(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	facts := r.burns(3)
	n := r.nodes[0]
	for _, f := range facts {
		r.sign(burnItem(f), 0)
	}
	if got := strings.Join(openKeys(t, n, cert.Burn), ","); got != "0,1,2" {
		t.Fatal(got)
	}
	r.sign(burnItem(facts[0]), 1, 2)
	r.sign(burnItem(facts[1]), 1, 2)
	r.sign(burnItem(facts[2]), 1, 2)
	n.collect()
	n.run()
	r.w.AdvanceCreditsBlocks(10)
	n.run()
	if got := openKeys(t, n, cert.Burn); len(got) != 0 {
		t.Fatal("settled and still there", got)
	}
}

// A restart writes it again from what the store has.
func TestOpenFileAfterARestart(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	r.sign(burnItem(f), 0)
	must(t, n.pub.PutOpen(cert.Burn, nil))
	n.open()
	must(t, n.p.Restore(ctx))
	if got := openKeys(t, n, cert.Burn); len(got) != 1 {
		t.Fatal(got)
	}
}

// The signature of a former key, kept while the copies are behind, is the one in open.json too.
func TestOpenFileCarriesAFormerKeysSignature(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	r.sign(burnItem(f), 0)
	key, err := keys.GenerateECKey(filepath.Join(t.TempDir(), "key"))
	must(t, err)
	n.signer = &countingSigner{Signer: key}
	behind := true
	n.formerKey = func([]cert.Target) bool { return behind }
	n.open()
	must(t, n.p.Restore(ctx))
	signer := func() common.Address {
		t.Helper()
		openKeys(t, n, cert.Burn)
		l, _, err := n.pub.GetOpen(cert.Burn)
		must(t, err)
		if len(l) != 1 {
			t.Fatal(l)
		}
		return r.signerOf(f, l[0].Sig)
	}
	if a := signer(); a != r.w.Identities[0].Signer.Address() {
		t.Fatal(a)
	}
	behind = false
	n.collect()
	if a := signer(); a != key.Address() {
		t.Fatal(a)
	}
}

// Fresh certificates are collected from one file a peer: no single file is asked.
func TestCollectFromOpenFiles(t *testing.T) {
	t.Parallel()
	r := newRig(t, 5, 0)
	facts := r.burns(4)
	n := r.nodes[0]
	peers := n.counted()
	// 2, 3 and 4 have signed nothing: each has a file, without these
	for _, i := range []int{2, 3, 4} {
		must(t, r.nodes[i].pub.PutOpen(cert.Burn, nil))
	}
	for _, f := range facts {
		r.sign(burnItem(f), 0, 1)
	}
	n.collect()
	for _, f := range facts {
		if got := n.p.Signatures(cert.Burn, f.Key(), f.StructHash(r.w.Bridge()), r.members()); got != 2 {
			t.Fatal(f.Key(), got)
		}
	}
	// those of 2, 3 and 4 are missing from their files: not asked one by one before 30 s
	if peers.count() != 0 {
		t.Fatal("single files asked", peers.asked)
	}
	r.w.Advance(31 * time.Second)
	n.collect()
	if len(peers.asked[url(1)]) != 0 || len(peers.asked[url(3)]) == 0 {
		t.Fatal(peers.asked)
	}
}

// A false signature, another fact's hash and an unknown key in a peer's file cost only themselves; after 30 s what is
// still missing is asked file by file.
func TestHostileOpenFile(t *testing.T) {
	t.Parallel()
	r := newRig(t, 5, 0)
	facts := r.burns(3)
	n := r.nodes[0]
	peers := n.counted()
	other, err := keys.GenerateECKey(filepath.Join(t.TempDir(), "key"))
	must(t, err)
	signed, err := other.SignDigest(cert.Digest(r.w.ChainID(), facts[0], r.w.Bridge(), r.w.VaultAddress()))
	must(t, err)
	stranger := hexutil.Encode(signed[:])
	peers.change = func(base string, l []publish.OpenSig) ([]publish.OpenSig, error) {
		if base != url(1) {
			return nil, publish.ErrPeer
		}
		l = slices.Clone(l)
		l[0].Sig = stranger // of its own fact, by nobody's key
		l[1].Hash = hexutil.Encode(bytes.Repeat([]byte{1}, 32))
		return append(l, publish.OpenSig{Key: "99", Hash: l[2].Hash, Sig: l[2].Sig}), nil
	}
	n.peers = peers
	n.build()
	for _, f := range facts {
		r.sign(burnItem(f), 0, 1)
	}
	have := func() (out []int) {
		for _, f := range facts {
			out = append(out, n.p.Signatures(cert.Burn, f.Key(), f.StructHash(r.w.Bridge()), r.members()))
		}
		return out
	}
	n.collect()
	if !slices.Equal(have(), []int{1, 1, 2}) || len(peers.asked[url(1)]) != 0 {
		t.Fatal(have(), peers.asked[url(1)])
	}
	r.w.Advance(31 * time.Second)
	n.collect()
	asked := slices.Clone(peers.asked[url(1)])
	slices.Sort(asked)
	if !slices.Equal(have(), []int{2, 2, 2}) || !slices.Equal(asked, []string{"0", "1"}) {
		t.Fatal(have(), asked)
	}
}

// A peer without open.json is collected as before: each file, at once.
func TestPeerWithoutOpenFile(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	peers := n.counted()
	peers.change = func(string, []publish.OpenSig) ([]publish.OpenSig, error) { return nil, publish.ErrPeerNotFound }
	n.peers = peers
	n.build()
	r.sign(burnItem(f), 0, 1, 2)
	n.collect()
	if got := n.p.Signatures(cert.Burn, f.Key(), f.StructHash(r.w.Bridge()), r.members()); got != 3 || peers.count() != 2 {
		t.Fatal(got, peers.asked)
	}
}

type mintAPI = contracts.Mint

type mintSigs struct {
	mintAPI
	got *[][][65]byte
}

func (m mintSigs) Mint(ctx context.Context, f cert.Fact, sigs [][65]byte) error {
	*m.got = append(*m.got, sigs)
	return m.mintAPI.Mint(ctx, f, sigs)
}

// A mint goes with every collected signature, sorted by signer; a burn with its threshold alone.
func TestMintGoesWithEverySignature(t *testing.T) {
	t.Parallel()
	r := newRig(t, 7, 0)
	burn := r.burns(1)[0]
	id := r.w.Deposit(user(2), 1000*usd, 0)
	mint := r.w.MintFact(id)
	n := r.nodes[0]
	var minted [][][65]byte
	var burned [][][65]byte
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Mint = mintSigs{ten.Mint, &minted}
		ten.Custody = custodyHook{ten.Custody, hooks{relay: func(c context.Context, s cert.Signed) (contracts.RelayResult, error) {
			burned = append(burned, s.Sigs)
			return r.w.Custody(0).Relay(c, s)
		}}}
		return ten
	}
	n.build()
	r.sign(pipeline.Item{Fact: mint}, seq(7)...)
	r.sign(burnItem(burn), seq(7)...)
	n.collect()
	n.run()
	if len(minted) != 1 || len(minted[0]) != 7 || len(burned) != 1 || len(burned[0]) != 4 {
		t.Fatal(len(minted), len(burned), minted, burned)
	}
	var signers []common.Address
	for _, sig := range minted[0] {
		a, err := eip712.Recover(cert.Digest(r.w.ChainID(), mint, r.w.Bridge(), r.w.VaultAddress()), sig)
		must(t, err)
		signers = append(signers, a)
	}
	if !slices.IsSortedFunc(signers, func(a, b common.Address) int { return bytes.Compare(a[:], b[:]) }) {
		t.Fatal(signers)
	}
}

// members are those of set 0.
func (r *rig) members() (out []cert.Member) {
	for _, id := range r.w.Identities {
		out = append(out, cert.Member{Signer: id.Signer.Address(), NodeWallet: id.NodeWallet})
	}
	return out
}

// A full open.json has left its oldest out: what is not in it is asked for at once.
func TestFullOpenFile(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	peers := n.counted()
	peers.change = func(string, []publish.OpenSig) (l []publish.OpenSig, _ error) {
		for i := range 256 {
			l = append(l, publish.OpenSig{Key: strconv.Itoa(1000 + i)})
		}
		return l, nil
	}
	n.peers = peers
	n.build()
	r.sign(burnItem(f), 0, 1, 2)
	n.collect()
	if got := n.p.Signatures(cert.Burn, f.Key(), f.StructHash(r.w.Bridge()), r.members()); got != 3 || peers.count() != 2 {
		t.Fatal(got, peers.asked)
	}
}
