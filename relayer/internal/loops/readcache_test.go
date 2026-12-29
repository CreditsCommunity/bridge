package loops_test

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/thrift/lib/go/thrift"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// stateNode is a node in the process for one contract of the sim: its state is the contract's channel ends as they are
// now, and so is the answer of the getter it runs.
type stateNode struct {
	api.API
	head func() int64
	of   contracts.Common
	runs atomic.Int64
}

func (s *stateNode) SyncStateGet(context.Context) (*api.SyncStateResult_, error) {
	return syncedAt(s.head()), nil
}

func syncedAt(head int64) *api.SyncStateResult_ {
	return &api.SyncStateResult_{Status: &general.APIResponse{}, LastBlock: head, CurrRound: head}
}

// headOf is the head of the world's chain.
func headOf(c *wdCluster) func() int64 {
	return func() int64 {
		s, err := c.W.Chain().Sync(ctx)
		if err != nil {
			panic(err)
		}
		return s.LastBlock
	}
}

// synced is a round of node for a step of head head, the node's head read first as a watch does.
func synced(t *testing.T, node *credits.Node, head int64) context.Context {
	t.Helper()
	_, err := node.Sync(ctx)
	must(t, err)
	of := node.Round(ctx, head)
	if _, ok := credits.RoundOf(of); !ok {
		t.Fatal("no round")
	}
	return of
}

func (s *stateNode) text() (string, *general.APIResponse) {
	ends, err := s.of.Channels(context.Background())
	if err != nil {
		return "", &general.APIResponse{Code: 1, Message: err.Error()}
	}
	text, err := json.Marshal(ends)
	if err != nil {
		return "", &general.APIResponse{Code: 1, Message: err.Error()}
	}
	return string(text), &general.APIResponse{}
}

func (s *stateNode) SmartContractGet(context.Context, general.Address) (*api.SmartContractGetResult_, error) {
	text, status := s.text()
	return &api.SmartContractGetResult_{Status: status, SmartContract: &api.SmartContract{ObjectState: []byte(text)}}, nil
}

func (s *stateNode) TransactionFlow(context.Context, *api.Transaction) (*api.TransactionFlowResult_, error) {
	s.runs.Add(1)
	text, status := s.text()
	return &api.TransactionFlowResult_{Status: status, ID: &api.TransactionId{}, Fee: &general.Amount{},
		SmartContractResult_: credits.VString(text)}, nil
}

