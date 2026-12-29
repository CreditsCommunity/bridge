package loops_test

import (
	"context"
	"errors"
	"math/big"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const sigURL = "https://r.example/sig"

// firstWave leaves each relayer with Registry and Bonds alone, as before the second wave.
func (c *cluster) firstWave() {
	for _, e := range c.Envs {
		full := c.W.Ten(e.I)
		e.Ten = contracts.Ten{Registry: full.Registry, Bonds: full.Bonds}
		e.L.Ten = e.Ten
	}
}

// secondWave gives each relayer all ten contracts.
func (c *cluster) secondWave() {
	for _, e := range c.Envs {
		e.Ten = c.W.Ten(e.I)
		e.L.Ten = e.Ten
	}
}

// bootWorld is n relayers in Registry's Bootstrap, their bonds bound, with good delegations and reachable nodes.
func bootWorld(t *testing.T, n int) *cluster {
	t.Helper()
	c := newClusterOf(t, sim.Options{Relayers: n, Founders: n, NoGenesis: true})
	c.firstWave()
	c.healthy()
	c.W.Advance(time.Minute) // the day's first block is deep
	return c
}

// applyBoot is identity i's applyRelayer with both Bind signatures.
func (c *cluster) applyBoot(t *testing.T, i int) {
	t.Helper()
	id := c.W.Identities[i]
	reg := c.W.Registry(i)
	nonce, err := reg.ApplyNonce(ctx, id.NodeWallet)
	must(t, err)
	chain := new(big.Int).SetUint64(c.W.ChainID())
	d := eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address(),
		EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, ChainID: chain, CreditsContract: c.W.Bridge(), Nonce: nonce})
	wallet, err := id.Wallet.SignDigest(d)
	must(t, err)
	signer, err := id.Signer.SignDigest(d)
	must(t, err)
	_, err = reg.ApplyRelayer(ctx, contracts.Application{EvmWallet: id.Wallet.Address(), EvmSigner: id.Signer.Address(),
		CsReturn: id.CsReturn, SignatureURL: sigURL, NodeAPI: "r" + strconv.Itoa(i) + ".example:9090", Version: "0.1.0",
		WalletSig: wallet, SignerSig: signer})
	must(t, err)
}

// bootstrap is rounds of Refresh and BootstrapStep, two minutes apart.
func (c *cluster) bootstrap(t *testing.T, rounds int, envs ...*env) {
	t.Helper()
	for range rounds {
		for _, e := range envs {
			e.refresh(t)
			must(t, e.L.BootstrapStep(ctx))
		}
		c.W.Advance(2*time.Minute + time.Second)
	}
}

func (c *cluster) day() uint64 { return uint64(c.W.NowMs() / 86_400_000) }

func registryState(t *testing.T, c *cluster) string {
	t.Helper()
	raw, err := c.W.Registry(0).StateRaw(ctx)
	must(t, err)
	s, err := contracts.ParseRegistryState(raw)
	must(t, err)
	return s
}

// activations counts the calls of activateBootstrap.
type activations struct {
	contracts.Registry
	n *int
}

func (a activations) ActivateBootstrap(ctx context.Context) error {
	*a.n++
	return a.Registry.ActivateBootstrap(ctx)
}

// relays counts the Registry relays of one relayer.
type relayCount struct {
	contracts.Registry
	n *int
}

func (r relayCount) Relay(ctx context.Context, s cert.Signed) (contracts.RelayResult, error) {
	*r.n++
	return r.Registry.Relay(ctx, s)
}

func TestBootstrapConditionsSignedAndRelayed(t *testing.T) {
	t.Parallel()
	c := bootWorld(t, 3)
	relays := 0
	for _, e := range c.Envs {
		c.applyBoot(t, e.I)
		e.L.Ten.Registry = relayCount{e.L.Ten.Registry, &relays}
	}
	c.bootstrap(t, 1, c.Envs...)
	got, err := c.W.Registry(0).Bootstrap(ctx, c.day())
	must(t, err)
	if len(got) != 3 {
		t.Fatalf("%+v", got)
	}
	for _, v := range got {
		if v.D != cert.True || v.T != cert.True || v.F != cert.True || v.B != cert.True {
			t.Errorf("relayer %d: %+v", v.RelayerID, v)
		}
	}
	if relays != 3 {
		t.Fatalf("%d relays", relays)
	}
	// nothing more today
	c.bootstrap(t, 3, c.Envs...)
	if relays != 3 {
		t.Fatalf("%d relays after more rounds", relays)
	}
}

