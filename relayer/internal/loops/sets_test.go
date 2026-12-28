package loops_test

import (
	"cmp"
	"context"
	"encoding/json"
	"math/big"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

var copyTargets = []cert.Target{cert.TargetToken, cert.TargetMint, cert.TargetCustody, cert.TargetBonds,
	cert.TargetExchange, cert.TargetAttest, cert.TargetTally, cert.TargetRewards, cert.TargetGov}

func newKey(t *testing.T) *keys.ECKey {
	t.Helper()
	k, err := keys.GenerateECKey(filepath.Join(t.TempDir(), "key"))
	must(t, err)
	return k
}

// bindSigs are the wallet's and the new key's signatures of relayer i's Bind of key with nonce.
func (c *cluster) bindSigs(t *testing.T, i int, key *keys.ECKey, nonce uint64) (walletSig, signerSig [65]byte) {
	t.Helper()
	id := c.W.Identities[i]
	chain := new(big.Int).SetUint64(c.W.ChainID())
	d := eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address(),
		EvmSigner: key.Address(), CsReturn: id.CsReturn, ChainID: chain, CreditsContract: c.W.Bridge(), Nonce: nonce})
	walletSig, err := id.Wallet.SignDigest(d)
	must(t, err)
	signerSig, err = key.SignDigest(d)
	must(t, err)
	return walletSig, signerSig
}

// rotate changes relayer i's key in Registry only, which records the next set.
func (c *cluster) rotate(t *testing.T, i int, key *keys.ECKey) {
	t.Helper()
	r, err := c.W.Registry(i).Relayer(ctx, uint64(i))
	must(t, err)
	walletSig, signerSig := c.bindSigs(t, i, key, r.BindNonce)
	if err := c.W.Registry(i).RotateSigner(ctx, key.Address(), walletSig, signerSig); err != nil {
		t.Fatalf("rotate: %v (%s)", err, c.W.LastRefusal())
	}
}

// bindInBondsOnly is relayer i's own bindUpdate of key, which Registry never sees.
func (c *cluster) bindInBondsOnly(t *testing.T, i int, key *keys.ECKey) {
	t.Helper()
	id := c.W.Identities[i]
	walletSig, signerSig := c.bindSigs(t, i, key, 5)
	must(t, c.W.Bonds(i).BindUpdate(ctx, contracts.BindArgs{NodeWallet: id.NodeWallet, EvmSigner: key.Address(),
		CsReturn: id.CsReturn, Nonce: 5, WalletSig: walletSig, SignerSig: signerSig[:]}))
}

func (e *env) sets(t *testing.T) {
	t.Helper()
	e.refresh(t)
	must(t, loops.SetsStep(ctx, e.L))
}

// deepSets sees the recorded sets and, ten blocks later, signs what may be signed.
func (c *cluster) deepSets(t *testing.T, envs ...*env) {
	t.Helper()
	for _, e := range envs {
		e.sets(t)
	}
	c.W.AdvanceCreditsBlocks(10)
	for _, e := range envs {
		e.sets(t)
	}
}

// waivedSets is deepSets by every relayer, then what the cycles that follow do: the pipelines collect each other's
// signatures of the later sets, and the set that waited for them is signed.
func (c *cluster) waivedSets(t *testing.T) {
	t.Helper()
	c.deepSets(t, c.Envs...)
	c.collectAndSet(t, c.Envs...)
}

func (c *cluster) collectAndSet(t *testing.T, envs ...*env) {
	t.Helper()
	for _, e := range envs {
		must(t, e.Pipe.Collect(ctx))
	}
	for _, e := range envs {
		e.sets(t)
	}
}

func (e *env) setSigned(t *testing.T, nonce uint64) bool {
	t.Helper()
	_, ok := e.signed(t, cert.SignerSet, nonce)
	return ok
}

func (c *cluster) setFact(t *testing.T, nonce int64) cert.Fact {
	t.Helper()
	r, ok, err := c.W.Registry(0).SignerSetRecord(ctx, nonce)
	must(t, err)
	if !ok {
		t.Fatal("no set")
	}
	f, err := cert.NewSignerSet(r.Nonce, r.Members, true)
	must(t, err)
	return f
}

// relaySet puts set nonce in the copies of targets, outside the loops.
func (c *cluster) relaySet(t *testing.T, nonce int64, targets []cert.Target, ids ...int) {
	t.Helper()
	s := c.W.Sign(c.setFact(t, nonce), ids...)
	for _, x := range targets {
		if _, err := c.Envs[0].Ten.Target(x).Relay(ctx, s); err != nil {
			t.Fatalf("set %d to %s: %v (%s)", nonce, x, err, c.W.LastRefusal())
		}
	}
}

