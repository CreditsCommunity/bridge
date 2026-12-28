package main

import (
	"bytes"
	"encoding/hex"
	"io"
	"io/fs"
	"math/big"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// typist answers one question of setup for each read; when it has no more, the input has ended.
type typist struct{ answers []func() string }

func (y *typist) Read(p []byte) (int, error) {
	if len(y.answers) == 0 {
		return 0, io.EOF
	}
	a := y.answers[0]()
	y.answers = y.answers[1:]
	return copy(p, a+"\n"), nil
}

func says(s string) func() string { return func() string { return s } }

// setupRig is an operator before the first setup: a node key, no relayer keys, no bond, CS for the bond and fees.
func setupRig(t *testing.T) (*sim.World, *rig) {
	t.Helper()
	w, r := unbonded(t)
	must(t, os.Remove(r.cfg.Polygon.SignerKeyFile))
	must(t, os.Remove(r.cfg.Polygon.SubmitterKeyFile))
	r.cfg.Polygon.SignerKeyFile = filepath.Join(r.cfg.Keys.Dir, "RelayerSignerPrivate.txt")
	r.cfg.Polygon.SubmitterKeyFile = filepath.Join(r.cfg.Keys.Dir, "RelayerGasPrivate.txt")
	r.cfg.Polygon.PolygonWallet = r.id().Wallet.Address().Hex()
	r.cfg.Polygon.MinSubmitterPOL = "2"
	r.cfg.Publish.PublicURL = "https://r0.example/sig"
	r.op.loadSetup = func(string) (config.Config, error) { return r.cfg, nil }
	r.op.terminal = func() bool { return true }
	return w, r
}

func (r *rig) setup(answers ...func() string) (string, error) {
	r.t.Helper()
	r.op.in = &typist{answers}
	out, err := r.run("setup")
	r.noSecrets(out, err)
	return out, err
}

// noSecrets fails when a private key is in the output, the error, or any file but the private key files.
func (r *rig) noSecrets(out string, err error) {
	r.t.Helper()
	texts := map[string]string{"output": out}
	if err != nil {
		texts["error"] = err.Error()
	}
	var secrets []string
	private := []string{r.cfg.Credits.NodeKeyFile, r.cfg.Polygon.SignerKeyFile, r.cfg.Polygon.SubmitterKeyFile}
	for _, p := range private {
		if b, err := os.ReadFile(p); err == nil && len(b) > 20 {
			secrets = append(secrets, strings.TrimSpace(string(b)))
		}
	}
	must(r.t, filepath.WalkDir(filepath.Dir(r.cfg.Keys.Dir), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || p == private[0] || p == private[1] || p == private[2] {
			return err
		}
		b, err := os.ReadFile(p)
		texts[p] = string(b)
		return err
	}))
	for what, text := range texts {
		for _, s := range secrets {
			if strings.Contains(strings.ToLower(text), strings.ToLower(s[:16])) {
				r.t.Errorf("a private key is in %s", what)
			}
		}
	}
}

func (r *rig) address(path string) common.Address {
	r.t.Helper()
	k, err := keys.LoadECKey(path)
	must(r.t, err)
	return k.Address()
}

func (r *rig) read(path string) string {
	r.t.Helper()
	b, err := os.ReadFile(path)
	must(r.t, err)
	return string(b)
}

func (r *rig) publicFile(name string) string { return filepath.Join(r.cfg.Keys.Dir, name) }

