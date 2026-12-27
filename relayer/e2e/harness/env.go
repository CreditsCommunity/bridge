// Package harness runs the end-to-end tests of the relayer (plan Task 38): real relayer processes against the ten real
// contracts in the harness node and the real vault on a local Anvil. Everything is local, every key is a test key.
package harness

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/e2e/rpcproxy"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	// ConservativePrice opens Exchange's band: csUSDC per CS.
	ConservativePrice = "0.02"
	finalityLag       = 3
	cs                = units.CS(1_000_000)
)

// Env is a running test bridge.
type Env struct {
	Work      string
	Mode      string // harness or network
	Nodes     int
	Anvil     *Anvil
	Proxies   [2]*rpcproxy.Proxy
	Contracts config.ContractsCfg
	Vault     common.Address
	USDC      common.Address
	Relayers  []*Proc
	Master    *keys.NodeKey

	ahead   time.Duration // of the machine's clock, for the chains and the relayers
	T0Ms    int64         // the genesis' t0: hours, days and epochs count from it
	Credits *Credits
	Ten     contracts.Ten
	// Facts is what a suite measured, for the report.
	Facts map[string]any
	// SeenApplied holds what a suite has seen a contract answer applied (target, type and key).
	SeenApplied map[string]bool
	suite       string   // what it was set up for
	net         *network // the network mode (network.go)

	opts      options
	founders  []*founder
	node      *Proc
	servers   []*http.Server
	rpcURLs   []string
	usdcABI   abi.ABI
	vaultABI  abi.ABI
	deployAt  uint64
	caPEM     string
	ca        *ecdsa.PrivateKey
	caCert    *x509.Certificate
	contracts map[string]string // address by contract name
	// the machine's load since began, and the arguments of the harness node for the relayers' own executors
	sampler *sampler
	began   time.Time
	readers []string
}

// options come from the environment (run.sh).
type options struct {
	repo, bin, jar, jdk string
	users               []string // one OS user per relayer; none: the harness' own, insecure_same_user
	blockMs             int
}

type founder struct {
	user, dir, conf   string
	node              Wallet
	ret               Wallet
	donors            [2]Wallet
	wallet            *ecdsa.PrivateKey // the Polygon wallet
	signer, submitter common.Address
	listen, binary    string
	spec              configSpec
}

func (f *founder) evmWallet() common.Address { return crypto.PubkeyToAddress(f.wallet.PublicKey) }

// testKey is the secp256k1 test key of name.
func testKey(name string) *ecdsa.PrivateKey {
	seed := sha256.Sum256([]byte("relayer-e2e " + name))
	k, err := crypto.ToECDSA(seed[:])
	if err != nil {
		panic(err)
	}
	return k
}

func readOptions(relayers int) (options, error) {
	o := options{repo: os.Getenv("E2E_REPO"), bin: os.Getenv("E2E_BIN"), jar: os.Getenv("HARNESS_JAR"),
		jdk: os.Getenv("HARNESS_JDK"), blockMs: 1260}
	for name, v := range map[string]string{"E2E_REPO": o.repo, "E2E_BIN": o.bin, "HARNESS_JAR": o.jar,
		"HARNESS_JDK": o.jdk, "CREDITS_NODE": os.Getenv("CREDITS_NODE")} {
		if !filepath.IsAbs(v) {
			return o, fmt.Errorf("%s must be set to an absolute path (run.sh sets them)", name)
		}
	}
	if v := os.Getenv("E2E_BLOCK_MS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 100 {
			return o, fmt.Errorf("E2E_BLOCK_MS %q: a number of at least 100", v)
		}
		o.blockMs = n
	}
	if v := os.Getenv("E2E_USERS"); v != "" {
		o.users = strings.Split(v, ",")
		if len(o.users) < relayers {
			return o, fmt.Errorf("E2E_USERS names %d users for %d relayers", len(o.users), relayers)
		}
	}
	return o, nil
}

func (e *Env) log(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "%s harness: "+format+"\n", append([]any{time.Now().UTC().Format("15:04:05")}, a...)...)
}