// Fewer than three applicants: no value counts, so nothing is signed and the day's one signature is not spent.
func TestBootstrapWaitsForThreeApplicants(t *testing.T) {
	t.Parallel()
	c := bootWorld(t, 3)
	relays := 0
	for _, e := range c.Envs {
		e.L.Ten.Registry = relayCount{e.L.Ten.Registry, &relays}
	}
	c.applyBoot(t, 0)
	c.applyBoot(t, 1)
	c.bootstrap(t, 2, c.Envs...)
	if relays != 0 {
		t.Fatalf("%d relays with two applicants", relays)
	}
	c.applyBoot(t, 2)
	c.bootstrap(t, 1, c.Envs...)
	if relays != 3 {
		t.Fatalf("%d relays once the third applied", relays)
	}
}

// deadChain is a candidate node that cannot be reached.
type deadChain struct{ credits.Chain }

func (deadChain) Block(context.Context, int64) (credits.Block, error) {
	return credits.Block{}, errors.New("unreachable")
}

// A value that cannot be read is retried, and is unknown in the end, never false.
func TestBootstrapUnreadableIsUnknownNotFalse(t *testing.T) {
	t.Parallel()
	c := bootWorld(t, 3)
	relays := 0
	for _, e := range c.Envs {
		c.applyBoot(t, e.I)
		e.L.DialRemote = func(string) credits.Chain { return deadChain{} }
		e.L.Ten.Registry = relayCount{e.L.Ten.Registry, &relays}
	}
	c.bootstrap(t, 3, c.Envs...)
	if relays != 0 {
		t.Fatalf("%d relays while the full-node check could not be made", relays)
	}
	c.W.Advance(time.Hour)
	// the jump of the sim's clock leaves blocks the block watch did not see: a few rounds until it is deep again
	c.bootstrap(t, 5, c.Envs...)
	got, err := c.W.Registry(0).Bootstrap(ctx, c.day())
	must(t, err)
	if relays != 3 || len(got) != 3 || got[0].F != cert.Unknown || got[0].D != cert.True {
		t.Fatalf("relays %d, %+v", relays, got)
	}
}

func TestActivateBootstrapOnceAtThree(t *testing.T) {
	t.Parallel()
	c := bootWorld(t, 3)
	n := 0
	for _, e := range c.Envs {
		e.L.Ten.Registry = activations{e.L.Ten.Registry, &n}
	}
	c.applyBoot(t, 0)
	c.applyBoot(t, 1)
	c.bootstrap(t, 3, c.Envs...)
	if n != 0 || registryState(t, c) != "Bootstrap" {
		t.Fatalf("%d activations with two applicants", n)
	}
	c.applyBoot(t, 2)
	c.bootstrap(t, 4, c.Envs...)
	if n != 1 || registryState(t, c) != "AwaitingVault" {
		t.Fatalf("%d activations, state %s", n, registryState(t, c))
	}
}

// Three applicants of whom only two are qualified: nothing is sent.
func TestActivateBootstrapNeedsThreeQualified(t *testing.T) {
	t.Parallel()
	c := bootWorld(t, 3)
	n := 0
	for _, e := range c.Envs {
		c.applyBoot(t, e.I)
		e.L.Ten.Registry = activations{e.L.Ten.Registry, &n}
		e.L.DialRemote = func(addr string) credits.Chain {
			if strings.HasPrefix(addr, "r2.") {
				return deadChain{}
			}
			return c.W.Chain()
		}
	}
	c.bootstrap(t, 2, c.Envs...)
	c.W.Advance(time.Hour)
	c.bootstrap(t, 7, c.Envs...)
	got, err := c.W.Registry(0).Bootstrap(ctx, c.day())
	must(t, err)
	if len(got) != 3 || got[0].F != cert.True || got[2].F != cert.Unknown {
		t.Fatalf("%+v", got)
	}
	if n != 0 {
		t.Fatalf("%d activations with two qualified", n)
	}
}

// beaten lets another relayer activate while this one is between its reading of the applicants and its sending.
type beaten struct {
	contracts.Registry
	other func()
}