func (c *cluster) binds(t *testing.T) (n int) {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetBonds), 0, 100)
	must(t, err)
	for _, r := range rows {
		if r.Method == "bindUpdate" {
			n++
		}
	}
	return n
}

func (c *cluster) boundTo(t *testing.T, key common.Address, i int) bool {
	t.Helper()
	k, ok, err := c.W.Bonds(0).Key(ctx, key)
	must(t, err)
	return ok && k.NodeWallet == c.W.Identities[i].NodeWallet
}

func TestBindRelayedFromRegistryToBonds(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	key := newKey(t)
	c.rotate(t, 1, key)
	if c.boundTo(t, key.Address(), 1) {
		t.Fatal("bound by Registry alone")
	}
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.BindRelayStep(ctx, e.L))
	}
	if !c.boundTo(t, key.Address(), 1) || c.binds(t) != 1 {
		t.Fatal(c.binds(t))
	}
}

// Another nonce than the one signed, or a signature of another: nothing is paid.
type lyingBinds struct {
	contracts.Registry
	lie func(*contracts.BindRec)
}

func (l lyingBinds) Bind(ctx context.Context, id uint64, k int) (contracts.BindRec, bool, error) {
	v, ok, err := l.Registry.Bind(ctx, id, k)
	l.lie(&v)
	return v, ok, err
}

func TestBadBindNotRelayed(t *testing.T) {
	t.Parallel()
	for name, lie := range map[string]func(*contracts.BindRec){
		"nonce":       func(v *contracts.BindRec) { v.Nonce++ },
		"walletSig":   func(v *contracts.BindRec) { v.WalletSig[3]++ },
		"signerSig":   func(v *contracts.BindRec) { v.SignerSig[3]++ },
		"noSignerSig": func(v *contracts.BindRec) { v.HasSignerSig = false },
		"nodeWallet":  func(v *contracts.BindRec) { v.NodeWallet = user(3) },
	} {
		c := newCluster(t, 3)
		c.rotate(t, 1, newKey(t))
		e := c.Envs[0]
		e.refresh(t)
		e.L.Ten.Registry = lyingBinds{e.L.Ten.Registry, lie}
		must(t, loops.BindRelayStep(ctx, e.L))
		if c.binds(t) != 0 {
			t.Fatal(name, "relayed")
		}
	}
}

type refusingBonds struct {
	contracts.Bonds
	calls *int
}

func (r refusingBonds) BindUpdate(context.Context, contracts.BindArgs) error {
	*r.calls++
	return &contracts.CallError{NodeCode: 1, NodeMessage: "call to contract failed"}
}