// serve gives a client of s, with the read cache.
func serve(t *testing.T, s api.API) *credits.Node {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	var (
		mu    sync.Mutex
		conns []net.Conn
		wg    sync.WaitGroup
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer c.Close()
				trans := thrift.NewTBufferedTransport(thrift.NewTSocketFromConnConf(c, nil), 4096)
				proto := thrift.NewTBinaryProtocolConf(trans, nil)
				p := api.NewAPIProcessor(s)
				for {
					if ok, err := p.Process(context.Background(), proto, proto); !ok || err != nil {
						return
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		l.Close()
		<-done
		mu.Lock()
		for _, c := range conns {
			c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	n := credits.Dial(l.Addr().String(), 5*time.Second)
	n.EnableReadCache(contracts.RolledBackBlocks)
	return n
}

// cachedBonds is Bonds whose channel ends, where the watchdog counts the slashes, are read through a node with the
// read cache.
type cachedBonds struct {
	contracts.Bonds
	node *credits.Node
	addr [32]byte
}

func (b cachedBonds) Channels(ctx context.Context) (ends []contracts.ChannelEnd, err error) {
	v, err := b.node.Read(ctx, [32]byte{1}, b.addr, "getChannels")
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal([]byte(v.GetVString()), &ends)
	return ends, err
}

// round is one cycle of the watchdog of e, a confirmation depth after the one before, its reads through node marked
// as the relayer marks each run of a step.
func (c *wdCluster) round(t *testing.T, e *env, node *credits.Node) {
	t.Helper()
	c.jump(t, 20*time.Second)
	token := c.W.Address(cert.TargetToken)
	e.L.Cfg.Contracts.Token = base58.Encode(token[:])
	must(t, e.L.Refresh(ctx))
	of := synced(t, node, e.L.Health.Head)
	must(t, e.L.Refresh(of))
	must(t, loops.WatchdogStep(of, e.L))
}

// A slash made from a false claim that Custody never recorded, landed between two rounds of the watchdog, is seen in
// the next one with the read cache on.
func TestFalseClaimBetweenRoundsSeenWithReadCache(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	stub := &stateNode{of: e.L.Ten.Bonds, head: headOf(c)}
	node := serve(t, stub)
	e.L.Ten.Bonds = cachedBonds{e.L.Ten.Bonds, node, c.W.Address(cert.TargetBonds)}
	c.round(t, e, node)
	c.round(t, e, node)
	e.healthyWatch(t)
	runs := stub.runs.Load()
	c.round(t, e, node)
	e.healthyWatch(t)
	if runs == 0 || stub.runs.Load() == runs {
		t.Fatal("a round takes what an earlier one read", runs, stub.runs.Load())
	}
	c.fabricated(t)
	c.round(t, e, node)
	c.round(t, e, node)
	if !slices.Contains(checksOf(t, e), "fabricated-slash") || c.pauseKind() == 0 {
		t.Fatalf("%v runs %d %d", e.L.Alarms, runs, stub.runs.Load())
	}
}

// answering is a node whose contract stays at one state while its getter answers what answer says of its n-th run: a
// wrong executor, or a block removed while the getter ran.
type answering struct {
	api.API
	runs   atomic.Int64
	answer func(n int64) string
	head   func() int64
	state  atomic.Int64
}

func (s *answering) SyncStateGet(context.Context) (*api.SyncStateResult_, error) {
	return syncedAt(s.head()), nil
}

func (s *answering) SmartContractGet(context.Context, general.Address) (*api.SmartContractGetResult_, error) {
	return &api.SmartContractGetResult_{Status: &general.APIResponse{},
		SmartContract: &api.SmartContract{ObjectState: []byte(strconv.FormatInt(s.state.Load(), 10) + " state")}}, nil
}

func (s *answering) TransactionFlow(context.Context, *api.Transaction) (*api.TransactionFlowResult_, error) {
	return &api.TransactionFlowResult_{Status: &general.APIResponse{}, ID: &api.TransactionId{}, Fee: &general.Amount{},
		SmartContractResult_: credits.VString(s.answer(s.runs.Add(1)))}, nil
}

// cachedSupply is Token whose total supply is read through a node with the read cache.
type cachedSupply struct {
	contracts.Token
	node *credits.Node
}

func (c cachedSupply) TotalSupply(ctx context.Context) (supply units.CsUSDC, err error) {
	v, err := c.node.Read(ctx, [32]byte{1}, [32]byte{7}, "totalSupply")
	if err != nil {
		return 0, err
	}
	err = json.Unmarshal([]byte(v.GetVString()), &supply)
	return supply, err
}

// One wrong answer, the right ones after it: the suspicion is not confirmed by the first one given again.
func TestOneWrongAnswerIsNotConfirmedByTheReadCache(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	real, err := e.L.Ten.Token.TotalSupply(ctx)
	must(t, err)
	stub := &answering{head: headOf(c), answer: func(n int64) string {
		if n == 1 {
			return strconv.FormatInt(int64(real)+1_000_000_000_000, 10)
		}
		return strconv.FormatInt(int64(real), 10)
	}}
	node := serve(t, stub)
	e.L.Ten.Token = cachedSupply{e.L.Ten.Token, node}
	c.round(t, e, node)
	if e.L.WatchdogOK || stub.runs.Load() != 1 {
		t.Fatal("the wrong answer is no suspicion", e.L.Alarms, stub.runs.Load())
	}
	for range 2 {
		c.round(t, e, node)
	}
	if len(failures(e)) != 0 || !e.L.WatchdogOK || c.pauseKind() != 0 || c.vaultPaused(t) {
		t.Fatalf("confirmed: %v ok %v runs %d pause %d", e.L.Alarms, e.L.WatchdogOK, stub.runs.Load(), c.pauseKind())
	}
}

// getPause answers older than the believed one are believed only when they come again over some blocks: one such
// answer, kept and given again, would come again by itself.
func TestOneOlderPauseIsNotConfirmedByTheReadCache(t *testing.T) {
	t.Parallel()
	var head atomic.Int64
	head.Store(100)
	stub := &answering{head: head.Load, answer: func(n int64) string {
		if n == 2 {
			return "1" // the episode before the believed one
		}
		return "2"
	}}
	node := serve(t, stub)
	history := &pauses{}
	source := contracts.PauseSource{History: history,
		Members: func(context.Context) ([][32]byte, error) { return [][32]byte{{5}}, nil },
		Head:    func(context.Context) (int64, error) { return head.Load(), nil },
		Now:     func(context.Context) (int64, error) { return head.Load() * 1000, nil },
		Read: func(ctx context.Context) (contracts.PauseState, error) {
			v, err := node.Read(ctx, [32]byte{1}, [32]byte{7}, "getPause")
			if err != nil {
				return contracts.PauseState{}, err
			}
			nonce, err := strconv.ParseUint(v.GetVString(), 10, 64)
			return contracts.PauseState{Nonce: nonce}, err
		}}
	var watch contracts.PauseWatch
	history.call(90)
	if p, err := watch.State(synced(t, node, head.Load()), source); err != nil || p.Nonce != 2 {
		t.Fatal(p, err)
	}
	history.call(101) // calls for a read: answered with the episode before
	head.Store(110)
	stub.state.Add(1) // the state changed: the older answer is read and kept under it
	if p, err := watch.State(synced(t, node, head.Load()), source); err == nil && p.Nonce != 2 {
		t.Fatal("believed at once", p)
	}
	head.Store(130) // well over the blocks an older answer has to stand
	if p, err := watch.State(synced(t, node, head.Load()), source); err != nil || p.Nonce != 2 {
		t.Fatal("the older answer was given again and believed", p, err, stub.runs.Load())
	}
}

// The read of Token's pause that several steps wait for outlives the step that started it and others join it: it is
// of no round, so it takes nothing from the cache.
func TestSharedPauseReadIsOfNoRound(t *testing.T) {
	t.Parallel()
	caller := synced(t, serve(t, &answering{head: func() int64 { return 9 }}), 0)
	marked := true
	reads := loops.NewPauseReads(ctx)
	must(t, loops.ReadPause(reads, caller, markedPause{marked: &marked}))
	reads.Wait()
	if marked {
		t.Fatal("the shared read is of its starter's round")
	}
}

type markedPause struct {
	contracts.Token
	marked *bool
}

func (p markedPause) Pause(ctx context.Context) (contracts.PauseState, error) {
	_, *p.marked = credits.RoundOf(ctx)
	return contracts.PauseState{}, nil
}

// pauses is a history of pause calls of the member 5, the newest first.
type pauses struct{ rows []credits.ContractTx }

func (p *pauses) call(seq int64) {
	p.rows = append([]credits.ContractTx{{ID: credits.TxID{Seq: seq}, Kind: credits.KindCall, Source: [32]byte{5},
		Method: "pause", State: credits.StateSuccess, StateTx: credits.TxID{Seq: seq + 1}}}, p.rows...)
}

func (p *pauses) ContractTxs(_ context.Context, _ [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if offset >= int64(len(p.rows)) {
		return nil, nil
	}
	return p.rows[offset:min(offset+limit, int64(len(p.rows)))], nil
}

type markedAttest struct {
	attestAPI
	day  uint64
	seen *[]bool // whether each getAttestation of day was of a round
}

func (a markedAttest) Attestation(ctx context.Context, kind string, period uint64, chunk int) (contracts.AttestationState, error) {
	if period == a.day {
		_, marked := credits.RoundOf(ctx)
		*a.seen = append(*a.seen, marked)
	}
	return a.attestAPI.Attestation(ctx, kind, period, chunk)
}

// The one look back at a report after a replaced block takes nothing from the read cache.
func TestReportRecheckIsOfNoRound(t *testing.T) {
	c := attestCluster(t, 4)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	var seen []bool
	e.L.Ten.Attest = markedAttest{e.L.Ten.Attest, c.today() - 1, &seen}
	node := serve(t, &stateNode{head: func() int64 { return 100 }})
	step := func() {
		t.Helper()
		must(t, e.L.ReportsStep(synced(t, node, 100)))
	}
	for range int(e.L.Cfg.Credits.Confirmations) + 10 {
		e.refresh(t)
		step()
		e.W.AdvanceCreditsBlocks(1)
	}
	// an hour later the report is found counted
	c.advance(t, time.Hour)
	e.refresh(t)
	seen = nil
	step()
	if len(seen) == 0 || slices.Contains(seen, false) {
		t.Fatal(seen)
	}
	replaced := e.L.Health.Head
	c.advance(t, time.Hour)
	e.refresh(t)
	e.L.Health.LastUncertain = replaced
	seen = nil
	step()
	if len(seen) == 0 || slices.Contains(seen, true) {
		t.Fatal(seen)
	}
}