func (b beaten) Bootstrap(ctx context.Context, day uint64) ([]cert.BootEntry, error) {
	out, err := b.Registry.Bootstrap(ctx, day)
	b.other()
	return out, err
}

// Another applicant was first: nothing is sent.
func TestActivateBootstrapNotSentAfterAnother(t *testing.T) {
	t.Parallel()
	c := bootWorld(t, 3)
	n := 0
	for _, e := range c.Envs {
		c.applyBoot(t, e.I)
	}
	c.bootstrap(t, 1, c.Envs...)
	e := c.Envs[0]
	e.L.Ten.Registry = activations{e.L.Ten.Registry, &n}
	e.refresh(t)
	must(t, e.L.BootstrapStep(ctx)) // qualified: the delay starts
	c.W.Advance(2*time.Minute + time.Second)
	e.refresh(t)
	first := false
	e.L.Ten.Registry = beaten{e.L.Ten.Registry, func() {
		if !first {
			first = true
			must(t, c.W.Registry(1).ActivateBootstrap(ctx))
		}
	}}
	must(t, e.L.BootstrapStep(ctx))
	if n != 0 || !first {
		t.Fatalf("%d activations after another's (%v)", n, first)
	}
}

// The fee is checked before activateBootstrap.
func TestActivateBootstrapNeedsTheFee(t *testing.T) {
	t.Parallel()
	c := bootWorld(t, 3)
	n := 0
	for _, e := range c.Envs {
		c.applyBoot(t, e.I)
		e.L.Ten.Registry = activations{e.L.Ten.Registry, &n}
		e.L.Cfg.Credits.MaxFeeCS = "0.1"
	}
	c.bootstrap(t, 1, c.Envs...)
	for _, id := range c.W.Identities[:3] {
		c.W.SetBalance(id.NodeWallet, 1)
	}
	c.bootstrap(t, 3, c.Envs...)
	if n != 0 {
		t.Fatalf("%d activations without the fee", n)
	}
}

// ---- genesis --------------------------------------------------------------------------------

func (c *cluster) finalized(t *testing.T) uint64 {
	t.Helper()
	m, err := evm.NewMulti([]evm.Source{c.W.Source(0), c.W.Source(1)})
	must(t, err)
	h, err := m.CommonFinalized(ctx)
	must(t, err)
	return h.Number.Uint64()
}

// sources is what genesis-sign of relayer i reads, with the values of the sim's own genesis.
func (c *cluster) sources(t *testing.T, i int) loops.GenesisSources {
	t.Helper()
	w := c.W
	return loops.GenesisSources{Ten: w.Ten(i), Chain: w.Chain(), Vault: w.VaultReader(), Block: c.finalized(t),
		Bridge: w.Bridge(), Values: cert.GenesisValues{Token: w.Address(cert.TargetToken),
			Custody: w.Address(cert.TargetCustody), Exchange: w.Address(cert.TargetExchange),
			Attest: w.Address(cert.TargetAttest), Tally: w.Address(cert.TargetTally), Gov: w.Address(cert.TargetGov),
			Bonds: w.Address(cert.TargetBonds), Mint: w.Address(cert.TargetMint),
			Rewards: w.Address(cert.TargetRewards), Vault: w.VaultAddress(), ConservativePrice: 100_000}}
}

func (c *cluster) signGenesis(t *testing.T, i int) loops.GenesisDoc {
	t.Helper()
	e := c.Envs[i]
	doc, err := loops.BuildGenesis(ctx, c.sources(t, i))
	must(t, err)
	must(t, loops.SignGenesis(loops.GenesisKeys{ByHand: true, Store: e.Store, Pub: e.Pub, Signer: c.W.Identities[i].Signer,
		ChainID: c.W.ChainID(), Bridge: c.W.Bridge()}, doc))
	return doc
}

// awaiting is three founders after activateBootstrap, with the second wave deployed.
func awaiting(t *testing.T) *cluster {
	t.Helper()
	c := bootWorld(t, 3)
	for _, e := range c.Envs {
		c.applyBoot(t, e.I)
	}
	c.bootstrap(t, 4, c.Envs...)
	if s := registryState(t, c); s != "AwaitingVault" {
		t.Fatal(s)
	}
	c.secondWave()
	return c
}

