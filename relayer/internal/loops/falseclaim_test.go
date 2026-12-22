package loops_test

import (
	"context"
	"math/big"
	"strconv"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// falsify proves in Custody a claim signed by key, by identity `by`.
func (c *wcluster) falsify(t *testing.T, by int, key *keys.ECKey, id uint64) contracts.FalseClaimRec {
	t.Helper()
	claim := claimOf(id, 1)
	sig, err := key.SignDigest(eip712.Digest(eip712.VaultDomain(bigInt(c.W.ChainID()), c.W.VaultAddress()), claim))
	must(t, err)
	f, err := c.W.Custody(by).ProveFalseSignature(ctx, contracts.Proof{ID: id, To: claim.To, Amount: 1, Sig: sig})
	if err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
	rec, ok, err := c.W.Custody(by).FalseClaim(ctx, f)
	must(t, err)
	if !ok {
		t.Fatal("no record")
	}
	return rec
}

func (e *env) falseClaims(t *testing.T) {
	t.Helper()
	e.refresh(t)
	must(t, loops.FalseClaimStep(ctx, e.L))
}

// signFalse is the step, 10 blocks, the step, by each of envs.
func (c *wcluster) signFalse(t *testing.T, envs ...*env) {
	t.Helper()
	for _, e := range envs {
		e.falseClaims(t)
	}
	c.W.AdvanceCreditsBlocks(10)
	for _, e := range envs {
		e.falseClaims(t)
	}
}

func (c *wcluster) slashID(t *testing.T, i int) int64 {
	t.Helper()
	b, ok, err := c.W.Bonds(0).Bond(ctx, c.W.Identities[i].NodeWallet)
	must(t, err)
	if !ok {
		t.Fatal("no bond")
	}
	return b.SlashID
}

func TestFalseClaimSignedAsCustodyShowsIt(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	rec := c.falsify(t, 0, c.W.Identities[1].Signer, 100)
	c.signFalse(t, c.Envs...)
	for _, e := range c.Envs {
		f, ok := e.signed(t, cert.FalseClaim, rec.FalseID)
		if !ok || f.StructHash(c.W.Bridge()) != rec.Fact().StructHash(c.W.Bridge()) {
			t.Fatal(ok, f)
		}
	}
	c.pipe(t)
	if c.slashID(t, 1) < 0 {
		t.Fatal("not slashed", c.W.LastRefusal())
	}
}

func TestFalseClaimWaitsForDepth(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	rec := c.falsify(t, 0, c.W.Identities[1].Signer, 100)
	e := c.Envs[0]
	e.falseClaims(t)
	c.W.AdvanceCreditsBlocks(9)
	e.falseClaims(t)
	if _, ok := e.signed(t, cert.FalseClaim, rec.FalseID); ok {
		t.Fatal("signed before 10 blocks")
	}
	c.W.AdvanceCreditsBlocks(1)
	e.falseClaims(t)
	if _, ok := e.signed(t, cert.FalseClaim, rec.FalseID); !ok {
		t.Fatal("not signed", e.L.Alarms)
	}
}

// archived is the archive with one false claim Custody no longer holds.
type archived struct {
	loops.Records
	rec contracts.FalseClaimRec
	seq int64
}

func (a archived) Get(ctx context.Context, src archive.Source, id uint64) (archive.Record, error) {
	if src != archive.FalseClaims || id != a.rec.FalseID {
		return a.Records.Get(ctx, src, id)
	}
	rec := a.rec
	return archive.Record{Source: src, ID: id, Seq: a.seq, Final: true, FalseClaim: &rec}, nil
}

// history records n more keys in Custody's signer history by sets of the founders and two new members, and proves a
// claim of each new key.
func (c *wcluster) proveMany(t *testing.T, n int) {
	t.Helper()
	founders := []cert.Member{}
	for _, id := range c.W.Identities[:3] {
		founders = append(founders, cert.Member{Signer: id.Signer.Address(), NodeWallet: id.NodeWallet,
			EvmWallet: id.Wallet.Address()})
	}
	nonce := uint64(0)
	send := func(members []cert.Member) {
		nonce++
		f, err := cert.NewSignerSet(nonce, members, nonce > 0)
		must(t, err)
		if _, err := c.W.Custody(0).Relay(ctx, c.W.Sign(f, 0, 1, 2)); err != nil {
			t.Fatalf("set %d: %v (%s)", nonce, err, c.W.LastRefusal())
		}
	}
	made := 0
	for made < n {
		var fresh []*keys.ECKey
		members := append([]cert.Member{}, founders...)
		for range 2 {
			k := newKey(t)
			fresh = append(fresh, k)
			var node [32]byte
			copy(node[:], k.Address().Bytes())
			node[31] = 1
			members = append(members, cert.Member{Signer: k.Address(), NodeWallet: node, EvmWallet: common.Address{19: 1}})
		}
		send(members)
		for _, k := range fresh {
			if made < n {
				c.falsify(t, 0, k, 1000)
				made++
			}
		}
		send(founders)
	}
}

func TestFalseClaimFromArchiveAfterEviction(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	e := c.Envs[0]
	first := c.falsify(t, 0, c.W.Identities[1].Signer, 100)
	head, err := c.W.Chain().Sync(ctx)
	must(t, err)
	c.proveMany(t, 256)
	if _, ok, err := c.W.Custody(0).FalseClaim(ctx, first.FalseID); err != nil || ok {
		t.Fatal("still kept", ok, err)
	}
	e.L.Records = archived{e.L.Records, first, head.LastBlock}
	for range 6 {
		e.falseClaims(t)
		c.W.AdvanceCreditsBlocks(10)
	}
	f, ok := e.signed(t, cert.FalseClaim, first.FalseID)
	if !ok || f.StructHash(c.W.Bridge()) != first.Fact().StructHash(c.W.Bridge()) {
		t.Fatal("not signed from the archive", e.L.Alarms)
	}
	if e.cursor(t, store.CurNextFalseClaimToCertify) != 0 {
		// Bonds has not taken the first claim: the cursor stays on it
		t.Fatal("cursor past a claim Bonds does not have")
	}
}

func TestBindRelayedBeforeFalseClaim(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	k := newKey(t)
	c.rotate(t, 1, k)
	c.relaySet(t, 1, []cert.Target{cert.TargetCustody, cert.TargetBonds}, 0, 2, 3)
	rec := c.falsify(t, 0, k, 100)
	if _, ok, err := c.W.Bonds(0).Key(ctx, k.Address()); err != nil || ok {
		t.Fatal("bound already", err)
	}
	// without the Bind Bonds answers state and records nothing
	if _, err := c.W.Bonds(0).Relay(ctx, c.W.Sign(rec.Fact(), 0, 2, 3)); err == nil {
		t.Fatal("applied without the Bind")
	}
	c.signFalse(t, c.Envs[0], c.Envs[2], c.Envs[3])
	if _, ok, err := c.W.Bonds(0).Key(ctx, k.Address()); err != nil || !ok {
		t.Fatal("the Bind was not relayed", err)
	}
	c.pipe(t)
	if c.slashID(t, 1) < 0 {
		t.Fatal("not slashed", c.W.LastRefusal())
	}
}

func (c *wcluster) returns(t *testing.T) (n int) {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetBonds), 0, 100)
	must(t, err)
	for _, r := range rows {
		if r.Method == "returnSlash" {
			n++
		}
	}
	return n
}