func TestRefusedBindBacksOff(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.rotate(t, 1, newKey(t))
	e := c.Envs[0]
	calls := 0
	step := func() {
		e.refresh(t)
		e.L.Ten.Bonds = refusingBonds{c.W.Bonds(0), &calls}
		must(t, loops.BindRelayStep(ctx, e.L))
	}
	step()
	step()
	if calls != 1 {
		t.Fatal(calls)
	}
	c.jump(t, 11*time.Minute)
	step()
	c.jump(t, 11*time.Minute)
	step()
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestTwoRotationsBothBindsAnyOrder(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	a, b := newKey(t), newKey(t)
	c.rotate(t, 1, a)
	c.rotate(t, 1, b)
	c.deepSets(t, c.Envs[0])
	if !c.boundTo(t, a.Address(), 1) || !c.boundTo(t, b.Address(), 1) || c.binds(t) != 2 {
		t.Fatal(c.binds(t))
	}
	if !c.Envs[0].setSigned(t, 1) || !c.Envs[0].setSigned(t, 2) {
		t.Fatal(c.Envs[0].L.Alarms)
	}
}

func TestSetNotSignedWhileKeyUnbound(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	key := newKey(t)
	c.bindInBondsOnly(t, 3, key) // the key is now relayer 3's in Bonds
	c.rotate(t, 1, key)
	e := c.Envs[0]
	c.deepSets(t, e)
	if e.setSigned(t, 1) || !e.alarm("set-unbound-key") {
		t.Fatal(e.L.Alarms)
	}
}

func TestSetSignedWhenKeyReplacedInLaterSet(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	key := newKey(t)
	c.bindInBondsOnly(t, 3, key)
	c.rotate(t, 1, key)
	c.rotate(t, 1, newKey(t))
	c.waivedSets(t)
	for i, e := range c.Envs {
		if !e.setSigned(t, 1) || !e.setSigned(t, 2) || e.alarm("set-unbound-key") || !e.alarm("set-waived-key") {
			t.Fatal(i, e.L.Alarms)
		}
	}
}

type unboundBonds struct {
	contracts.Bonds
	wallet [32]byte
}

func (u unboundBonds) Health(context.Context) (contracts.BondsHealth, error) {
	return contracts.BondsHealth{UnboundKeys: [][32]byte{u.wallet}}, nil
}

// A key of an earlier bond life is still shown by getKey; unboundKeys says it is not bound.
func TestSetNotSignedWithKeyBondsListsUnbound(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.rotate(t, 1, newKey(t))
	e := c.Envs[0]
	for range 2 {
		e.refresh(t)
		e.L.Ten.Bonds = unboundBonds{c.W.Bonds(0), c.W.Identities[0].NodeWallet}
		must(t, loops.SetsStep(ctx, e.L))
		c.W.AdvanceCreditsBlocks(10)
	}
	if e.setSigned(t, 1) || !e.alarm("set-unbound-key") {
		t.Fatal(e.L.Alarms)
	}
}

func TestSetSignedAfterDepthOncePerNonce(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.rotate(t, 1, newKey(t))
	c.rotate(t, 2, newKey(t))
	e := c.Envs[0]
	e.sets(t)
	c.W.AdvanceCreditsBlocks(9)
	e.sets(t)
	if e.setSigned(t, 1) || e.setSigned(t, 2) {
		t.Fatal("signed before depth")
	}
	c.W.AdvanceCreditsBlocks(1)
	e.sets(t)
	file, ok, err := e.Pub.GetCert(cert.SignerSet, "2")
	must(t, err)
	if !ok || !e.setSigned(t, 1) {
		t.Fatal(e.L.Alarms)
	}
	rec, ok, err := e.Store.Cert(cert.SignerSet, "2")
	must(t, err)
	hash, sig, found, err := e.Store.VaultSig("signerset", 2)
	must(t, err)
	if !ok || !found || hash != rec.Hash || sig != rec.Sig || rec.Hash != c.setFact(t, 2).StructHash(c.W.Bridge()) {
		t.Fatal(found, ok)
	}
	// the signature is over the vault's digest, what updateSigners takes
	a, err := eip712.Recover(cert.Digest(c.W.ChainID(), c.setFact(t, 2), c.W.Bridge(), c.W.VaultAddress()), sig)
	must(t, err)
	if a != c.W.Identities[0].Signer.Address() {
		t.Fatal("not the vault digest")
	}
	e.sets(t)
	if again, _, _ := e.Pub.GetCert(cert.SignerSet, "2"); again != file {
		t.Fatal("signed again")
	}
}

func TestSetRelayedToEveryLaggingCopyInOrder(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.rotate(t, 1, newKey(t))
	first, _, err := c.W.Registry(0).SignerSetRecord(ctx, 1)
	must(t, err)
	for _, x := range copyTargets {
		if x != cert.TargetExchange {
			c.relaySet(t, 1, []cert.Target{x}, 0, 2, 3)
		}
	}
	c.W.Advance(time.Hour)
	c.rotate(t, 2, newKey(t))
	second, _, err := c.W.Registry(0).SignerSetRecord(ctx, 2)
	must(t, err)
	c.W.PrimeStore(c.Envs[0].Store, watched)
	c.jump(t, 0)

	e := c.Envs[0]
	e.refresh(t)
	lags := loops.CopyLags(e.L)
	if len(lags) != 9 || lags[cert.TargetExchange] != (loops.Lag{Behind: 2, SinceMs: second.RecordedAtMs}) {
		t.Fatalf("before any step the latest set bounds the age: %+v", lags)
	}
	e.sets(t)
	lags = loops.CopyLags(e.L)
	if lags[cert.TargetExchange] != (loops.Lag{Behind: 2, SinceMs: first.RecordedAtMs}) ||
		lags[cert.TargetToken] != (loops.Lag{Behind: 1, SinceMs: second.RecordedAtMs}) {
		t.Fatalf("%+v", lags)
	}

	c.deepSets(t, c.Envs...)
	for range 3 {
		c.pipe(t)
	}
	for _, x := range copyTargets {
		if c.W.CopyNonce(x) != 2 {
			t.Fatal(x, c.W.CopyNonce(x))
		}
	}
	count := map[string]int{}
	var exchange []string
	for _, r := range c.W.Relays(cert.SignerSet) {
		if r.Outcome != "applied" {
			t.Fatalf("%+v", r)
		}
		count[r.Key]++
		if r.Target == cert.TargetExchange {
			exchange = append(exchange, r.Key)
		}
	}
	if count["1"] != 9 || count["2"] != 9 || len(exchange) != 2 || exchange[0] != "1" || exchange[1] != "2" {
		t.Fatal(count, exchange)
	}
	e.refresh(t)
	if len(loops.CopyLags(e.L)) != 0 {
		t.Fatal(loops.CopyLags(e.L))
	}
}

func TestSetNotRelayedAtT(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 14)
	c.rotate(t, 13, newKey(t))
	c.deepSets(t, c.Envs[:7]...)
	c.pipe(t)
	c.pipe(t)
	if len(c.W.Relays(cert.SignerSet)) != 0 {
		t.Fatalf("%+v", c.W.Relays(cert.SignerSet))
	}
	c.jump(t, 0) // the watch of relayer 7 has not run while time passed
	c.deepSets(t, c.Envs[7])
	c.pipe(t)
	if len(c.W.Relays(cert.SignerSet)) != 9 {
		t.Fatalf("%+v", c.W.Relays(cert.SignerSet))
	}
}

