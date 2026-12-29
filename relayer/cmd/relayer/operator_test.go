package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

var ctx = context.Background()

const bondCS = 100_000 * 1_000_000 // units of 10^-6 CS

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// rig is the operator of identity i of a sim world, with its own directories.
type rig struct {
	t   *testing.T
	w   *sim.World
	i   int
	cfg config.Config
	out bytes.Buffer
	op  *operator
	// bonds, when set, wraps the Bonds adapter.
	bonds func(contracts.Bonds) contracts.Bonds
}

// secret is the text of the sim's key of kind for identity i, as sim.identities derives it.
func secret(kind string, i int) []byte {
	return crypto.Keccak256([]byte(fmt.Sprintf("credits bridge sim %s %d", kind, i)))
}

func keyFile(t *testing.T, path, text string) string {
	t.Helper()
	must(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

func newRig(t *testing.T, w *sim.World, i int) *rig {
	t.Helper()
	dir := t.TempDir()
	keysDir, data := filepath.Join(dir, "keys"), filepath.Join(dir, "node")
	must(t, os.Mkdir(keysDir, 0o700))
	must(t, os.Mkdir(data, 0o700))
	r := &rig{t: t, w: w, i: i}
	c := &r.cfg
	c.Credits.NodeAPI = "127.0.0.1:9090"
	c.Credits.MaxFeeCS = "0.1"
	c.Credits.Confirmations = 10
	c.Credits.NodeKeyFile = keyFile(t, filepath.Join(keysDir, "node.key"),
		base58.Encode(ed25519.NewKeyFromSeed(secret("node", i))))
	c.Polygon.ChainID = w.ChainID()
	c.Polygon.SignerKeyFile = keyFile(t, filepath.Join(keysDir, "signer.key"), hex.EncodeToString(secret("signer", i)))
	c.Polygon.SubmitterKeyFile = keyFile(t, filepath.Join(keysDir, "submitter.key"),
		hex.EncodeToString(secret("submitter", i)))
	c.Keys = config.KeysCfg{Dir: keysDir, NodeDataDir: data, InsecureSameUser: true}
	c.Store.Path = filepath.Join(dir, "db", "store.db")
	c.Publish.Dir = filepath.Join(dir, "pub")
	// the own public URL, as a web server in front of publish.dir serves it
	c.Publish.PublicURL, c.Relayer.AllowHTTPPeers = serve(t, c.Publish.Dir), true
	bridge, bonds := w.Bridge(), w.Address(cert.TargetBonds)
	c.Contracts.Registry, c.Contracts.Bonds = base58.Encode(bridge[:]), base58.Encode(bonds[:])
	r.op = &operator{
		in: strings.NewReader(""), out: &r.out, now: w.Clock.Now,
		load:    func(string) (config.Config, error) { return r.cfg, nil },
		version: func() (string, error) { return "0.1.0", nil },
		connect: r.connect,
	}
	return r
}

func serve(t *testing.T, dir string) string {
	t.Helper()
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (r *rig) connect(_ context.Context, cfg config.Config, _ *keys.NodeKey) (link, error) {
	ten := r.w.Ten(r.i)
	if cfg.Contracts.Token == "" { // the first wave alone
		ten = contracts.Ten{Registry: ten.Registry, Bonds: ten.Bonds}
	}
	ten.Registry = servedRegistry{ten.Registry, r.w}
	if r.bonds != nil {
		ten.Bonds = r.bonds(ten.Bonds)
	}
	m, err := evm.NewMulti([]evm.Source{r.w.Source(0), r.w.Source(1)})
	if err != nil {
		return link{}, err
	}
	pol := func(ctx context.Context, a common.Address) (*big.Int, error) {
		return r.w.Source(0).BalanceAt(ctx, a, nil)
	}
	return link{chain: r.w.Chain(), ten: ten, vault: r.w.VaultReader(), pol: pol, finalized: func(ctx context.Context) (uint64, error) {
		h, err := m.CommonFinalized(ctx)
		if err != nil {
			return 0, err
		}
		return h.Number.Uint64(), nil
	}}, nil
}

// run runs a subcommand and returns what it printed.
func (r *rig) run(name string, args ...string) (string, error) {
	r.out.Reset()
	err := r.op.run(ctx, append([]string{name, "-config", "relayer.toml"}, args...))
	return r.out.String(), err
}

func (r *rig) id() sim.Identity { return r.w.Identities[r.i] }

func (r *rig) csReturn() string { x := r.id().CsReturn; return base58.Encode(x[:]) }

// walletSig is the Polygon wallet's Bind signature with nonce.
func (r *rig) walletSig(nonce uint64) string {
	r.t.Helper()
	id := r.id()
	chain := new(big.Int).SetUint64(r.w.ChainID())
	d := eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address(),
		EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, ChainID: chain, CreditsContract: r.w.Bridge(), Nonce: nonce})
	sig, err := id.Wallet.SignDigest(d)
	must(r.t, err)
	return hexutil.Encode(sig[:])
}

func (r *rig) bondArgs(nonce uint64) []string {
	return []string{"-evm-wallet", r.id().Wallet.Address().Hex(), "-cs-return", r.csReturn(),
		"-nonce", strconv.FormatUint(nonce, 10), "-wallet-sig", r.walletSig(nonce)}
}

func (r *rig) balance() units.CS {
	r.t.Helper()
	v, err := r.w.Chain().Balance(ctx, r.id().NodeWallet)
	must(r.t, err)
	return v
}

func (r *rig) bond() (contracts.Bond, bool) {
	r.t.Helper()
	b, ok, err := r.w.Bonds(r.i).Bond(ctx, r.id().NodeWallet)
	must(r.t, err)
	return b, ok
}

// unbonded is a world before its genesis where identity i holds no bond (the sim binds everyone's) but has the CS.
func unbonded(t *testing.T) (*sim.World, *rig) {
	t.Helper()
	w := sim.NewWorld(sim.Options{Relayers: 3, Founders: 3, NoGenesis: true})
	r := newRig(t, w, 0)
	must(t, w.Bonds(0).WithdrawBond(ctx))
	w.SetBalance(r.id().NodeWallet, bondCS+10*1_000_000)
	return w, r
}

func TestBondPaysOnlyMissing(t *testing.T) {
	t.Parallel()
	w, r := unbonded(t)
	// a part was paid before
	must(t, w.Bonds(0).PayBond(ctx, 40_000*1_000_000))
	before := r.balance()
	out, err := r.run("bond", r.bondArgs(2)...)
	must(t, err)
	paid := before - r.balance()
	if paid < 60_000*1_000_000 || paid > 60_001*1_000_000 {
		t.Fatalf("paid %s CS", paid)
	}
	b, ok := r.bond()
	if !ok || b.BondCS != bondCS || b.EvmWallet != r.id().Wallet.Address() {
		t.Fatalf("%v %+v", ok, b)
	}
	bonds := w.Address(cert.TargetBonds)
	for _, s := range []string{"60000", base58.Encode(bonds[:]), "31337", "127.0.0.1:9090"} {
		if !strings.Contains(out, s) {
			t.Errorf("output without %q:\n%s", s, out)
		}
	}
	// again: nothing is paid
	before = r.balance()
	_, err = r.run("bond", r.bondArgs(2)...)
	must(t, err)
	if r.balance() != before {
		t.Fatalf("paid again %s", before-r.balance())
	}
}

func TestBondRefusesBeforePaying(t *testing.T) {
	t.Parallel()
	_, r := unbonded(t)
	before := r.balance()
	// a wallet signature of another nonce
	args := r.bondArgs(2)
	args[len(args)-1] = r.walletSig(3)
	if _, err := r.run("bond", args...); err == nil || !strings.Contains(err.Error(), "wallet-sig") {
		t.Fatal(err)
	}
	// no money
	r.w.SetBalance(r.id().NodeWallet, 1_000_000)
	if _, err := r.run("bond", r.bondArgs(2)...); err == nil || !strings.Contains(err.Error(), "balance") {
		t.Fatal(err)
	}
	r.w.SetBalance(r.id().NodeWallet, before)
	if r.balance() != before {
		t.Fatal("paid")
	}
}

// lostPay is a payment whose outcome is unknown and that the contract does not show.
type lostPay struct {
	contracts.Bonds
	contracts.BondDeposits
	n *int
}

func (l lostPay) PayBond(context.Context, units.CS) error {
	*l.n++
	return fmt.Errorf("cut: %w", credits.ErrOutcomeUnknown)
}

func TestBondStopsAfterUnknownPayment(t *testing.T) {
	t.Parallel()
	_, r := unbonded(t)
	n := 0
	r.bonds = func(b contracts.Bonds) contracts.Bonds { return lostPay{b, b.(contracts.BondDeposits), &n} }
	if _, err := r.run("bond", r.bondArgs(2)...); err == nil {
		t.Fatal("no error")
	}
	if _, err := r.run("bond", r.bondArgs(2)...); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("%d payments", n)
	}
	// the operator checked the wallet: the payment did not happen
	r.bonds = nil
	_, err := r.run("bond", append(r.bondArgs(2), "-previous-payment-failed")...)
	must(t, err)
	if _, ok := r.bond(); !ok {
		t.Fatal("no bond")
	}
}

