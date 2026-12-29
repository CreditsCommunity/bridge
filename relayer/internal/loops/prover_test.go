package loops_test

import (
	"context"
	"math/big"
	"strconv"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/merkle"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// newProver is n relayers, wired as newWithdrawals, with the Token address of the configuration.
func newProver(t *testing.T, n int) *wcluster {
	t.Helper()
	return newProverWith(t, n, 3000*usd)
}

func newProverWith(t *testing.T, n int, amount units.CsUSDC) *wcluster {
	t.Helper()
	c := newWithdrawals(t, n, amount)
	for _, e := range c.Envs {
		token := c.W.Address(cert.TargetToken)
		e.L.Cfg.Contracts.Token = base58.Encode(token[:])
	}
	return c
}

func (p claimPeers) ClaimIndex(_ context.Context, base string) ([]uint64, error) {
	i, err := strconv.Atoi(base)
	if err != nil {
		return nil, publish.ErrBadURL
	}
	return p.c.Envs[i].Pub.ClaimIndex()
}

func claimOf(id uint64, amount int64) eip712.Claim {
	return eip712.Claim{WithdrawalID: id, To: evmUser, Amount: big.NewInt(amount)}
}

func claimFile(c *wcluster, claim eip712.Claim, signer common.Address, sig [65]byte) publish.ClaimFile {
	hash := eip712.HashStruct(claim)
	return publish.ClaimFile{ChainID: strconv.FormatUint(c.W.ChainID(), 10), Vault: c.W.VaultAddress().Hex(),
		WithdrawalID: strconv.FormatUint(claim.WithdrawalID, 10), Kind: claim.Kind, To: claim.To.Hex(),
		Amount: claim.Amount.String(), CreditsTo: hexutil.Encode(claim.CreditsTo[:]), Fallback: claim.Fallback.Hex(),
		Signer: signer.Hex(), Signature: hexutil.Encode(sig[:]), ClaimHash: hexutil.Encode(hash[:]),
		CreditsBlock: 1, CreditsBlockHash: hexutil.Encode(hash[:]), Version: "1"}
}

// serve publishes claim, signed by relayer i, as relayer i's own claim file.
func (c *wcluster) serve(t *testing.T, i int, claim eip712.Claim) {
	t.Helper()
	sig := c.W.SignClaim(claim, i)[0]
	must(t, c.Envs[i].Pub.PutClaim(claimFile(c, claim, c.W.Identities[i].Signer.Address(), sig)))
}

func (e *env) prove(t *testing.T) {
	t.Helper()
	e.refresh(t)
	must(t, loops.ProverStep(ctx, e.L))
}

// proofs is the number of proveFalseSignature calls Custody got.
func (c *wcluster) proofs(t *testing.T) (n int) {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetCustody), 0, 100)
	must(t, err)
	for _, r := range rows {
		if r.Method == "proveFalseSignature" {
			n++
		}
	}
	return n
}

func (c *wcluster) falseOf(t *testing.T, i int) (uint64, bool) {
	t.Helper()
	id, ok, err := c.W.Custody(0).FalseClaimOf(ctx, c.W.Identities[i].Signer.Address())
	must(t, err)
	return id, ok
}

func TestProveIDBeyondMargin(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	c.serve(t, 1, claimOf(64, 1*int64(usd)))
	c.Envs[0].prove(t)
	if _, ok := c.falseOf(t, 1); !ok {
		t.Fatal("not proved", c.Envs[0].L.Alarms, c.W.LastRefusal())
	}
}

func TestNotProvableInsideMargin(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	c.serve(t, 1, claimOf(63, 1*int64(usd)))
	c.Envs[0].prove(t)
	if _, ok := c.falseOf(t, 1); ok || c.proofs(t) != 0 {
		t.Fatal("proved inside the margin")
	}
	p, why, err := loops.IsFalse(ctx, c.Envs[0].L, claimOf(63, 1), c.W.SignClaim(claimOf(63, 1), 1)[0])
	must(t, err)
	if p != nil || why == "" {
		t.Fatal(p, why)
	}
}

// recordOne burns amount and records it in Custody.
func (c *wcluster) recordOne(t *testing.T) contracts.Withdrawal {
	t.Helper()
	id := c.burn(t, 10*usd)
	c.record(t, id)
	w, ok := c.W.Record(id)
	if !ok {
		t.Fatal("no record")
	}
	return w
}

