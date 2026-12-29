// Command relayer: `relayer setup` walks an operator from a node key to a sent application, and `relayer keys` prints
// the addresses. setup only looks at what is there and calls what the single commands call: it can be stopped and run
// again at any point, and it replaces nothing.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unicode"

	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"
	"golang.org/x/sys/unix"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	relayerUser = "credits-relayer"
	// designBond is the bond of the current design, shown while no contract says it.
	designBond = units.CS(100_000 * 1_000_000)
)

// loadSetupConfig reads the configuration of setup and keys. Before the signed release it has no contract address,
// and the Polygon wallet may be filled in later: both are taken as empty, everything else is checked as for run.
func loadSetupConfig(path string) (config.Config, error) {
	c, err := config.Load(path)
	if err != nil {
		return c, err
	}
	filled := c
	if filled.Contracts == (config.ContractsCfg{}) {
		stand := base58.Encode([]byte(strings.Repeat("\x01", 32)))
		filled.Contracts.Registry, filled.Contracts.Bonds = stand, stand
	}
	if filled.Polygon.PolygonWallet == "" {
		filled.Polygon.PolygonWallet = common.Address{19: 1}.Hex()
	}
	return c, filled.Validate()
}

func isTerminal(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok {
		return false
	}
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}

// ---- keys --------------------------------------------------------------------------------------

func (o *operator) keys(_ context.Context, fl *flag.FlagSet, args []string) error {
	if err := parse(fl, args); err != nil {
		return err
	}
	cfg, err := o.setupConfig(fl)
	if err != nil {
		return err
	}
	// no store: this works while the relayer runs
	files := []string{cfg.Credits.NodeKeyFile, cfg.Polygon.SignerKeyFile, cfg.Polygon.SubmitterKeyFile}
	if err := keys.CheckIsolation(cfg.Keys, files, os.Getuid(), lookupUser); err != nil {
		return err
	}
	node, err := keys.LoadNodeKey(cfg.Credits.NodeKeyFile)
	if err != nil {
		return err
	}
	signer, err := keys.LoadECKey(cfg.Polygon.SignerKeyFile)
	if err != nil {
		return err
	}
	gas, err := keys.LoadECKey(cfg.Polygon.SubmitterKeyFile)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(o.out, "node wallet  %s\nsigner       %s\ngas          %s\n", base58.Encode(pub(node)),
		signer.Address().Hex(), gas.Address().Hex())
	return err
}

func (o *operator) setupConfig(fl *flag.FlagSet) (config.Config, error) {
	path := fl.Lookup("config").Value.String()
	if path == "" {
		return config.Config{}, errors.New("-config is needed")
	}
	return o.loadSetup(path)
}

// ---- setup -------------------------------------------------------------------------------------

// walk is one run of setup.
type walk struct {
	o    *operator
	in   *bufio.Reader
	path string // of the configuration
	cfg  config.Config
	me   string // the user setup runs as

	done, missing []string
	next          string
}

func (w *walk) say(format string, a ...any) { fmt.Fprintf(w.o.out, format+"\n", a...) }

// ask prints prompt and reads one line; false when the input has ended.
func (w *walk) ask(prompt string) (string, bool) {
	fmt.Fprint(w.o.out, prompt)
	line, err := w.in.ReadString('\n')
	return strings.TrimSpace(line), err == nil || line != ""
}

func (w *walk) command(args string) string {
	return fmt.Sprintf("sudo -u %s relayer %s -config %s", relayerUser, args, quote(w.path))
}

var plainRE = regexp.MustCompile(`^[A-Za-z0-9_./:=@+-]+$`)

