package relayer_test

// The final review, I-1 and M-2: what a relayer signed before it changed its key, and where it reads its posts from.

import (
	"context"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// rotate has x's record take a new key in Bonds and Registry, as ctl rotate-signer does; x still runs with the old.
func (x *node) rotate(t *testing.T) *keys.ECKey {
	t.Helper()
	key, err := keys.GenerateECKey(filepath.Join(t.TempDir(), "key"))
	must(t, err)
	w, id := x.rig.W, x.rig.W.Identities[x.i]
	rec, err := w.Registry(x.i).Relayer(ctx, id.RelayerID)
	must(t, err)
	chain := new(big.Int).SetUint64(w.ChainID())
	d := eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address(),
		EvmSigner: key.Address(), CsReturn: id.CsReturn, ChainID: chain, CreditsContract: w.Bridge(), Nonce: rec.BindNonce})
	walletSig, err := id.Wallet.SignDigest(d)
	must(t, err)
	signerSig, err := key.SignDigest(d)
	must(t, err)
	must(t, w.Bonds(x.i).BindUpdate(ctx, contracts.BindArgs{NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address(),
		EvmSigner: key.Address(), CsReturn: id.CsReturn, Nonce: rec.BindNonce, WalletSig: walletSig,
		SignerSig: signerSig[:]}))
	must(t, w.Registry(x.i).RotateSigner(ctx, key.Address(), walletSig, signerSig))
	return key
}

// use restarts x with another signing key.
func (x *node) use(t *testing.T, key *keys.ECKey) {
	t.Helper()
	before := x.change
	x.change = func(d *relayer.Deps) {
		if before != nil {
			before(d)
		}
		d.Signer = key
	}
	x.restart(t)
}

// held runs the cluster until the nine copies and the vault hold set n.
func (g *rig) held(t *testing.T, n uint64) {
	t.Helper()
	for range 40 {
		head, err := g.W.Source(0).FinalizedHeader(ctx)
		must(t, err)
		v, err := g.W.VaultReader().Values(ctx, head.Number.Uint64())
		must(t, err)
		behind := v.SignerNonce < n
		for _, target := range cert.Targets(cert.Fact{Type: cert.SignerSet}) {
			behind = behind || g.W.CopyNonce(target) < n
		}
		if !behind {
			g.run(t, 2) // and it is final
			return
		}
		g.run(t, 1)
	}
	t.Fatalf("set %d is not held: %v", n, g.Nodes[0].r.Alarms())
}

// claimSigs are the signatures of the published claim files of id, in signer order, and their signers.
func (g *rig) claimSigs(t *testing.T, id uint64) (c eip712.Claim, sigs [][65]byte, who []common.Address) {
	t.Helper()
	w, ok := g.W.Record(id)
	if !ok {
		t.Fatal("no record")
	}
	c = w.Claim()
	digest := eip712.Digest(eip712.VaultDomain(new(big.Int).SetUint64(g.W.ChainID()), g.W.VaultAddress()), c)
	by := map[common.Address][65]byte{}
	for _, x := range g.Nodes {
		f, ok, err := x.pub.GetClaim(id)
		must(t, err)
		if !ok {
			continue
		}
		sig := [65]byte(hexutil.MustDecode(f.Signature))
		a, err := eip712.Recover(digest, sig)
		must(t, err)
		if common.HexToAddress(f.Signer) != a {
			t.Errorf("the file of relayer %d names %s and is signed by %s", x.i, f.Signer, a)
		}
		by[a] = sig
		who = append(who, a)
	}
	slices.SortFunc(who, func(a, b common.Address) int { return a.Cmp(b) })
	for _, a := range who {
		sigs = append(sigs, by[a])
	}
	return c, sigs, who
}

func quiet(t *testing.T, x *node) {
	t.Helper()
	if x.alarm("store-lost") || x.alarm(loops.AlarmCertConflict) || x.alarm("restart-unchecked") {
		t.Fatalf("relayer %d: %v", x.i, x.r.Alarms())
	}
}

