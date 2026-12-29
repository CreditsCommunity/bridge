package loops_test

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/thrift/lib/go/thrift"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// stateNode is a node in the process for one contract of the sim: its state is the contract's channel ends as they are
// now, and so is the answer of the getter it runs.
type stateNode struct {
	api.API
	of   contracts.Common
	runs atomic.Int64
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
func serve(t *testing.T, s *stateNode) *credits.Node {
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
	n.EnableReadCache()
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

// A slash made from a false claim that Custody never recorded, landed between two rounds of the watchdog, is seen in
// the next one with the read cache on.
func TestFalseClaimBetweenRoundsSeenWithReadCache(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	stub := &stateNode{of: e.L.Ten.Bonds}
	e.L.Ten.Bonds = cachedBonds{e.L.Ten.Bonds, serve(t, stub), c.W.Address(cert.TargetBonds)}
	c.judged(t, e)
	e.healthyWatch(t)
	runs := stub.runs.Load()
	watch(t, e)
	e.healthyWatch(t)
	if runs == 0 || stub.runs.Load() != runs {
		t.Fatal("the unchanged contract is read again", runs, stub.runs.Load())
	}
	c.fabricated(t)
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "fabricated-slash") || c.pauseKind() == 0 || stub.runs.Load() == runs {
		t.Fatalf("%v runs %d %d", e.L.Alarms, runs, stub.runs.Load())
	}
}