func (c *cluster) genesisStep(t *testing.T, i int) {
	t.Helper()
	c.Envs[i].refresh(t)
	must(t, c.Envs[i].L.GenesisStep(ctx))
}

// genesisOf is getGenesis of each target, "" for none.
func (c *cluster) genesisOf(t *testing.T) map[cert.Target]string {
	t.Helper()
	out := map[cert.Target]string{}
	ten := c.W.Ten(0)
	for target := cert.TargetToken; target <= cert.TargetRewards; target++ {
		g, ok, err := ten.Target(target).Genesis(ctx)
		must(t, err)
		if ok {
			out[target] = hexutil.Encode(g[:])
		} else {
			out[target] = ""
		}
	}
	return out
}

func (c *cluster) locked(t *testing.T, i int) bool {
	t.Helper()
	b, ok, err := c.W.Bonds(0).Bond(ctx, c.W.Identities[i].NodeWallet)
	must(t, err)
	return ok && b.Locked
}

func (c *cluster) wantGenesis(t *testing.T, without ...cert.Target) {
	t.Helper()
	f := c.W.GenesisFact()
	h := f.StructHash(c.W.Bridge())
	want := hexutil.Encode(h[:])
	for target, got := range c.genesisOf(t) {
		w := want
		if slices.Contains(without, target) {
			w = ""
		}
		if got != w {
			t.Errorf("%s: genesis %q, want %q", target, got, w)
		}
	}
}

func TestGenesisRelayedToAllTen(t *testing.T) {
	t.Parallel()
	c := awaiting(t)
	doc := c.signGenesis(t, 0)
	if h, want := doc.Fact.StructHash(c.W.Bridge()), c.W.GenesisFact(); h != want.StructHash(c.W.Bridge()) {
		t.Fatalf("genesis %v, want %v", doc.Fact, want)
	}
	// one signature of three is not more than half
	c.genesisStep(t, 0)
	for target, g := range c.genesisOf(t) {
		if g != "" {
			t.Fatalf("%s has a genesis with one signature", target)
		}
	}
	c.signGenesis(t, 1)
	c.genesisStep(t, 0)
	c.wantGenesis(t, cert.TargetBonds)
	c.signGenesis(t, 2)
	c.genesisStep(t, 0)
	c.wantGenesis(t)
	for i := range 3 {
		if !c.locked(t, i) {
			t.Errorf("bond %d not locked", i)
		}
	}
	// View.Genesis is read from the contracts' genesis
	c.Envs[2].refresh(t)
	g := c.Envs[2].L.View.Genesis
	if g == nil || g.T0 != doc.Values.T0 || g.Vault != c.W.VaultAddress() {
		t.Fatalf("view genesis %+v", g)
	}
	// nothing more is sent
	before := len(c.W.Relays(cert.Genesis))
	c.genesisStep(t, 0)
	c.genesisStep(t, 1)
	if n := len(c.W.Relays(cert.Genesis)); n != before {
		t.Fatalf("%d relays after done, was %d", n, before)
	}
}

// A founder's own store holds no signature: it relays nothing.
func TestGenesisStepNeedsOwnSignature(t *testing.T) {
	t.Parallel()
	c := awaiting(t)
	c.signGenesis(t, 0)
	c.signGenesis(t, 1)
	c.genesisStep(t, 2)
	for target, g := range c.genesisOf(t) {
		if g != "" {
			t.Fatalf("%s has a genesis", target)
		}
	}
}

func TestGenesisToBondsWithoutAFounder(t *testing.T) {
	t.Parallel()
	c := awaiting(t)
	c.signGenesis(t, 0)
	c.signGenesis(t, 1)
	c.genesisStep(t, 0)
	c.wantGenesis(t, cert.TargetBonds)
	c.W.Advance(23 * time.Hour)
	c.genesisStep(t, 0)
	c.wantGenesis(t, cert.TargetBonds)
	c.W.Advance(time.Hour + time.Second)
	c.genesisStep(t, 0)
	c.wantGenesis(t)
	if !c.locked(t, 0) || !c.locked(t, 1) || c.locked(t, 2) {
		t.Fatal(c.locked(t, 0), c.locked(t, 1), c.locked(t, 2))
	}
	e := c.Envs[0]
	e.refresh(t)
	if checks := checksOf(t, e); !slices.Contains(checks, "unbonded") {
		t.Fatalf("watchdog: %v", checks)
	}
	// the founder that signed nothing gets View.Genesis from a member's file
	c.Envs[2].refresh(t)
	if c.Envs[2].L.View.Genesis != nil {
		t.Fatal("a genesis with no file here")
	}
	must(t, c.Envs[2].L.GenesisStep(ctx))
	if g := c.Envs[2].L.View.Genesis; g == nil || g.Vault != c.W.VaultAddress() {
		t.Fatalf("view genesis %+v", g)
	}
	must(t, c.W.Bonds(2).LockBond(ctx))
	e.refresh(t)
	if checks := checksOf(t, e); slices.Contains(checks, "unbonded") {
		t.Fatalf("watchdog after lock-bond: %v", checks)
	}
}

