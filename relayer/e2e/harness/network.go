// The network mode (plan Task 40): the same bridge and relayers on the private network of real Credits nodes that
// ci/testnet/run.sh of CreditsCommunity/node runs, instead of the harness node. Only ever that network: it starts from
// block 0 and listens on loopback; the deployer is the wallet run.sh generated for its last node.

package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apache/thrift/lib/go/thrift"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	// maxTestHead is deploy10.py's TEST_CHAIN_MAX_BLOCK: a chain above it is a live one.
	maxTestHead = 5_000_000
	// What a founder gets on the network: the deployer holds the 60,000 CS fund.py gave a node, not millions. The
	// delegations are far below D's 500,000: the harness attests D for the founders (bootstrapNetwork), and they are
	// there so that the relayers read real delegation records.
	netNodeCS = 2_500 * cs
)

var netDonations = [2]units.CS{100 * cs, 50 * cs}

// network is what the network mode adds to an Env.
type network struct {
	apis    []string // of n1..nN
	runWork string   // run.sh's work directory
	watched int      // the node run.sh's restart test stops

	mu     sync.Mutex
	events []NodeEvent
}

// NodeEvent is the watched node's API going away (Up false) or coming back.
type NodeEvent struct {
	At time.Time `json:"at"`
	Up bool      `json:"up"`
}

func networkAPIs(nodes int) []string {
	out := []string{"127.0.0.1:9090"}
	for i := 2; i <= nodes; i++ {
		out = append(out, "127.0.0.1:"+strconv.Itoa(9100+i))
	}
	return out
}

// nodeAPI is the node relayer i uses and names in Registry.
func (e *Env) nodeAPI(i int) string {
	if e.net == nil {
		return e.Credits.Addr
	}
	return e.net.apis[i%len(e.net.apis)]
}

func testChain(head int64) error {
	if head < 0 || head > maxTestHead {
		return fmt.Errorf("the node's last block is %d: not a private test network, nothing is sent", head)
	}
	return nil
}

// attachNetwork takes the place of startNode: run.sh's network is already running and funded.
func (e *Env) attachNetwork(ctx context.Context) error {
	runWork := os.Getenv("E2E_NET_WORK")
	nodes, err := strconv.Atoi(os.Getenv("E2E_NET_NODES"))
	if err != nil || nodes < 3 || nodes > 61 || !filepath.IsAbs(runWork) {
		return errors.New("E2E_NET_WORK (run.sh's work directory) and E2E_NET_NODES must be set (credits_hook.py does)")
	}
	e.net = &network{apis: networkAPIs(nodes), runWork: runWork, watched: nodes}
	e.Nodes = nodes
	node := credits.Dial(e.net.apis[0], 2*time.Minute)
	sync, err := node.Sync(ctx)
	if err != nil {
		return err
	}
	if err := testChain(sync.LastBlock); err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(runWork, fmt.Sprintf("n%d", nodes), "NodePrivate.txt"))
	if err != nil {
		return err
	}
	keyFile := filepath.Join(e.Work, "deployer.key")
	if err := os.WriteFile(keyFile, raw, 0o600); err != nil {
		return err
	}
	if e.Master, err = keys.LoadNodeKey(keyFile); err != nil {
		return err
	}
	for i := range e.Relayers {
		f := e.newFounder(i)
		if e.opts.users != nil {
			f.user = e.opts.users[i]
		}
		e.founders = append(e.founders, f)
	}
	e.Credits = &Credits{Node: node, Addr: e.net.apis[0], Master: e.Master, confirm: true}
	go e.watchNode(ctx)
	return nil
}