// §7.5: a pause and a failing watchdog do not stop a signer set.
func TestSetSignedDuringPauseAndWatchdogFailure(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.rotate(t, 1, newKey(t))
	must(t, c.W.Token(0).PauseCall(ctx, "test"))
	for range 2 {
		for _, e := range c.Envs {
			e.refresh(t)
			e.L.WatchdogOK = false
			must(t, loops.SetsStep(ctx, e.L))
		}
		c.W.AdvanceCreditsBlocks(10)
	}
	c.pipe(t)
	c.pipe(t)
	for _, x := range copyTargets {
		if c.W.CopyNonce(x) != 1 {
			t.Fatal(x, c.W.CopyNonce(x), c.W.LastRefusal())
		}
	}
}

// The copies are served and the vault is not: the vault signature is still made (Task 30 submits it).
func TestSetSignedForTheVaultAlone(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.rotate(t, 1, newKey(t))
	c.relaySet(t, 1, copyTargets, 0, 2)
	e := c.Envs[0]
	c.deepSets(t, e)
	_, _, found, err := e.Store.VaultSig("signerset", 1)
	must(t, err)
	if !found || !e.setSigned(t, 1) {
		t.Fatal(e.L.Alarms)
	}
	c.pipe(t)
	if len(c.W.Relays(cert.SignerSet)) != 9 {
		t.Fatalf("relayed again: %+v", c.W.Relays(cert.SignerSet))
	}
}

// Registry keeps the last 64 sets in full and then their hashes: an older one comes from the own archive.
type oldSet struct {
	contracts.Registry
	nonce uint64
}

func (o oldSet) SignerSetRecord(ctx context.Context, n int64) (contracts.SetRecord, bool, error) {
	v, ok, err := o.Registry.SignerSetRecord(ctx, n)
	if uint64(n) == o.nonce {
		v = contracts.SetRecord{Nonce: v.Nonce, Hash: v.Hash}
	}
	return v, ok, err
}

func TestOldSetComesFromTheArchive(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"archived", "not archived", "archived other"} {
		c := newCluster(t, 3)
		c.rotate(t, 1, newKey(t))
		e := c.Envs[0]
		rec, _, err := c.W.Registry(0).SignerSetRecord(ctx, 1)
		must(t, err)
		if kind == "archived other" {
			rec.Members = rec.Members[1:]
		}
		if kind != "not archived" {
			data, err := json.Marshal(rec)
			must(t, err)
			must(t, e.Store.PutRecord("sets", 1, data, 1, true))
		}
		for range 2 {
			e.refresh(t)
			e.L.Ten.Registry = oldSet{c.W.Registry(0), 1}
			must(t, loops.SetsStep(ctx, e.L))
			c.W.AdvanceCreditsBlocks(10)
		}
		if e.setSigned(t, 1) != (kind == "archived") || e.alarm("set-lost") == (kind == "archived") {
			t.Fatal(kind, e.L.Alarms)
		}
	}
}

// A node that gives members which are not those of the recorded hash is not believed.
type otherMembers struct{ contracts.Registry }

func (o otherMembers) SignerSetRecord(ctx context.Context, n int64) (contracts.SetRecord, bool, error) {
	v, ok, err := o.Registry.SignerSetRecord(ctx, n)
	if len(v.Members) > 2 {
		v.Members = v.Members[1:]
	}
	return v, ok, err
}

func TestSetNotOfItsHashNotSigned(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.rotate(t, 1, newKey(t))
	e := c.Envs[0]
	for range 2 {
		e.refresh(t)
		e.L.Ten.Registry = otherMembers{c.W.Registry(0)}
		must(t, loops.SetsStep(ctx, e.L))
		c.W.AdvanceCreditsBlocks(10)
	}
	if e.setSigned(t, 1) || !e.alarm("set-differs") {
		t.Fatal(e.L.Alarms)
	}
}

// bothRounds runs SetsStep, ten blocks, SetsStep again, with tamper applied after each Refresh.
func (c *cluster) bothRounds(t *testing.T, e *env, tamper func(*loops.Env)) {
	t.Helper()
	for range 2 {
		e.refresh(t)
		tamper(e.L)
		must(t, loops.SetsStep(ctx, e.L))
		c.W.AdvanceCreditsBlocks(10)
	}
}

type noBond struct {
	contracts.Bonds
	wallet [32]byte
}

