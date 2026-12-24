package rpcproxy_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/e2e/rpcproxy"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

var vault = common.HexToAddress("0x5fbdb2315678afecb367f032d93f642f64180aa3")

func header(n uint64) *types.Header {
	return &types.Header{Number: new(big.Int).SetUint64(n), Difficulty: big.NewInt(0), Time: 1_700_000_000 + n, Extra: []byte{}}
}

func depositLog(id, block uint64) types.Log {
	data := make([]byte, 96)
	data[31] = 100 // amount
	return types.Log{
		Address:     vault,
		Topics:      []common.Hash{evm.DepositTopic, common.BigToHash(new(big.Int).SetUint64(id)), common.HexToHash("0xabc")},
		Data:        data,
		BlockNumber: block,
		BlockHash:   header(block).Hash(),
		TxHash:      common.BigToHash(big.NewInt(int64(1000 + id))),
		Index:       uint(id),
	}
}

// upstream is a chain of `latest` blocks with a Deposit of id 1 in block 5 and of id 2 in block 6.
type upstream struct{ latest uint64 }

func (u upstream) answer(method string, params []json.RawMessage) any {
	number := func(raw json.RawMessage) uint64 {
		var tag string
		_ = json.Unmarshal(raw, &tag)
		if tag == "latest" {
			return u.latest
		}
		n, err := hexutil.DecodeUint64(tag)
		if err != nil {
			panic("tag " + tag + " reached the upstream")
		}
		return n
	}
	logs := []types.Log{depositLog(1, 5), depositLog(2, 6)}
	switch method {
	case "eth_blockNumber":
		return hexutil.Uint64(u.latest)
	case "eth_getBlockByNumber":
		h := header(number(params[0]))
		return h
	case "eth_getLogs":
		var q struct{ FromBlock, ToBlock json.RawMessage }
		_ = json.Unmarshal(params[0], &q)
		out := []types.Log{}
		for _, l := range logs {
			if l.BlockNumber >= number(q.FromBlock) && l.BlockNumber <= number(q.ToBlock) {
				out = append(out, l)
			}
		}
		return out
	case "eth_getTransactionReceipt":
		return &types.Receipt{Status: 1, Logs: []*types.Log{&logs[0], &logs[1]}, TxHash: logs[0].TxHash,
			BlockHash: logs[0].BlockHash, BlockNumber: big.NewInt(5)}
	}
	return nil
}