func (e *Env) watchNode(ctx context.Context) {
	addr := e.net.apis[e.net.watched-1]
	up := true
	for ctx.Err() == nil {
		c, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err == nil {
			_ = c.Close()
		}
		if now := err == nil; now != up {
			up = now
			e.log("node %d: API up %t", e.net.watched, up)
			e.net.mu.Lock()
			e.net.events = append(e.net.events, NodeEvent{At: time.Now(), Up: up})
			e.net.mu.Unlock()
		}
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

// NodeEvents is what was seen of the node run.sh's restart test stops.
func (e *Env) NodeEvents() []NodeEvent {
	e.net.mu.Lock()
	defer e.net.mu.Unlock()
	return append([]NodeEvent(nil), e.net.events...)
}

// NodeAPIs are the public APIs of the network's nodes.
func (e *Env) NodeAPIs() []string { return append([]string(nil), e.net.apis...) }

// RunWork is run.sh's work directory.
func (e *Env) RunWork() string { return e.net.runWork }

// received waits for a transfer the node has taken: a real node answers before the block.
func (c *Credits) received(ctx context.Context, to [32]byte, want units.CS) error {
	return poll(ctx, 2*time.Minute, "a transfer to arrive", func() (bool, error) {
		got, err := c.Node.Balance(ctx, to)
		return err == nil && got >= want, err
	})
}

// StateHashes are the hashes of the contract's state on every node ("absent" where there is none).
func (e *Env) StateHashes(ctx context.Context, contract string) ([]string, error) {
	address, err := Key(contract)
	if err != nil {
		return nil, err
	}
	var out []string
	for i := range e.net.apis {
		var r *api.SmartContractGetResult_
		err := e.raw(ctx, i, func(c *api.APIClient) (err error) {
			r, err = c.SmartContractGet(ctx, address[:])
			return err
		})
		switch {
		case err != nil:
			out = append(out, "unreachable")
		case r.Status == nil || r.Status.Code != 0 || r.SmartContract == nil:
			out = append(out, "absent")
		default:
			h := sha256.Sum256(r.SmartContract.ObjectState)
			out = append(out, hex.EncodeToString(h[:8]))
		}
	}
	return out, nil
}

// SameState waits until every node holds the contract with one state.
func (e *Env) SameState(ctx context.Context, timeout time.Duration, contract string) (string, error) {
	var hash string
	err := e.wait(ctx, timeout, "one state of "+contract+" on every node", func() (bool, error) {
		got, err := e.StateHashes(ctx, contract)
		if err != nil {
			return false, err
		}
		for _, h := range got {
			if h == "absent" || h == "unreachable" || h != got[0] {
				return false, fmt.Errorf("states %v", got)
			}
		}
		hash = got[0]
		return true, nil
	})
	return hash, err
}

// Contracts10 are the ten addresses in the order they are deployed.
func (e *Env) Contracts10() []string {
	c := e.Contracts
	return []string{c.Registry, c.Bonds, c.Token, c.Mint, c.Custody, c.Exchange, c.Attest, c.Tally, c.Gov, c.Rewards}
}

func (e *Env) sameStates(ctx context.Context, addresses ...string) error {
	for _, a := range addresses {
		if a == "" {
			continue
		}
		if _, err := e.SameState(ctx, 5*time.Minute, a); err != nil {
			return err
		}
	}
	return nil
}

// bootEntries is what an applicant of nodeWallet attests: every condition of every other applicant true.
func bootEntries(applicants []contracts.Relayer, nodeWallet [32]byte) []cert.BootEntry {
	var out []cert.BootEntry
	for _, r := range applicants {
		x := cert.BootEntry{RelayerID: r.ID}
		if r.NodeWallet != nodeWallet {
			x.D, x.T, x.F, x.B = cert.True, cert.True, cert.True, cert.True
		}
		out = append(out, x)
	}
	return out
}

// bootstrapNetwork takes the place of bootstrap. A chain that starts today has no block of the 30 days before today,
// so the trusted condition of every applicant is false until tomorrow (and seven relayers have only five nodes): the
// relayers withhold their BootstrapConditions and the harness sends, with each founder's keys, the rows that say all
// four are true, while the relayers run. activateBootstrap is the relayers' own: they send it once every applicant is
// qualified, so set 0 is all the founders.
func (e *Env) bootstrapNetwork(ctx context.Context) error {
	for i := range e.Relayers {
		if err := e.StartRelayer(i, "withhold=BootstrapConditions", ""); err != nil {
			return err
		}
	}
	applicants, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return err
	}
	if len(applicants) != len(e.founders) {
		return fmt.Errorf("Registry holds %d applicants, not %d", len(applicants), len(e.founders))
	}
	if err := e.ownBootRows(ctx); err != nil {
		return err
	}
	bridge, err := Key(e.Contracts.Registry)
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
	for i, f := range e.founders {
		signers, err := e.signerKeys(ctx, []int{i})
		if err != nil {
			return err
		}
		fact, err := cert.NewBootstrapConditions(uint64(head.TimeMs/86_400_000), bootEntries(applicants, f.node.Public()))
		if err != nil {
			return err
		}
		sigs, err := signAll(signers, cert.Digest(chainID, fact, bridge, common.Address{}))
		if err != nil {
			return err
		}
		registry := contracts.NewRegistry(e.Credits.Node, f.node, bridge, maxFee)
		// the founder's relayer sends from the same wallet: a row that the nodes refuse beside its call is sent again
		var sent, over bool
		for try := 1; !sent && !over; try++ {
			r, err := registry.Relay(ctx, cert.Signed{Fact: fact, Sigs: sigs})
			if sent = err == nil && (r.Delivered() || r.Final()); sent {
				break
			}
			// after the fifth row every applicant is qualified, and a relayer may already have activated the bootstrap
			state, serr := e.registryState(ctx)
			if over = serr == nil && state != "Bootstrap"; over {
				break
			}
			err = fmt.Errorf("BootstrapConditions of relayer %d (%s): answer %q: %v", i+1,
				crypto.PubkeyToAddress(signers[0].PublicKey), r.Answer, errors.Join(err, serr))
			if try == 3 {
				return err
			}
			e.log("try %d: %v", try, err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Second):
			}
		}
		if over {
			break
		}
	}
	err = e.wait(ctx, 8*time.Minute, "Registry to reach AwaitingVault", func() (bool, error) {
		state, err := e.registryState(ctx)
		return state == "AwaitingVault", err
	})
	if err != nil {
		return err
	}
	founders, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return err
	}
	for _, r := range founders {
		if r.Status != contracts.RelayerActive {
			return fmt.Errorf("applicant %d is not a founder: set 0 was recorded without it", r.ID)
		}
	}
	if err := e.deploy(ctx, "wave2", "REGISTRY_KEY="+e.Contracts.Registry); err != nil {
		return err
	}
	return e.sameStates(ctx, e.Contracts10()...)
}