func (n noBond) Bond(ctx context.Context, w [32]byte) (contracts.Bond, bool, error) {
	if w == n.wallet {
		return contracts.Bond{}, false, nil
	}
	return n.Bonds.Bond(ctx, w)
}

// merged is Bonds' history with rows of the test's own put in their places. The indexes of the real rows are spread
// ten apart, so that a row of the test's fits before or after one in the same block.
type merged struct {
	credits.Chain
	bonds [32]byte
	rows  []credits.ContractTx
}

func spread(id credits.TxID) credits.TxID { return credits.TxID{Seq: id.Seq, Index: id.Index*10 + 5} }

func (m merged) ContractTxs(ctx context.Context, a [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if a != m.bonds {
		return m.Chain.ContractTxs(ctx, a, offset, limit)
	}
	all := slices.Clone(m.rows)
	for from := int64(0); ; from += 100 {
		page, err := m.Chain.ContractTxs(ctx, a, from, 100)
		if err != nil {
			return nil, err
		}
		for _, r := range page {
			r.ID, r.StateTx, r.StartTx = spread(r.ID), spread(r.StateTx), spread(r.StartTx)
			all = append(all, r)
		}
		if len(page) < 100 {
			break
		}
	}
	slices.SortStableFunc(all, func(a, b credits.ContractTx) int {
		return cmp.Or(cmp.Compare(b.ID.Seq, a.ID.Seq), cmp.Compare(b.ID.Index, a.ID.Index))
	})
	return all[min(int(offset), len(all)):min(int(offset+limit), len(all))], nil
}

// payment is a transfer of cs CS from wallet to Bonds, without a state row.
func payment(bonds, wallet [32]byte, id credits.TxID, cs int32) credits.ContractTx {
	return credits.ContractTx{ID: id, Kind: credits.KindTransfer, Source: wallet, Target: bonds,
		Amount: general.Amount{Integral: cs}, State: credits.StateSuccess}
}

// bindRow is the bindUpdate of Bonds' history.
func (c *cluster) bindRow(t *testing.T) credits.ContractTx {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetBonds), 0, 100)
	must(t, err)
	i := slices.IndexFunc(rows, func(r credits.ContractTx) bool { return r.Method == "bindUpdate" })
	return rows[i]
}

// A key bound in an earlier life of the bond: getKey still names the wallet, and no bond stands behind the key. A new
// life takes a deposit of a whole bond after the key was bound; what the wallet paid before the call that bound it, by
// block time and by place in the block, is of the key's own life.
func TestSetNotSignedWithKeyOfAnEndedBondLife(t *testing.T) {
	t.Parallel()
	for kind, want := range map[string]bool{
		"no bond": false, "paid again since": false, "paid in two parts since": false,
		"paid in the block before": true, "paid earlier in the same block": true, "paid later in the same block": false,
		"a stray payment since": true, "refused payment since": true,
	} {
		c := newCluster(t, 3)
		id, bonds := c.W.Identities[1], c.W.Address(cert.TargetBonds)
		c.rotate(t, 1, newKey(t))
		e := c.Envs[0]
		c.W.AdvanceCreditsBlocks(5)
		e.refresh(t)
		must(t, loops.BindRelayStep(ctx, e.L))
		bound := c.bindRow(t).ID // getKey's from is the time of this block
		c.W.AdvanceCreditsBlocks(5)
		if kind == "refused payment since" {
			if err := c.W.Bonds(1).PayBond(ctx, 100_000_000_000); err == nil {
				t.Fatal("a bound wallet paid")
			}
			c.W.AdvanceCreditsBlocks(2)
		}
		info, err := c.W.Chain().Sync(ctx)
		must(t, err)
		since := credits.TxID{Seq: info.LastBlock}
		at := spread(bound)
		var rows []credits.ContractTx
		add := func(id1 credits.TxID, cs int32) { rows = append(rows, payment(bonds, id.NodeWallet, id1, cs)) }
		switch kind {
		case "paid again since":
			add(since, 100_000)
		case "paid in two parts since":
			add(since, 30_000)
			add(credits.TxID{Seq: since.Seq, Index: 1}, 20_000)
		case "paid in the block before":
			add(credits.TxID{Seq: bound.Seq - 1}, 100_000)
		case "paid earlier in the same block":
			add(credits.TxID{Seq: at.Seq, Index: at.Index - 1}, 100_000)
		case "paid later in the same block":
			add(credits.TxID{Seq: at.Seq, Index: at.Index + 1}, 100_000)
		case "a stray payment since":
			add(since, 1)
		}
		c.bothRounds(t, e, func(l *loops.Env) {
			if kind == "no bond" {
				l.Ten.Bonds = noBond{c.W.Bonds(0), id.NodeWallet}
			}
			l.Chain = merged{c.W.Chain(), bonds, rows}
		})
		if e.setSigned(t, 1) != want || e.alarm("set-unbound-key") == want {
			t.Fatal(kind, e.L.Alarms)
		}
	}
}