func TestProveRecentHashDiffersOnlyAfterProofDepth(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	w := c.recordOne(t)
	e := c.Envs[0]
	bad := claimOf(w.ID, int64(w.Amount)+1)
	sig := c.W.SignClaim(bad, 1)[0]
	e.refresh(t)
	for _, x := range []struct {
		ms    int64
		proof bool
	}{{199_000, false}, {199_999, false}, {200_000, true}} {
		e.L.View.NowMs = w.TimeMs + x.ms
		p, why, err := loops.IsFalse(ctx, e.L, bad, sig)
		must(t, err)
		if (p != nil) != x.proof || (p != nil && len(p.MerklePath) != 0) {
			t.Fatal(x.ms, p, why)
		}
	}
	// the record's own claim is never false
	good := w.Claim()
	p, _, err := loops.IsFalse(ctx, e.L, good, c.W.SignClaim(good, 1)[0])
	must(t, err)
	if p != nil {
		t.Fatal("an honest claim is false")
	}
	c.serve(t, 1, bad)
	e.prove(t)
	if _, ok := c.falseOf(t, 1); ok {
		t.Fatal("proved before the depth")
	}
	c.jump(t, 201*time.Second)
	e.prove(t)
	if _, ok := c.falseOf(t, 1); !ok {
		t.Fatal("not proved after the depth", c.W.LastRefusal())
	}
}

// many records n withdrawals.
func (c *wcluster) many(t *testing.T, n int) {
	t.Helper()
	for range n {
		c.record(t, c.burn(t, 10*usd))
	}
}

func TestProveCompactedBucketPath(t *testing.T) {
	t.Parallel()
	c := newProverWith(t, 3, 6000*usd)
	c.many(t, 512)
	if _, ok := c.W.Record(3); ok {
		t.Fatal("still kept")
	}
	e := c.Envs[0]
	bad := claimOf(3, 2*int64(usd))
	c.serve(t, 1, bad)
	e.prove(t)
	if _, ok := c.falseOf(t, 1); !ok {
		t.Fatal("not proved", e.L.Alarms, c.W.LastRefusal())
	}
	p, why, err := loops.IsFalse(ctx, e.L, bad, c.W.SignClaim(bad, 1)[0])
	must(t, err)
	if p == nil || len(p.MerklePath) != 32*9 {
		t.Fatal(why)
	}
	b, _, err := c.W.Token(0).Burn(ctx, 3)
	must(t, err)
	good := claimOf(3, int64(b.Amount))
	good.To = b.To
	p, _, err = loops.IsFalse(ctx, e.L, good, c.W.SignClaim(good, 1)[0])
	must(t, err)
	if p != nil {
		t.Fatal("the compacted record's own claim is false")
	}
}

// folded is Custody with its first two buckets folded into one root.
type folded struct {
	contracts.Custody
	sent *[]contracts.Proof
}

func (f folded) WithdrawalRoot(ctx context.Context, b uint64) ([32]byte, bool, error) {
	if b < 2 {
		return [32]byte{}, false, nil
	}
	return f.Custody.WithdrawalRoot(ctx, b)
}

func (f folded) WithdrawalFoldRoot(ctx context.Context, fold uint64) ([32]byte, bool, error) {
	var roots [][32]byte
	for b := range uint64(2) {
		r, ok, err := f.Custody.WithdrawalRoot(ctx, b)
		if err != nil || !ok {
			return [32]byte{}, false, err
		}
		roots = append(roots, r)
	}
	return merkle.Fold(roots), fold == 0, nil
}

func (f folded) ProveFalseSignature(_ context.Context, p contracts.Proof) (uint64, error) {
	*f.sent = append(*f.sent, p)
	return 0, nil
}

func TestProveFoldPath(t *testing.T) {
	t.Parallel()
	c := newProverWith(t, 3, 6000*usd)
	c.many(t, 512)
	e := c.Envs[0]
	var sent []contracts.Proof
	e.L.Ten.Custody = folded{c.W.Custody(0), &sent}
	e.L.SetFoldBuckets(2)
	bad := claimOf(3, 2*int64(usd))
	c.serve(t, 1, bad)
	for range 3 {
		if len(sent) == 0 {
			e.prove(t)
		}
	}
	if len(sent) != 1 || len(sent[0].MerklePath) != 32*10 {
		t.Fatal(len(sent), e.L.Alarms)
	}
	root, ok, err := e.L.Ten.Custody.WithdrawalFoldRoot(ctx, 0)
	must(t, err)
	var path [][32]byte
	for i := 32; i < len(sent[0].MerklePath); i += 32 {
		path = append(path, [32]byte(sent[0].MerklePath[i:i+32]))
	}
	if !ok || !merkle.Verify([32]byte(sent[0].MerklePath[:32]), 3, path, root) {
		t.Fatal("the path does not prove the leaf")
	}
}

