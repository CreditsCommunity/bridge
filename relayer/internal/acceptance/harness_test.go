//go:build faults && acceptance

// Acceptance scenarios of the spec (§12.4, §16) on the simulated chains of package sim: N relayers, each wired by
// relayer.New as cmd/relayer does it, with faults only through faults.Parse. Time is the simulated clock.
package acceptance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/signer/core/apitypes"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

var ctx = context.Background()

const (
	// watched are the block hashes a store is primed with: above proofDepth + 2 x confirmations.
	watched     = 130
	deployBlock = 50_000_000
	// round is the simulated time between two cycles of a relayer: above the submit delay (60 s).
	round = 61 * time.Second
	// usdc is one csUSDC in its smallest unit.
	usdc = 1_000_000
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// user is the Credits wallet of a user of the scenario.
func user(n byte) [32]byte { return [32]byte{0: 0xee, 31: n} }

// evmUser is the Polygon address of a user of the scenario.
func evmUser(n byte) common.Address { return common.Address{0: 0xee, 19: n} }

// ---- the cluster --------------------------------------------------------------------------------

// options of a cluster. The zero value is seven honest relayers, all founders (T 4, majority 4, U 5).
type options struct {
	sim.Options
	// faults is the RELAYER_FAULTS text of a relayer, by index.
	faults map[int]string
	// noGenesisFile: the relayers start with new stores after the genesis, without its file. By default each relayer
	// of set 0 has a store from before the genesis, which it signed, as in production.
	noGenesisFile bool
	genesisByHand bool // as cluster's
	// wire changes what a starting process is wired from (the stress tests: chaos_test.go).
	wire func(*node, *relayer.Deps)
	// noPrime: a restarted relayer has not seen the blocks made while it was away, as in production.
	noPrime bool
	// runSpares: the identities in no set run a relayer too (they apply to be members later).
	runSpares bool
	// claimPayments leaves claim_payments on, as in production: the relayers claim each withdrawal for its user. The
	// scenarios of the spec claim by hand, with the signers and at the time they say.
	claimPayments bool
}

type cluster struct {
	wire    func(*node, *relayer.Deps)
	noPrime bool
	// claimPayments: as options'.
	claimPayments bool
	// founders is how many of the identities the configuration names as founders.
	founders      int
	t             *testing.T
	W             *sim.World
	N             []*node
	noGenesisFile bool
	// genesisByHand puts the genesis file where every relayer that starts looks for it: until S2-4 is repaired one that
	// did not sign it never has it.
	genesisByHand bool
}

type node struct {
	i      int
	c      *cluster
	dir    string
	faults string
	// up: the process runs. A stopped one makes no cycle and serves no file.
	up   bool
	st   *store.Store
	pub  *publish.Publisher
	r    *relayer.Relayer
	logs *logBuffer
}

// newCluster is a world with its relayers, all running and none cycled yet.
func newCluster(t *testing.T, o options) *cluster {
	t.Helper()
	if o.Relayers == 0 {
		o.Relayers = 7
	}
	c := &cluster{t: t, W: sim.NewWorld(o.Options), noGenesisFile: o.noGenesisFile, genesisByHand: o.genesisByHand, founders: o.Relayers,
		wire: o.wire, noPrime: o.noPrime, claimPayments: o.claimPayments}
	n := o.Relayers
	if o.runSpares {
		n += o.Spares
	}
	for i := range n {
		x := &node{i: i, c: c, dir: t.TempDir(), faults: o.faults[i], logs: &logBuffer{}}
		c.N = append(c.N, x)
		x.start()
	}
	t.Cleanup(func() {
		for _, x := range c.N {
			x.stop()
		}
	})
	return c
}

// config is the configuration of production: the defaults of config.Load (max_in_flight and the turns included,
// claim_payments only where the scenario asks for it), with the addresses of the world and the public URL of x.
func (x *node) config() config.Config {
	t, w := x.c.t, x.c.W
	t.Helper()
	empty := filepath.Join(x.dir, "relayer.toml")
	must(t, os.WriteFile(empty, nil, 0o600))
	c, err := config.Load(empty)
	must(t, err)
	key := func(target cert.Target) string { a := w.Address(target); return base58.Encode(a[:]) }
	bridge := w.Bridge()
	c.Contracts = config.ContractsCfg{Registry: base58.Encode(bridge[:]), Bonds: key(cert.TargetBonds),
		Token: key(cert.TargetToken), Mint: key(cert.TargetMint), Custody: key(cert.TargetCustody),
		Exchange: key(cert.TargetExchange), Attest: key(cert.TargetAttest), Tally: key(cert.TargetTally),
		Rewards: key(cert.TargetRewards), Gov: key(cert.TargetGov)}
	c.Polygon.ChainID, c.Polygon.Vault = w.ChainID(), w.VaultAddress().Hex()
	c.Polygon.VaultDeployBlock = deployBlock
	c.Polygon.ClaimPayments = x.c.claimPayments
	c.Publish.Dir, c.Publish.PublicURL = filepath.Join(x.dir, "pub"), url(x.i)
	keys := filepath.Join(x.dir, "keys")
	must(t, os.MkdirAll(keys, 0o700))
	c.Keys = config.KeysCfg{Dir: keys, NodeDataDir: x.dir, InsecureSameUser: true}
	for _, id := range w.Identities[:x.c.founders] {
		c.Relayer.Founders = append(c.Relayer.Founders, base58.Encode(id.NodeWallet[:]))
	}
	return c
}

// start starts x's process: a store (the one it had, if any), a publisher and relayer.New.
func (x *node) start() {
	t, w := x.c.t, x.c.W
	t.Helper()
	if x.up {
		return
	}
	id := w.Identities[x.i]
	set, err := faults.Parse(x.faults)
	must(t, err)
	file := filepath.Join(x.dir, "db", "store.db")
	_, errFile := os.Stat(file)
	fresh := errors.Is(errFile, os.ErrNotExist)
	st, err := store.Open(file, store.Identity{ChainID: w.ChainID(),
		Vault: w.VaultAddress(), Registry: w.Bridge(), NodeWallet: id.NodeWallet})
	must(t, err)
	if fresh || !x.c.noPrime {
		must(t, w.PrimeStore(st, watched))
	}
	cfg := x.config()
	pub, err := publish.New(cfg.Publish.Dir, w.ChainID(), w.Bridge())
	must(t, err)
	if fresh && !x.c.noGenesisFile {
		x.genesisSign(st, pub)
	}
	if x.c.genesisByHand {
		if _, ok, err := pub.GetCert(cert.Genesis, "0"); err != nil || !ok {
			x.c.putGenesis(pub, x.i)
		}
	}
	polygon, err := evm.NewMulti([]evm.Source{w.Source(0), w.Source(1)})
	must(t, err)
	peers := clusterPeers{x.c}
	w.Restart(x.i)
	deps := relayer.Deps{
		DialRemote: func(string) credits.Chain { return w.Chain() },
		Cfg:        cfg, Store: st, Pub: pub, Peers: peers, Own: peers, Ten: w.Ten(x.i), Chain: w.Chain(),
		Polygon: polygon, Vault: w.VaultReader(), Submitter: w.Submitter(x.i), NodeWallet: id.NodeWallet,
		Signer: id.Signer, Clock: w.Clock, Seed: int64(x.i + 1), Faults: set, Version: "0.1.0",
		Log: slog.New(slog.NewTextHandler(x.logs, &slog.HandlerOptions{Level: slog.LevelWarn})),
		// no deadline of a step fires: a cycle waits for every step, so a run is the same on a loaded machine
		After: func(time.Duration) <-chan time.Time { return nil },
	}
	if x.c.wire != nil {
		x.c.wire(x, &deps)
	}
	r, err := relayer.New(deps)
	must(t, err)
	x.st, x.pub, x.r, x.up = st, pub, r, true
}

// genesisSign is what `relayer genesis-sign` does on a new store, before the relayer first runs. A relayer that is in
// no set of the genesis has nothing to sign: it gets the genesis from a member.
func (x *node) genesisSign(st *store.Store, pub *publish.Publisher) {
	t, w := x.c.t, x.c.W
	t.Helper()
	f := w.GenesisFact()
	values, set0, err := loops.DecodeGenesis(f)
	must(t, err)
	signer := w.Identities[x.i].Signer
	if !slices.ContainsFunc(set0, func(m cert.Member) bool { return m.Signer == signer.Address() }) {
		return
	}
	must(t, loops.SignGenesis(loops.GenesisKeys{Store: st, Pub: pub, Signer: signer, ChainID: w.ChainID(),
		Bridge: w.Bridge(), Own: func() (publish.CertFile, bool, error) { return publish.CertFile{}, false, nil }},
		loops.GenesisDoc{Fact: f, Values: values, Set0: set0}))
}

// stop ends x's process; its store and files stay.
func (x *node) stop() {
	if !x.up {
		return
	}
	x.up = false
	x.r.Close()
	must(x.c.t, x.st.Close())
}

// restartWith stops x and starts it again with these faults ("" is honest).
func (x *node) restartWith(f string) {
	x.c.t.Helper()
	x.stop()
	x.faults = f
	x.start()
}

func (x *node) cycle() {
	x.c.t.Helper()
	must(x.c.t, x.r.Cycle(ctx))
}

func (x *node) alarm(name string) bool { return x.up && slices.Contains(x.r.Alarms(), name) }

func (x *node) wallet() [32]byte       { return x.c.W.Identities[x.i].NodeWallet }
func (x *node) signer() common.Address { return x.c.W.Identities[x.i].Signer.Address() }

func (c *cluster) stop(ids ...int) {
	for _, i := range ids {
		c.N[i].stop()
	}
}

func (c *cluster) start(ids ...int) {
	c.t.Helper()
	for _, i := range ids {
		c.N[i].start()
	}
}

// ---- time ---------------------------------------------------------------------------------------

// step is one round: a cycle of every running relayer, then the round's time.
func (c *cluster) step() {
	c.t.Helper()
	for _, x := range c.N {
		if x.up {
			x.cycle()
		}
	}
	c.W.Advance(round)
}

// run is n rounds.
func (c *cluster) run(n int) {
	c.t.Helper()
	for range n {
		c.step()
	}
}

// until runs rounds until cond holds, at most max of them.
func (c *cluster) until(what string, max int, cond func() bool) {
	c.t.Helper()
	for range max {
		if cond() {
			return
		}
		c.step()
	}
	if !cond() {
		c.dump()
		c.t.Fatalf("after %d rounds: not %s", max, what)
	}
}

// jump moves the time on by d, as if every relayer's block watch had seen the blocks in between.
func (c *cluster) jump(d time.Duration) {
	c.t.Helper()
	c.W.Advance(d)
	for _, x := range c.N {
		if x.up {
			must(c.t, c.W.PrimeStore(x.st, watched))
		}
	}
}

// firstVaultView moves on to the first full hour after the vault's deploy and runs until Bonds holds a view of it. The
// hour the world starts in began before the vault: it has no view, and what needs one (withdrawing a bond) waits.
func (c *cluster) firstVaultView() {
	c.t.Helper()
	const hour = int64(time.Hour / time.Millisecond)
	now := c.W.NowMs()
	c.jump(time.Duration((now/hour+1)*hour-now)*time.Millisecond + time.Minute)
	c.until("Bonds holds a vault view", 30, func() bool {
		_, _, err := c.W.Bonds(0).VaultView(ctx)
		return err == nil
	})
}

// dump logs what a failure needs: the alarms, the last refusal of a contract and the last warnings of each relayer.
func (c *cluster) dump() {
	c.t.Helper()
	c.t.Log("last refusal:", c.W.LastRefusal())
	for _, x := range c.N {
		if !x.up {
			c.t.Logf("relayer %d: stopped", x.i)
			continue
		}
		c.t.Logf("relayer %d: alarms %v\n%s", x.i, x.r.Alarms(), x.logs.tail(8))
	}
}

// publishFirst cycles only the relayers ids until each publishes a claim: the others then find the claims when they
// first read their peers' indexes (they read one once an hour).
func (c *cluster) publishFirst(ids ...int) {
	c.t.Helper()
	for range 4 {
		for _, i := range ids {
			c.N[i].cycle()
		}
		c.W.Advance(round)
	}
	for _, i := range ids {
		list, err := c.N[i].pub.ClaimIndex()
		must(c.t, err)
		if len(list) == 0 {
			c.dump()
			c.t.Fatalf("relayer %d published no claim", i)
		}
	}
}

// ---- what a scenario reads ----------------------------------------------------------------------

// failed says that x's watchdog has logged a failure of check.
func (x *node) failed(check string) bool {
	return strings.Contains(x.logs.String(), "check="+check+" ")
}

// paused says whether Token is paused.
func (c *cluster) paused() bool { return c.W.PauseState().Kind != 0 }

// applied counts the relays (Mint: mint calls) of type ty that a contract applied.
func (c *cluster) applied(ty cert.Type) (n int) {
	for _, r := range c.W.Relays(ty) {
		if r.Outcome == "applied" {
			n++
		}
	}
	return n
}

// appliedTo are the indexes of the relayers whose relay of type ty the contract target applied.
func (c *cluster) appliedTo(ty cert.Type, target cert.Target) (submitters []int) {
	for _, r := range c.W.Relays(ty) {
		if r.Outcome == "applied" && r.Target == target {
			submitters = append(submitters, r.Submitter)
		}
	}
	return submitters
}

// balance is the csUSDC of a wallet in Token.
func (c *cluster) balance(wallet [32]byte) units.CsUSDC {
	c.t.Helper()
	v, err := c.W.Token(0).BalanceOf(ctx, wallet)
	must(c.t, err)
	return v
}

// ---- a user -------------------------------------------------------------------------------------

// fund deposits amt for wallet and runs until Token has credited it.
func (c *cluster) fund(wallet [32]byte, amt units.CsUSDC) (deposit uint64) {
	c.t.Helper()
	deposit = c.W.Deposit(wallet, amt, 0)
	c.until("credited deposit "+strconv.FormatUint(deposit, 10), 30, func() bool { return c.W.Credited(deposit) })
	return deposit
}

// claimFiles are the claims of withdrawal id that the running relayers publish, one per signer.
func (c *cluster) claimFiles(id uint64) (out []publish.ClaimFile) {
	c.t.Helper()
	for _, x := range c.N {
		if !x.up {
			continue
		}
		f, ok, err := x.pub.GetClaim(id)
		must(c.t, err)
		if ok {
			out = append(out, f)
		}
	}
	return out
}

// pay is a user's claim on the vault with the signatures the relayers publish. It answers the vault's refusal.
func (c *cluster) pay(id uint64) error {
	c.t.Helper()
	files := c.claimFiles(id)
	// as the claim page does: only the signatures of the vault's present set
	set := c.W.VaultSigners()
	files = slices.DeleteFunc(files, func(f publish.ClaimFile) bool { return !set[common.HexToAddress(f.Signer)] })
	if len(files) == 0 {
		return errors.New("no claim is published")
	}
	sort.Slice(files, func(i, j int) bool {
		a, b := common.HexToAddress(files[i].Signer), common.HexToAddress(files[j].Signer)
		return bytes.Compare(a[:], b[:]) < 0
	})
	f := files[0]
	amount, ok := new(big.Int).SetString(f.Amount, 10)
	if !ok {
		c.t.Fatalf("withdrawal %d: amount %q", id, f.Amount)
	}
	claim := eip712.Claim{WithdrawalID: id, Kind: f.Kind, To: common.HexToAddress(f.To),
		Amount: amount, Fallback: common.HexToAddress(f.Fallback)}
	copy(claim.CreditsTo[:], hexutil.MustDecode(f.CreditsTo))
	var sigs [][65]byte
	for _, x := range files {
		if x.ClaimHash != f.ClaimHash {
			c.t.Fatalf("withdrawal %d: two claims are published: %+v and %+v", id, f, x)
		}
		sigs = append(sigs, [65]byte(hexutil.MustDecode(x.Signature)))
	}
	return c.W.Claim(claim, sigs)
}

// do is the operator of relayer i: it prepares op on the control service and executes it, signing with the Polygon
// wallet what the plan asks to be signed.
func (c *cluster) do(i int, op control.Op) control.Result {
	c.t.Helper()
	s := c.operator(c.N[i])
	p, err := s.Prepare(ctx, op)
	must(c.t, err)
	var sig []byte
	if len(p.TypedData) > 0 {
		sig, err = signTyped(c.W.Identities[i].Wallet, p.TypedData)
		must(c.t, err)
	}
	r, err := s.Execute(ctx, p.ID, sig)
	must(c.t, err)
	if r.Refusal != nil {
		c.t.Fatalf("relayer %d, %s: refused %+v (%s)", i, op.Kind, r.Refusal, c.W.LastRefusal())
	}
	return r
}

// operator is the control service of x as its operator meets it: the guard of a running relayer has run within the
// last seconds, while the simulated clock jumps by more than a verdict lasts between a cycle and a command.
func (c *cluster) operator(x *node) *control.Service {
	c.t.Helper()
	if err := x.r.GuardRun(ctx); err != nil {
		c.t.Log("guard before an operator's command:", err)
	}
	return control.NewService(x.r, control.Options{})
}

// signTyped is the signature of k, as a wallet's, over the typed data.
func signTyped(k *keys.ECKey, data []byte) ([]byte, error) {
	var td apitypes.TypedData
	if err := json.Unmarshal(data, &td); err != nil {
		return nil, err
	}
	hash, _, err := apitypes.TypedDataAndHash(td)
	if err != nil {
		return nil, err
	}
	sig, err := k.SignDigest([32]byte(hash))
	return sig[:], err
}

// slashByHand proves a claim that relayer of signed for a payment Custody never recorded and relays its FalseClaim
// with the signature of every relayer, of's too.
func (c *cluster) slashByHand(of int) {
	c.t.Helper()
	to := c.W.Identities[0].Submitter.Address()
	id := uint64(1000 + of)
	claim := eip712.Claim{WithdrawalID: id, To: to, Amount: big.NewInt(1)}
	falseID, err := c.W.Custody(0).ProveFalseSignature(ctx, contracts.Proof{ID: id, To: to, Amount: 1,
		Sig: c.W.SignClaim(claim, of)[0]})
	must(c.t, err)
	rec, ok, err := c.W.Custody(0).FalseClaim(ctx, falseID)
	must(c.t, err)
	if !ok {
		c.t.Fatal("no false claim", falseID)
	}
	all := make([]int, len(c.N))
	for i := range all {
		all[i] = i
	}
	_, err = c.W.Bonds(0).Relay(ctx, c.W.Sign(rec.Fact(), all...))
	must(c.t, err)
}

// ---- peers and logs -----------------------------------------------------------------------------

// url is the signatureUrl the sim's Registry holds for relayer i.
func url(i int) string { return "https://relayer" + strconv.Itoa(i) + ".example/sig" }

var errUnreachable = errors.New("acceptance: the relayer does not answer")

// clusterPeers serves the files of the relayer of a URL, of a running one.
type clusterPeers struct{ c *cluster }

func (p clusterPeers) pub(base string) (*publish.Publisher, error) {
	for _, x := range p.c.N {
		if url(x.i) == base {
			if !x.up {
				return nil, errUnreachable
			}
			return x.pub, nil
		}
	}
	return nil, publish.ErrPeerNotFound
}

func found[T any](v T, ok bool, err error) (T, error) {
	if err == nil && !ok {
		err = publish.ErrPeerNotFound
	}
	return v, err
}

func (p clusterPeers) Cert(_ context.Context, base string, t cert.Type, key string) (publish.CertFile, error) {
	pub, err := p.pub(base)
	if err != nil {
		return publish.CertFile{}, err
	}
	return found(pub.GetCert(t, key))
}

func (p clusterPeers) Open(_ context.Context, base string, t cert.Type) ([]publish.OpenSig, error) {
	pub, err := p.pub(base)
	if err != nil {
		return nil, err
	}
	return found(pub.GetOpen(t))
}

func (p clusterPeers) Claim(_ context.Context, base string, id uint64) (publish.ClaimFile, error) {
	pub, err := p.pub(base)
	if err != nil {
		return publish.ClaimFile{}, err
	}
	return found(pub.GetClaim(id))
}

func (p clusterPeers) ClaimIndex(_ context.Context, base string) ([]uint64, error) {
	pub, err := p.pub(base)
	if err != nil {
		return nil, err
	}
	return pub.ClaimIndex()
}

func (p clusterPeers) Archive(_ context.Context, base, source string, id uint64) (publish.ArchiveFile, error) {
	pub, err := p.pub(base)
	if err != nil {
		return publish.ArchiveFile{}, err
	}
	return found(pub.GetArchive(source, id))
}

func (p clusterPeers) Update(_ context.Context, base, kind string, nonce uint64) (publish.UpdateFile, error) {
	pub, err := p.pub(base)
	if err != nil {
		return publish.UpdateFile{}, err
	}
	return found(pub.GetUpdate(kind, nonce))
}

// logBuffer keeps the warnings and errors of one relayer, the last logKept bytes of them at least, and counts the bytes
// of all of them by their message.
type logBuffer struct {
	mu   sync.Mutex
	b    bytes.Buffer
	said map[string]*logCount
}

type logCount struct {
	n, bytes int
	first    string
}

const logKept = 16 << 20

var logMessage = regexp.MustCompile(`msg=("[^"]*"|\S+)(?: step=(\S+))?`)

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.said == nil {
		b.said = map[string]*logCount{}
	}
	what := string(logMessage.Find(p))
	c := b.said[what]
	if c == nil {
		c = &logCount{first: fmt.Sprintf("%.700s", p)}
		b.said[what] = c
	}
	c.n++
	c.bytes += len(p)
	if b.b.Len() > 2*logKept {
		rest := b.b.Bytes()[b.b.Len()-logKept:]
		rest = bytes.Clone(rest[bytes.IndexByte(rest, '\n')+1:])
		b.b = bytes.Buffer{}
		b.b.Write(rest)
	}
	return b.b.Write(p)
}

// most is what was said with the most bytes: n messages, each with its first line.
func (b *logBuffer) most(n int) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	keys := make([]string, 0, len(b.said))
	for k := range b.said {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(x, y string) int { return b.said[y].bytes - b.said[x].bytes })
	var out strings.Builder
	for _, k := range keys[:min(n, len(keys))] {
		c := b.said[k]
		fmt.Fprintf(&out, "%d lines, %d KB: %s\n", c.n, c.bytes>>10, c.first)
	}
	return out.String()
}

// total is the bytes of all that was said, kept or not.
func (b *logBuffer) total() (n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.said {
		n += c.bytes
	}
	return n
}

// size is the memory it holds.
func (b *logBuffer) size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Cap()
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func (b *logBuffer) tail(n int) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	lines := strings.Split(strings.TrimRight(b.b.String(), "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}