// Two bad rotations, fewer than T: no set waives them, the grace does, and the honest sets that follow go through.
func TestTwoBadRotationsSignAfterTheGrace(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	a, b := newKey(t), newKey(t)
	c.bindInBondsOnly(t, 2, a)
	c.bindInBondsOnly(t, 3, b)
	c.rotate(t, 1, a)
	c.rotate(t, 1, b)
	c.waivedSets(t)
	e := c.Envs[0]
	if e.setSigned(t, 1) || e.setSigned(t, 2) || !e.alarm("set-unbound-key") {
		t.Fatal(e.L.Alarms)
	}
	c.wait(t, loops.SetUnboundGrace)
	c.rotate(t, 0, newKey(t))
	c.waivedSets(t)
	c.waivedSets(t)
	c.signedBy(t, true, 1, 2, 3)
}

// A later set waives a key only once it is deep itself.
func TestLaterSetWaivesOnlyAtDepth(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	bad := newKey(t)
	c.bindInBondsOnly(t, 3, bad)
	c.rotate(t, 1, bad)
	for _, e := range c.Envs {
		e.sets(t)
	}
	c.W.AdvanceCreditsBlocks(10)
	c.rotate(t, 1, newKey(t))
	for range 2 {
		for _, e := range c.Envs {
			e.sets(t)
			if e.setSigned(t, 1) || e.setSigned(t, 2) {
				t.Fatal("signed")
			}
		}
	}
	c.W.AdvanceCreditsBlocks(10)
	for _, e := range c.Envs {
		e.sets(t)
	}
	c.collectAndSet(t, c.Envs...)
	if e := c.Envs[0]; !e.setSigned(t, 1) || !e.setSigned(t, 2) {
		t.Fatal(e.L.Alarms)
	}
}

// A member who is gone from a later signable set counts as replaced: without this the chain of sets could never
// pass the set that holds its key.
func TestSetSignedWhenTheMemberLeftInALaterSet(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.memberWithBadKeyLeaves(t)
	c.waivedSets(t)
	for i, e := range c.Envs {
		if !e.setSigned(t, 1) || !e.setSigned(t, 2) || !e.alarm("set-waived-key") {
			t.Fatal(i, e.L.Alarms)
		}
	}
	for range 3 {
		c.pipe(t)
	}
	for _, x := range copyTargets {
		if c.W.CopyNonce(x) != 2 {
			t.Fatal(x, c.W.CopyNonce(x), c.W.LastRefusal())
		}
	}
}

// memberWithBadKeyLeaves records set 1, with relayer 1's key bound to relayer 3 in Bonds, then set 2 without
// relayer 1.
func (c *cluster) memberWithBadKeyLeaves(t *testing.T) {
	t.Helper()
	bad := newKey(t)
	c.bindInBondsOnly(t, 3, bad)
	c.rotate(t, 1, bad)
	c.leave(t, 1)
	later := c.setFact(t, -1)
	if later.Fields[0] != "2" || strings.Contains(later.Payload, strings.ToLower(bad.Address().Hex()[2:])) {
		t.Fatal(later)
	}
}

// The set with the unbound key waits until the later set can follow it at once: a majority of its members, the
// unbound key not counted, have signed the later one.
func TestSetWaitsForTheLaterCertificate(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.memberWithBadKeyLeaves(t)
	two := []*env{c.Envs[0], c.Envs[2]}
	for range 2 {
		c.deepSets(t, two...)
		c.collectAndSet(t, two...)
	}
	for _, e := range two {
		if e.setSigned(t, 1) || !e.setSigned(t, 2) || !e.alarm("set-unbound-key") {
			t.Fatal(e.L.Alarms)
		}
	}
	c.jump(t, 0)
	c.deepSets(t, c.Envs[3])
	c.collectAndSet(t, c.Envs[3], c.Envs[0])
	if !c.Envs[3].setSigned(t, 1) || !c.Envs[0].setSigned(t, 1) {
		t.Fatal("the third signature was there", c.Envs[3].L.Alarms, c.Envs[0].L.Alarms)
	}
}

// hangingPeers answers nothing until the caller gives up.
type hangingPeers struct{ publish.PeerFetcher }

func (hangingPeers) Cert(ctx context.Context, _ string, _ cert.Type, _ string) (publish.CertFile, error) {
	<-ctx.Done()
	return publish.CertFile{}, ctx.Err()
}

// The step asks no peer: the signatures it counts are those the pipeline holds.
func TestHangingPeersDoNotDelayTheStep(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.memberWithBadKeyLeaves(t)
	e := c.Envs[0]
	e.Peers = hangingPeers{}
	e.start(t)
	start := time.Now()
	c.deepSets(t, e)
	e.sets(t)
	if e.setSigned(t, 1) || !e.setSigned(t, 2) || time.Since(start) > 10*time.Second {
		t.Fatal(e.L.Alarms, time.Since(start))
	}
}