// A payment that landed and whose answer was lost is not made again: the next run reads the deposit.
func TestBondAfterALandedPaymentWithoutAnswer(t *testing.T) {
	t.Parallel()
	for _, extra := range [][]string{nil, {"-previous-payment-failed"}} {
		w, r := unbonded(t)
		before := r.balance()
		w.OutcomeUnknown(r.i, 1)
		if _, err := r.run("bond", r.bondArgs(2)...); err == nil || !strings.Contains(err.Error(), "unknown") {
			t.Fatal(err)
		}
		_, err := r.run("bond", append(r.bondArgs(2), extra...)...)
		must(t, err)
		if paid := before - r.balance(); paid < bondCS || paid > bondCS+1_000_000 {
			t.Fatalf("%v: paid %s CS", extra, paid)
		}
		if b, ok := r.bond(); !ok || b.BondCS != bondCS {
			t.Fatalf("%v: %v %+v", extra, ok, b)
		}
	}
}

func TestFirstWaveIsRegistryAndBonds(t *testing.T) {
	t.Parallel()
	w, r := unbonded(t)
	_, err := r.run("bond", r.bondArgs(2)...)
	must(t, err)
	args := []string{"-signature-url", "https://r0.example/sig", "-node-api", "r0.example:9090",
		"-wallet-sig", r.walletSig(0)}
	_, err = r.run("apply", args...)
	must(t, err)
	list, err := w.Registry(0).Relayers(ctx)
	must(t, err)
	if len(list) != 1 || list[0].NodeWallet != r.id().NodeWallet || list[0].Status != contracts.RelayerApplied ||
		list[0].Version != "0.1.0" || list[0].CsReturn != r.id().CsReturn {
		t.Fatalf("%+v", list)
	}
	before := r.balance()
	_, err = r.run("apply", args...)
	must(t, err)
	if r.balance() != before {
		t.Fatal("applied twice")
	}
}