// Two of three members change their keys while a withdrawal is not claimed yet: it is claimed in the end.
func TestUnclaimedWithdrawalSurvivesTwoRotations(t *testing.T) {
	t.Parallel()
	g := three(t)
	id, _ := claimed(t, g)
	before := map[int]store.Signed{}
	for i, x := range g.Nodes {
		w, _, err := x.st.SignedWithdrawal(id)
		must(t, err)
		before[i] = w
	}
	for i := range 2 {
		x := g.Nodes[i]
		key := x.rotate(t)
		g.held(t, uint64(i+1))
		x.use(t, key)
		must(t, x.r.Recover(ctx))
		quiet(t, x)
		g.run(t, 2)
		f, ok, err := x.pub.GetClaim(id)
		must(t, err)
		if !ok || common.HexToAddress(f.Signer) != key.Address() {
			t.Errorf("relayer %d: the claim is not signed with the new key", i)
		}
		w, _, err := x.st.SignedWithdrawal(id)
		must(t, err)
		if w.ClaimHash != before[i].ClaimHash || f.ClaimHash != hexutil.Encode(w.ClaimHash[:]) {
			t.Fatal("another claim")
		}
	}
	// no alarm at the next start, and nothing is written anew
	for _, x := range g.Nodes {
		was := files(t, x.tree())
		x.restart(t)
		must(t, x.r.Recover(ctx))
		quiet(t, x)
		now := files(t, x.tree())
		for p, data := range was {
			if strings.HasPrefix(p, "certs/") && now[p] != data {
				t.Errorf("relayer %d: %s changed at the second start", x.i, p)
			}
		}
	}
	g.run(t, 2)
	c, sigs, who := g.claimSigs(t, id)
	if err := g.W.Claim(c, sigs); err != nil {
		t.Fatalf("the vault refuses the claim signed by %v: %v", who, err)
	}
	if !g.W.Paid(id) {
		t.Fatal("not paid")
	}
}

// The signature made anew is of the stored claim alone: with a file over another claim, or a record of Custody that is
// not the stored claim's, nothing is signed.
func TestRotationNeverSignsAnotherClaim(t *testing.T) {
	t.Parallel()
	cases := map[string]func(t *testing.T, g *rig, x *node, id uint64){
		"the file says another claim": func(t *testing.T, g *rig, x *node, id uint64) {
			f, _, err := x.pub.GetClaim(id)
			must(t, err)
			w, _ := g.W.Record(id)
			c := w.Claim()
			c.Amount = big.NewInt(77_000_000)
			sig, err := g.W.Identities[x.i].Signer.SignDigest(eip712.Digest(
				eip712.VaultDomain(new(big.Int).SetUint64(g.W.ChainID()), g.W.VaultAddress()), c))
			must(t, err)
			hash := eip712.HashStruct(c)
			f.Amount, f.ClaimHash, f.Signature = "77000000", hexutil.Encode(hash[:]), hexutil.Encode(sig[:])
			must(t, x.pub.PutClaim(f))
		},
		"Custody says another claim": func(_ *testing.T, _ *rig, x *node, id uint64) {
			x.change = func(d *relayer.Deps) { d.Ten.Custody = changedCustody{d.Ten.Custody, id, false} }
		},
		"Custody has no such claim any more": func(_ *testing.T, _ *rig, x *node, id uint64) {
			x.change = func(d *relayer.Deps) { d.Ten.Custody = changedCustody{d.Ten.Custody, id, true} }
		},
	}
	for name, spoil := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := three(t)
			id, _ := claimed(t, g)
			x := g.Nodes[0]
			key := x.rotate(t)
			g.held(t, 1)
			spoil(t, g, x, id)
			x.use(t, key)
			g.run(t, 3)
			f, _, err := x.pub.GetClaim(id)
			must(t, err)
			if common.HexToAddress(f.Signer) == key.Address() {
				t.Fatalf("signed with the new key: %+v", f)
			}
			// what Custody lost is the watchdog's: with it failing nothing is signed at all
			if !x.alarm(loops.AlarmCertConflict) && !x.alarm(loops.AlarmWatchdogFailure) {
				t.Fatal("no alarm", x.r.Alarms())
			}
		})
	}
}

// changedCustody is a Custody whose record of id is another, or gone with the ids after it.
type changedCustody struct {
	contracts.Custody
	id   uint64
	gone bool
}