// signsBind is the operator pasting the Polygon wallet's signature of the Bind that setup wrote out.
func (r *rig) signsBind(nonce uint64) func() string {
	return func() string {
		signer := r.address(r.cfg.Polygon.SignerKeyFile)
		chain := new(big.Int).SetUint64(r.w.ChainID())
		id := r.id()
		m := eip712.Bind{NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address(), EvmSigner: signer,
			CsReturn: id.CsReturn, ChainID: chain, CreditsContract: r.w.Bridge(), Nonce: nonce}
		if nonce == 0 {
			want, err := eip712.TypedDataJSON(eip712.BindDomain(chain), m)
			must(r.t, err)
			got := r.read(filepath.Join(filepath.Dir(r.cfg.Store.Path), "bind-typed-data.json"))
			if strings.TrimSpace(got) != string(want) {
				r.t.Errorf("typed data written:\n%s\nwant\n%s", got, want)
			}
		}
		sig, err := id.Wallet.SignDigest(eip712.Digest(eip712.BindDomain(chain), m))
		must(r.t, err)
		return hexutil.Encode(sig[:])
	}
}

func (r *rig) walk() []func() string {
	return []func() string{says(r.csReturn()), r.signsBind(0), says("r0.example:9090"),
		says("send"), says("send"), says("send")}
}

func (r *rig) applied() bool {
	r.t.Helper()
	list, err := r.w.Registry(r.i).Relayers(ctx)
	must(r.t, err)
	for _, x := range list {
		if x.NodeWallet == r.id().NodeWallet && x.Status == contracts.RelayerApplied {
			return true
		}
	}
	return false
}

func contains(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(text, s) {
			t.Errorf("without %q:\n%s", s, text)
		}
	}
}

func TestSetupNeedsATerminal(t *testing.T) {
	t.Parallel()
	_, r := setupRig(t)
	r.op.terminal = func() bool { return false }
	_, err := r.setup()
	if err == nil {
		t.Fatal("no error")
	}
	contains(t, err.Error(), "terminal", "keygen", "bind-typed-data", "bond", "apply")
	if _, err := os.Stat(r.cfg.Polygon.SignerKeyFile); err == nil {
		t.Fatal("a key was made")
	}
}

// Without the node key setup prints the copy that needs no root by path: read as the node's user, written as the
// relayer's. The printed line is run, with sudo stubbed, on folder names that need quoting.
func TestSetupWithoutNodeKey(t *testing.T) {
	t.Parallel()
	_, r := setupRig(t)
	text := r.read(r.cfg.Credits.NodeKeyFile)
	must(t, os.Remove(r.cfg.Credits.NodeKeyFile))
	data := filepath.Join(t.TempDir(), "it's a node; $HOME")
	must(t, os.Mkdir(data, 0o700))
	keyFile(t, filepath.Join(data, "NodePrivate.txt"), text)
	r.cfg.Keys.NodeDataDir, r.cfg.Keys.NodeUser = data, "node user"
	keysDir := r.cfg.Keys.Dir + " of 'the' relayer"
	must(t, os.Rename(r.cfg.Keys.Dir, keysDir))
	r.cfg.Keys.Dir = keysDir
	for _, p := range []*string{&r.cfg.Credits.NodeKeyFile, &r.cfg.Polygon.SignerKeyFile,
		&r.cfg.Polygon.SubmitterKeyFile} {
		*p = filepath.Join(keysDir, filepath.Base(*p))
	}
	out, err := r.setup()
	if err == nil {
		t.Fatal("no error")
	}
	contains(t, out, "sudo -u 'node user' cat -- ", "| "+asSelf(t)+"sh -c 'umask 077; set -C; cat > ")
	for _, never := range []string{"install -o", "install-relayer.sh"} {
		if strings.Contains(out, never) {
			t.Error("printed", never)
		}
	}
	if _, err := os.Stat(r.cfg.Credits.NodeKeyFile); err == nil {
		t.Fatal("setup copied it")
	}
	line := regexp.MustCompile(`(?m)^  (sudo -u .*)$`).FindStringSubmatch(out)
	if line == nil {
		t.Fatal(out)
	}
	stub := "sudo() { shift 2; \"$@\"; }\n"
	if o, err := exec.Command("bash", "-c", stub+line[1]).CombinedOutput(); err != nil {
		t.Fatal(err, string(o))
	}
	if r.read(r.cfg.Credits.NodeKeyFile) != text {
		t.Fatal("not the key")
	}
	info, err := os.Stat(r.cfg.Credits.NodeKeyFile)
	must(t, err)
	if info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode())
	}
	// the line never replaces a file
	if _, err := exec.Command("bash", "-c", stub+line[1]).CombinedOutput(); err == nil {
		t.Fatal("overwritten")
	}
	// a copy that is no key (a failed read leaves an empty file): say to remove it, and repeat
	for _, bad := range []string{"", "not a key\n"} {
		must(t, os.WriteFile(r.cfg.Credits.NodeKeyFile, []byte(bad), 0o600))
		out, err = r.setup()
		if err == nil {
			t.Fatal("taken")
		}
		contains(t, out, asSelf(t)+"rm "+quote(r.cfg.Credits.NodeKeyFile), line[1])
	}
}