func TestBindTypedDataMatchesEIP712(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../../testvectors/bind.json")
	must(t, err)
	var f struct {
		Domain  struct{ ChainID string } `json:"domain"`
		Keys    []struct{ Name, PrivateKey, Address string }
		Vectors []struct {
			Name, PrimaryType, Digest string
			Message                   map[string]string
		}
	}
	must(t, json.Unmarshal(raw, &f))
	chain, err := strconv.ParseUint(f.Domain.ChainID, 10, 64)
	must(t, err)
	word := func(s string) [32]byte { return [32]byte(hexutil.MustDecode(s)) }
	n := 0
	for _, v := range f.Vectors {
		if v.PrimaryType != "Bind" {
			continue
		}
		n++
		var signer *keys.ECKey
		for _, k := range f.Keys {
			if common.HexToAddress(k.Address) == common.HexToAddress(v.Message["evmSigner"]) {
				signer, err = keys.LoadECKey(keyFile(t, filepath.Join(t.TempDir(), "k"), strings.TrimPrefix(k.PrivateKey, "0x")))
				must(t, err)
			}
		}
		if signer == nil {
			t.Fatal("no key for " + v.Name)
		}
		nonce, err := strconv.ParseUint(v.Message["nonce"], 10, 64)
		must(t, err)
		out, err := bindTypedData(signer, eip712.Bind{NodeWallet: word(v.Message["nodeWallet"]),
			EvmWallet: common.HexToAddress(v.Message["evmWallet"]), EvmSigner: signer.Address(),
			CsReturn: word(v.Message["csReturn"]), ChainID: new(big.Int).SetUint64(chain),
			CreditsContract: word(v.Message["creditsContract"]), Nonce: nonce})
		must(t, err)
		if out.Digest != v.Digest {
			t.Errorf("%s: digest %s, want %s", v.Name, out.Digest, v.Digest)
		}
		sig := hexutil.MustDecode(out.SignerSignature)
		got, err := eip712.Recover(word(v.Digest), [65]byte(sig))
		must(t, err)
		if got != signer.Address() {
			t.Errorf("%s: signed by %s", v.Name, got)
		}
		var typed struct {
			PrimaryType string
			Message     map[string]any
		}
		must(t, json.Unmarshal(out.TypedData, &typed))
		if typed.PrimaryType != "Bind" || len(typed.Message) != 7 {
			t.Errorf("%s: typed data %s", v.Name, out.TypedData)
		}
	}
	if n == 0 {
		t.Fatal("no Bind vector")
	}
}