// poll asks cond every second until it is true, it fails, or timeout passes.
func poll(ctx context.Context, timeout time.Duration, what string, cond func() (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last error
	for {
		ok, err := cond()
		if ok {
			return nil
		}
		last = err
		select {
		case <-ctx.Done():
			if last != nil {
				return fmt.Errorf("waited %s for %s: %w", timeout, what, last)
			}
			return fmt.Errorf("waited %s for %s", timeout, what)
		case <-time.After(time.Second):
		}
	}
}

// wait is poll that also ends when a relayer has exited.
func (e *Env) wait(ctx context.Context, timeout time.Duration, what string, cond func() (bool, error)) error {
	e.log("waiting for %s", what)
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	err := poll(ctx, timeout, what, func() (bool, error) {
		for i, p := range e.Relayers {
			if p != nil && !p.Running() {
				cancel(fmt.Errorf("relayer %d exited: %v (see logs/r%d.log)", i+1, p.err, i+1))
				return false, context.Cause(ctx)
			}
		}
		return cond()
	})
	if cause := context.Cause(ctx); err != nil && cause != nil && !errors.Is(cause, context.Canceled) {
		return fmt.Errorf("waiting for %s: %w", what, cause)
	}
	return err
}

// The ports the harness gives out lie below 32768, where Linux takes the ports of outgoing connections from: one of
// those would else be on a port between its choice here and the listening of the process it is for.
const firstPort, lastPort = 20000, 32000

var lastGiven atomic.Int64

// freePort is a port nobody listens on, never given before by this process.
func freePort() (int, error) {
	const n = lastPort - firstPort
	lastGiven.CompareAndSwap(0, int64(os.Getpid()*97%n)+1)
	for range n {
		port := firstPort + int(lastGiven.Add(1)%n)
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		return port, l.Close()
	}
	return 0, fmt.Errorf("no free port from %d to %d", firstPort, lastPort)
}

// Setup makes a bridge up to its genesis, with relayers founders, all running. suite names what it is set up for. On
// an error the Env is still returned, to be closed.
func Setup(ctx context.Context, work, mode string, relayers int, suite string) (*Env, error) {
	if mode != "harness" && mode != "network" {
		return nil, fmt.Errorf("mode %q: harness or network", mode)
	}
	if relayers < 3 {
		return nil, errors.New("a bridge needs at least 3 relayers")
	}
	opts, err := readOptions(relayers)
	if err != nil {
		return nil, err
	}
	if work, err = filepath.Abs(work); err != nil {
		return nil, err
	}
	e := &Env{Work: work, Mode: mode, Nodes: 1, Relayers: make([]*Proc, relayers), opts: opts,
		contracts: map[string]string{}, Facts: map[string]any{}, suite: suite}
	for _, d := range []string{"", "logs", "conf", "node-data", "replay"} {
		if err := os.MkdirAll(filepath.Join(work, d), 0o755); err != nil {
			return e, err
		}
		if err := os.Chmod(filepath.Join(work, d), 0o755); err != nil {
			return e, err
		}
	}
	for _, name := range []string{nodeClock, relayerClock} {
		if err := e.writeClock(name, 0); err != nil {
			return e, err
		}
	}
	abort, _ := ctx.Value(abortKey{}).(context.CancelCauseFunc)
	if os.Getenv("E2E_READERS") != "1" {
		abort = nil
	}
	e.began = time.Now()
	if e.sampler, err = startSampler(filepath.Join(work, "logs", "machine.jsonl"), e.lateVerdicts, abort); err != nil {
		return e, err
	}
	type setupStep = struct {
		name string
		f    func(context.Context) error
	}
	steps := []setupStep{
		{"Anvil and the Polygon RPC proxies", e.startPolygon},
		{"the harness node", e.startNode},
		{"wave 1", e.wave1},
		{"the founders", e.foundersSetup},
		{"the bootstrap", e.bootstrap},
		{"the genesis", e.genesis},
		{"the submitters", e.submitters},
	}
	if mode == "network" {
		steps[1] = setupStep{"the private network", e.attachNetwork}
		steps[4] = setupStep{"the bootstrap", e.bootstrapNetwork}
	}
	for _, step := range steps {
		e.log("setup (%s): %s", suite, step.name)
		if err := step.f(ctx); err != nil {
			return e, fmt.Errorf("setup: %s: %w", step.name, err)
		}
	}
	return e, nil
}

// Close stops everything the harness started.
func (e *Env) Close() {
	for i, p := range e.Relayers {
		if p != nil && p.Running() {
			e.log("stopping relayer %d", i+1)
			if err := p.Stop(); err != nil {
				e.log("relayer %d: %v", i+1, err)
			}
		}
	}
	if e.node != nil {
		if err := e.node.Stop(); err != nil {
			e.log("harness node: %v", err)
		}
	}
	for _, s := range e.servers {
		_ = s.Close()
	}
	if e.Anvil != nil {
		e.Anvil.Close()
	}
	if e.sampler != nil {
		e.sampler.Stop()
	}
}

func (e *Env) startPolygon(ctx context.Context) error {
	var err error
	if e.Anvil, err = startAnvil(ctx, e.Work); err != nil {
		return err
	}
	for i := range e.Proxies {
		e.Proxies[i] = rpcproxy.New(e.Anvil.URL, finalityLag)
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		s := &http.Server{Handler: e.Proxies[i], ReadHeaderTimeout: time.Minute}
		go func() { _ = s.Serve(l) }()
		e.servers = append(e.servers, s)
		e.rpcURLs = append(e.rpcURLs, "http://"+l.Addr().String())
	}
	out := filepath.Join(e.opts.repo, "contracts", "evm", "out")
	e.usdcABI, e.USDC, _, err = e.Anvil.deployArtifact(ctx, out, "MockUsdc.sol", "MockUsdc")
	return err
}

// usdc is the address as the Credits contracts hold it: lowercase.
func (e *Env) usdc() string { return strings.ToLower(e.USDC.Hex()) }

func (e *Env) startNode(ctx context.Context) error {
	master := TestWallet("master")
	keyFile := filepath.Join(e.Work, "deployer.key")
	if err := os.WriteFile(keyFile, master.keyFile(), 0o600); err != nil {
		return err
	}
	var err error
	if e.Master, err = keys.LoadNodeKey(keyFile); err != nil {
		return err
	}
	port, err := freePort()
	if err != nil {
		return err
	}
	argv := []string{"python3", filepath.Join(e.opts.repo, "relayer", "e2e", "harnessnode", "server.py"),
		"--port", strconv.Itoa(port), "--jar", "community=" + e.opts.jar, "--jdk", e.opts.jdk,
		"--block-ms", strconv.Itoa(e.opts.blockMs), "--fund", master.B58() + "=100000000",
		"--work", filepath.Join(e.Work, "node"), "--clock-offset", filepath.Join(e.Work, nodeClock)}
	if v := os.Getenv("E2E_METER"); v != "" {
		argv = append(argv, "--meter", v)
	}
	for i := range e.Relayers {
		f := e.newFounder(i)
		if e.opts.users != nil {
			f.user = e.opts.users[i]
		}
		e.founders = append(e.founders, f)
		argv = append(argv, "--trusted", f.node.B58())
	}
	var wallets []string
	for _, f := range e.founders {
		wallets = append(wallets, f.node.B58())
	}
	if e.readers, err = readerArgs(os.Getenv("E2E_READERS"), os.Getenv("E2E_READER_HEAP"), wallets); err != nil {
		return err
	}
	if len(e.readers) > 0 {
		heap, _ := strconv.Atoi(e.readers[len(e.readers)-1])
		_, available, _ := memory()
		if err := preflight(len(e.Relayers), heap, available); err != nil {
			return err
		}
		argv = append(argv, e.readers...)
	}
	log := filepath.Join(e.Work, "logs", "node.log")
	if e.node, err = start("", []string{"PYTHONUNBUFFERED=1"}, log, "listening on", argv...); err != nil {
		return err
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	e.Credits = &Credits{Node: credits.Dial(addr, 2*time.Minute), Addr: addr, Master: e.Master}
	return nil
}

func (e *Env) deploy(ctx context.Context, wave string, consts ...string) error {
	out, err := deploy10(ctx, e.opts.repo, e.Work, wave, e.Credits.Addr, filepath.Join(e.Work, "deployer.key"),
		append([]string{"USDC_TOKEN=" + e.usdc()}, consts...))
	if err != nil {
		return err
	}
	for name, a := range out {
		e.contracts[name] = a
	}
	c := e.contracts
	e.Contracts = config.ContractsCfg{Registry: c["Registry"], Bonds: c["Bonds"], Token: c["Token"], Mint: c["Mint"],
		Custody: c["Custody"], Exchange: c["Exchange"], Attest: c["Attest"], Tally: c["Tally"], Rewards: c["Rewards"],
		Gov: c["Gov"]}
	return e.buildTen()
}

// buildTen is the harness' own adapters of the deployed contracts: it reads with them.
func (e *Env) buildTen() error {
	c := e.Contracts
	n, m := e.Credits.Node, e.Master
	// the harness reads timed getters too (Gov's proposals), paid by the master, with a budget that never binds
	timed := contracts.WithTimed(contracts.NewTimedReader(n, m, maxFee, &timedCount{}, 1<<30, nil))
	for _, x := range []struct {
		address string
		set     func([32]byte)
	}{
		{c.Registry, func(a [32]byte) { e.Ten.Registry = contracts.NewRegistry(n, m, a, maxFee, timed) }},
		{c.Bonds, func(a [32]byte) { e.Ten.Bonds = contracts.NewBonds(n, m, a, maxFee, timed) }},
		{c.Token, func(a [32]byte) { e.Ten.Token = contracts.NewToken(n, m, a, maxFee, timed) }},
		{c.Mint, func(a [32]byte) { e.Ten.Mint = contracts.NewMint(n, m, a, maxFee, timed) }},
		{c.Custody, func(a [32]byte) { e.Ten.Custody = contracts.NewCustody(n, m, a, maxFee, timed) }},
		{c.Exchange, func(a [32]byte) { e.Ten.Exchange = contracts.NewExchange(n, m, a, maxFee, timed) }},
		{c.Attest, func(a [32]byte) { e.Ten.Attest = contracts.NewAttest(n, m, a, maxFee, timed) }},
		{c.Tally, func(a [32]byte) { e.Ten.Tally = contracts.NewTally(n, m, a, maxFee, timed) }},
		{c.Rewards, func(a [32]byte) { e.Ten.Rewards = contracts.NewRewards(n, m, a, maxFee, timed) }},
		{c.Gov, func(a [32]byte) { e.Ten.Gov = contracts.NewGov(n, m, a, maxFee, timed) }},
	} {
		if x.address == "" {
			continue
		}
		a, err := Key(x.address)
		if err != nil {
			return err
		}
		x.set(a)
	}
	return nil
}

// Key is the 32-byte key of a base58 address.
func Key(s string) ([32]byte, error) {
	b, err := base58.Decode(s)
	if err != nil || len(b) != 32 {
		return [32]byte{}, fmt.Errorf("%q: not a contract address", s)
	}
	return [32]byte(b), nil
}

func (e *Env) wave1(ctx context.Context) error {
	if err := e.deploy(ctx, "wave1"); err != nil || e.net == nil {
		return err
	}
	return e.sameStates(ctx, e.Contracts.Registry, e.Contracts.Bonds)
}

// ---- founders -------------------------------------------------------------------------------------

// Relayer runs the relayer binary's command args for relayer i, as its user, and returns what it printed.
func (e *Env) Relayer(ctx context.Context, i int, args ...string) ([]byte, error) {
	f := e.founders[i]
	argv := append([]string{filepath.Join(e.opts.bin, "relayer"), args[0], "-config", f.conf}, args[1:]...)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	return run(ctx, f.user, []string{"SSL_CERT_FILE=" + e.caPEM}, nil, argv...)
}

// Ctl runs `relayer ctl --json --yes` against relayer i.
func (e *Env) Ctl(ctx context.Context, i int, args ...string) ([]byte, error) {
	f := e.founders[i]
	argv := append([]string{filepath.Join(e.opts.bin, "relayer"), "ctl", "-config", f.conf, "--json", "--yes"}, args...)
	return run(ctx, f.user, []string{"SSL_CERT_FILE=" + e.caPEM}, nil, argv...)
}

// AcceptIncident is relayer i's operator accepting the finding id of check: the id is typed, as ctl asks.
func (e *Env) AcceptIncident(ctx context.Context, i int, check string, id uint64, reason string) error {
	f := e.founders[i]
	_, err := run(ctx, f.user, []string{"SSL_CERT_FILE=" + e.caPEM}, []byte(strconv.FormatUint(id, 10)+"\n"),
		filepath.Join(e.opts.bin, "relayer"), "ctl", "-config", f.conf, "--json", "--yes", "accept-incident", check,
		strconv.FormatUint(id, 10), "--reason", reason)
	return err
}

func (e *Env) writeConfig(i int) error {
	f := e.founders[i]
	f.spec.Contracts = e.Contracts
	return os.WriteFile(f.conf, []byte(f.spec.toml()), 0o644)
}

// cert makes the certificate of a relayer's https server, signed by the test authority.
func (e *Env) cert(dir string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "relayer"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(48 * time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, e.caCert, &key.PublicKey, e.ca)
	if err != nil {
		return err
	}
	raw, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "key.pem"),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: raw}), 0o600)
}