func TestSetupWithoutContracts(t *testing.T) {
	t.Parallel()
	_, r := setupRig(t)
	r.cfg.Contracts = config.ContractsCfg{}
	r.cfg.Polygon.PolygonWallet = ""
	out, err := r.setup()
	must(t, err)
	signer, gas := r.address(r.cfg.Polygon.SignerKeyFile), r.address(r.cfg.Polygon.SubmitterKeyFile)
	if signer == gas {
		t.Fatal("one key")
	}
	for name, a := range map[string]common.Address{"RelayerSignerPublic.txt": signer, "RelayerGasPublic.txt": gas} {
		if got := r.read(r.publicFile(name)); got != a.Hex()+"\n" {
			t.Errorf("%s: %q", name, got)
		}
	}
	node := r.id().NodeWallet
	contains(t, out, signer.Hex(), gas.Hex(), base58.Encode(node[:]), "100000", "POL", "signed release",
		r.cfg.Polygon.SignerKeyFile, r.cfg.Polygon.SubmitterKeyFile)
	if _, err := os.Stat(r.cfg.Store.Path); err == nil {
		t.Error("a store without contracts")
	}
	// again: nothing is replaced
	before := r.read(r.cfg.Polygon.SignerKeyFile) + r.read(r.cfg.Polygon.SubmitterKeyFile)
	_, err = r.setup()
	must(t, err)
	if r.read(r.cfg.Polygon.SignerKeyFile)+r.read(r.cfg.Polygon.SubmitterKeyFile) != before {
		t.Fatal("replaced")
	}
}

func TestSetupInterruptedAndRunAgain(t *testing.T) {
	t.Parallel()
	_, r := setupRig(t)
	start := r.balance()
	// stopped at the CS return wallet, after the keys
	out, err := r.setup()
	if err == nil {
		t.Fatal("finished without an answer")
	}
	keysText := r.read(r.cfg.Polygon.SignerKeyFile) + r.read(r.cfg.Polygon.SubmitterKeyFile)
	contains(t, out, "Missing", "relayer setup -config relayer.toml")
	// stopped at the signature
	out, err = r.setup(says(r.csReturn()))
	if err == nil {
		t.Fatal("finished without a signature")
	}
	contains(t, out, "sign.html", "official claim site", "signed release")
	// signed; the payment refused
	out, err = r.setup(r.signsBind(0), says("r0.example:9090"), says("yes"))
	if err == nil || !strings.Contains(err.Error(), "not confirmed") {
		t.Fatal(err)
	}
	bonds := r.w.Address(cert.TargetBonds)
	contains(t, out, "100000", base58.Encode(bonds[:]), "31337", "127.0.0.1:9090")
	if r.balance() != start {
		t.Fatal("paid without a confirmation")
	}
	// paid; bindBond refused: nothing more is asked but the confirmations
	_, err = r.setup(says("send"), says(""))
	if err == nil {
		t.Fatal("finished")
	}
	if _, ok := r.bond(); ok || r.balance() == start {
		t.Fatal("expected a payment and no bond yet")
	}
	paid := r.balance()
	// bound; applyRelayer refused
	_, err = r.setup(says("send"))
	if err == nil {
		t.Fatal("finished")
	}
	if _, ok := r.bond(); !ok || r.applied() {
		t.Fatal("expected a bond and no application")
	}
	if paid-r.balance() > 1_000_000 {
		t.Fatal("paid the bond twice")
	}
	out, err = r.setup(says("send"))
	must(t, err)
	if !r.applied() {
		t.Fatal("not applied")
	}
	contains(t, out, "Done", "relayer ctl status", "relayer-tui", "console")
	// once more: nothing is asked and nothing is sent
	before := r.balance()
	out, err = r.setup()
	must(t, err)
	contains(t, out, "applied")
	if r.balance() != before {
		t.Fatal("sent again")
	}
	if r.read(r.cfg.Polygon.SignerKeyFile)+r.read(r.cfg.Polygon.SubmitterKeyFile) != keysText {
		t.Fatal("a key was replaced")
	}
}

