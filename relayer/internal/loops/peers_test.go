package loops_test

import (
	"context"
	"math/big"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// openVault is a vault with the signers of the test, at its migration time.
type openVault struct {
	evm.VaultReader
	signers []common.Address
	need    int
}

func (v openVault) Signers(context.Context, uint64) (uint64, []common.Address, error) {
	return 0, v.signers, nil
}
func (v openVault) Thresholds(context.Context, uint64) (int, int, error) { return v.need, v.need, nil }
func (v openVault) MigrationTime(context.Context, uint64) (uint64, error) {
	return 1, nil
}
func (v openVault) Claimed(context.Context, uint64, uint64) (bool, error) { return false, nil }

// manyPeers answers the claim of an id with the peer's signature when answer says so; a hanging peer only returns
// when the caller gives up.
type manyPeers struct {
	publish.PeerFetcher
	hang   map[string]bool
	answer func(url string, id uint64) (publish.ClaimFile, bool)
	mu     sync.Mutex
	asked  map[string]int
}

func (p *manyPeers) Claim(ctx context.Context, url string, id uint64) (publish.ClaimFile, error) {
	p.mu.Lock()
	p.asked[url]++
	p.mu.Unlock()
	if p.hang[url] {
		<-ctx.Done()
		return publish.ClaimFile{}, ctx.Err()
	}
	if f, ok := p.answer(url, id); ok {
		return f, nil
	}
	return publish.ClaimFile{}, publish.ErrPeerNotFound
}

// count is the fetches made of url, total those of all: publish.Ask can return before its last fetches do.
func (p *manyPeers) count(url string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.asked[url]
}

func (p *manyPeers) total() (n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, v := range p.asked {
		n += v
	}
	return n
}

// records counts what would be sent.
type records struct {
	evm.Submitter
	sent []evm.SignedUpdate
}

func (r *records) Submit(_ context.Context, u evm.SignedUpdate) (common.Hash, error) {
	r.sent = append(r.sent, u)
	return common.Hash{1}, nil
}

// peerRig is one relayer with kind 1 claims of its own and n peers that are vault signers.
type peerRig struct {
	c     *wcluster
	e     *env
	peers *manyPeers
	sent  *records
}

func newPeerRig(t *testing.T, n, hanging int, claims []uint64, complete func(id uint64) bool) *peerRig {
	t.Helper()
	c := &wcluster{cluster: newCluster(t, 3)}
	e := c.Envs[0]
	c.wire(e)
	chain := c.W.ChainID()
	domain := eip712.VaultDomain(bigInt(chain), c.W.VaultAddress())
	claim := func(id uint64) eip712.Claim {
		return eip712.Claim{WithdrawalID: id, Kind: 1, To: evmUser, Amount: big.NewInt(1), CreditsTo: user(2),
			Fallback: evmUser}
	}
	signers := []common.Address{e.L.Self.Signer}
	urls := map[common.Address]string{}
	keys := map[string]func([32]byte) string{}
	p := &manyPeers{hang: map[string]bool{}, asked: map[string]int{}}
	for i := range n {
		key, err := crypto.ToECDSA(crypto.Keccak256([]byte("peer " + strconv.Itoa(i))))
		must(t, err)
		a, url := crypto.PubkeyToAddress(key.PublicKey), "peer"+strconv.Itoa(i)
		signers, urls[a], p.hang[url] = append(signers, a), url, i < hanging
		keys[url] = func(digest [32]byte) string {
			sig, err := crypto.Sign(digest[:], key)
			must(t, err)
			sig[64] += 27
			return hexutil.Encode(sig)
		}
	}
	p.answer = func(url string, id uint64) (publish.ClaimFile, bool) {
		if !complete(id) {
			return publish.ClaimFile{}, false
		}
		return publish.ClaimFile{Signature: keys[url](eip712.Digest(domain, claim(id)))}, true
	}
	for _, id := range claims {
		cl := claim(id)
		hash := eip712.HashStruct(cl)
		must(t, e.Store.RecordWithdrawal(store.Signed{ID: id, ClaimHash: hash}))
		sig, err := e.W.Identities[0].Signer.SignDigest(eip712.Digest(domain, cl))
		must(t, err)
		zero := hexutil.Encode(make([]byte, 32))
		creditsTo := user(2)
		must(t, e.Pub.PutClaim(publish.ClaimFile{ChainID: strconv.FormatUint(chain, 10),
			Vault: c.W.VaultAddress().Hex(), WithdrawalID: strconv.FormatUint(id, 10), Kind: 1, To: evmUser.Hex(),
			Amount: "1", CreditsTo: hexutil.Encode(creditsTo[:]), Fallback: evmUser.Hex(),
			Signer: e.L.Self.Signer.Hex(), Signature: hexutil.Encode(sig[:]), ClaimHash: hexutil.Encode(hash[:]),
			CreditsBlockHash: zero}))
	}
	sent := &records{Submitter: e.L.Submitter}
	e.L.Submitter, e.L.Peers = sent, p
	e.L.Vault = openVault{e.L.Vault, signers, 7}
	e.L.MemberURLs = func() map[common.Address]string { return urls }
	return &peerRig{c, e, p, sent}
}

// step is one MigrationClaimsStep; it returns how long it took.
func (r *peerRig) step(t *testing.T) time.Duration {
	t.Helper()
	r.e.refresh(t)
	start := time.Now()
	must(t, loops.MigrationClaimsStep(ctx, r.e.L))
	return time.Since(start)
}

func TestClaimCompletesDespiteHangingPeers(t *testing.T) {
	t.Parallel()
	r := newPeerRig(t, 63, 40, []uint64{0}, func(uint64) bool { return true })
	r.step(t) // the delay starts
	r.c.jump(t, 121*time.Second)
	if took := r.step(t); took > 4*time.Second {
		t.Fatalf("took %v", took)
	}
	if len(r.sent.sent) != 1 || len(r.sent.sent[0].Sigs) != 7 {
		t.Fatalf("%+v", r.sent.sent)
	}
}

// A hanging peer is waited for once a step, however many claims are incomplete.
func TestHangingPeerCostsOneWaitAStep(t *testing.T) {
	t.Parallel()
	r := newPeerRig(t, 8, 2, []uint64{0, 1, 2, 3}, func(uint64) bool { return false })
	r.step(t)
	r.c.jump(t, 121*time.Second)
	if took := r.step(t); took > 9*time.Second {
		t.Fatalf("took %v", took)
	}
	if r.peers.count("peer0") != 1 || r.peers.count("peer5") != 4 || len(r.sent.sent) != 0 {
		t.Fatal(r.peers.count("peer0"), r.peers.count("peer5"))
	}
}

func TestIncompleteClaimsDoNotStarveACompleteOne(t *testing.T) {
	t.Parallel()
	var ids []uint64
	for i := range uint64(40) {
		ids = append(ids, i)
	}
	r := newPeerRig(t, 8, 0, ids, func(id uint64) bool { return id == 39 })
	for range 6 {
		before := r.peers.total()
		r.step(t)
		after := r.peers.total()
		if after-before > 16*8 {
			t.Fatalf("%d fetches in one step", after-before)
		}
		r.c.jump(t, 121*time.Second)
	}
	if len(r.sent.sent) != 1 || r.sent.sent[0].Message.(eip712.Claim).WithdrawalID != 39 {
		t.Fatalf("%+v", r.sent.sent)
	}
}

// slowRecords takes 10 s of the relayer's clock for each record.
type slowRecords struct {
	loops.Records
	c     *wcluster
	calls *int
}

func (s slowRecords) Get(ctx context.Context, src archive.Source, id uint64) (archive.Record, error) {
	*s.calls++
	s.c.W.Advance(10 * time.Second)
	return s.Records.Get(ctx, src, id)
}

func TestBurnStepStopsAtItsBudget(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 100*usd)
	for range 5 {
		c.burn(t, 10*usd)
	}
	c.deep(t)
	e, calls := c.Envs[0], 0
	e.L.Records = slowRecords{e.L.Records, c, &calls}
	e.refresh(t)
	must(t, loops.BurnStep(ctx, e.L))
	if calls != 2 || e.cursor(t, store.CurNextBurnToCertify) != 2 {
		t.Fatalf("%d reads, cursor %d", calls, e.cursor(t, store.CurNextBurnToCertify))
	}
}