// vaultClaim is claim signed by ids, taken by the vault, final.
func (c *wcluster) vaultClaim(t *testing.T, claim eip712.Claim, ids ...int) {
	t.Helper()
	if err := c.W.Claim(claim, c.W.SignClaim(claim, ids...)); err != nil {
		t.Fatalf("claim: %v", err)
	}
	c.finalize()
}

func TestProveFromVaultClaimCalldata(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	c.vaultClaim(t, claimOf(200, 5*int64(usd)), 0, 1, 2)
	c.Envs[0].prove(t)
	_, self := c.falseOf(t, 0)
	_, one := c.falseOf(t, 1)
	_, two := c.falseOf(t, 2)
	if self || !one || !two {
		t.Fatal(self, one, two, c.Envs[0].L.Alarms, c.W.LastRefusal())
	}
}

func TestProveOncePerSigner(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	c.serve(t, 1, claimOf(64, 1))
	e := c.Envs[0]
	e.prove(t)
	c.serve(t, 1, claimOf(65, 1))
	c.jump(t, 2*time.Hour)
	e.prove(t)
	if n := c.proofs(t); n != 1 {
		t.Fatal(n, "calls")
	}
	// another relayer, which never proved: Custody's getFalseClaimOf is set, so it does not call
	c.Envs[2].prove(t)
	if n := c.proofs(t); n != 1 {
		t.Fatal(n, "calls")
	}
}

func TestProveWhileTokenPausedAndBlocked(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	must(t, c.W.Token(1).PauseCall(ctx, "x"))
	must(t, c.W.Token(2).PauseCall(ctx, "y"))
	c.serve(t, 1, claimOf(64, 1))
	e := c.Envs[0]
	e.refresh(t)
	e.L.View.Blocked, e.L.WatchdogOK = true, false
	must(t, loops.ProverStep(ctx, e.L))
	if _, ok := c.falseOf(t, 1); !ok {
		t.Fatal("not proved", c.W.LastRefusal())
	}
}

func TestSignerNotInHistoryIgnored(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	stranger := newKey(t)
	claim := claimOf(64, 1)
	digest := eip712.Digest(eip712.VaultDomain(bigInt(c.W.ChainID()), c.W.VaultAddress()), claim)
	sig, err := stranger.SignDigest(digest)
	must(t, err)
	must(t, c.Envs[1].Pub.PutClaim(claimFile(c, claim, stranger.Address(), sig)))
	c.Envs[0].prove(t)
	if c.proofs(t) != 0 {
		t.Fatal("a call for a key Custody never held")
	}
}

func TestProverIsOwnNodeWalletNeverCalls(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	c.serve(t, 0, claimOf(64, 1))
	c.vaultClaim(t, claimOf(200, 1), 0, 1)
	// relayer 0's own claim file is read from its own peer list too
	c.Envs[0].prove(t)
	if _, ok := c.falseOf(t, 0); ok || c.proofs(t) != 1 {
		t.Fatal("proved itself, or asked to", c.proofs(t))
	}
}

// Peers' files are untrusted: a claim of another vault, a signature that is none and an amount not in canonical form
// are dropped, and the good one is still proved.
func TestOneBadPeerFileDoesNotStopTheOthers(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	bad := claimFile(c, claimOf(66, 1), c.W.Identities[1].Signer.Address(), [65]byte{1})
	must(t, c.Envs[1].Pub.PutClaim(bad))
	other := claimFile(c, claimOf(65, 1), c.W.Identities[1].Signer.Address(), c.W.SignClaim(claimOf(65, 1), 1)[0])
	other.Vault = common.Address{19: 1}.Hex()
	must(t, c.Envs[1].Pub.PutClaim(other))
	c.serve(t, 2, claimOf(64, 1))
	c.Envs[0].prove(t)
	_, one := c.falseOf(t, 1)
	_, two := c.falseOf(t, 2)
	if one || !two {
		t.Fatal(one, two)
	}
}