func TestSetupInOneRun(t *testing.T) {
	t.Parallel()
	_, r := setupRig(t)
	_, err := r.setup(r.walk()...)
	must(t, err)
	if !r.applied() {
		t.Fatal("not applied")
	}
}

func TestSetupPublicFiles(t *testing.T) {
	t.Parallel()
	_, r := setupRig(t)
	r.cfg.Contracts = config.ContractsCfg{}
	_, err := r.setup()
	must(t, err)
	public := r.publicFile("RelayerSignerPublic.txt")
	want := r.read(public)
	// missing: repaired
	must(t, os.Remove(public))
	_, err = r.setup()
	must(t, err)
	if r.read(public) != want {
		t.Fatal("not repaired")
	}
	// wrong mode
	must(t, os.Chmod(public, 0o644))
	_, err = r.setup()
	if err == nil {
		t.Fatal("mode 0644 taken")
	}
	contains(t, err.Error(), asSelf(t)+"chmod 600 "+public)
	must(t, os.Chmod(public, 0o600))
	// not the key's address: stop, and leave it
	other := r.read(r.publicFile("RelayerGasPublic.txt"))
	must(t, os.WriteFile(public, []byte(other), 0o600))
	_, err = r.setup()
	if err == nil {
		t.Fatal("a mismatch taken")
	}
	contains(t, err.Error(), public, "does not match")
	if r.read(public) != other {
		t.Fatal("replaced")
	}
	// the private key is gone and the public file stays: no new key
	must(t, os.WriteFile(public, []byte(want), 0o600))
	must(t, os.Remove(r.cfg.Polygon.SignerKeyFile))
	_, err = r.setup()
	if err == nil {
		t.Fatal("a new key for a public file of another")
	}
	contains(t, err.Error(), "backup")
	if _, err := os.Stat(r.cfg.Polygon.SignerKeyFile); err == nil {
		t.Fatal("made")
	}
}

func TestSetupSaysHowToFixIsolation(t *testing.T) {
	t.Parallel()
	_, r := setupRig(t)
	r.cfg.Contracts = config.ContractsCfg{}
	_, err := r.setup()
	must(t, err)
	for _, x := range []struct {
		path string
		mode os.FileMode
		back os.FileMode
		want string
	}{
		{r.cfg.Polygon.SignerKeyFile, 0o640, 0o600, asSelf(t) + "chmod 600 " + r.cfg.Polygon.SignerKeyFile},
		{r.cfg.Polygon.SubmitterKeyFile, 0o604, 0o600, asSelf(t) + "chmod 600 " + r.cfg.Polygon.SubmitterKeyFile},
		{r.cfg.Credits.NodeKeyFile, 0o660, 0o600, asSelf(t) + "chmod 600 " + r.cfg.Credits.NodeKeyFile},
		{r.cfg.Keys.Dir, 0o755, 0o700, asSelf(t) + "chmod 700 " + r.cfg.Keys.Dir},
	} {
		must(t, os.Chmod(x.path, x.mode))
		_, err := r.setup()
		if err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s %o: %v", x.path, x.mode, err)
		}
		// root never acts by path inside a folder of the relayer's user
		if err != nil && strings.Contains(err.Error(), "as root") {
			t.Error(err)
		}
		must(t, os.Chmod(x.path, x.back))
	}
}