func (e *Env) authority() error {
	var err error
	if e.ca, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		return err
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "relayer e2e test authority"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(48 * time.Hour), IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &e.ca.PublicKey, e.ca)
	if err != nil {
		return err
	}
	if e.caCert, err = x509.ParseCertificate(der); err != nil {
		return err
	}
	e.caPEM = filepath.Join(e.Work, "ca.pem")
	return os.WriteFile(e.caPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

// HTTPClient trusts the test authority.
func (e *Env) HTTPClient() *http.Client {
	pool := x509.NewCertPool()
	pool.AddCert(e.caCert)
	return &http.Client{Timeout: 10 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
}

// relayerDir makes relayer i's directory and, with a user of its own, gives it to that user.
func (e *Env) relayerDir(ctx context.Context, i int) error {
	f := e.founders[i]
	for _, d := range []string{"", "keys", "db", "public", "control", "tls"} {
		mode := os.FileMode(0o700)
		if d == "" || d == "public" {
			mode = 0o755
		}
		path := filepath.Join(f.dir, d)
		if err := os.MkdirAll(path, mode); err != nil {
			return err
		}
		if err := os.Chmod(path, mode); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(f.dir, "keys", "node.key"), f.node.keyFile(), 0o600); err != nil {
		return err
	}
	if err := e.cert(filepath.Join(f.dir, "tls")); err != nil {
		return err
	}
	if f.user != "" {
		if _, err := run(ctx, "", nil, nil, "sudo", "-n", "chown", "-R", f.user+":", f.dir); err != nil {
			return err
		}
	}
	return nil
}

func (e *Env) foundersSetup(ctx context.Context) error {
	if err := e.authority(); err != nil {
		return err
	}
	me, err := user.Current()
	if err != nil {
		return err
	}
	for i, f := range e.founders {
		if err := e.enrol(ctx, i, f, me.Username); err != nil {
			return fmt.Errorf("founder %d: %w", i+1, err)
		}
	}
	return nil
}

// enrol funds and delegates to the node wallet of f, writes its configuration and keys, and has it bond and apply. i
// is its index in founders.
func (e *Env) enrol(ctx context.Context, i int, f *founder, me string) error {
	year := e.Now().Add(366 * 24 * time.Hour)
	own, donations := 5000*cs, [2]units.CS{300_000 * cs, 250_000 * cs}
	if e.net != nil {
		own, donations = netNodeCS, netDonations
	}
	if err := e.Credits.Transfer(ctx, e.Master, f.node.Public(), own); err != nil {
		return err
	}
	for j, amount := range donations {
		d := f.donors[j]
		if err := e.Credits.Transfer(ctx, e.Master, d.Public(), amount+10*cs); err != nil {
			return err
		}
		if err := e.Credits.Delegate(ctx, d, f.node.Public(), amount, year); err != nil {
			return err
		}
	}
	if err := e.relayerDir(ctx, i); err != nil {
		return err
	}
	port, err := freePort()
	if err != nil {
		return err
	}
	f.spec = configSpec{Dir: f.dir, NodeAPI: e.nodeAPI(i), NodeDataDir: filepath.Join(e.Work, "node-data"),
		NodeUser: me, SameUser: f.user == "", RPC: e.rpcURLs, Listen: fmt.Sprintf("127.0.0.1:%d", port),
		PolygonWallet: f.evmWallet().Hex(), CopyLagPause: copyLagPause(e.suite)}
	f.spec.Vault, f.spec.VaultBlock = e.vaultHex(), e.deployAt
	if i < len(e.Relayers) {
		for _, x := range e.founders[:len(e.Relayers)] {
			f.spec.Founders = append(f.spec.Founders, x.node.B58())
		}
	}
	// after genesis a relayer replays the contracts, and its configuration is refused without the build to replay
	if first := e.founders[0].spec; first.Jar != "" {
		if f.spec.ReplayPort, err = freePort(); err != nil {
			return err
		}
		f.spec.Jar, f.spec.JDK, f.spec.Classes = first.Jar, first.JDK, first.Classes
	}
	if err := e.writeConfig(i); err != nil {
		return err
	}
	for name, at := range map[string]*common.Address{"signer": &f.signer, "submitter": &f.submitter} {
		out, err := e.Relayer(ctx, i, "keygen", "-out", filepath.Join(f.dir, "keys", name+".key"))
		if err != nil {
			return err
		}
		*at = common.HexToAddress(strings.TrimSpace(string(out)))
	}
	return e.join(ctx, i)
}

func (e *Env) vaultHex() string {
	if e.Vault == (common.Address{}) {
		return ""
	}
	return e.Vault.Hex()
}

// Apply makes one more relayer, which runs as the harness' own user and is not started: it bonds and applies, and
// waits for the vote. It returns its id in Registry.
func (e *Env) Apply(ctx context.Context) (uint64, error) {
	me, err := user.Current()
	if err != nil {
		return 0, err
	}
	i := len(e.founders)
	f := e.newFounder(i)
	e.founders = append(e.founders, f)
	if err := e.enrol(ctx, i, f, me.Username); err != nil {
		return 0, fmt.Errorf("applicant: %w", err)
	}
	list, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return 0, err
	}
	for _, r := range list {
		if r.NodeWallet == f.node.Public() {
			return r.ID, nil
		}
	}
	return 0, errors.New("Registry holds no record of the applicant")
}

func (e *Env) newFounder(i int) *founder {
	f := &founder{node: TestWallet(fmt.Sprintf("node %d", i)), ret: TestWallet(fmt.Sprintf("return %d", i)),
		donors: [2]Wallet{TestWallet(fmt.Sprintf("donor %d a", i)), TestWallet(fmt.Sprintf("donor %d b", i))},
		wallet: testKey(fmt.Sprintf("polygon wallet %d", i)), binary: "relayer",
		dir:  filepath.Join(e.Work, fmt.Sprintf("r%d", i+1)),
		conf: filepath.Join(e.Work, "conf", fmt.Sprintf("r%d.toml", i+1))}
	return f
}

// walletSig is the founder's Polygon wallet's signature of the Bind that bind-typed-data shows.
func (e *Env) walletSig(ctx context.Context, i int) (string, error) {
	f := e.founders[i]
	out, err := e.Relayer(ctx, i, "bind-typed-data", "-evm-wallet", f.evmWallet().Hex(), "-cs-return", f.ret.B58())
	if err != nil {
		return "", err
	}
	var bind struct {
		Digest string `json:"digest"`
	}
	if err := json.Unmarshal(out, &bind); err != nil {
		return "", fmt.Errorf("bind-typed-data printed %q: %w", out, err)
	}
	digest, err := hexutil.Decode(bind.Digest)
	if err != nil {
		return "", err
	}
	sig, err := crypto.Sign(digest, f.wallet)
	if err != nil {
		return "", err
	}
	sig[64] += 27
	return hexutil.Encode(sig), nil
}

// join bonds and applies with the operator's commands.
func (e *Env) join(ctx context.Context, i int) error {
	f := e.founders[i]
	sig, err := e.walletSig(ctx, i)
	if err != nil {
		return err
	}
	out, err := e.Relayer(ctx, i, "bond", "-evm-wallet", f.evmWallet().Hex(), "-cs-return", f.ret.B58(), "-wallet-sig", sig)
	if err != nil {
		return err
	}
	if !strings.Contains(string(out), "bonded: ") {
		return fmt.Errorf("bond printed %q", out)
	}
	if sig, err = e.walletSig(ctx, i); err != nil {
		return err
	}
	out, err = e.Relayer(ctx, i, "apply", "-signature-url", "https://"+f.spec.Listen, "-node-api", e.nodeAPI(i),
		"-wallet-sig", sig)
	if err != nil {
		return err
	}
	if !strings.Contains(string(out), "applied") {
		return fmt.Errorf("apply printed %q", out)
	}
	return nil
}

// ---- processes ------------------------------------------------------------------------------------

// StartRelayer starts relayer i with RELAYER_FAULTS = faults and the binary of that name ("" is "relayer").
func (e *Env) StartRelayer(i int, faults, binary string) error {
	if p := e.Relayers[i]; p != nil && p.Running() {
		return fmt.Errorf("relayer %d is running", i+1)
	}
	f := e.founders[i]
	if binary != "" {
		f.binary = binary
	}
	env := []string{"SSL_CERT_FILE=" + e.caPEM, "RELAYER_FAULTS=" + faults,
		"RELAYER_METER=" + cmp.Or(os.Getenv("E2E_METER"), os.Getenv("E2E_RELAYER_METER")),
		"RELAYER_CLOCK_OFFSET_FILE=" + filepath.Join(e.Work, relayerClock)}
	p, err := start(f.user, env, filepath.Join(e.Work, "logs", fmt.Sprintf("r%d.log", i+1)), "relayer running",
		filepath.Join(e.opts.bin, f.binary), "run", "-config", f.conf)
	if err != nil {
		return err
	}
	e.Relayers[i] = p
	return nil
}

// RelayerLog is what relayer i has logged, over all its runs.
func (e *Env) RelayerLog(i int) []byte {
	b, _ := os.ReadFile(filepath.Join(e.Work, "logs", fmt.Sprintf("r%d.log", i+1)))
	return b
}

// StopRelayer stops relayer i with SIGTERM.
func (e *Env) StopRelayer(i int) error {
	p := e.Relayers[i]
	if p == nil {
		return fmt.Errorf("relayer %d is not running", i+1)
	}
	e.Relayers[i] = nil
	return p.Stop()
}

// KillRelayer kills relayer i.
func (e *Env) KillRelayer(i int) {
	if p := e.Relayers[i]; p != nil {
		p.Kill()
		e.Relayers[i] = nil
	}
}

// StartAll starts every relayer; StopAll stops them.
func (e *Env) StartAll() error { return e.startAll() }

// StopAll stops every relayer.
func (e *Env) StopAll() error { return e.stopAll() }

// WaitFinalized waits until Polygon's finalized block is at or above the latest of now.
func (e *Env) WaitFinalized(ctx context.Context) error {
	var at hexutil.Uint64
	if err := e.Anvil.call(ctx, &at, "eth_blockNumber"); err != nil {
		return err
	}
	return poll(ctx, time.Minute, "the finalized block", func() (bool, error) {
		var latest hexutil.Uint64
		err := e.Anvil.call(ctx, &latest, "eth_blockNumber")
		return uint64(latest) >= uint64(at)+finalityLag, err
	})
}

func (e *Env) startAll() error {
	for i := range e.Relayers {
		if err := e.StartRelayer(i, "", ""); err != nil {
			return err
		}
	}
	return nil
}

func (e *Env) stopAll() error {
	var errs []error
	for i := range e.Relayers {
		errs = append(errs, e.StopRelayer(i))
	}
	return errors.Join(errs...)
}

// ---- bootstrap and genesis ------------------------------------------------------------------------

func (e *Env) registryState(ctx context.Context) (string, error) {
	raw, err := e.Ten.Registry.StateRaw(ctx)
	if err != nil {
		return "", err
	}
	return contracts.ParseRegistryState(raw)
}

// bootstrap starts the relayers in the first wave: they attest each other and send activateBootstrap by themselves.
// Then wave 2, with the recorded set 0.
func (e *Env) bootstrap(ctx context.Context) error {
	if err := e.startAll(); err != nil {
		return err
	}
	// a fresh store signs nothing for proofDepth (100) blocks; activateBootstrap waits up to 2 minutes more
	wait := 100*time.Duration(e.opts.blockMs)*time.Millisecond + 6*time.Minute
	err := e.wait(ctx, wait, "Registry to reach AwaitingVault", func() (bool, error) {
		state, err := e.registryState(ctx)
		return state == "AwaitingVault", err
	})
	if err != nil {
		return err
	}
	// the first-wave relayers keep running during the deploys, as operators' would
	return e.deploy(ctx, "wave2", "REGISTRY_KEY="+e.Contracts.Registry)
}

type vaultFounder struct {
	Signer     common.Address
	NodeWallet [32]byte
	EvmWallet  common.Address
}

func (e *Env) deployVault(ctx context.Context) error {
	list := make([]vaultFounder, len(e.founders))
	for i, f := range e.founders {
		list[i] = vaultFounder{f.signer, f.node.Public(), f.evmWallet()}
	}
	slices.SortFunc(list, func(a, b vaultFounder) int { return a.Signer.Cmp(b.Signer) })
	bridge, err := Key(e.Contracts.Registry)
	if err != nil {
		return err
	}
	out := filepath.Join(e.opts.repo, "contracts", "evm", "out")
	e.vaultABI, e.Vault, e.deployAt, err = e.Anvil.deployArtifact(ctx, out, "UsdcVault.sol", "UsdcVault", e.USDC, list,
		big.NewInt(20_000_000_000), big.NewInt(4_000_000_000), bridge)
	return err
}

// jarCopy puts the executor jar where every relayer's user can read it, with the jars its module form needs beside it.
func (e *Env) jarCopy() (string, error) {
	jars, err := filepath.Glob(filepath.Join(filepath.Dir(e.opts.jar), "*.jar"))
	if err != nil {
		return "", err
	}
	dir := filepath.Join(e.Work, "replay")
	for _, from := range jars {
		if from == e.opts.jar {
			continue
		}
		if err := copyFile(from, filepath.Join(dir, filepath.Base(from))); err != nil {
			return "", err
		}
	}
	path := filepath.Join(dir, "contract-executor.jar")
	return path, copyFile(e.opts.jar, path)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// genesis deploys the vault, gives the relayers the ten contracts, has each founder sign the genesis and waits until
// the ten contracts hold it.
func (e *Env) genesis(ctx context.Context) error {
	if err := e.deployVault(ctx); err != nil {
		return err
	}
	jar, err := e.jarCopy()
	if err != nil {
		return err
	}
	classes, err := classHashes(e.Work)
	if err != nil {
		return err
	}
	if err := e.stopAll(); err != nil {
		return err
	}
	for i, f := range e.founders {
		port, err := freePort()
		if err != nil {
			return err
		}
		f.spec.Vault, f.spec.VaultBlock = e.Vault.Hex(), e.deployAt
		f.spec.Jar, f.spec.JDK, f.spec.ReplayPort, f.spec.Classes = jar, e.opts.jdk, port, classes
		if err := e.writeConfig(i); err != nil {
			return err
		}
	}
	err = poll(ctx, time.Minute, "the vault's block to be finalized", func() (bool, error) {
		var latest hexutil.Uint64
		err := e.Anvil.call(ctx, &latest, "eth_blockNumber")
		return uint64(latest) >= e.deployAt+finalityLag, err
	})
	if err != nil {
		return err
	}
	sync, err := e.Credits.Node.Sync(ctx)
	if err != nil {
		return err
	}
	head, err := e.Credits.Node.Block(ctx, sync.LastBlock)
	if err != nil {
		return err
	}
	// one t0 for all: the founders may sign on two sides of an hour
	e.T0Ms = head.TimeMs / 3_600_000 * 3_600_000
	t0 := strconv.FormatInt(e.T0Ms, 10)
	c := e.Contracts
	for i := range e.founders {
		out, err := e.Relayer(ctx, i, "genesis-sign", "-token", c.Token, "-mint", c.Mint, "-custody", c.Custody,
			"-bonds", c.Bonds, "-exchange", c.Exchange, "-attest", c.Attest, "-tally", c.Tally, "-rewards", c.Rewards,
			"-gov", c.Gov, "-vault", e.Vault.Hex(), "-conservative-price", ConservativePrice, "-t0", t0, "-yes")
		if err != nil {
			return fmt.Errorf("founder %d: %w", i+1, err)
		}
		if !strings.Contains(string(out), "signed and published") {
			return fmt.Errorf("founder %d: genesis-sign printed %q", i+1, out)
		}
	}
	if err := e.startAll(); err != nil {
		return err
	}
	return e.wait(ctx, 8*time.Minute, "the ten contracts to hold the genesis", func() (bool, error) {
		var first [32]byte
		for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
			g, ok, err := e.Ten.Target(t).Genesis(ctx)
			if err != nil || !ok {
				return false, errors.Join(err, fmt.Errorf("%s has no genesis", t))
			}
			if t == cert.TargetToken {
				first = g
			} else if g != first {
				return false, fmt.Errorf("%s holds another genesis", t)
			}
		}
		return true, nil
	})
}

// submitters has each Polygon wallet register its relayer's submitter, which gets POL.
func (e *Env) submitters(ctx context.Context) error {
	for i, f := range e.founders {
		if err := e.Anvil.fund(ctx, f.evmWallet()); err != nil {
			return err
		}
		if _, err := e.Anvil.send(ctx, f.evmWallet(), &e.Vault, evm.SetSubmitterCalldata(f.submitter), nil); err != nil {
			return fmt.Errorf("founder %d: setSubmitter: %w", i+1, err)
		}
		pol := new(big.Int).Mul(big.NewInt(100), big.NewInt(1e18))
		if _, err := e.Anvil.send(ctx, e.Anvil.dev, &f.submitter, nil, pol); err != nil {
			return fmt.Errorf("founder %d: POL for the submitter: %w", i+1, err)
		}
	}
	return nil
}

// timedCount is the harness' contracts.TimedStore.
type timedCount struct{ n int }

func (c *timedCount) TimedReads(uint64) (int, units.CS, error) { return c.n, 0, nil }
func (c *timedCount) AddTimedRead(uint64, units.CS) (int, error) {
	c.n++
	return c.n, nil
}