func (c changedCustody) Withdrawal(ctx context.Context, id uint64) (contracts.Withdrawal, bool, error) {
	w, ok, err := c.Custody.Withdrawal(ctx, id)
	if id == c.id && c.gone {
		return contracts.Withdrawal{}, false, err
	}
	if id == c.id {
		w.Amount++
		w.Hash = eip712.HashStruct(w.Claim())
	}
	return w, ok, err
}

func (c changedCustody) NextWithdrawalID(ctx context.Context) (uint64, error) {
	if c.gone {
		return c.id, nil
	}
	return c.Custody.NextWithdrawalID(ctx)
}

// While the watchdog fails or Token is fully paused nothing is signed anew either; afterwards it is.
func TestRotationSignsNoClaimWhileTheWatchdogFails(t *testing.T) {
	t.Parallel()
	g := three(t)
	id, _ := claimed(t, g)
	x := g.Nodes[0]
	key := x.rotate(t)
	g.held(t, 1)
	x.change = failing
	x.use(t, key)
	x.cycles(t, 2)
	f, _, err := x.pub.GetClaim(id)
	must(t, err)
	if common.HexToAddress(f.Signer) == key.Address() {
		t.Fatal("signed while the watchdog fails", x.r.Alarms())
	}
}

// After a change of key a claim file that is gone is not written at the start, where no rule of a first signature is
// asked: the withdrawal step signs it, if it may. Without a change it is written at the start as it was
// (TestRecoverRepublishesMissingFiles).
func TestMissingClaimFileAfterARotation(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(id uint64) func(*relayer.Deps)
		record bool // the withdrawal file is gone too
		signed bool // in the end
		alarm  string
	}{
		"all well":                 {signed: true},
		"with the withdrawal file": {record: true, signed: true},
		"the watchdog fails":       {change: func(uint64) func(*relayer.Deps) { return failing }, alarm: loops.AlarmWatchdogFailure},
		"Custody has another claim": {change: func(id uint64) func(*relayer.Deps) {
			return func(d *relayer.Deps) {
				d.GuardTen = d.Ten // the watchdog does not see it
				d.Ten.Custody = changedCustody{d.Ten.Custody, id, false}
			}
		}, alarm: loops.AlarmCertConflict},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := three(t)
			id, _ := claimed(t, g)
			x := g.Nodes[0]
			was, _, err := x.pub.GetClaim(id)
			must(t, err)
			key := x.rotate(t)
			g.held(t, 1)
			n := strconv.FormatUint(id, 10) + ".json"
			must(t, os.Remove(filepath.Join(x.tree(), "claims", n)))
			if c.record {
				must(t, os.Remove(filepath.Join(x.tree(), "withdrawals", n)))
			}
			if c.change != nil {
				x.change = c.change(id)
			}
			x.use(t, key)
			must(t, x.r.Recover(ctx))
			if f, ok, err := x.pub.GetClaim(id); err != nil || ok {
				t.Error("signed at the start", f.Signer, err)
			}
			x.cycles(t, 3)
			f, ok, err := x.pub.GetClaim(id)
			must(t, err)
			if ok != c.signed || ok && (common.HexToAddress(f.Signer) != key.Address() || f.ClaimHash != was.ClaimHash) {
				t.Errorf("published %t: %+v %v", ok, f, x.r.Alarms())
			}
			if c.alarm != "" && !x.alarm(c.alarm) {
				t.Error("no alarm", c.alarm, x.r.Alarms())
			}
		})
	}
}

// mintCopy is contracts.Mint under a name that leaves its method Mint free.
type mintCopy = contracts.Mint

// rotatedMint is Mint once it holds the signer set with wallet's new key: the next set, as on chain members change
// with the nonce.
type rotatedMint struct {
	mintCopy
	wallet [32]byte
	signer common.Address
}

func (m rotatedMint) CopySet(ctx context.Context, nonce int64) (contracts.CopySet, error) {
	set, err := m.mintCopy.CopySet(ctx, nonce)
	set.Members = slices.Clone(set.Members)
	if len(set.Members) > 0 {
		set.Nonce++
	}
	for i := range set.Members {
		if set.Members[i].NodeWallet == m.wallet {
			set.Members[i].Signer = m.signer
		}
	}
	return set, err
}