func TestSetupTooLittleCS(t *testing.T) {
	t.Parallel()
	_, r := setupRig(t)
	r.w.SetBalance(r.id().NodeWallet, 5_000_000)
	out, err := r.setup(says(r.csReturn()), r.signsBind(0), says("r0.example:9090"), says("send"))
	if err == nil || !strings.Contains(err.Error(), "balance") {
		t.Fatal(err)
	}
	contains(t, out, "99995", "Missing")
	if r.balance() != 5_000_000 {
		t.Fatal("sent")
	}
}

func TestSetupWrongWalletSignature(t *testing.T) {
	t.Parallel()
	_, r := setupRig(t)
	start := r.balance()
	// a wallet key pasted instead of a signature is not printed back
	pasted := hex.EncodeToString(secret("wallet", 0))
	out, err := r.setup(says(r.csReturn()), r.signsBind(3), says(pasted), says("0x1234"), says(""),
		says("send"))
	if err == nil {
		t.Fatal("no error")
	}
	contains(t, out, "not the signature of "+r.id().Wallet.Address().Hex())
	if strings.Contains(out+err.Error(), pasted[:16]) {
		t.Error("the pasted text is printed")
	}
	if r.balance() != start {
		t.Fatal("sent")
	}
	// and the right one is taken after a wrong one
	_, err = r.setup(r.signsBind(3), r.signsBind(0), says("r0.example:9090"), says("send"), says("send"), says("send"))
	must(t, err)
	if !r.applied() {
		t.Fatal("not applied")
	}
}

func TestSetupRefusesNodeWalletAsReturn(t *testing.T) {
	t.Parallel()
	_, r := setupRig(t)
	node := r.id().NodeWallet
	out, err := r.setup(says(base58.Encode(node[:])))
	if err == nil {
		t.Fatal("no error")
	}
	contains(t, out, "not this node's wallet")
}

func TestSetupUnknownPaymentIsNotResent(t *testing.T) {
	t.Parallel()
	_, r := setupRig(t)
	n := 0
	r.bonds = func(b contracts.Bonds) contracts.Bonds { return lostPay{b, b.(contracts.BondDeposits), &n} }
	_, err := r.setup(says(r.csReturn()), r.signsBind(0), says("r0.example:9090"), says("send"))
	if err == nil {
		t.Fatal("no error")
	}
	out, err := r.setup(says("send"), says("send"), says("send"))
	if err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatal(err)
	}
	contains(t, out, "-previous-payment-failed", "history")
	if n != 1 {
		t.Fatalf("%d payments", n)
	}
}

func TestSetupRefusesWhileTheRelayerRuns(t *testing.T) {
	t.Parallel()
	w, r := setupRig(t)
	st, err := store.Open(r.cfg.Store.Path, store.Identity{ChainID: w.ChainID(), Registry: w.Bridge(),
		NodeWallet: r.id().NodeWallet})
	must(t, err)
	defer st.Close()
	if _, err := r.setup(); err == nil || !strings.Contains(err.Error(), "relayer running") {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.cfg.Polygon.SignerKeyFile); err == nil {
		t.Fatal("a key was made")
	}
}