// The command prints the typed data of the relayer's own node wallet, key and bridge.
func TestBindTypedDataCommand(t *testing.T) {
	t.Parallel()
	w := sim.NewWorld(sim.Options{Relayers: 3, Founders: 3, NoGenesis: true})
	r := newRig(t, w, 1)
	out, err := r.run("bind-typed-data", "-evm-wallet", r.id().Wallet.Address().Hex(), "-cs-return", r.csReturn(),
		"-nonce", "4")
	must(t, err)
	var got bindOutput
	must(t, json.Unmarshal([]byte(out), &got))
	sig := hexutil.MustDecode(r.walletSig(4))
	who, err := eip712.Recover([32]byte(hexutil.MustDecode(got.Digest)), [65]byte(sig))
	must(t, err)
	if who != r.id().Wallet.Address() {
		t.Fatal("another digest")
	}
	// the wallet is never the signing key
	if _, err := r.run("bind-typed-data", "-evm-wallet", r.id().Signer.Address().Hex(), "-cs-return", r.csReturn()); err == nil {
		t.Fatal("the signer as wallet")
	}
}

func TestSetupRefusesWhileRelayerRuns(t *testing.T) {
	t.Parallel()
	w := sim.NewWorld(sim.Options{Relayers: 3, Founders: 3, NoGenesis: true})
	r := newRig(t, w, 0)
	st, err := store.Open(r.cfg.Store.Path, store.Identity{ChainID: w.ChainID(), Registry: w.Bridge(),
		NodeWallet: r.id().NodeWallet})
	must(t, err)
	defer st.Close()
	before := r.balance()
	cmds := map[string][]string{
		"bond":               r.bondArgs(2),
		"apply":              {"-signature-url", "https://r0.example/sig", "-node-api", "r0.example:9090", "-wallet-sig", r.walletSig(0)},
		"lock-bond":          {"-genesis-hash", "0x" + strings.Repeat("11", 32)},
		"bind-typed-data":    {"-evm-wallet", r.id().Wallet.Address().Hex(), "-cs-return", r.csReturn()},
		"genesis-sign":       genesisArgs(w),
		"submitter-calldata": {"-vault", w.VaultAddress().Hex()},
		"keygen":             {"-out", filepath.Join(r.cfg.Keys.Dir, "new.key")},
	}
	for name, args := range cmds {
		if _, err := r.run(name, args...); err == nil || !strings.Contains(err.Error(), "relayer running: use relayer ctl") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(r.cfg.Keys.Dir, "new.key")); err == nil {
		t.Error("a key was written")
	}
	if r.balance() != before {
		t.Error("something was sent")
	}
}