func TestFirstWaveIsRegistryAndBonds(t *testing.T) {
	t.Parallel()
	c := bootWorld(t, 3)
	for _, e := range c.Envs {
		c.applyBoot(t, e.I)
	}
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, e.L.BootstrapStep(ctx))
		must(t, e.L.GenesisStep(ctx))
		if e.L.View.Genesis != nil {
			t.Fatal("a genesis before any")
		}
	}
	c.bootstrap(t, 4, c.Envs...)
	if s := registryState(t, c); s != "AwaitingVault" {
		t.Fatal(s)
	}
}

// strangerGenesis is a genesis of the same ten addresses whose set 0 is the identities ids.
func strangerGenesis(t *testing.T, c *cluster, ids []int) cert.Signed {
	t.Helper()
	doc, err := loops.BuildGenesis(ctx, c.sources(t, 0))
	must(t, err)
	var members []cert.Member
	for _, i := range ids {
		id := c.W.Identities[i]
		members = append(members, cert.Member{Signer: id.Signer.Address(), NodeWallet: id.NodeWallet,
			EvmWallet: id.Wallet.Address()})
	}
	f, err := cert.NewGenesis(doc.Values, members, doc.Versions)
	must(t, err)
	return c.W.Sign(f, ids...)
}

func TestSecondWaveRefusesStrangerGenesis(t *testing.T) {
	t.Parallel()
	c := newClusterOf(t, sim.Options{Relayers: 3, Founders: 3, Spares: 3, NoGenesis: true})
	c.firstWave()
	c.healthy()
	for _, e := range c.Envs {
		c.applyBoot(t, e.I)
	}
	c.bootstrap(t, 4, c.Envs...)
	c.secondWave()
	// A contract of the second wave takes only the recorded set 0 (SET0_HASH); the contract's word for another set
	// is "mismatch" (lib/Genesis.java), "signature" for the real fact signed by strangers.
	s := strangerGenesis(t, c, []int{3, 4, 5})
	for _, target := range []cert.Target{cert.TargetToken, cert.TargetRegistry} {
		if _, err := c.W.Ten(3).Target(target).Relay(ctx, s); err == nil {
			t.Fatalf("%s took a stranger's genesis", target)
		}
		if w := c.W.LastRefusal(); !strings.HasPrefix(w, "mismatch") {
			t.Fatalf("%s: %q", target, w)
		}
	}
	doc := c.signGenesis(t, 0)
	if _, err := c.W.Token(3).Relay(ctx, c.W.Sign(doc.Fact, 3, 4, 5)); err == nil {
		t.Fatal("Token took strangers' signatures")
	}
	if w := c.W.LastRefusal(); !strings.HasPrefix(w, "signature") {
		t.Fatal(w)
	}
}