// Outcome is what the node answered to a call, whatever it answered.
func (e *Env) Outcome(ctx context.Context, from Wallet, contract, method string,
	params ...*general.Variant) (credits.SendResult, error) {
	to, err := Key(contract)
	if err != nil {
		return credits.SendResult{}, err
	}
	return e.Credits.Node.Send(ctx, from, func(id uint64) (*api.Transaction, error) {
		return credits.NewCall(from, id, to, method, params, maxFee, time.Now())
	})
}

// uncertain is the watch's store, in memory.
type uncertain struct {
	mu     sync.Mutex
	hashes map[int64][]byte
	seq    int64
}

func (u *uncertain) BlockHash(seq int64) ([]byte, bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	h, ok := u.hashes[seq]
	return h, ok, nil
}

func (u *uncertain) PutBlockHash(seq int64, hash []byte) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.hashes[seq] = hash
	return nil
}

func (u *uncertain) PruneBelow(seq int64) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	for k := range u.hashes {
		if k < seq {
			delete(u.hashes, k)
		}
	}
	return nil
}

func (u *uncertain) UncertainSeq() (int64, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.seq, nil
}

func (u *uncertain) SetUncertainSeq(seq int64) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.seq = max(u.seq, seq)
	return nil
}

// BlockWatch is what the relayers' block watch sees of node 1 between two calls of its stop.
type BlockWatch struct {
	Updates   int     `json:"updates"`
	Failed    int     `json:"failed"`
	Uncertain []int64 `json:"uncertainBlocks"` // each new "last uncertain block" after the first
}