// Every set between the two needs its certificate too.
func TestTwoBadRotationsAndAGoodOne(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	a, b := newKey(t), newKey(t)
	c.bindInBondsOnly(t, 2, a)
	c.bindInBondsOnly(t, 3, b)
	c.rotate(t, 1, a)
	c.rotate(t, 1, b)
	c.rotate(t, 1, newKey(t))
	c.waivedSets(t)
	c.collectAndSet(t, c.Envs...)
	if e := c.Envs[0]; !e.setSigned(t, 1) || !e.setSigned(t, 2) || !e.setSigned(t, 3) {
		t.Fatal(e.L.Alarms)
	}
}

// A payment is left out only on the word of its state row, which can be on an earlier page; the node's own "failed"
// without one counts as a payment that may have been taken.
func TestPaymentSkippedOnlyByItsStateRow(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"state row", "no state row"} {
		c := newCluster(t, 3)
		bonds, wallet := c.W.Address(cert.TargetBonds), c.W.Identities[1].NodeWallet
		c.rotate(t, 1, newKey(t))
		e := c.Envs[0]
		e.refresh(t)
		must(t, loops.BindRelayStep(ctx, e.L))
		c.W.AdvanceCreditsBlocks(5)
		info, err := c.W.Chain().Sync(ctx)
		must(t, err)
		payment := credits.ContractTx{ID: credits.TxID{Seq: info.LastBlock, Index: 7}, Kind: credits.KindTransfer,
			Source: wallet, Target: bonds, Amount: general.Amount{Integral: 100_000}, State: credits.StateFailed}
		first := credits.ContractTx{ID: credits.TxID{Seq: info.LastBlock, Index: 9}, Kind: credits.KindState,
			Source: bonds, Target: bonds, StartTx: payment.ID}
		if kind == "no state row" {
			first.StartTx.Index++
		}
		rows := []credits.ContractTx{first}
		for i := range 99 {
			rows = append(rows, credits.ContractTx{ID: credits.TxID{Seq: info.LastBlock, Index: int32(100 + i)},
				Kind: credits.KindCall, Target: bonds})
		}
		rows = append(rows, payment)
		c.bothRounds(t, e, func(l *loops.Env) { l.Chain = merged{c.W.Chain(), bonds, rows} })
		if e.setSigned(t, 1) != (kind == "state row") {
			t.Fatal(kind, e.L.Alarms)
		}
	}
}

// A signature by the key nobody can slash does not make the later certificate ready.
func TestSignatureOfAnUnaccountedKeyDoesNotCount(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	bad := newKey(t)
	c.bindInBondsOnly(t, 3, bad)
	c.rotate(t, 1, bad)
	c.rotate(t, 1, newKey(t))
	f := c.setFact(t, 2)
	sig, err := bad.SignDigest(cert.Digest(c.W.ChainID(), f, c.W.Bridge(), c.W.VaultAddress()))
	must(t, err)
	hash := f.StructHash(c.W.Bridge())
	must(t, c.Envs[1].Pub.PutCert(publish.CertFile{Type: f.Type.Name(), Key: f.Key(), StructHash: hexutil.Encode(hash[:]),
		Fields: f.FieldsText(), Payload: f.Payload, Signer: bad.Address().Hex(), Signature: hexutil.Encode(sig[:])}))
	two := []*env{c.Envs[0], c.Envs[2]}
	c.deepSets(t, two...)
	for range 2 {
		c.collectAndSet(t, two...)
	}
	if e := c.Envs[0]; e.setSigned(t, 1) || !e.setSigned(t, 2) || !e.alarm("set-unbound-key") {
		t.Fatal(e.L.Alarms)
	}
}

// leave is relayer i leaving Registry, which records the next set without it.
func (c *cluster) leave(t *testing.T, i int) {
	t.Helper()
	r, err := c.W.Registry(i).Relayer(ctx, uint64(i))
	must(t, err)
	chain := new(big.Int).SetUint64(c.W.ChainID())
	sig, err := c.W.Identities[i].Wallet.SignDigest(eip712.Digest(eip712.BindDomain(chain), eip712.Leave{
		NodeWallet: r.NodeWallet, ChainID: chain, CreditsContract: c.W.Bridge(), Nonce: r.BindNonce}))
	must(t, err)
	must(t, c.W.Registry(i).Leave(ctx, sig[:]))
}

// unserved peers do not give relayer of's signature of set key.
type unserved struct {
	publish.PeerFetcher
	of, key string
}