// A peer's genesis file is compared field by field with the own one; signatures count only for set 0.
func TestGenesisPeerFilesAreUntrusted(t *testing.T) {
	t.Parallel()
	c := newClusterOf(t, sim.Options{Relayers: 3, Founders: 3, Spares: 1, NoGenesis: true})
	c.firstWave()
	c.healthy()
	for _, e := range c.Envs {
		c.applyBoot(t, e.I)
	}
	c.bootstrap(t, 4, c.Envs...)
	c.secondWave()
	doc := c.signGenesis(t, 0)
	bridge := c.W.Bridge()
	hash := doc.Fact.StructHash(bridge)
	digest := cert.Digest(c.W.ChainID(), doc.Fact, bridge, common.Address{})
	put := func(at int, f cert.Fact, h [32]byte, signer int, d [32]byte) {
		sig, err := c.W.Identities[signer].Signer.SignDigest(d)
		must(t, err)
		must(t, c.Envs[at].Pub.PutCert(publish.CertFile{Type: f.Type.Name(), Key: f.Key(), StructHash: hexutil.Encode(h[:]),
			Fields: f.FieldsText(), Payload: f.Payload, Signer: c.W.Identities[signer].Signer.Address().Hex(),
			Signature: hexutil.Encode(sig[:])}))
	}
	// a stranger's signature over the right fact, served by a member
	put(1, doc.Fact, hash, 3, digest)
	// another fact (another cap), signed by the member
	other := doc.Values
	other.Cap -= units.CsUSDC(1_000_000)
	f, err := cert.NewGenesis(other, doc.Set0, doc.Versions)
	must(t, err)
	put(2, f, f.StructHash(bridge), 2, cert.Digest(c.W.ChainID(), f, bridge, common.Address{}))
	c.genesisStep(t, 0)
	for target, g := range c.genesisOf(t) {
		if g != "" {
			t.Fatalf("%s has a genesis", target)
		}
	}
	// nothing was even sent: the stranger's signature does not make a majority
	if len(c.W.Relays(cert.Genesis)) != 0 || slices.Contains(c.Envs[0].L.Alarms, loops.AlarmGenesisRefused) {
		t.Fatal("relayed", c.Envs[0].L.Alarms)
	}
	if !slices.Contains(c.Envs[0].L.Alarms, loops.AlarmGenesisDiffers) {
		t.Fatal(c.Envs[0].L.Alarms)
	}
}

// ---- what is refused before signing ---------------------------------------------------------

type otherGenesis struct{ contracts.Custody }

func (otherGenesis) Genesis(context.Context) ([32]byte, bool, error) { return [32]byte{1}, true, nil }

type noGenesisAnswer struct{ contracts.Custody }

func (noGenesisAnswer) Genesis(context.Context) ([32]byte, bool, error) {
	return [32]byte{}, false, errors.New("no answer")
}

type fakeVault struct {
	evm.VaultReader
	evm.VaultMembers
	values  func(*cert.VaultValues)
	node    func([32]byte) [32]byte
	signers func([]common.Address) []common.Address
	wallet  func(common.Address) common.Address
}

func (v fakeVault) EvmWalletOf(ctx context.Context, n [32]byte, b uint64) (common.Address, error) {
	out, err := v.VaultMembers.EvmWalletOf(ctx, n, b)
	if v.wallet != nil {
		out = v.wallet(out)
	}
	return out, err
}

func (v fakeVault) Values(ctx context.Context, b uint64) (cert.VaultValues, error) {
	out, err := v.VaultReader.Values(ctx, b)
	if v.values != nil {
		v.values(&out)
	}
	return out, err
}

func (v fakeVault) Signers(ctx context.Context, b uint64) (uint64, []common.Address, error) {
	n, out, err := v.VaultReader.Signers(ctx, b)
	if v.signers != nil {
		out = v.signers(out)
	}
	return n, out, err
}

func (v fakeVault) NodeWalletOf(ctx context.Context, a common.Address, b uint64) ([32]byte, error) {
	out, err := v.VaultMembers.NodeWalletOf(ctx, a, b)
	if v.node != nil {
		out = v.node(out)
	}
	return out, err
}

type bigSet struct{ contracts.Registry }

func (b bigSet) SignerSetRecord(ctx context.Context, nonce int64) (contracts.SetRecord, bool, error) {
	s, ok, err := b.Registry.SignerSetRecord(ctx, nonce)
	for i := len(s.Members); i <= 30; i++ {
		s.Members = append(s.Members, cert.Member{Signer: common.Address{19: byte(i + 1)}, NodeWallet: [32]byte{byte(i + 1)},
			EvmWallet: common.Address{18: 1, 19: byte(i + 1)}})
	}
	return s, ok, err
}