func TestReturnSlashAfter60Days(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	id := c.slashed(t, 2)
	s := c.slashID(t, 2)
	c.appeal(t, 2, uint64(s))
	_ = id
	e := c.Envs[0]
	c.jump(t, 59*24*time.Hour)
	e.falseClaims(t)
	if c.returns(t) != 0 {
		t.Fatal("before 60 days")
	}
	c.jump(t, 24*time.Hour+time.Minute)
	e.falseClaims(t)
	e.falseClaims(t)
	c.jump(t, time.Hour)
	e.falseClaims(t)
	if n := c.returns(t); n != 1 {
		t.Fatal(n, "calls", e.L.Alarms, c.W.LastRefusal())
	}
	if rec, ok, err := c.W.Bonds(0).Slash(ctx, uint64(s)); err != nil || ok && rec.ReserveLeft != 0 {
		t.Fatal(rec, err)
	}
}

// leaveBond is relayer i leaving in Bonds too, which releases its bond.
func (c *wcluster) leaveBond(t *testing.T, i int) {
	t.Helper()
	chain := new(big.Int).SetUint64(c.W.ChainID())
	node := c.W.Identities[i].NodeWallet
	sig, err := c.W.Identities[i].Wallet.SignDigest(eip712.Digest(eip712.BindDomain(chain), eip712.Leave{
		NodeWallet: node, ChainID: chain, CreditsContract: c.W.Bridge(), Nonce: 100}))
	must(t, err)
	must(t, c.W.Bonds(0).LeaveBond(ctx, node, 100, sig))
}

func TestFalseClaimReceivedIsSuccess(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[0]
	c.exit(t, 3)
	c.jump(t, 30*24*time.Hour+time.Hour)
	b := c.bond(t, 3)
	at := uint64((max(b.ExitAtMs, b.RemovedFromVaultAt) + 30*86_400_000 + 3_600_000) / 3_600_000 * 3_600_000)
	clear, err := cert.NewBondClear(b.NodeWallet, uint64(b.ExitNonce), at)
	must(t, err)
	c.jump(t, time.Hour)
	if _, err := c.W.Bonds(0).Relay(ctx, c.W.Sign(clear, 0, 1, 2)); err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
	c.leaveBond(t, 3)
	must(t, c.W.Bonds(3).WithdrawBond(ctx))
	rec := c.falsify(t, 0, c.W.Identities[3].Signer, 100)
	c.signFalse(t, c.Envs[:3]...)
	c.pipe(t)
	cd, err := c.W.Bonds(0).CertDone(ctx, cert.FalseClaim, strconv.FormatUint(rec.FalseID, 10))
	must(t, err)
	if cd.State != "received" {
		t.Fatal(cd, c.W.LastRefusal())
	}
	e.falseClaims(t)
	if e.cursor(t, store.CurNextFalseClaimToCertify) != rec.FalseID+1 {
		t.Fatal("not done", e.L.Alarms)
	}
	r, ok, err := e.Store.RelayState(cert.FalseClaim, strconv.FormatUint(rec.FalseID, 10), cert.TargetBonds)
	must(t, err)
	if !ok || r.State != store.RelayDone {
		t.Fatal(ok, r)
	}
}