// A certificate that waits when the key changes gets the new key's signature, in the store too, and an own post by the
// old key is no conflict.
func TestPendingCertificateIsSignedAgainAfterARotation(t *testing.T) {
	t.Parallel()
	g := three(t)
	keysOf := queued(t, g, 1)
	x := g.Nodes[0]
	old, _, err := x.st.Cert(cert.Mint, keysOf[0])
	must(t, err)
	must(t, g.W.Registry(0).Post(ctx, cert.Mint, keysOf[0], old.Sig))
	key := x.rotate(t)
	// its target holds the new key: while it holds the former one, that signature stays (F3-3, below)
	x.change = func(d *relayer.Deps) {
		holdWallet(d)
		w := g.W.Identities[x.i].NodeWallet
		d.Ten.Mint = rotatedMint{d.Ten.Mint, w, key.Address()}
	}
	x.use(t, key)
	for range 2 {
		must(t, x.r.GuardRun(ctx)) // restart checks come after the guard's first run, and sign under its verdict
		must(t, x.r.Recover(ctx))
		quiet(t, x)
		rec, _, err := x.st.Cert(cert.Mint, keysOf[0])
		must(t, err)
		fact, err := cert.Parse(rec.Type, rec.Fields, rec.Payload)
		must(t, err)
		digest := cert.Digest(g.W.ChainID(), fact, g.W.Bridge(), g.W.VaultAddress())
		a, err := eip712.Recover(digest, rec.Sig)
		must(t, err)
		f, _, err := x.pub.GetCert(cert.Mint, keysOf[0])
		must(t, err)
		if rec.Hash != old.Hash || a != key.Address() || f.Signature != hexutil.Encode(rec.Sig[:]) ||
			common.HexToAddress(f.Signer) != key.Address() {
			t.Fatalf("signed by %s, the file says %s", a, f.Signer)
		}
		// an attempt that read the posts before the store was written anew comes to the same end
		must(t, x.st.SetCursor("ownPostScan", 0))
		x.restart(t)
	}
}

// The same in the order of the program: the restart checks before the first run of the guard, under which nothing is
// signed; the certificate gets the new key's signature after it.
func TestPendingCertificateIsSignedAgainAfterTheGuardsRun(t *testing.T) {
	t.Parallel()
	g := three(t)
	keysOf := queued(t, g, 1)
	x := g.Nodes[0]
	old, _, err := x.st.Cert(cert.Mint, keysOf[0])
	must(t, err)
	must(t, g.W.Registry(0).Post(ctx, cert.Mint, keysOf[0], old.Sig))
	key := x.rotate(t)
	x.change = func(d *relayer.Deps) {
		holdWallet(d)
		w := g.W.Identities[x.i].NodeWallet
		d.Ten.Mint = rotatedMint{d.Ten.Mint, w, key.Address()}
	}
	x.use(t, key)
	signer := func() common.Address {
		rec, _, err := x.st.Cert(cert.Mint, keysOf[0])
		must(t, err)
		fact, err := cert.Parse(rec.Type, rec.Fields, rec.Payload)
		must(t, err)
		a, err := eip712.Recover(cert.Digest(g.W.ChainID(), fact, g.W.Bridge(), g.W.VaultAddress()), rec.Sig)
		must(t, err)
		if rec.Hash != old.Hash {
			t.Fatal("another hash")
		}
		return a
	}
	must(t, x.r.Recover(ctx))
	if signer() == key.Address() {
		t.Fatal("signed with no verdict")
	}
	must(t, x.r.GuardRun(ctx))
	g.jump(t, 31*time.Second)
	must(t, x.r.GuardRun(ctx))
	must(t, x.r.SlowRun(ctx))
	f, _, err := x.pub.GetCert(cert.Mint, keysOf[0])
	must(t, err)
	if a := signer(); a != key.Address() || common.HexToAddress(f.Signer) != key.Address() {
		t.Fatalf("signed by %s, the file says %s", a, f.Signer)
	}
}