func TestKeysCommand(t *testing.T) {
	t.Parallel()
	w := sim.NewWorld(sim.Options{Relayers: 3, Founders: 3, NoGenesis: true})
	r := newRig(t, w, 0)
	r.op.loadSetup = func(string) (config.Config, error) { return r.cfg, nil }
	// it works while the relayer runs
	st, err := store.Open(r.cfg.Store.Path, store.Identity{ChainID: w.ChainID(), Registry: w.Bridge(),
		NodeWallet: r.id().NodeWallet})
	must(t, err)
	defer st.Close()
	out, err := r.run("keys")
	must(t, err)
	r.noSecrets(out, err)
	node := r.id().NodeWallet
	want := "node wallet  " + base58.Encode(node[:]) + "\n" +
		"signer       " + r.address(r.cfg.Polygon.SignerKeyFile).Hex() + "\n" +
		"gas          " + r.address(r.cfg.Polygon.SubmitterKeyFile).Hex() + "\n"
	if out != want {
		t.Fatalf("%q want %q", out, want)
	}
	must(t, os.Chmod(r.cfg.Polygon.SignerKeyFile, 0o644))
	if _, err := r.run("keys"); err == nil {
		t.Fatal("an open key file taken")
	}
	// the rules of the start, not only of each file
	must(t, os.Chmod(r.cfg.Polygon.SignerKeyFile, 0o600))
	must(t, os.Chmod(r.cfg.Keys.Dir, 0o755))
	if _, err := r.run("keys"); err == nil {
		t.Fatal("an open key directory taken")
	}
}