func (u upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	type request struct {
		ID     json.RawMessage   `json:"id"`
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	one := func(q request) map[string]any {
		return map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": u.answer(q.Method, q.Params)}
	}
	w.Header().Set("Content-Type", "application/json")
	if len(body) > 0 && body[0] == '[' {
		var batch []request
		_ = json.Unmarshal(body, &batch)
		out := []any{}
		for _, q := range batch {
			out = append(out, one(q))
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	var q request
	_ = json.Unmarshal(body, &q)
	_ = json.NewEncoder(w).Encode(one(q))
}

// serve starts a proxy of finality lag 3 in front of url and dials it as the relayer does.
func serve(t *testing.T, url string) (*rpcproxy.Proxy, evm.Source, string) {
	t.Helper()
	p := rpcproxy.New(url, 3)
	s := httptest.NewServer(p)
	t.Cleanup(s.Close)
	src, err := evm.DialSource(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	return p, src, s.URL
}

func fake(t *testing.T, latest uint64) string {
	t.Helper()
	s := httptest.NewServer(upstream{latest})
	t.Cleanup(s.Close)
	return s.URL
}

var query = ethereum.FilterQuery{FromBlock: big.NewInt(0), ToBlock: big.NewInt(10), Addresses: []common.Address{vault},
	Topics: [][]common.Hash{{evm.DepositTopic}}}

func logs(t *testing.T, s evm.Source) []types.Log {
	t.Helper()
	out, err := s.FilterLogs(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func ids(logs []types.Log) (out []uint64) {
	for _, l := range logs {
		out = append(out, l.Topics[1].Big().Uint64())
	}
	return out
}

func TestFinalizedIsLatestMinusLag(t *testing.T) {
	ctx := context.Background()
	for latest, want := range map[uint64]uint64{16: 13, 2: 0} {
		_, src, url := serve(t, fake(t, latest))
		h, err := src.FinalizedHeader(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if h.Number.Uint64() != want {
			t.Errorf("latest %d: finalized %d, want %d", latest, h.Number.Uint64(), want)
		}
		// in a batch and as a bound of a log query too
		body := `[{"jsonrpc":"2.0","id":1,"method":"eth_getLogs","params":[{"fromBlock":"0x0","toBlock":"finalized"}]},` +
			`{"jsonrpc":"2.0","id":2,"method":"eth_getBlockByNumber","params":["finalized",false]}]`
		resp, err := http.Post(url, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		var batch []struct{ Result json.RawMessage }
		err = json.NewDecoder(resp.Body).Decode(&batch)
		resp.Body.Close()
		var block types.Header
		if err != nil || len(batch) != 2 || json.Unmarshal(batch[1].Result, &block) != nil || block.Number.Uint64() != want {
			t.Errorf("latest %d: batch %s, %v", latest, batch, err)
		}
	}
}

func TestDropDepositLog(t *testing.T) {
	p, src, _ := serve(t, fake(t, 16))
	if got := ids(logs(t, src)); len(got) != 2 {
		t.Fatalf("without a fault: %v", got)
	}
	p.SetFault(rpcproxy.DropDepositLog{ID: 1})
	if got := ids(logs(t, src)); len(got) != 1 || got[0] != 2 {
		t.Errorf("logs %v", got)
	}
	var r struct{ Logs []types.Log }
	call(t, p, "eth_getTransactionReceipt", `["0x00000000000000000000000000000000000000000000000000000000000003e9"]`, &r)
	if got := ids(r.Logs); len(got) != 1 || got[0] != 2 {
		t.Errorf("receipt logs %v", got)
	}
	p.ClearFaults()
	if got := ids(logs(t, src)); len(got) != 2 {
		t.Errorf("after ClearFaults: %v", got)
	}
}

func call(t *testing.T, p *rpcproxy.Proxy, method, params string, result any) {
	t.Helper()
	w := httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(
		`{"jsonrpc":"2.0","id":7,"method":"`+method+`","params":`+params+`}`)))
	var out struct{ Result json.RawMessage }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %v", w.Body, err)
	}
	if err := json.Unmarshal(out.Result, result); err != nil {
		t.Fatalf("%s: %v", out.Result, err)
	}
}

func TestAlterDepositLog(t *testing.T) {
	p, src, _ := serve(t, fake(t, 16))
	p.SetFault(rpcproxy.AlterDepositLog{ID: 2})
	got := logs(t, src)
	if len(got) != 2 || got[0].Data[31] != 100 || got[1].Data[31] != 101 {
		t.Errorf("amounts %x %x", got[0].Data[:32], got[1].Data[:32])
	}
}

// two sources of one chain disagree about block 5 once one of them alters it, each consistent with itself.
func TestAlterBlockHash(t *testing.T) {
	ctx := context.Background()
	url := fake(t, 16)
	_, honest, _ := serve(t, url)
	p, liar, _ := serve(t, url)
	m, err := evm.NewMulti([]evm.Source{honest, liar})
	if err != nil {
		t.Fatal(err)
	}
	q := query
	q.ToBlock = big.NewInt(13)
	if _, err := m.Logs(ctx, q); err != nil {
		t.Fatal(err)
	}
	p.SetFault(rpcproxy.AlterBlockHash{N: 5})
	h, err := liar.HeaderByNumber(ctx, big.NewInt(5))
	if err != nil {
		t.Fatalf("the altered header must be a valid header: %v", err)
	}
	if h.Hash() == header(5).Hash() {
		t.Error("block 5 has its real hash")
	}
	if got := logs(t, liar); got[0].BlockHash != h.Hash() || got[1].BlockHash != header(6).Hash() {
		t.Error("logs do not follow the altered block")
	}
	if _, err := m.Logs(ctx, q); !errors.Is(err, evm.ErrDisagree) || errors.Is(err, evm.ErrBadData) {
		t.Errorf("sources: %v", err)
	}
}

// The proxy in front of a real Anvil (the Foundry version of evm-vault.yml); E2E_REQUIRE_ANVIL=1 in CI.
func TestProxyOnAnvil(t *testing.T) {
	bin, err := exec.LookPath("anvil")
	if err != nil {
		if os.Getenv("E2E_REQUIRE_ANVIL") == "1" {
			t.Fatal(err)
		}
		t.Skip("anvil not on PATH")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	// cancun, as Polygon (and the vault's foundry.toml): a Prague header has requestsHash, which go-ethereum 1.14.12 does
	// not hash, so the relayer refuses it
	anvil := exec.Command(bin, "--port", port, "--silent", "--hardfork", "cancun")
	if err := anvil.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = anvil.Process.Kill(); _ = anvil.Wait() })
	url := "http://127.0.0.1:" + port
	p, src, proxyURL := serve(t, url)
	ctx := context.Background()
	for i := 0; ; i++ {
		resp, err := http.Post(url, "application/json", strings.NewReader(
			`{"jsonrpc":"2.0","id":1,"method":"anvil_mine","params":["0x10"]}`))
		if err == nil {
			resp.Body.Close()
			break
		}
		if i == 100 {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	h, err := src.FinalizedHeader(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if h.Number.Uint64() != 13 {
		t.Fatalf("finalized %d of latest 16 (%s)", h.Number.Uint64(), proxyURL)
	}
	p.SetFault(rpcproxy.AlterBlockHash{N: 13})
	altered, err := src.HeaderByNumber(ctx, big.NewInt(13))
	if err != nil {
		t.Fatal(err)
	}
	if altered.Hash() == h.Hash() {
		t.Error("block 13 has its real hash")
	}
}

// The finalized block can be held where it is while the chain goes on, so that a test can replace what comes after.
func TestHoldFinalized(t *testing.T) {
	p, src, _ := serve(t, fake(t, 16))
	at := func() uint64 {
		h, err := src.FinalizedHeader(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return h.Number.Uint64()
	}
	p.SetFault(rpcproxy.HoldFinalized{At: 5})
	if got := at(); got != 5 {
		t.Errorf("held at 5: finalized %d", got)
	}
	p.ClearFaults()
	if got := at(); got != 13 {
		t.Errorf("released: finalized %d", got)
	}
	p.SetFault(rpcproxy.HoldFinalized{At: 100})
	if got := at(); got != 13 {
		t.Errorf("held ahead of the chain: finalized %d", got)
	}
}

func TestASourceThatIsDownAnswersNobody(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":"0x5"}`)
	}))
	defer up.Close()
	p := rpcproxy.New(up.URL, 3)
	ask := func() int {
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"eth_blockNumber","params":[]}`)))
		return w.Code
	}
	p.SetFault(rpcproxy.Down{})
	if got := ask(); got != http.StatusServiceUnavailable {
		t.Fatalf("down: %d", got)
	}
	p.ClearFaults()
	if got := ask(); got != http.StatusOK {
		t.Fatalf("back: %d", got)
	}
}