// quote writes s as one word of a shell command.
func quote(s string) string {
	if plainRE.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (o *operator) setup(ctx context.Context, fl *flag.FlagSet, args []string) error {
	if err := parse(fl, args); err != nil {
		return err
	}
	if !o.terminal() {
		return errors.New("setup: it asks questions and needs a terminal; without one, use the single commands: " +
			"relayer keygen, bind-typed-data, bond, apply (and relayer keys for the addresses)")
	}
	cfg, err := o.setupConfig(fl)
	if err != nil {
		return err
	}
	w := &walk{o: o, in: bufio.NewReader(o.in), path: fl.Lookup("config").Value.String(), cfg: cfg, me: relayerUser}
	if u, err := user.Current(); err == nil {
		w.me = u.Username
	}
	w.next = w.command("setup")
	defer func() { o.confirm = nil }()
	err = w.steps(ctx)
	w.summary()
	return err
}

func (w *walk) summary() {
	w.say("\n== Summary")
	for _, x := range []struct {
		title string
		lines []string
	}{{"Done", w.done}, {"Missing", w.missing}} {
		if len(x.lines) > 0 {
			w.say("%s:\n  - %s", x.title, strings.Join(x.lines, "\n  - "))
		}
	}
	w.say("Next: %s", w.next)
	w.say("Eligibility is seen, once the relayer runs, with `relayer ctl status -config %s`, with relayer-tui and in the "+
		"web console (control.console_listen).", quote(w.path))
}

func (w *walk) steps(ctx context.Context) error {
	node, err := w.isolated()
	if err != nil {
		w.missing = append(w.missing, "the checks of the key folder and the node key")
		return err
	}
	linked := w.cfg.Contracts.Registry != ""
	var s *session
	if linked { // the store's lock: not while the relayer runs
		s = &session{cfg: w.cfg, node: node}
		if s.bridge, err = contractKey("contracts.registry", w.cfg.Contracts.Registry); err != nil {
			return err
		}
		s.store, err = store.Open(w.cfg.Store.Path, store.Identity{ChainID: w.cfg.Polygon.ChainID, Registry: s.bridge,
			NodeWallet: node.Public()})
		if errors.Is(err, store.ErrLocked) {
			return errRunning
		}
		if err != nil {
			return err
		}
		defer s.store.Close()
	}
	signer, gas, err := w.makeKeys()
	if err != nil {
		w.missing = append(w.missing, "the signer and gas keys")
		return err
	}
	// the unit keeps the key folder read-only: `relayer ctl` needs its secret there before the first start
	if err := control.MakeSecret(filepath.Join(w.cfg.Keys.Dir, control.SecretFile)); err != nil {
		return err
	}
	w.done = append(w.done, "node key, signer key and gas key")
	if !linked {
		w.waiting(ctx, node, gas)
		return nil
	}
	s.signer = signer
	return w.join(ctx, s, gas)
}

// isolated makes the checks the start makes on what is there, and loads the node key.
func (w *walk) isolated() (*keys.NodeKey, error) {
	w.say("== 1. Isolation of the keys")
	c := w.cfg
	var files []string
	for _, f := range []string{c.Credits.NodeKeyFile, c.Polygon.SignerKeyFile, c.Polygon.SubmitterKeyFile} {
		if _, err := os.Lstat(f); !errors.Is(err, fs.ErrNotExist) {
			files = append(files, f)
		}
	}
	if err := keys.CheckIsolation(c.Keys, files, os.Getuid(), lookupUser); err != nil {
		if strings.ContainsFunc(c.Keys.NodeDataDir, unicode.IsControl) { // the error repeats the path: no line of its own
			err = errors.New(strconv.Quote(err.Error()))
		}
		return nil, fmt.Errorf("%w\nWhat to do: %s", err, w.remedy(files))
	}
	if _, err := os.Lstat(c.Credits.NodeKeyFile); errors.Is(err, fs.ErrNotExist) {
		w.say("The relayer's copy of the node key is missing. setup never copies it: run this, then setup again.\n\n%s\n\n"+
			"The key then exists in two places on this machine: never run it in a second node.", w.copyNodeKey())
		return nil, fmt.Errorf("no node key at %s", c.Credits.NodeKeyFile)
	}
	node, err := keys.LoadNodeKey(c.Credits.NodeKeyFile)
	if err != nil {
		w.say("%s is not a node key (a copy that failed leaves it empty). Remove it, then copy it again and run setup:\n\n"+
			"  %s\n%s", c.Credits.NodeKeyFile, w.asMe("rm "+quote(c.Credits.NodeKeyFile)), w.copyNodeKey())
		return nil, err
	}
	w.say("ok")
	return node, nil
}

// copyNodeKey is the command that copies the node key: read with the rights of the node's user and written with the
// relayer's, never over a file. Nothing of it runs as root by path, where a link of the node's user would be followed.
func (w *walk) copyNodeKey() string {
	c := w.cfg
	user := c.Keys.NodeUser
	if user == "" {
		user = "NODE_USER" // keys.node_user is not set
	}
	write := "umask 077; set -C; cat > " + quote(c.Credits.NodeKeyFile)
	return fmt.Sprintf("  sudo -u %s cat -- %s | %s", quote(user), quote(filepath.Join(c.Keys.NodeDataDir,
		"NodePrivate.txt")), w.asMe("sh -c "+quote(write)))
}

// remedy says what to do about the first rule of keys.CheckIsolation that does not hold.
func (w *walk) remedy(files []string) string {
	c, uid := w.cfg.Keys, os.Getuid()
	asRelayer := "run setup as the relayer's user: " + w.command("setup")
	if node, err := lookupUser(c.NodeUser); uid == 0 || !c.InsecureSameUser && err == nil && node == uid {
		return asRelayer
	} else if !c.InsecureSameUser && c.NodeUser != "" && err != nil {
		return "set keys.node_user in " + w.path + " to the user the node runs as"
	}
	data, err := os.Stat(c.NodeDataDir)
	if errors.Is(err, fs.ErrPermission) {
		folder, link := blocking(c.NodeDataDir)
		why := ""
		switch {
		case strings.ContainsFunc(c.NodeDataDir, unicode.IsControl):
			why = "has a control character"
		case link:
			why = "goes through a link"
		default:
			return accessRemedy(w.me, folder, folderOwner, userName)
		}
		return fmt.Sprintf("the relayer's user cannot read keys.node_data_dir %q, which %s. Set keys.node_data_dir in "+
			"the config to the real folder of the node, then run setup again.", c.NodeDataDir, why)
	}
	if err != nil || !data.IsDir() {
		return "set keys.node_data_dir in " + w.path + " to the node's folder, and let the relayer's user pass through " +
			"the folders above it"
	}
	if !c.InsecureSameUser && ownerOf(data) == uid {
		return asRelayer
	}
	// Nothing here is done as root by path: the folders belong to the relayer's user, who could put a link in the way.
	dir, err := os.Stat(c.Dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return w.asMe("mkdir -m 0700 " + quote(c.Dir))
	case err != nil || !dir.IsDir():
		return "put a folder of the relayer's user, mode 0700, at " + c.Dir
	case ownerOf(dir) != uid:
		return c.Dir + " belongs to another user: move it away, make it again with " +
			w.asMe("mkdir -m 0700 "+quote(c.Dir)) + " and restore the key files from your backup as that user"
	case dir.Mode().Perm() != 0o700:
		return w.asMe("chmod 700 " + quote(c.Dir))
	}
	for _, f := range files {
		info, err := os.Lstat(f)
		switch {
		case err != nil:
		case !info.Mode().IsRegular():
			return "put the key file itself at " + f + ", not a link or another kind of file"
		case ownerOf(info) != uid:
			return w.ownerRemedy(f)
		case info.Mode().Perm()&0o077 != 0:
			return w.asMe("chmod 600 " + quote(f))
		}
	}
	return "see the rules in relayer-guide.md: keys.dir outside the node's folder, every key file inside keys.dir"
}

// blocking is the folder of path that the running user cannot pass through, or link true when the path goes through a
// link as far as that user can see.
func blocking(path string) (folder string, link bool) {
	folder = "."
	if filepath.IsAbs(path) {
		folder = string(filepath.Separator)
	}
	for _, name := range strings.Split(path, string(filepath.Separator)) {
		next := filepath.Join(folder, name)
		info, err := os.Lstat(next)
		if err != nil { // what is in folder cannot be looked at
			break
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return next, true
		}
		folder = next
	}
	return folder, false
}

// accessRemedy says how to let the relayer's user, and nobody else, pass through folder. The command runs as the
// folder's owner. As root it is given only when the folder and all above it are root's and nobody else can write in
// them: else root could be led to another folder.
func accessRemedy(me, folder string, stat func(string) (int, fs.FileMode, error), name func(int) string) string {
	uid, _, err := stat(folder)
	if err != nil {
		return fmt.Sprintf("the relayer's user cannot pass through %s, which cannot be read: %v", folder, err)
	}
	as := "sudo "
	if uid != 0 {
		owner := name(uid)
		if owner == "" {
			owner = "#" + strconv.Itoa(uid)
		}
		as += "-u " + quote(owner) + " "
	} else {
		for dir := folder; ; dir = filepath.Dir(dir) {
			u, mode, err := stat(dir)
			if err != nil || u != 0 || mode.Perm()&0o022 != 0 {
				return fmt.Sprintf("the relayer's user cannot pass through %s, and %s is not a folder that only root can "+
					"change: these folders must be fixed first (owned by root, not writable by group or others)", folder, dir)
			}
			if dir == filepath.Dir(dir) {
				break
			}
		}
	}
	return fmt.Sprintf("the relayer's user cannot pass through %s. Run:\n\n  %ssetfacl -m u:%s:x -- %s\n\n"+
		"It lets the relayer's user alone pass through that folder, not list or read it; files inside that are readable "+
		"by all become reachable to it. If setfacl is not there, install the acl package. Then run setup again.",
		folder, as, me, quote(folder))
}

func folderOwner(path string) (int, fs.FileMode, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, 0, err
	}
	return ownerOf(info), info.Mode(), nil
}