func (u unserved) Cert(ctx context.Context, base string, t cert.Type, key string) (publish.CertFile, error) {
	if base == u.of && key == u.key {
		return publish.CertFile{}, publish.ErrPeerNotFound
	}
	return u.PeerFetcher.Cert(ctx, base, t, key)
}

// Set j is counted on the members of set j-1, not on those of the set that waits. Set 1 has seven members, sets 2
// and 3 have six and five (relayers 2 and 3 left) and set 4 ends the bad key: three signatures of set 4 are a majority
// of set 3, not of set 1.
func TestEachLaterSetIsCountedOnTheSetBeforeIt(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	bad := newKey(t)
	c.bindInBondsOnly(t, 3, bad)
	c.rotate(t, 1, bad)
	c.leave(t, 2)
	c.leave(t, 3)
	c.rotate(t, 1, newKey(t))
	envs := []*env{c.Envs[0], c.Envs[3], c.Envs[4], c.Envs[5]}
	for _, e := range envs {
		if e.I != 3 {
			e.Peers = unserved{e.Peers, "3", "4"}
			e.start(t)
		}
	}
	c.deepSets(t, envs...)
	for range 4 {
		c.collectAndSet(t, envs...)
	}
	e := c.Envs[0]
	if !e.setSigned(t, 3) || !e.setSigned(t, 2) || !e.setSigned(t, 1) {
		t.Fatal(e.L.Alarms, e.Pipe.Pending())
	}
}

// The case that stalled: a member of the current copy (relayer 1, with its old key, which set 1 does not count) signs
// the later set before the others publish, so relayers 0, 1 and 2 hold a majority of the copy's set for set 2;
// relayer 3 signs later, is still asked, and the certificate completes.
func TestLateSignerStillEndsTheWait(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.memberWithBadKeyLeaves(t)
	three := c.Envs[:3]
	c.deepSets(t, three...)
	c.collectAndSet(t, three...)
	c.jump(t, 0)
	c.deepSets(t, c.Envs[3])
	for range 2 {
		c.collectAndSet(t, c.Envs...)
	}
	for i, e := range c.Envs {
		if !e.setSigned(t, 1) {
			t.Fatal(i, e.L.Alarms, e.Pipe.Pending())
		}
	}
	for range 3 {
		c.pipe(t)
	}
	for _, x := range copyTargets {
		if c.W.CopyNonce(x) != 2 {
			t.Fatal(x, c.W.CopyNonce(x), c.W.LastRefusal())
		}
	}
}

// Set 2 is counted on set 1, whose new key of relayer 1 is in no copy yet: it is asked.
func TestMemberOfTheSetBeforeInNoCopyIsAsked(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	key := newKey(t)
	c.rotate(t, 1, key)
	c.rotate(t, 2, newKey(t))
	one := c.Envs[1]
	c.W.Identities[1].Signer = key
	one.urls[key.Address()] = "1"
	one.start(t)
	c.deepSets(t, c.Envs[0], one)
	must(t, c.Envs[0].Pipe.Collect(ctx))
	member := []cert.Member{{Signer: key.Address(), NodeWallet: c.W.Identities[1].NodeWallet}}
	if got := c.Envs[0].Pipe.Signatures(cert.SignerSet, "2", c.setFact(t, 2).StructHash(c.W.Bridge()), member); got != 1 {
		t.Fatal(got)
	}
}

// redone is Registry after a replaced block: the set of nonce was recorded anew without its last member.
type redone struct {
	contracts.Registry
	nonce  uint64
	bridge [32]byte
}

func (r redone) SignerSetRecord(ctx context.Context, n int64) (contracts.SetRecord, bool, error) {
	v, ok, err := r.Registry.SignerSetRecord(ctx, n)
	if err != nil || !ok || uint64(n) != r.nonce {
		return v, ok, err
	}
	v.Members = v.Members[:len(v.Members)-1]
	f, err := cert.NewSignerSet(v.Nonce, v.Members, true)
	v.Hash = f.StructHash(r.bridge)
	return v, ok, err
}

// Signatures of the set that was recorded before do not make the one recorded now ready.
func TestSignaturesOfAReplacedRecordDoNotCount(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.memberWithBadKeyLeaves(t)
	envs := []*env{c.Envs[0], c.Envs[2], c.Envs[3]}
	c.deepSets(t, envs...)
	for _, e := range envs {
		must(t, e.Pipe.Collect(ctx))
	}
	e := c.Envs[0]
	for range 2 {
		e.refresh(t)
		e.L.Ten.Registry = redone{c.W.Registry(0), 2, c.W.Bridge()}
		must(t, loops.SetsStep(ctx, e.L))
		c.W.AdvanceCreditsBlocks(10)
	}
	if e.setSigned(t, 1) || !e.alarm("set-differs") || !e.alarm("set-unbound-key") {
		t.Fatal(e.L.Alarms)
	}
}