func TestKeygenPrintsOnlyAddress(t *testing.T) {
	t.Parallel()
	w := sim.NewWorld(sim.Options{Relayers: 3, Founders: 3, NoGenesis: true})
	r := newRig(t, w, 0)
	path := filepath.Join(r.cfg.Keys.Dir, "new.key")
	r.out.Reset()
	must(t, r.op.run(ctx, []string{"keygen", "-out", path}))
	out := r.out.String()
	if !regexp.MustCompile(`^0x[0-9a-fA-F]{40}\n$`).MatchString(out) {
		t.Fatalf("%q", out)
	}
	info, err := os.Stat(path)
	must(t, err)
	if info.Mode().Perm() != fs.FileMode(0o600) {
		t.Fatal(info.Mode())
	}
	k, err := keys.LoadECKey(path)
	must(t, err)
	if k.Address().Hex()+"\n" != out {
		t.Fatal("another address")
	}
	text, err := os.ReadFile(path)
	must(t, err)
	r.out.Reset()
	err = r.op.run(ctx, []string{"keygen", "-out", path})
	if err == nil || r.out.Len() != 0 {
		t.Fatal("overwritten", r.out.String())
	}
	if strings.Contains(err.Error(), strings.TrimSpace(string(text))) {
		t.Fatal("the key in the error")
	}
	after, err := os.ReadFile(path)
	must(t, err)
	if !bytes.Equal(after, text) {
		t.Fatal("overwritten")
	}
}

func genesisArgs(w *sim.World) []string {
	var args []string
	for name, t := range map[string]cert.Target{"token": cert.TargetToken, "mint": cert.TargetMint,
		"custody": cert.TargetCustody, "bonds": cert.TargetBonds, "exchange": cert.TargetExchange,
		"attest": cert.TargetAttest, "tally": cert.TargetTally, "rewards": cert.TargetRewards, "gov": cert.TargetGov} {
		a := w.Address(t)
		args = append(args, "-"+name, base58.Encode(a[:]))
	}
	return append(args, "-vault", w.VaultAddress().Hex(), "-conservative-price", "0.1")
}

// thisHour is the t0 the founders of w agree on.
func thisHour(w *sim.World) string { return strconv.FormatInt(w.NowMs()/3_600_000*3_600_000, 10) }

// activated is a world where the identities ids applied and activateBootstrap recorded them as set 0.
func activated(t *testing.T, relayers int, ids []int) *sim.World {
	t.Helper()
	w := sim.NewWorld(sim.Options{Relayers: relayers, Founders: relayers, NoGenesis: true})
	chain := new(big.Int).SetUint64(w.ChainID())
	for _, i := range ids {
		id, reg := w.Identities[i], w.Registry(i)
		d := eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address(),
			EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, ChainID: chain, CreditsContract: w.Bridge()})
		ws, err := id.Wallet.SignDigest(d)
		must(t, err)
		ss, err := id.Signer.SignDigest(d)
		must(t, err)
		_, err = reg.ApplyRelayer(ctx, contracts.Application{EvmWallet: id.Wallet.Address(), EvmSigner: id.Signer.Address(),
			CsReturn: id.CsReturn, SignatureURL: "https://r.example/sig", NodeAPI: "r.example:9090", Version: "0.1.0",
			WalletSig: ws, SignerSig: ss})
		must(t, err)
	}
	var entries []cert.BootEntry
	for k := range ids {
		entries = append(entries, cert.BootEntry{RelayerID: uint64(k), D: cert.True, T: cert.True, F: cert.True, B: cert.True})
	}
	f, err := cert.NewBootstrapConditions(uint64(w.NowMs()/86_400_000), entries)
	must(t, err)
	for _, i := range ids {
		_, err = w.Registry(i).Relay(ctx, w.Sign(f, i))
		must(t, err)
	}
	must(t, w.Registry(ids[0]).ActivateBootstrap(ctx))
	return w
}