// The example configuration serves setup before the signed release: no contracts, no wallet.
func TestLoadSetupConfig(t *testing.T) {
	t.Parallel()
	c, err := loadSetupConfig("../../config.example.toml")
	must(t, err)
	if c.Contracts.Registry != "" || c.Contracts.Bonds != "" || c.Polygon.PolygonWallet != "" {
		t.Fatalf("filled in: %+v", c.Contracts)
	}
	const dir = "/var/lib/credits-relayer/keys/"
	for got, want := range map[string]string{c.Keys.Dir: "/var/lib/credits-relayer/keys",
		c.Credits.NodeKeyFile:      dir + "node.key",
		c.Polygon.SignerKeyFile:    dir + "RelayerSignerPrivate.txt",
		c.Polygon.SubmitterKeyFile: dir + "RelayerGasPrivate.txt"} {
		if got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
	// the rest is still checked
	text, err := os.ReadFile("../../config.example.toml")
	must(t, err)
	for _, broken := range []string{
		string(bytes.Replace(text, []byte("confirmations = 10"), []byte("confirmations = 1"), 1)),
		string(bytes.Replace(text, []byte(`registry = ""`), []byte(`registry = "11111111111111111111111111111112"`), 1)),
	} {
		p := keyFile(t, filepath.Join(t.TempDir(), "c.toml"), broken)
		if _, err := loadSetupConfig(p); err == nil {
			t.Error("a broken configuration taken")
		}
	}
}

// The systemd unit keeps the key directory read-only, so the relayer cannot make the secret of `relayer ctl` there:
// setup does, once.
func TestSetupMakesTheSecretOfCtl(t *testing.T) {
	t.Parallel()
	_, r := setupRig(t)
	r.cfg.Contracts = config.ContractsCfg{}
	_, err := r.setup()
	must(t, err)
	path := r.publicFile(control.SecretFile)
	secret := r.read(path)
	info, err := os.Stat(path)
	must(t, err)
	if info.Mode().Perm() != 0o600 || len(strings.TrimSpace(secret)) < 64 {
		t.Fatal(info.Mode())
	}
	out, err := r.setup()
	must(t, err)
	if r.read(path) != secret || strings.Contains(out, strings.TrimSpace(secret)[:16]) {
		t.Fatal("replaced or printed")
	}
}

// asSelf is the start of a command run as the user setup runs as.
func asSelf(t *testing.T) string {
	u, err := user.Current()
	must(t, err)
	return "sudo -u " + u.Username + " "
}

func TestSetupRemedyForAWrongOwner(t *testing.T) {
	t.Parallel()
	w := &walk{me: "credits-relayer"}
	got := w.ownerRemedy("/var/lib/credits-relayer/keys/node.key")
	contains(t, got, "sudo -u credits-relayer rm /var/lib/credits-relayer/keys/node.key", "restore")
	if strings.Contains(got, "chown") || strings.Contains(got, "as root") {
		t.Error(got)
	}
}

// A node under a home directory of mode 0750: setup names the folder that blocks and the command that lets the
// relayer's user alone pass, run as the folder's owner. Through a link, or with a control character, no command.
func TestSetupNamesTheFolderThatBlocks(t *testing.T) {
	t.Parallel()
	_, r := setupRig(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	home := filepath.Join(root, "a home; $x")
	must(t, os.MkdirAll(filepath.Join(home, "credits", "node"), 0o700))
	link := filepath.Join(root, "link")
	must(t, os.Symlink("a home; $x/credits", link))
	must(t, os.Chmod(home, 0o600)) // no search permission, as a 0750 home gives another user
	t.Cleanup(func() { os.Chmod(home, 0o700) })
	u, err := user.Current()
	must(t, err)
	r.cfg.Keys.NodeDataDir = filepath.Join(home, "credits", "node")
	_, err = r.setup()
	if err == nil {
		t.Fatal("no error")
	}
	contains(t, err.Error(), "sudo -u "+u.Username+" setfacl -m u:"+u.Username+":x -- "+quote(home)+"\n",
		"install the acl package", "not list or read", "readable by all")
	if strings.Contains(err.Error(), "chmod") {
		t.Error(err)
	}
	for data, want := range map[string]string{
		filepath.Join(link, "node"):                         "goes through a link",
		filepath.Join(home, "credits\n  sudo rm x", "node"): "control character",
	} {
		r.cfg.Keys.NodeDataDir = data
		_, err = r.setup()
		if err == nil {
			t.Fatal("no error")
		}
		contains(t, err.Error(), want, "keys.node_data_dir", "real folder")
		for _, no := range []string{"setfacl", "chmod", "\n  sudo"} {
			if strings.Contains(err.Error(), no) {
				t.Error(data, err)
			}
		}
	}
	// a folder that is not there is not a matter of permissions
	r.cfg.Keys.NodeDataDir = filepath.Join(t.TempDir(), "none")
	_, err = r.setup()
	if err == nil || strings.Contains(err.Error(), "setfacl") || !strings.Contains(err.Error(), "node_data_dir") {
		t.Fatal(err)
	}
}

// Whose command it is follows the folder's owner; root changes a folder only when nobody else could have put
// something else in its place.
func TestAccessCommand(t *testing.T) {
	t.Parallel()
	type folder struct {
		uid  int
		mode fs.FileMode
	}
	tree := func(m map[string]folder) func(string) (int, fs.FileMode, error) {
		return func(p string) (int, fs.FileMode, error) {
			f, ok := m[p]
			if !ok {
				return 0, 0, fs.ErrNotExist
			}
			return f.uid, f.mode, nil
		}
	}
	name := func(uid int) string { return map[int]string{1000: "the owner"}[uid] }
	ok := map[string]folder{"/": {0, 0o755}, "/srv": {0, 0o755}, "/srv/n o": {0, 0o750}}
	got := accessRemedy("credits-relayer", "/srv/n o", tree(ok), name)
	contains(t, got, "  sudo setfacl -m u:credits-relayer:x -- '/srv/n o'\n")
	got = accessRemedy("credits-relayer", "/home/a", tree(map[string]folder{"/home/a": {1000, 0o750}}), name)
	contains(t, got, "  sudo -u 'the owner' setfacl -m u:credits-relayer:x -- /home/a\n")
	got = accessRemedy("credits-relayer", "/home/b", tree(map[string]folder{"/home/b": {1001, 0o750}}), name)
	contains(t, got, "  sudo -u '#1001' setfacl ")
	for what, above := range map[string]folder{"another's": {1000, 0o755}, "group writable": {0, 0o775},
		"writable by others": {0, 0o757}} {
		got = accessRemedy("credits-relayer", "/srv/n o", tree(map[string]folder{"/": {0, 0o755}, "/srv": above,
			"/srv/n o": {0, 0o750}}), name)
		contains(t, got, "/srv", "fixed first")
		if strings.Contains(got, "setfacl -m") {
			t.Error(what, got)
		}
	}
}