// A file under the own name and a former key of the record is not a lost store; one of a stranger's key is.
func TestFilesOfAFormerKeyAreNoMisfit(t *testing.T) {
	t.Parallel()
	for name, stranger := range map[string]bool{"a former key": false, "a key never its own": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := three(t)
			id, d := claimed(t, g)
			x := g.Nodes[0]
			by := g.W.Identities[0].Signer
			key := x.rotate(t)
			if stranger {
				by = g.W.Identities[1].Signer
			}
			mint := strconv.FormatUint(d, 10)
			f, _, err := x.pub.GetCert(cert.Mint, mint)
			must(t, err)
			sig, err := by.SignDigest(cert.Digest(g.W.ChainID(), g.W.MintFact(d), g.W.Bridge(), g.W.VaultAddress()))
			must(t, err)
			f.Signer, f.Signature = key.Address().Hex(), hexutil.Encode(sig[:])
			must(t, x.pub.PutCert(f))
			c, _, err := x.pub.GetClaim(id)
			must(t, err)
			if !stranger {
				c.Signer = key.Address().Hex()
				must(t, x.pub.PutClaim(c))
			}
			x.use(t, key)
			_ = x.r.Recover(ctx)
			if x.alarm("store-lost") != stranger || x.alarm(loops.AlarmCertConflict) != stranger {
				t.Fatal(x.r.Alarms())
			}
		})
	}
}

// What a former key published for a subject the store does not hold is all that may be signed for it.
func TestAFormerKeysOtherFactIsNotContradicted(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Relayers: 3, Founders: 3}, 1)
	x := g.Nodes[0]
	f := g.W.MintFact(g.W.Deposit(user(1), 100_000_000, 0))
	forged(t, x)
	x.use(t, x.rotate(t))
	must(t, x.r.Recover(ctx))
	quiet(t, x)
	err := x.r.Pipeline().Sign(ctx, pipeline.Item{Fact: f, Seq: 1})
	if _, ok, _ := x.st.Cert(cert.Mint, f.Key()); !errors.Is(err, store.ErrConflict) || ok {
		t.Fatal("signed another fact than a former key did:", err)
	}
}

// A store lost after a rotation: the claim file of the former key stands for the claim, which is signed anew.
func TestLostStoreAfterARotationSignsTheSameClaim(t *testing.T) {
	t.Parallel()
	g := three(t)
	id, _ := claimed(t, g)
	x := g.Nodes[0]
	before, _, err := x.pub.GetClaim(id)
	must(t, err)
	key := x.rotate(t)
	g.held(t, 1)
	x.use(t, key)
	x.dropStore(t, false)
	g.run(t, 8)
	f, _, err := x.pub.GetClaim(id)
	must(t, err)
	if common.HexToAddress(f.Signer) != key.Address() || f.ClaimHash != before.ClaimHash || x.alarm(relayer.AlarmClaimMissing) {
		t.Fatalf("%+v %v", f, x.r.Alarms())
	}
}

// The vault's next set, signed before the key changed, is published with a signature of the new key.
func TestVaultSetIsSignedAgainAfterARotation(t *testing.T) {
	t.Parallel()
	g := three(t)
	x := g.Nodes[0]
	noVault := func(d *relayer.Deps) { d.Submitter = nil }
	for _, y := range g.Nodes {
		y.change = noVault
		y.restart(t)
	}
	g.Nodes[1].rotate(t) // set 1, which nobody brings to the vault
	for range 12 {
		g.run(t, 1)
	}
	if _, ok, err := x.pub.GetUpdate("signerset", 1); err != nil || !ok {
		t.Fatal("not published before", err, x.r.Alarms())
	}
	key := x.rotate(t)
	x.use(t, key)
	g.run(t, 3)
	f, _, err := x.pub.GetUpdate("signerset", 1)
	must(t, err)
	rec, _, err := x.st.Cert(cert.SignerSet, "1")
	must(t, err)
	fact, err := cert.Parse(rec.Type, rec.Fields, rec.Payload)
	must(t, err)
	a, err := eip712.Recover(cert.Digest(g.W.ChainID(), fact, g.W.Bridge(), g.W.VaultAddress()),
		[65]byte(hexutil.MustDecode(f.Signature)))
	must(t, err)
	if a != key.Address() || common.HexToAddress(f.Signer) != a {
		t.Fatalf("the file names %s and is signed by %s, the key is %s", f.Signer, a, key.Address())
	}
}