// userName is the name of the user uid, empty when the system knows none.
func userName(uid int) string {
	u, err := user.LookupId(strconv.Itoa(uid))
	if err != nil {
		return ""
	}
	return u.Username
}

func ownerOf(info fs.FileInfo) int {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return int(st.Uid)
	}
	return -1
}

// asMe is command run as the relayer's user.
func (w *walk) asMe(command string) string { return "sudo -u " + w.me + " " + command }

// ownerRemedy is what to do about a key file of another user.
func (w *walk) ownerRemedy(path string) string {
	return fmt.Sprintf("%s belongs to another user: remove it with %s, then restore it from your backup as %s (for node.key, "+
		"setup then shows the command that copies it)", path, w.asMe("rm "+quote(path)), w.me)
}

// makeKeys makes the signer and gas keys that are missing, keeps their public files, and shows the addresses.
func (w *walk) makeKeys() (signer, gas *keys.ECKey, err error) {
	w.say("\n== 2. The relayer's keys")
	if signer, err = w.key("signer", w.cfg.Polygon.SignerKeyFile); err != nil {
		return nil, nil, err
	}
	if gas, err = w.key("gas", w.cfg.Polygon.SubmitterKeyFile); err != nil {
		return nil, nil, err
	}
	if signer.Address() == gas.Address() {
		return nil, nil, errors.New("the signer key and the gas key are the same key: they must differ")
	}
	if wallet := common.HexToAddress(w.cfg.Polygon.PolygonWallet); w.cfg.Polygon.PolygonWallet != "" &&
		(wallet == signer.Address() || wallet == gas.Address()) {
		return nil, nil, errors.New("polygon.polygon_wallet is a key of this server: it must be your own Polygon wallet")
	}
	w.say("signer address (signs certificates)  %s\ngas address (pays the gas, holds POL) %s",
		signer.Address().Hex(), gas.Address().Hex())
	w.say("Back up these private key files now, offline, and show them to nobody:\n  %s\n  %s\n"+
		"and keep the backup of the node's NodePrivate.txt.", w.cfg.Polygon.SignerKeyFile, w.cfg.Polygon.SubmitterKeyFile)
	return signer, gas, nil
}