func TestGenesisSetMustEqualVault(t *testing.T) {
	t.Parallel()
	// the vault holds four signers, Registry's set 0 three
	w := activated(t, 4, []int{0, 1, 2})
	r := newRig(t, w, 0)
	_, err := r.run("genesis-sign", append(genesisArgs(w), "-yes", "-t0", thisHour(w))...)
	if err == nil || !strings.Contains(err.Error(), "vault") {
		t.Fatal(err)
	}
	pub, err := publish.New(r.cfg.Publish.Dir, w.ChainID(), w.Bridge())
	must(t, err)
	if _, ok, err := pub.GetCert(cert.Genesis, "0"); ok || err != nil {
		t.Fatal("published", ok, err)
	}
}

func TestGenesisSignShowsAllAndAsks(t *testing.T) {
	t.Parallel()
	w := activated(t, 3, []int{0, 1, 2})
	r := newRig(t, w, 0)
	t0 := strconv.FormatInt(w.NowMs()/3_600_000*3_600_000, 10)
	published := func() (publish.CertFile, bool) {
		pub, err := publish.New(r.cfg.Publish.Dir, w.ChainID(), w.Bridge())
		must(t, err)
		f, ok, err := pub.GetCert(cert.Genesis, "0")
		must(t, err)
		return f, ok
	}
	// no confirmation
	r.op.in = strings.NewReader("no\n")
	out, err := r.run("genesis-sign", genesisArgs(w)...)
	if err == nil || !strings.Contains(err.Error(), "not confirmed") {
		t.Fatal(err)
	}
	if _, ok := published(); ok {
		t.Fatal("published without confirmation")
	}
	want := []string{w.VaultAddress().Hex(), "20000", "4000", "0.1", t0, "0.1.0"}
	for target := cert.TargetToken; target <= cert.TargetRewards; target++ {
		a := w.Address(target)
		want = append(want, base58.Encode(a[:]))
	}
	for _, id := range w.Identities[:3] {
		want = append(want, strings.ToLower(id.Signer.Address().Hex()), base58.Encode(id.NodeWallet[:]),
			strings.ToLower(id.Wallet.Address().Hex()))
	}
	for _, s := range want {
		if !strings.Contains(strings.ToLower(out), strings.ToLower(s)) {
			t.Errorf("not shown: %q\n%s", s, out)
		}
	}
	// a node behind the clock: t0 would be another hour's
	r.op.now = func() time.Time { return w.Clock.Now().Add(5 * time.Minute) }
	if _, err = r.run("genesis-sign", append(genesisArgs(w), "-yes", "-t0", thisHour(w))...); err == nil || !strings.Contains(err.Error(), "sync") {
		t.Fatal(err)
	}
	r.op.now = w.Clock.Now
	// a flag that differs from the configuration
	bridge := w.Bridge()
	r.cfg.Contracts.Gov = base58.Encode(bridge[:])
	if _, err = r.run("genesis-sign", append(genesisArgs(w), "-yes", "-t0", thisHour(w))...); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatal(err)
	}
	r.cfg.Contracts.Gov = ""
	if _, ok := published(); ok {
		t.Fatal("published after a refusal")
	}
	r.op.in = strings.NewReader("sign\n")
	_, err = r.run("genesis-sign", genesisArgs(w)...)
	must(t, err)
	f, ok := published()
	sim := w.GenesisFact()
	hash := sim.StructHash(w.Bridge())
	if !ok || f.StructHash != hexutil.Encode(hash[:]) {
		t.Fatalf("%v %+v", ok, f)
	}
	// later the same day: the signed genesis is kept, with its t0
	w.Advance(3 * time.Hour)
	_, err = r.run("genesis-sign", append(genesisArgs(w), "-yes", "-t0", t0)...)
	must(t, err)
	if again, _ := published(); again != f {
		t.Fatal("another genesis")
	}
	// another price is another genesis
	args := genesisArgs(w)
	args[len(args)-1] = "0.2"
	if _, err = r.run("genesis-sign", append(args, "-yes", "-t0", t0)...); err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatal(err)
	}
	// the second founder signs the first one's t0
	r1 := newRig(t, w, 1)
	out, err = r1.run("genesis-sign", append(genesisArgs(w), "-yes", "-t0", t0)...)
	must(t, err)
	if !strings.Contains(out, f.StructHash) {
		t.Fatal(out)
	}
}