// A start with a key the contracts do not hold yet is not refused: it names those that miss it.
func TestStartWithAKeyNotHeldYetNamesTheContracts(t *testing.T) {
	t.Parallel()
	g := three(t)
	g.run(t, 1)
	x := g.Nodes[0]
	x.use(t, x.rotate(t))
	x.logs = &syncBuffer{}
	x.restart(t)
	must(t, x.r.Recover(ctx))
	log := x.logs.String()
	for _, name := range []string{"Token", "Gov", "vault"} {
		if !strings.Contains(log, "do not hold this signing key yet") || !strings.Contains(log, name) {
			t.Fatalf("%s is not named: %s", name, log)
		}
	}
	quiet(t, x)
}

// ---- Registry's posts ----------------------------------------------------------------------------

// countedHistory counts the pages read of the contract at.
type countedHistory struct {
	credits.Chain
	at    [32]byte
	mu    *sync.Mutex
	pages *int
}

func (c countedHistory) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if contract == c.at {
		c.mu.Lock()
		*c.pages++
		c.mu.Unlock()
	}
	return c.Chain.ContractTxs(ctx, contract, offset, limit)
}

// junkRows are n failed calls of strangers in old blocks.
func junkRows(n int) (out []credits.ContractTx) {
	for i := range n {
		out = append(out, credits.ContractTx{ID: credits.TxID{Seq: int64(i/1000) + 1, Index: int32(i % 1000)},
			Kind: credits.KindCall, Method: "junk", State: credits.StateFailed})
	}
	return out
}

// A restart reads Registry's posts from where the last start stopped, not the whole history.
func TestRestartReadsOnlyTheNewPosts(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Relayers: 3, Founders: 3}, 1)
	x := g.Nodes[0]
	rows, mu, pages := junkRows(30_000), &sync.Mutex{}, 0
	x.change = func(d *relayer.Deps) {
		d.Chain = countedHistory{junkHistory{d.Chain, g.W.Bridge(), &sync.Mutex{}, &rows}, g.W.Bridge(), mu, &pages}
	}
	// the newest row is far above the old ones
	g.W.AdvanceCreditsBlocks(1000)
	must(t, g.W.Registry(1).Post(ctx, cert.Burn, "0", [65]byte{64: 27}))
	g.W.AdvanceCreditsBlocks(10)
	x.restart(t)
	must(t, x.r.Recover(ctx))
	first := pages
	pages = 0
	x.restart(t)
	must(t, x.r.Recover(ctx))
	if first < 300 || pages > 10 {
		t.Fatalf("%d pages at the first start, %d at the second", first, pages)
	}
	// a post made meanwhile is still found, and what it says stays known to the starts after it
	f := g.W.MintFact(g.W.Deposit(user(1), 100_000_000, 0))
	other := forged(t, x)
	must(t, os.Remove(filepath.Join(x.tree(), "certs", "Mint", "0.json")))
	must(t, g.W.Registry(0).Post(ctx, cert.Mint, f.Key(), [65]byte(hexutil.MustDecode(other.Signature))))
	g.jump(t, time.Minute)
	for range 2 {
		x.restart(t)
		must(t, x.r.Recover(ctx))
		if !x.alarm("store-lost") {
			t.Fatal("the new post is not read", x.r.Alarms())
		}
	}
	err := x.r.Pipeline().Sign(ctx, pipeline.Item{Fact: f, Seq: 1})
	if rec, ok, _ := x.st.Cert(cert.Mint, f.Key()); err == nil || ok {
		t.Fatalf("signed another fact than the posted one: %v %+v", err, rec)
	}
}

// The first start of a new relayer on a history longer than one attempt reads ends in no store-lost.
func TestFirstStartOnALongHistoryIsNoLostStore(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Relayers: 3, Founders: 3}, 1)
	x := g.Nodes[0]
	rows := []credits.ContractTx{}
	cut := 0
	x.change = func(d *relayer.Deps) {
		d.Chain = failsOnce{junkHistory{d.Chain, g.W.Bridge(), &sync.Mutex{}, &rows}, g.W.Bridge(), &cut}
	}
	x.restart(t)
	if err := x.r.Recover(ctx); err == nil {
		t.Fatal("the posts were read")
	}
	if x.alarm("store-lost") {
		t.Fatal("marked for posts not read yet", x.r.Alarms())
	}
	must(t, x.r.Recover(ctx))
	quiet(t, x)
}

// failsOnce ends the first reading of a contract's history early, as the limit of an attempt does.
type failsOnce struct {
	credits.Chain
	at  [32]byte
	cut *int
}