// key loads the key of path, or makes it, and keeps the public file beside it.
func (w *walk) key(name, path string) (*keys.ECKey, error) {
	public, hasPublic := keys.PublicPath(path)
	var k *keys.ECKey
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Lstat(public); hasPublic && err == nil {
			return nil, fmt.Errorf("%s is there and its private key %s is not: restore the private key from your backup "+
				"(a new key is not made in its place)", public, path)
		}
		if k, err = keys.GenerateECKey(path); err != nil {
			return nil, err
		}
		w.say("made the %s key %s", name, path)
	} else if k, err = keys.LoadECKey(path); err != nil {
		return nil, err
	}
	if !hasPublic {
		return k, nil
	}
	have, err := keys.ReadPublic(public)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return k, keys.WritePublic(public, k.Address())
	case errors.Is(err, keys.ErrInsecureKeyFile):
		if info, statErr := os.Lstat(public); statErr == nil && ownerOf(info) != os.Getuid() {
			return nil, fmt.Errorf("%w\nWhat to do: %s", err, w.ownerRemedy(public))
		}
		return nil, fmt.Errorf("%w\nWhat to do: %s", err, w.asMe("chmod 600 "+quote(public)))
	case err != nil:
		return nil, err
	case have != k.Address():
		return nil, fmt.Errorf("%s does not match the key in %s: find out which of the two is right before anything else "+
			"(the address of the key is %s)", public, path, k.Address().Hex())
	}
	return k, nil
}