// WatchBlocks runs the relayers' block watch on node 1 until stop, which says what it saw.
func (e *Env) WatchBlocks(ctx context.Context) (stop func() BlockWatch) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	watch := credits.NewWatch(e.Credits.Node, &uncertain{hashes: map[int64][]byte{}}, 3, 100, time.Now)
	var out BlockWatch
	go func() {
		defer close(done)
		last := int64(-1)
		for ctx.Err() == nil {
			h, err := watch.Update(ctx)
			switch {
			case err != nil:
				out.Failed++
			case last < 0:
				out.Updates, last = out.Updates+1, h.LastUncertain
			default:
				out.Updates++
				if h.LastUncertain != last {
					last = h.LastUncertain
					out.Uncertain = append(out.Uncertain, last)
				}
			}
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	}()
	return func() BlockWatch {
		cancel()
		<-done
		return out
	}
}

// Network says whether the bridge is on real nodes.
func (e *Env) Network() bool { return e.net != nil }

// ClassHashes are the sha256_classes of the builds of the replayed contracts.
func (e *Env) ClassHashes() (map[string]string, error) { return classHashes(e.Work) }

// ExecutorJar and JDK are the ones the relayers replay on.
func (e *Env) ExecutorJar() (jar, jdk string) { return e.opts.jar, e.opts.jdk }

// RunningRelayers are the indexes of the relayers that run now.
func (e *Env) RunningRelayers() []int {
	var out []int
	for i, p := range e.Relayers {
		if p != nil && p.Running() {
			out = append(out, i)
		}
	}
	return out
}

// LogLines are the lines of relayer i's log that hold text.
func (e *Env) LogLines(i int, text string) ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(e.Work, "logs", fmt.Sprintf("r%d.log", i+1)))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, text) {
			out = append(out, line)
		}
	}
	return out, nil
}

// SendRaw hands node 1 the call of from with the inner id as given, past the client's own allocator, and returns the
// node's status.
func (e *Env) SendRaw(ctx context.Context, from Wallet, inner uint64, contract, method string,
	params ...*general.Variant) (int8, string, error) {
	to, err := Key(contract)
	if err != nil {
		return 0, "", err
	}
	tx, err := credits.NewCall(from, inner, to, method, params, maxFee, time.Now())
	if err != nil {
		return 0, "", err
	}
	var r *api.TransactionFlowResult_
	err = e.raw(ctx, 0, func(c *api.APIClient) (err error) {
		r, err = c.TransactionFlow(ctx, tx)
		return err
	})
	if err != nil {
		return 0, "", err
	}
	return r.Status.Code, r.Status.Message, nil
}

// LastInnerID is the highest inner id node 1 knows of the wallet.
func (e *Env) LastInnerID(ctx context.Context, wallet [32]byte) (uint64, error) {
	var last int64
	err := e.raw(ctx, 0, func(c *api.APIClient) error {
		r, err := c.WalletTransactionsCountGet(ctx, wallet[:])
		if err == nil {
			last = int64(r.LastTransactionInnerId)
		}
		return err
	})
	return uint64(max(last, 0)), err
}

// raw is one request to node i on a connection of its own.
func (e *Env) raw(ctx context.Context, i int, request func(*api.APIClient) error) error {
	trans := thrift.NewTBufferedTransport(thrift.NewTSocketConf(e.net.apis[i],
		&thrift.TConfiguration{ConnectTimeout: 10 * time.Second, SocketTimeout: 3 * time.Minute}), 4096)
	if err := trans.Open(); err != nil {
		return err
	}
	defer trans.Close()
	p := thrift.NewTBinaryProtocolConf(trans, &thrift.TConfiguration{})
	return request(api.NewAPIClient(thrift.NewTStandardClient(p, p)))
}

// Chain is node 1 as a relayer reads it.
func (e *Env) Chain() *credits.Node { return e.Credits.Node }