func (c failsOnce) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if contract == c.at {
		if *c.cut++; *c.cut == 1 {
			return nil, context.DeadlineExceeded
		}
	}
	return c.Chain.ContractTxs(ctx, contract, offset, limit)
}

// Review of the night's fixes, I-2 (a): a relayer restarted with a key no contract holds keeps, through its restart
// checks, the signature of the former key on what is not settled: the copies count that one (F3-3).
func TestFormerKeySignatureKeptAtTheRestartChecks(t *testing.T) {
	t.Parallel()
	g := three(t)
	g.run(t, 2)
	x := g.Nodes[0]
	d := g.W.Deposit(user(1), 100_000_000, 0)
	g.run(t, 8)
	if !g.W.Minted(d) {
		t.Fatal("not minted")
	}
	n, err := g.W.BurnForEvm(user(1), 10_000_000, common.Address{19: 7})
	must(t, err)
	id := strconv.FormatUint(n, 10)
	// only node 0 runs, so the Burn never gets its threshold
	for range 4 {
		x.cycle(t)
		g.W.Advance(61 * time.Second)
	}
	f, ok, err := x.pub.GetCert(cert.Burn, id)
	must(t, err)
	if !ok {
		t.Fatal("the burn is not signed")
	}
	old := common.HexToAddress(f.Signer)
	key, err := keys.GenerateECKey(filepath.Join(t.TempDir(), "k"))
	must(t, err)
	x.change = func(d *relayer.Deps) { d.Signer = key }
	x.restart(t)
	must(t, x.r.Recover(ctx))
	f, _, err = x.pub.GetCert(cert.Burn, id)
	must(t, err)
	if common.HexToAddress(f.Signer) != old {
		t.Errorf("the restart withdrew the signature of %s: the file is by %s", old, f.Signer)
	}
}

// onceDown fails one reading of the values, when armed.
type onceDown struct {
	contracts.Token
	armed *atomic.Bool
}

func (o onceDown) Pause(ctx context.Context) (contracts.PauseState, error) {
	if o.armed.CompareAndSwap(true, false) {
		return contracts.PauseState{}, errors.New("down")
	}
	return o.Token.Pause(ctx)
}

// Which copies hold another key is in the values: without them the first attempt after a rotation makes no Restore,
// which would withdraw the former key's signatures (review night N-2).
func TestFormerKeySignatureKeptWhenTheValuesAreNotRead(t *testing.T) {
	t.Parallel()
	g := three(t)
	g.run(t, 2)
	x := g.Nodes[0]
	d := g.W.Deposit(user(1), 100_000_000, 0)
	g.run(t, 8)
	if !g.W.Minted(d) {
		t.Fatal("not minted")
	}
	n, err := g.W.BurnForEvm(user(1), 10_000_000, common.Address{19: 7})
	must(t, err)
	id := strconv.FormatUint(n, 10)
	// only node 0 runs, so the Burn never gets its threshold
	for range 4 {
		x.cycle(t)
		g.W.Advance(61 * time.Second)
	}
	f, ok, err := x.pub.GetCert(cert.Burn, id)
	must(t, err)
	if !ok {
		t.Fatal("the burn is not signed")
	}
	old := common.HexToAddress(f.Signer)
	key, err := keys.GenerateECKey(filepath.Join(t.TempDir(), "k"))
	must(t, err)
	armed := &atomic.Bool{}
	x.change = func(d *relayer.Deps) {
		d.Signer = key
		d.Ten.Token = onceDown{d.Ten.Token, armed}
	}
	x.restart(t)
	signedBy := func() common.Address {
		f, _, err := x.pub.GetCert(cert.Burn, id)
		must(t, err)
		return common.HexToAddress(f.Signer)
	}
	armed.Store(true)
	err = x.r.Recover(ctx)
	if armed.Load() {
		t.Fatal("the values were not read")
	}
	if err == nil {
		t.Error("the attempt passed without the values")
	}
	if by := signedBy(); by != old {
		t.Fatalf("withdrew the signature of %s: the file is by %s", old, by)
	}
	must(t, x.r.Recover(ctx))
	if by := signedBy(); by != old {
		t.Errorf("the next attempt withdrew the signature of %s: the file is by %s", old, by)
	}
}
