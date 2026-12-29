package credits

import (
	"context"
	"net"
	"sync"
	"testing"

	"github.com/apache/thrift/lib/go/thrift"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// stub is an in-process node: api.API on 127.0.0.1, with the answers the test sets.
type stub struct {
	api.API // the methods the client never calls

	addr string

	mu          sync.Mutex
	calls       map[string]int
	flows       []*api.Transaction
	lastInnerID int64
	// answers of TransactionFlow in order; after the last, success
	answers []*api.TransactionFlowResult_
	// close the connection instead of answering the next TransactionFlow
	failNextFlowWithDisconnect bool
	// pages, when not nil, answers TransactionsGet instead of contracts; it runs without the lock
	pages func(ctx context.Context, offset, limit int64) *api.TransactionsGetResult_
	// onFlow runs inside TransactionFlow, after the transaction is recorded
	onFlow func(n int)
	// decide, when not nil, gives the answer of every transaction; it runs without the lock
	decide func(tx *api.Transaction) *api.TransactionFlowResult_

	block chan struct{} // TransactionFlow waits on it, when not nil
	// states answers SmartContractGet; it runs without the lock
	states    func(c *connStub) *api.SmartContractGetResult_
	count     *api.WalletTransactionsCountGetResult_
	sync      *api.SyncStateResult_
	// syncs, when not nil, answers SyncStateGet instead of sync; it runs without the lock
	syncs     func() *api.SyncStateResult_
	pool      *api.PoolInfoGetResult_
	pools     *api.PoolListGetResult_
	wallet    *api.WalletDataGetResult_
	balance   *api.WalletBalanceGetResult_
	contracts *api.TransactionsGetResult_
	lastArgs  []int64
}

type connStub struct {
	*stub
	conn net.Conn
}

func newStub(t *testing.T) *stub {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := &stub{addr: l.Addr().String(), calls: map[string]int{}}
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
				p := api.NewAPIProcessor(&connStub{h, c})
				for {
					if ok, err := p.Process(context.Background(), proto, proto); !ok || err != nil {
						return
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		if h.block != nil {
			close(h.block)
		}
		l.Close()
		<-done
		mu.Lock()
		for _, c := range conns {
			c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	return h
}

func (h *stub) called(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls[name]++
}

func (h *stub) countCalls(name string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls[name]
}

func (h *stub) sent() []*api.Transaction {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]*api.Transaction(nil), h.flows...)
}

func (h *stub) setLast(n int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lastInnerID = n
}

func ok() *general.APIResponse { return &general.APIResponse{} }

func answer(code int8, message string) *api.TransactionFlowResult_ {
	return &api.TransactionFlowResult_{
		Status: &general.APIResponse{Code: code, Message: message},
		ID:     &api.TransactionId{},
		Fee:    &general.Amount{},
	}
}

func (s *connStub) TransactionFlow(_ context.Context, tx *api.Transaction) (*api.TransactionFlowResult_, error) {
	h := s.stub
	h.called("TransactionFlow")
	h.mu.Lock()
	h.flows = append(h.flows, tx)
	n := len(h.flows)
	disconnect := h.failNextFlowWithDisconnect
	h.failNextFlowWithDisconnect = false
	var a *api.TransactionFlowResult_
	if len(h.answers) > 0 {
		a, h.answers = h.answers[0], h.answers[1:]
	}
	onFlow, decide := h.onFlow, h.decide
	h.mu.Unlock()
	if onFlow != nil {
		onFlow(n)
	}
	if h.block != nil {
		<-h.block
	}
	if disconnect {
		s.conn.Close()
	}
	if decide != nil {
		a = decide(tx)
	}
	if a == nil {
		a = answer(0, "Success: ")
	}
	return a, nil
}

func (s *connStub) SmartContractGet(context.Context, general.Address) (*api.SmartContractGetResult_, error) {
	h := s.stub
	h.called("SmartContractGet")
	h.mu.Lock()
	states := h.states
	h.mu.Unlock()
	return states(s), nil
}

func (h *stub) WalletTransactionsCountGet(context.Context, general.Address) (*api.WalletTransactionsCountGetResult_, error) {
	h.called("WalletTransactionsCountGet")
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.count != nil {
		return h.count, nil
	}
	return &api.WalletTransactionsCountGetResult_{Status: ok(), LastTransactionInnerId: api.TransactionInnerId(h.lastInnerID)}, nil
}

func (h *stub) SyncStateGet(context.Context) (*api.SyncStateResult_, error) {
	h.called("SyncStateGet")
	if h.syncs != nil {
		return h.syncs(), nil
	}
	return h.sync, nil
}

func (h *stub) PoolInfoGet(_ context.Context, seq, index int64) (*api.PoolInfoGetResult_, error) {
	h.called("PoolInfoGet")
	h.lastArgs = []int64{seq, index}
	return h.pool, nil
}

func (h *stub) PoolListGetStable(_ context.Context, seq, limit int64) (*api.PoolListGetResult_, error) {
	h.called("PoolListGetStable")
	h.lastArgs = []int64{seq, limit}
	return h.pools, nil
}

func (h *stub) WalletDataGet(context.Context, general.Address) (*api.WalletDataGetResult_, error) {
	h.called("WalletDataGet")
	return h.wallet, nil
}

func (h *stub) WalletBalanceGet(context.Context, general.Address) (*api.WalletBalanceGetResult_, error) {
	h.called("WalletBalanceGet")
	return h.balance, nil
}

func (h *stub) TransactionsGet(ctx context.Context, _ general.Address, offset, limit int64) (*api.TransactionsGetResult_, error) {
	h.called("TransactionsGet")
	h.mu.Lock()
	pages := h.pages
	h.mu.Unlock()
	if pages != nil {
		return pages(ctx, offset, limit), nil
	}
	h.lastArgs = []int64{offset, limit}
	return h.contracts, nil
}