// balances shows the node wallet's CS against need, and the gas address's POL against the least it should hold.
func (w *walk) balances(ctx context.Context, l link, node *keys.NodeKey, gas *keys.ECKey, need units.CS) {
	w.say("node wallet %s", base58.Encode(pub(node)))
	if have, err := l.chain.Balance(ctx, node.Public()); err != nil {
		w.say("  CS balance: not read (%v); needed %s CS", err, need)
	} else if have < need {
		w.say("  holds %s CS of %s CS needed: send it %s CS more", have, need, need-have)
		w.missing = append(w.missing, fmt.Sprintf("%s CS on the node wallet", need-have))
	} else {
		w.say("  holds %s CS, needed %s CS: enough", have, need)
	}
	least := w.cfg.Polygon.MinSubmitterPOL
	w.say("gas address %s", gas.Address().Hex())
	wei, err := new(big.Int), errors.New("no Polygon source")
	if l.pol != nil {
		wei, err = l.pol(ctx, gas.Address())
	}
	if err != nil {
		w.say("  POL balance: not read (%v); keep at least %s POL on it", err, least)
		return
	}
	have := new(big.Rat).SetFrac(wei, new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	w.say("  holds %s POL, keep at least %s POL (polygon.min_submitter_pol)", have.FloatString(4), least)
	if want, ok := new(big.Rat).SetString(least); ok && have.Cmp(want) < 0 {
		w.missing = append(w.missing, "POL on the gas address "+gas.Address().Hex()+" (at least "+least+")")
	}
}

// waiting is what can be shown before the contracts are deployed.
func (w *walk) waiting(ctx context.Context, node *keys.NodeKey, gas *keys.ECKey) {
	w.say("\n== 3. Balances")
	w.say("The bond is %s CS in the current design (the contracts give the final figure), plus a little for fees.",
		designBond)
	l, err := w.o.connect(ctx, w.cfg, node)
	if err != nil {
		w.say("balances not read: %v", err)
	} else {
		w.balances(ctx, l, node, gas, designBond)
	}
	w.say("\nThe configuration has no contract addresses: the wallet's signature, the bond and the application wait for " +
		"the signed release.")
	w.missing = append(w.missing, "the contract addresses of the signed release, then signature, bond and application")
	w.next = "when the signed release is out, fill in [contracts] and run " + w.command("setup")
}

// setupState is what setup keeps beside the store, so that nothing is asked twice. None of it is secret.
type setupState struct {
	CsReturn  string `json:"csReturn,omitempty"`
	WalletSig string `json:"walletSig,omitempty"`
	NodeAPI   string `json:"nodeApi,omitempty"`
}

func (w *walk) stateFile(name string) string {
	return filepath.Join(filepath.Dir(w.cfg.Store.Path), name)
}

func (w *walk) keep(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := w.stateFile(name + ".tmp")
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, w.stateFile(name))
}

