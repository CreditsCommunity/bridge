package contracts

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apache/thrift/lib/go/thrift"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// stub is an in-process node (as in internal/credits) whose TransactionFlow answers by the method called.
type stub struct {
	api.API

	mu     sync.Mutex
	sent   []*api.Transaction // the calls that change state
	paidID int64              // the inner id of the last payment
	read   []*api.Transaction // the plain getters
	// flow answers a call or a getter; nil is an empty success
	flow    func(tx *api.Transaction) *api.TransactionFlowResult_
	nowMs   int64
	head    int64                    // the last block; 0: 7
	history []*api.SealedTransaction // newest first
	histErr bool
	drop    bool // close the connection instead of answering a send
}

type connStub struct {
	*stub
	conn net.Conn
}

func newStub(t *testing.T) (*stub, *credits.Node) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := &stub{nowMs: 1_700_000_000_000}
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
		l.Close()
		<-done
		mu.Lock()
		for _, c := range conns {
			c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	return h, credits.Dial(l.Addr().String(), 5*time.Second)
}

func (s *connStub) TransactionFlow(_ context.Context, tx *api.Transaction) (*api.TransactionFlowResult_, error) {
	h := s.stub
	h.mu.Lock()
	getter := tx.SmartContract != nil && tx.SmartContract.ForgetNewState
	if getter {
		h.read = append(h.read, tx)
	} else {
		h.sent = append(h.sent, tx)
	}
	// a payment is found in the wallet's history by its inner id: the node's answer to it says nothing
	if tx.SmartContract == nil {
		h.paidID = int64(tx.ID)
		h.history = append([]*api.SealedTransaction{{ID: &api.TransactionId{PoolSeq: 7}, Trxn: &api.Transaction{
			ID: tx.ID, Source: tx.Source, Target: tx.Target, TimeCreation: tx.TimeCreation,
			Type: api.TransactionType_TT_Transfer, Amount: tx.Amount, Balance: &general.Amount{}, Fee: tx.Fee,
		}}}, h.history...)
	}
	drop := h.drop && !getter
	flow := h.flow
	h.mu.Unlock()
	if drop {
		s.conn.Close()
	}
	var r *api.TransactionFlowResult_
	if flow != nil {
		r = flow(tx)
	}
	if r == nil {
		r = success(nil)
	}
	return r, nil
}

func (h *stub) WalletTransactionsCountGet(context.Context, general.Address) (*api.WalletTransactionsCountGetResult_, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return &api.WalletTransactionsCountGetResult_{Status: &general.APIResponse{},
		LastTransactionInnerId: api.TransactionInnerId(max(int64(len(h.sent)), h.paidID))}, nil
}

func (h *stub) SyncStateGet(context.Context) (*api.SyncStateResult_, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	last := max(h.head, 7)
	return &api.SyncStateResult_{Status: &general.APIResponse{}, LastBlock: last,
		CurrRound: last}, nil
}

func (h *stub) PoolInfoGet(_ context.Context, seq, _ int64) (*api.PoolInfoGetResult_, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := make([]byte, 32)
	return &api.PoolInfoGetResult_{Status: &general.APIResponse{}, IsFound: true, Pool: &api.Pool{
		PoolNumber: api.PoolNumber(seq), Time: api.Time(h.nowMs), Hash: key, PrevHash: key, Writer: key,
		TotalFee: &general.Amount{}}}, nil
}

func (h *stub) TransactionsGet(_ context.Context, _ general.Address, offset, limit int64) (*api.TransactionsGetResult_, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	status := &general.APIResponse{}
	if h.histErr {
		status = &general.APIResponse{Code: 2, Message: "no history"}
	}
	var rows []*api.SealedTransaction
	if offset < int64(len(h.history)) {
		rows = h.history[offset:min(offset+limit, int64(len(h.history)))]
	}
	return &api.TransactionsGetResult_{Status: status, Transactions: rows}, nil
}