// Claims that are Custody's, or cannot be judged yet, do not hide a false one behind them: neither of the same signer
// nor of another.
func TestFalseClaimBehindManyIsProved(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	for id := range uint64(6) {
		c.serve(t, 1, claimOf(id, 1))
	}
	c.serve(t, 1, claimOf(64, 1))
	sig := c.W.SignClaim(claimOf(65, 1), 2)[0]
	must(t, c.Envs[1].Pub.PutClaim(claimFile(c, claimOf(65, 1), c.W.Identities[2].Signer.Address(), sig)))
	c.Envs[0].prove(t)
	_, one := c.falseOf(t, 1)
	_, two := c.falseOf(t, 2)
	if !one || !two {
		t.Fatal(one, two, c.Envs[0].L.Alarms)
	}
}

// fileReads counts the reads of each claim file.
type fileReads struct {
	publish.PeerFetcher
	reads map[uint64]int
}

func (c fileReads) Claim(ctx context.Context, base string, n uint64) (publish.ClaimFile, error) {
	c.reads[n]++
	return c.PeerFetcher.Claim(ctx, base, n)
}

// A claim no place was free for is read again at the next step.
func TestClaimWithoutAPlaceIsReadAgain(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	for id := range uint64(5) {
		c.serve(t, 1, claimOf(id, 1))
	}
	e := c.Envs[0]
	reads := map[uint64]int{}
	e.L.Peers = fileReads{e.L.Peers, reads}
	e.prove(t)
	e.prove(t)
	if reads[0] != 1 || reads[4] != 2 {
		t.Fatal(reads)
	}
}

// bad is peers of which one hangs, or cannot give one claim file.
type bad struct {
	publish.PeerFetcher
	hangs string
	lost  uint64
	reads map[uint64]int
	order *[]string
}

func (b bad) ClaimIndex(ctx context.Context, base string) ([]uint64, error) {
	if b.order != nil {
		*b.order = append(*b.order, base)
	}
	if base == b.hangs {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return b.PeerFetcher.ClaimIndex(ctx, base)
}

func (b bad) Claim(ctx context.Context, base string, n uint64) (publish.ClaimFile, error) {
	if b.reads != nil {
		b.reads[n]++
	}
	if n == b.lost {
		return publish.ClaimFile{}, publish.ErrPeerNotFound
	}
	return b.PeerFetcher.Claim(ctx, base, n)
}

// first is the identity whose peer a new pass reads first.
func (c *wcluster) first(e *env) int {
	best := -1
	for i := range c.Envs {
		if c.Envs[i] != e && (best < 0 || c.W.Identities[i].Signer.Address().Cmp(c.W.Identities[best].Signer.Address()) < 0) {
			best = i
		}
	}
	return best
}

func TestHangingPeerDoesNotHideTheOthers(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	hung := c.first(e)
	other := 1 + hung%3
	c.serve(t, other, claimOf(64, 1))
	e.L.Peers = bad{PeerFetcher: e.L.Peers, hangs: e.urls[c.W.Identities[hung].Signer.Address()], lost: 1 << 40}
	e.refresh(t)
	limited, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	_ = loops.ProverStep(limited, e.L)
	if _, ok := c.falseOf(t, other); !ok {
		t.Fatal("not proved", e.L.Alarms)
	}
}

func TestPeersTakeTurnsOverARestart(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	var order []string
	peers := bad{PeerFetcher: e.L.Peers, lost: 1 << 40, order: &order}
	var firsts []string
	for range 3 {
		e.start(t)
		c.wire(e)
		token := c.W.Address(cert.TargetToken)
		e.L.Cfg.Contracts.Token = base58Of(token)
		e.L.Peers = peers
		order = order[:0]
		e.prove(t)
		firsts = append(firsts, order[0])
		c.jump(t, 2*time.Hour)
	}
	if firsts[0] == firsts[1] || firsts[1] == firsts[2] || firsts[0] == firsts[2] {
		t.Fatal(firsts)
	}
}

func TestUnreadableClaimFileIsDroppedWithAnAlarm(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	c.serve(t, 1, claimOf(5, 1))
	e := c.Envs[0]
	reads := map[uint64]int{}
	e.L.Peers = bad{PeerFetcher: e.L.Peers, lost: 5, reads: reads}
	alarmed := false
	for _, after := range []time.Duration{0, time.Minute, 11 * time.Minute, 61 * time.Minute, 25 * time.Hour,
		25 * time.Hour, 25 * time.Hour} {
		c.jump(t, after)
		e.prove(t)
		alarmed = alarmed || e.alarm("peer-claims-unreadable")
	}
	if reads[5] != 4 || !alarmed {
		t.Fatal(reads, alarmed)
	}
}