func TestGenesisRefused(t *testing.T) {
	t.Parallel()
	c := awaiting(t)
	wrap := func(s *loops.GenesisSources, f func(*fakeVault)) {
		v := fakeVault{VaultReader: s.Vault, VaultMembers: s.Vault.(evm.VaultMembers)}
		f(&v)
		s.Vault = v
	}
	cases := map[string]struct {
		change func(*loops.GenesisSources)
		want   string
	}{
		"another genesis": {func(s *loops.GenesisSources) { s.Ten.Custody = otherGenesis{s.Ten.Custody} }, "another genesis"},
		"unread genesis":  {func(s *loops.GenesisSources) { s.Ten.Custody = noGenesisAnswer{s.Ten.Custody} }, "getGenesis"},
		"equal addresses": {func(s *loops.GenesisSources) { s.Values.Gov = s.Values.Tally }, "equal"},
		"missing address": {func(s *loops.GenesisSources) { s.Values.Gov = [32]byte{} }, "not given"},
		"no contract":     {func(s *loops.GenesisSources) { s.Ten.Gov = nil }, "Gov"},
		"vault node wallet": {func(s *loops.GenesisSources) {
			wrap(s, func(v *fakeVault) { v.node = func([32]byte) [32]byte { return [32]byte{7} } })
		}, "vault"},
		"vault set": {func(s *loops.GenesisSources) {
			wrap(s, func(v *fakeVault) { v.signers = func(a []common.Address) []common.Address { return a[:2] } })
		}, "vault"},
		"vault extra signer": {func(s *loops.GenesisSources) {
			wrap(s, func(v *fakeVault) {
				v.signers = func(a []common.Address) []common.Address { return append(a, common.Address{19: 9}) }
			})
		}, "vault"},
		"vault Polygon wallet": {func(s *loops.GenesisSources) {
			wrap(s, func(v *fakeVault) { v.wallet = func(common.Address) common.Address { return common.Address{19: 7} } })
		}, "vault"},
		"vault nonce": {func(s *loops.GenesisSources) {
			wrap(s, func(v *fakeVault) { v.values = func(x *cert.VaultValues) { x.SignerNonce = 1 } })
		}, "vault"},
		"cap": {func(s *loops.GenesisSources) {
			wrap(s, func(v *fakeVault) {
				v.values = func(x *cert.VaultValues) { x.Cap, x.DailyCap = 20_000_000_001, 1 }
			})
		}, "cap"},
		"no price": {func(s *loops.GenesisSources) { s.Values.ConservativePrice = 0 }, "price"},
		"t0 not an hour": {func(s *loops.GenesisSources) {
			s.Values.T0 = uint64(c.W.NowMs()/3_600_000)*3_600_000 - 1
		}, "t0"},
		"t0 ahead": {func(s *loops.GenesisSources) {
			s.Values.T0 = uint64(c.W.NowMs()/3_600_000+2) * 3_600_000
		}, "t0"},
		"too many members": {func(s *loops.GenesisSources) { s.Ten.Registry = bigSet{s.Ten.Registry} }, "30"},
	}
	for name, tc := range cases {
		s := c.sources(t, 0)
		tc.change(&s)
		if _, err := loops.BuildGenesis(ctx, s); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

// Genesis is signed once: another one is refused, the same one can be written again.
func TestGenesisSignedOnce(t *testing.T) {
	t.Parallel()
	c := awaiting(t)
	doc := c.signGenesis(t, 0)
	c.signGenesis(t, 0)
	e := c.Envs[0]
	s := c.sources(t, 0)
	s.Values.ConservativePrice = 200_000
	other, err := loops.BuildGenesis(ctx, s)
	must(t, err)
	err = loops.SignGenesis(loops.GenesisKeys{ByHand: true, Store: e.Store, Pub: e.Pub, Signer: c.W.Identities[0].Signer,
		ChainID: c.W.ChainID(), Bridge: c.W.Bridge()}, other)
	if err == nil {
		t.Fatal("signed two genesis")
	}
	stranger, err := keys.GenerateECKey(filepath.Join(t.TempDir(), "k"))
	must(t, err)
	if err := loops.SignGenesis(loops.GenesisKeys{Store: c.Envs[1].Store, Pub: c.Envs[1].Pub, Signer: stranger,
		ChainID: c.W.ChainID(), Bridge: c.W.Bridge()}, doc); err == nil || !strings.Contains(err.Error(), "set 0") {
		t.Fatal("signed outside set 0:", err)
	}
	got, _, ok, err := loops.SignedGenesis(e.Store, c.W.Bridge())
	must(t, err)
	if !ok || got.StructHash(c.W.Bridge()) != doc.Fact.StructHash(c.W.Bridge()) {
		t.Fatal(ok, got)
	}
}