// setFlow sets the answers.
func (h *stub) setFlow(f func(tx *api.Transaction) *api.TransactionFlowResult_) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.flow = f
}

func (h *stub) sentCalls() []*api.Transaction {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]*api.Transaction(nil), h.sent...)
}

// reads are the plain getters run, by method.
func (h *stub) reads(method string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, tx := range h.read {
		if tx.SmartContract.Method == method {
			n++
		}
	}
	return n
}

func success(v *general.Variant) *api.TransactionFlowResult_ {
	return &api.TransactionFlowResult_{Status: &general.APIResponse{Message: "Success: "},
		ID: &api.TransactionId{}, Fee: &general.Amount{}, SmartContractResult_: v}
}

// failed is a node's answer to a call it says had no effect.
func failed(message string) *api.TransactionFlowResult_ {
	return &api.TransactionFlowResult_{Status: &general.APIResponse{Code: 1, Message: message},
		ID: &api.TransactionId{}, Fee: &general.Amount{}}
}

func str(s string) *general.Variant { return credits.VString(s) }
func num(n int64) *general.Variant  { return credits.VLong(n) }
func dec(s string) *general.Variant { return credits.VDecimal(s) }
func strResult(s string) func(*api.Transaction) *api.TransactionFlowResult_ {
	return func(*api.Transaction) *api.TransactionFlowResult_ { return success(str(s)) }
}

type testKey struct{ k ed25519.PrivateKey }

func (s testKey) Public() (p [32]byte) { copy(p[:], s.k.Public().(ed25519.PublicKey)); return }
func (s testKey) Sign(m []byte) []byte { return ed25519.Sign(s.k, m) }

var signer = testKey{ed25519.NewKeyFromSeed([]byte("contracts-test-seed-000000000000"))}

var address0 = [32]byte{1, 2, 3}

func maxFee() uint16 { return credits.EncodeMaxFee(0.1) }

// ---- fixtures: testdata written by scripts/gen_fixtures.py ------------------------------------------------------

type getterLine struct {
	Args []map[string]any `json:"args"`
	Type string           `json:"type"`
	Ret  any              `json:"ret"`
}

func getterLines(t *testing.T, contract, getter string) []getterLine {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", contract, getter+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	var out []getterLine
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		var g getterLine
		if err := json.Unmarshal([]byte(l), &g); err != nil {
			t.Fatal(err)
		}
		out = append(out, g)
	}
	return out
}

// answers are the non-empty String answers of a getter, with their first argument.
func answers(t *testing.T, contract, getter string) []getterLine {
	t.Helper()
	var out []getterLine
	for _, l := range getterLines(t, contract, getter) {
		if s, ok := l.Ret.(string); ok && s != "" {
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		t.Fatalf("no answer of %s.%s in the fixtures", contract, getter)
	}
	return out
}

func ret(l getterLine) string { return l.Ret.(string) }

func argLong(l getterLine) uint64   { return uint64(l.Args[0]["v_long"].(float64)) }
func argString(l getterLine) string { return l.Args[0]["v_string"].(string) }

// answerGetter makes the stub answer every getter and call with s.
func answerGetter(h *stub, s string) { h.setFlow(strResult(s)) }

type relayFixture struct {
	Contract string           `json:"contract"`
	Method   string           `json:"method"`
	Params   []map[string]any `json:"params"`
	Answer   string           `json:"answer"`
	Error    string           `json:"error"`
}

func (f relayFixture) str(i int) string { return f.Params[i]["v_string"].(string) }

func relayOf(t *testing.T, typ string) relayFixture {
	t.Helper()
	var f relayFixture
	readJSON(t, "relay_"+typ+".json", &f)
	return f
}

func answerFixtures(t *testing.T) map[string]relayFixture {
	t.Helper()
	var m map[string]relayFixture
	readJSON(t, "answers.json", &m)
	return m
}

func readJSON(t *testing.T, name string, v any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "common", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}