// join is steps 3 to 5 with the contracts: balances, the wallet's signature, the bond and the application.
func (w *walk) join(ctx context.Context, s *session, gas *keys.ECKey) error {
	w.say("\n== 3. Balances")
	l, err := w.o.bondsLink(ctx, s)
	if err != nil {
		return err
	}
	node := s.node.Public()
	applied, err := hasApplied(ctx, l, node)
	if err != nil {
		return err
	}
	bound, bonded, err := l.ten.Bonds.Bond(ctx, node)
	if err != nil {
		return fmt.Errorf("getBond: %w", err)
	}
	need, err := w.need(ctx, s, l, bonded, applied)
	if err != nil {
		return err
	}
	w.balances(ctx, l, s.node, gas, need)
	if applied {
		w.say("\nRegistry holds this relayer: it has applied.")
		w.done = append(w.done, "bond", "application: applied")
		w.missing = append(w.missing, "the service running, and the conditions of activation (see eligibility below); "+
			"a founder also signs the genesis (relayer-guide.md)")
		w.next = "sudo systemctl enable --now credits-relayer"
		return nil
	}

	w.say("\n== 4. The signature of your Polygon wallet")
	var state setupState
	if data, err := os.ReadFile(w.stateFile("setup.json")); err == nil {
		if err := json.Unmarshal(data, &state); err != nil {
			return fmt.Errorf("%s: %w (remove it and run setup again)", w.stateFile("setup.json"), err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var wallet common.Address
	var csReturn [32]byte
	if w.cfg.Polygon.PolygonWallet != "" {
		wallet = common.HexToAddress(w.cfg.Polygon.PolygonWallet)
	}
	if bonded {
		if wallet != (common.Address{}) && wallet != bound.EvmWallet {
			return fmt.Errorf("Bonds holds a bond of this node wallet for the Polygon wallet %s, not polygon.polygon_wallet "+
				"%s", bound.EvmWallet, wallet)
		}
		wallet, csReturn = bound.EvmWallet, bound.CsReturn
	}
	if wallet == (common.Address{}) {
		w.missing = append(w.missing, "polygon.polygon_wallet in "+w.path+" (your own Polygon wallet, not on this server)")
		return errors.New("polygon.polygon_wallet is empty")
	}
	if !bonded {
		if csReturn, err = w.csReturn(&state, node); err != nil {
			return err
		}
	}
	nonce, err := applyNonce(ctx, l, node)
	if err != nil {
		return err
	}
	m := s.bindMessage(wallet, csReturn, nonce)
	sig, err := w.signature(s, m, &state)
	if err != nil {
		return err
	}
	w.done = append(w.done, "the Polygon wallet's signature")
	return w.bondAndApply(ctx, s, l, m, sig, &state)
}

// need is the CS the steps left will take: the missing part of the bond, and a fee for each call.
func (w *walk) need(ctx context.Context, s *session, l link, bonded, applied bool) (units.CS, error) {
	fee, err := units.ParseCS(w.cfg.Credits.MaxFeeCS)
	if err != nil {
		return 0, fmt.Errorf("credits.max_fee_cs: %w", err)
	}
	var need units.CS
	if !applied {
		need += fee // applyRelayer
	}
	if bonded || applied {
		return need, nil
	}
	params, err := l.ten.Bonds.Params(ctx)
	if err != nil {
		return 0, fmt.Errorf("Bonds' params: %w", err)
	}
	want, err := units.ParseCS(params["bondAmount"])
	if err != nil || want <= 0 {
		return 0, errors.New("Bonds' bondAmount is not readable")
	}
	deposit, err := bondDeposit(ctx, l, s.node.Public())
	if err != nil {
		return 0, err
	}
	if missing := want - deposit; missing > 0 {
		need += missing + fee // the payment
	}
	return need + fee, nil // bindBond
}

func (w *walk) csReturn(state *setupState, node [32]byte) ([32]byte, error) {
	for {
		text := state.CsReturn
		if text == "" {
			w.say("The CS return wallet is the Credits wallet that gets the bond and your share of the rewards back. Its " +
				"key must not be on this server.")
			var ok bool
			if text, ok = w.ask("CS return wallet (base58, empty to stop): "); !ok || text == "" {
				w.missing = append(w.missing, "the CS return wallet and the Polygon wallet's signature")
				return [32]byte{}, errors.New("no CS return wallet given")
			}
		}
		key, err := contractKey("CS return wallet", text)
		if err == nil && key == node {
			err = errors.New("CS return wallet: it must be a wallet whose key is not on this server, not this node's wallet")
		}
		if err != nil {
			w.say("%v", err)
			state.CsReturn = ""
			continue
		}
		state.CsReturn = text
		w.say("CS return wallet %s (kept in %s: remove that file to give another)", text, w.stateFile("setup.json"))
		return key, w.keep("setup.json", state)
	}
}

// signature is the wallet's signature of m: the one kept, or one pasted now, checked before it is kept.
func (w *walk) signature(s *session, m eip712.Bind, state *setupState) ([65]byte, error) {
	if sig, err := signature65("signature", state.WalletSig); err == nil && s.checkWalletSig(m, sig) == nil {
		w.say("already signed by %s", m.EvmWallet)
		return sig, nil
	}
	typed, err := eip712.TypedDataJSON(eip712.BindDomain(m.ChainID), m)
	if err != nil {
		return [65]byte{}, err
	}
	file := w.stateFile("bind-typed-data.json")
	if err := w.keep("bind-typed-data.json", json.RawMessage(typed)); err != nil {
		return [65]byte{}, err
	}
	w.say("Sign this typed data with the Polygon wallet %s (eth_signTypedData_v4), on your own computer.\n"+
		"You can do it on the page sign.html of the official claim site (address in the signed release), or with any "+
		"other tool.\nIt is also in %s\n\n%s\n\nNever paste a private key or a recovery phrase here.", m.EvmWallet, file, typed)
	for {
		text, ok := w.ask("Paste the signature (0x..., empty to stop): ")
		if !ok || text == "" {
			w.missing = append(w.missing, "the signature of the Polygon wallet "+m.EvmWallet.Hex())
			return [65]byte{}, errors.New("no signature given: nothing was sent")
		}
		sig, err := signature65("signature", text)
		if err == nil {
			err = s.checkWalletSig(m, sig)
		}
		if err != nil {
			w.say("%v", err)
			continue
		}
		state.WalletSig = text
		return sig, w.keep("setup.json", state)
	}
}

// bondAndApply is step 5: what `relayer bond` and `relayer apply` do, each spending call confirmed.
func (w *walk) bondAndApply(ctx context.Context, s *session, l link, m eip712.Bind, sig [65]byte,
	state *setupState) error {
	w.say("\n== 5. Bond and application")
	url := w.cfg.Publish.PublicURL
	if !strings.HasPrefix(url, "https://") {
		w.missing = append(w.missing, "publish.public_url in "+w.path+": the https address of this relayer's published files")
		return errors.New("publish.public_url is not an https URL: nothing was sent")
	}
	if state.NodeAPI == "" {
		w.say("Registry also records an address of your node's API that the other relayers reach, to check it is a full node.")
		text, _ := w.ask("Node API address (host:port, empty to stop): ")
		if host, port, err := net.SplitHostPort(text); err != nil || host == "" || port == "" {
			w.missing = append(w.missing, "the public address of the node API (host:port)")
			return errors.New("no node API address given: nothing was sent")
		}
		state.NodeAPI = text
		if err := w.keep("setup.json", state); err != nil {
			return err
		}
	}
	w.say("signature URL %s, node API %s (kept in %s)", url, state.NodeAPI, w.stateFile("setup.json"))
	w.o.confirm = func() error {
		if text, _ := w.ask(`Type "send" to send it, anything else to stop: `); text != "send" {
			return errors.New("not confirmed: this call was not sent")
		}
		return nil
	}
	if err := w.o.payAndBind(ctx, s, l, m, sig, false); err != nil {
		w.missing = append(w.missing, "the bond", "the application")
		if _, pending, _ := s.store.Report(bondPayment); pending {
			w.next = fmt.Sprintf("run setup again later. Only if the node wallet's history shows that the payment did not "+
				"happen: %s", w.command(fmt.Sprintf("bond -evm-wallet %s -cs-return %s -nonce %d -wallet-sig %s "+
				"-previous-payment-failed", m.EvmWallet.Hex(), base58.Encode(m.CsReturn[:]), m.Nonce, state.WalletSig)))
		}
		return err
	}
	w.done = append(w.done, "bond")
	if err := w.o.sendApplication(ctx, s, l, url, state.NodeAPI, sig); err != nil {
		w.missing = append(w.missing, "the application")
		return err
	}
	w.done = append(w.done, "application: applied")
	w.missing = append(w.missing, "the service running, and the conditions of activation (see eligibility below); "+
		"a founder also signs the genesis (relayer-guide.md)")
	w.next = "sudo systemctl enable --now credits-relayer"
	return nil
}