// The signing key alone is not the founder: the node wallet of set 0 must be this relayer's too.
func TestGenesisSignNeedsOwnNodeWallet(t *testing.T) {
	t.Parallel()
	w := activated(t, 3, []int{0, 1, 2})
	r := newRig(t, w, 0)
	keyFile(t, r.cfg.Credits.NodeKeyFile, base58.Encode(ed25519.NewKeyFromSeed(secret("node", 9))))
	_, err := r.run("genesis-sign", append(genesisArgs(w), "-yes", "-t0", thisHour(w))...)
	if err == nil || !strings.Contains(err.Error(), "set 0") {
		t.Fatal(err)
	}
}

func TestLockBondChecksGenesisHash(t *testing.T) {
	t.Parallel()
	w := sim.NewWorld(sim.Options{Relayers: 3, Founders: 3})
	r := newRig(t, w, 0)
	hash := w.GenesisFact().StructHash(w.Bridge())
	want := hexutil.Encode(hash[:])
	if _, err := r.run("lock-bond", "-genesis-hash", "0x"+strings.Repeat("11", 32)); err == nil ||
		!strings.Contains(err.Error(), "genesis") {
		t.Fatal(err)
	}
	// already locked: nothing is sent
	before := r.balance()
	_, err := r.run("lock-bond", "-genesis-hash", want)
	must(t, err)
	if r.balance() != before {
		t.Fatal("sent")
	}
	// before the genesis
	w = sim.NewWorld(sim.Options{Relayers: 3, Founders: 3, NoGenesis: true})
	r = newRig(t, w, 0)
	if _, err := r.run("lock-bond", "-genesis-hash", want); err == nil || !strings.Contains(err.Error(), "genesis") {
		t.Fatal(err)
	}
	if b, _ := r.bond(); b.Locked {
		t.Fatal("locked")
	}
}

// linkedByAStranger is Bonds holding a genesis while Registry holds none, or another.
type linkedByAStranger struct {
	contracts.Bonds
	contracts.BondDeposits
}

func (linkedByAStranger) Genesis(context.Context) ([32]byte, bool, error) {
	return [32]byte{1}, true, nil
}

// No CS goes into a Bonds that a stranger linked: neither the bond's payment nor its Bind.
func TestBondRefusesStrangersGenesis(t *testing.T) {
	t.Parallel()
	_, r := unbonded(t)
	r.bonds = func(b contracts.Bonds) contracts.Bonds { return linkedByAStranger{b, b.(contracts.BondDeposits)} }
	before := r.balance()
	if _, err := r.run("bond", r.bondArgs(2)...); err == nil || !strings.Contains(err.Error(), "genesis") {
		t.Fatal(err)
	}
	if _, ok := r.bond(); ok || r.balance() != before {
		t.Fatal("paid or bound")
	}
}

func TestSubmitterCalldata(t *testing.T) {
	t.Parallel()
	w := sim.NewWorld(sim.Options{Relayers: 3, Founders: 3})
	r := newRig(t, w, 0)
	r.cfg.Polygon.Vault = w.VaultAddress().Hex()
	out, err := r.run("submitter-calldata")
	must(t, err)
	var got struct{ To, Data string }
	must(t, json.Unmarshal([]byte(out), &got))
	if common.HexToAddress(got.To) != w.VaultAddress() ||
		got.Data != hexutil.Encode(evm.SetSubmitterCalldata(r.id().Submitter.Address())) {
		t.Fatal(out)
	}
}

// Review F4-7: two founders who run genesis-sign -yes on the two sides of an hour, neither with -t0, would sign two
// geneses that differ in t0 alone.
func TestGenesisSignYesNeedsT0(t *testing.T) {
	t.Parallel()
	w := activated(t, 3, []int{0, 1, 2})
	r := newRig(t, w, 0)
	r.signsNothing(t, append(genesisArgs(w), "-yes"), "-yes needs -t0", "agree on one t0")
}
