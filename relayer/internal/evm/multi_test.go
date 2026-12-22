package evm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

var (
	ctx       = context.Background()
	vaultAddr = common.HexToAddress("0x00000000000000000000000000000000000000Aa")
	depositor = common.HexToAddress("0x1111111111111111111111111111111111111111")
)

const t0 = 1_700_000_000

// header is block n of the test chain; blocks are 3 s apart.
func header(n uint64) *types.Header {
	return &types.Header{Number: new(big.Int).SetUint64(n), Time: t0 + 3*n, Difficulty: big.NewInt(1), Extra: []byte("main")}
}

type fakeSource struct {
	head      uint64
	finalized uint64
	forks     map[uint64]*types.Header // overrides of single blocks
	logs      []types.Log
	queries   []ethereum.FilterQuery
	rawLogs   bool // return every log whatever the query says
	callOut   []byte
	err       map[string]error // by method name
	hang      string           // method that blocks until the context ends
}

func fake(head uint64) *fakeSource {
	return &fakeSource{head: head, finalized: head, forks: map[uint64]*types.Header{}, err: map[string]error{}}
}

func (f *fakeSource) gate(c context.Context, m string) error {
	if f.hang == m {
		<-c.Done()
		return c.Err()
	}
	return f.err[m]
}

func (f *fakeSource) at(n uint64) (*types.Header, error) {
	if h := f.forks[n]; h != nil {
		return h, nil
	}
	if n > f.head {
		return nil, ethereum.NotFound
	}
	return header(n), nil
}

func (f *fakeSource) forkAt(n uint64) {
	h := header(n)
	h.Extra = []byte("fork")
	f.forks[n] = h
}

func (f *fakeSource) FinalizedHeader(c context.Context) (*types.Header, error) {
	if err := f.gate(c, "finalized"); err != nil {
		return nil, err
	}
	return f.at(f.finalized)
}

func (f *fakeSource) HeaderByNumber(c context.Context, n *big.Int) (*types.Header, error) {
	if n == nil {
		return nil, errors.New("fake: latest asked")
	}
	if err := f.gate(c, "header"); err != nil {
		return nil, err
	}
	return f.at(n.Uint64())
}

func (f *fakeSource) FilterLogs(c context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	if err := f.gate(c, "logs"); err != nil {
		return nil, err
	}
	f.queries = append(f.queries, q)
	var out []types.Log
	for _, l := range f.logs {
		if f.rawLogs || (l.BlockNumber >= q.FromBlock.Uint64() && l.BlockNumber <= q.ToBlock.Uint64()) {
			l.Topics = append([]common.Hash(nil), l.Topics...)
			l.Data = append([]byte(nil), l.Data...)
			out = append(out, l)
		}
	}
	return out, nil
}

func (f *fakeSource) CallContract(c context.Context, _ ethereum.CallMsg, _ *big.Int) ([]byte, error) {
	if err := f.gate(c, "call"); err != nil {
		return nil, err
	}
	return f.callOut, nil
}

func (f *fakeSource) BalanceAt(context.Context, common.Address, *big.Int) (*big.Int, error) {
	return big.NewInt(0), nil
}

func (f *fakeSource) CodeAt(context.Context, common.Address, *big.Int) ([]byte, error) {
	return nil, nil
}

func (f *fakeSource) TransactionByHash(context.Context, common.Hash) (*types.Transaction, bool, error) {
	return nil, false, ethereum.NotFound
}

func word(v *big.Int) []byte { return common.LeftPadBytes(v.Bytes(), 32) }

// depLog is a Deposit log of the vault for id in the given block.
func depLog(id, block uint64) types.Log {
	data := append(word(big.NewInt(int64(1_000_000+id))), common.HexToHash("0xc0ffee").Bytes()...)
	data = append(data, word(new(big.Int).SetUint64(1<<63+id))...)
	return types.Log{
		Address:     vaultAddr,
		Topics:      []common.Hash{DepositTopic, common.BigToHash(new(big.Int).SetUint64(id)), common.BytesToHash(depositor.Bytes())},
		Data:        data,
		BlockNumber: block,
		BlockHash:   header(block).Hash(),
		TxHash:      common.BigToHash(new(big.Int).SetUint64(0xf000 + id)),
		Index:       uint(id),
	}
}

func pair(head uint64, logs ...types.Log) (*fakeSource, *fakeSource, *Multi) {
	a, b := fake(head), fake(head)
	a.logs, b.logs = clone(logs), clone(logs)
	return a, b, newMulti(a, b)
}

// clone copies the logs deeply: a test alters one source's copy.
func clone(logs []types.Log) (out []types.Log) {
	for _, l := range logs {
		l.Topics = append([]common.Hash(nil), l.Topics...)
		l.Data = append([]byte(nil), l.Data...)
		out = append(out, l)
	}
	return out
}

func newMulti(s ...Source) *Multi {
	m, err := NewMulti(s)
	if err != nil {
		panic(err)
	}
	return m
}

func three() []types.Log { return []types.Log{depLog(2, 10), depLog(3, 20), depLog(4, 30)} }

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("got %v, want %v", err, target)
	}
}

func TestNewMultiNeedsTwo(t *testing.T) {
	a := fake(1)
	for _, s := range [][]Source{nil, {a}, {a, nil}} {
		if _, err := NewMulti(s); err == nil {
			t.Fatalf("accepted %v", s)
		}
	}
}

func TestCommonFinalizedLowestAgreeing(t *testing.T) {
	a, b, m := pair(100)
	a.finalized, b.finalized = 98, 96
	h, err := m.CommonFinalized(ctx)
	if err != nil || h.Number.Uint64() != 96 || h.Hash() != header(96).Hash() {
		t.Fatal(h, err)
	}
}

func TestCommonFinalizedHashDisagree(t *testing.T) {
	a, b, m := pair(100)
	a.finalized, b.finalized = 98, 96
	b.forkAt(96)
	_, err := m.CommonFinalized(ctx)
	wantErr(t, err, ErrDisagree)
}

func TestCommonFinalizedUnreachable(t *testing.T) {
	for _, method := range []string{"finalized", "header"} {
		_, b, m := pair(100)
		boom := errors.New("boom")
		b.err[method] = boom
		h, err := m.CommonFinalized(ctx)
		wantErr(t, err, ErrUnavailable)
		wantErr(t, err, boom)
		if errors.Is(err, ErrDisagree) || h != nil {
			t.Fatal(h, err)
		}
	}
}

type nilSource struct{ *fakeSource }

func (nilSource) FinalizedHeader(context.Context) (*types.Header, error) { return nil, nil }

type panicSource struct{ *fakeSource }

func (panicSource) FinalizedHeader(context.Context) (*types.Header, error) { panic("bad") }

func TestCommonFinalizedBadSource(t *testing.T) {
	m := newMulti(fake(5), nilSource{fake(5)})
	_, err := m.CommonFinalized(ctx)
	wantErr(t, err, ErrBadData)
	wantErr(t, err, ErrDisagree)

	m = newMulti(fake(5), panicSource{fake(5)})
	_, err = m.CommonFinalized(ctx)
	wantErr(t, err, ErrUnavailable)

	// A header that is not the block asked for.
	a, b, m2 := pair(10)
	a.finalized = 5
	b.forks[5] = header(6)
	_, err = m2.CommonFinalized(ctx)
	wantErr(t, err, ErrBadData)
}

type deafSource struct {
	*fakeSource
	stop chan struct{}
}

func (d deafSource) FinalizedHeader(context.Context) (*types.Header, error) {
	<-d.stop
	return nil, errors.New("late")
}

func TestContextAndTimeout(t *testing.T) {
	_, b, m := pair(10)
	b.hang = "finalized"
	c, cancel := context.WithCancel(ctx)
	time.AfterFunc(10*time.Millisecond, cancel)
	_, err := m.CommonFinalized(c)
	wantErr(t, err, context.Canceled)

	stop := make(chan struct{})
	defer close(stop)
	m = newMulti(fake(10), deafSource{fake(10), stop})
	m.timeout = 20 * time.Millisecond
	_, err = m.CommonFinalized(ctx)
	wantErr(t, err, context.DeadlineExceeded)
	wantErr(t, err, ErrUnavailable)
}

func TestDepositTopic(t *testing.T) {
	if DepositTopic != crypto.Keccak256Hash([]byte("Deposit(uint64,address,uint256,bytes32,uint64)")) {
		t.Fatal(DepositTopic)
	}
}

func TestDepositsDecode(t *testing.T) {
	_, _, m := pair(100, three()...)
	got, err := m.Deposits(ctx, vaultAddr, 0, 100, 5000)
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	d := got[1]
	if d.ID != 3 || d.From != depositor || d.Amount.Int64() != 1_000_003 || d.CreditsTo != [32]byte(common.HexToHash("0xc0ffee")) ||
		d.MaxCsPrice.Uint64() != 1<<63+3 || d.TxHash != depLog(3, 20).TxHash || d.Block != 20 {
		t.Fatalf("%+v", d)
	}
	l := depLog(2, 10)
	copy(l.Data[64:], word(new(big.Int).SetUint64(math.MaxUint64)))
	_, _, m = pair(100, l)
	got, err = m.Deposits(ctx, vaultAddr, 0, 100, 5000)
	if err != nil || got[0].MaxCsPrice.Uint64() != math.MaxUint64 {
		t.Fatal(got, err)
	}
}

func TestDepositsOrderOfAnswerIrrelevant(t *testing.T) {
	_, b, m := pair(100, three()...)
	b.logs[0], b.logs[2] = b.logs[2], b.logs[0]
	// Providers may number logs differently; the order in the block is what counts.
	for i := range b.logs {
		b.logs[i].Index += 7
	}
	got, err := m.Deposits(ctx, vaultAddr, 0, 100, 5000)
	if err != nil || len(got) != 3 || got[0].ID != 2 || got[2].ID != 4 {
		t.Fatal(got, err)
	}
}

func TestDepositsLogDisagree(t *testing.T) {
	alter := map[string]func(*types.Log){
		"amount":    func(l *types.Log) { l.Data[31]++ },
		"creditsTo": func(l *types.Log) { l.Data[63]++ },
		"price":     func(l *types.Log) { l.Data[95]++ },
		"from":      func(l *types.Log) { l.Topics[2][31]++ },
		"tx":        func(l *types.Log) { l.TxHash[0]++ },
		"id": func(l *types.Log) {
			l.Topics[1] = common.BigToHash(big.NewInt(9))
			l.Index = 99
			l.BlockNumber = 40
			l.BlockHash = header(40).Hash()
		},
	}
	for name, f := range alter {
		_, b, m := pair(100, three()...)
		f(&b.logs[1])
		got, err := m.Deposits(ctx, vaultAddr, 0, 100, 5000)
		if !errors.Is(err, ErrDisagree) || got != nil {
			t.Fatal(name, got, err)
		}
	}
}

func TestDepositsMissingLogIsDisagree(t *testing.T) {
	for _, keep := range [][]types.Log{{depLog(2, 10), depLog(4, 30)}, {depLog(2, 10), depLog(3, 20)}, nil} {
		for side := 0; side < 2; side++ {
			a, b, m := pair(100, three()...)
			[]*fakeSource{a, b}[side].logs = keep
			got, err := m.Deposits(ctx, vaultAddr, 0, 100, 5000)
			if !errors.Is(err, ErrDisagree) || got != nil {
				t.Fatal(side, len(keep), got, err)
			}
		}
	}
}

func TestDepositsSourceErrorIsNotAgreement(t *testing.T) {
	for _, method := range []string{"logs", "header"} {
		_, b, m := pair(100, three()...)
		b.err[method] = errors.New("boom")
		got, err := m.Deposits(ctx, vaultAddr, 0, 100, 5000)
		wantErr(t, err, ErrUnavailable)
		if got != nil || errors.Is(err, ErrDisagree) {
			t.Fatal(got, err)
		}
	}
}

// Both sources return the same bad answer: it is refused all the same.
func TestDepositsRefusesBadLogs(t *testing.T) {
	bad := map[string]func(*types.Log){
		"address":      func(l *types.Log) { l.Address = depositor },
		"topic":        func(l *types.Log) { l.Topics[0][0]++ },
		"topics short": func(l *types.Log) { l.Topics = l.Topics[:2] },
		"no topics":    func(l *types.Log) { l.Topics = nil },
		"topics long":  func(l *types.Log) { l.Topics = append(l.Topics, common.Hash{}) },
		"id wide":      func(l *types.Log) { l.Topics[1][0] = 1 },
		"from wide":    func(l *types.Log) { l.Topics[2][0] = 1 },
		"data short":   func(l *types.Log) { l.Data = l.Data[:95] },
		"data long":    func(l *types.Log) { l.Data = append(l.Data, 0) },
		"data empty":   func(l *types.Log) { l.Data = nil },
		"data huge":    func(l *types.Log) { l.Data = make([]byte, 1<<20) },
		"price wide":   func(l *types.Log) { l.Data[64] = 1 },
		"removed":      func(l *types.Log) { l.Removed = true },
		"below range":  func(l *types.Log) { l.BlockNumber = 4; l.BlockHash = header(4).Hash() },
		"above range":  func(l *types.Log) { l.BlockNumber = 51; l.BlockHash = header(51).Hash() },
		"no tx":        func(l *types.Log) { l.TxHash = common.Hash{} },
		"no blockhash": func(l *types.Log) { l.BlockHash = common.Hash{} },
	}
	for name, f := range bad {
		a, b, m := pair(100)
		l := depLog(3, 20)
		f(&l)
		a.logs, b.logs, a.rawLogs, b.rawLogs = []types.Log{l}, []types.Log{l}, true, true
		got, err := m.Deposits(ctx, vaultAddr, 5, 50, 5000)
		if !errors.Is(err, ErrBadData) || got != nil {
			t.Fatal(name, got, err)
		}
	}
}

func TestDepositsRefusesDuplicates(t *testing.T) {
	sameLog := []types.Log{depLog(3, 20), depLog(3, 20)}
	sameID := []types.Log{depLog(3, 20), depLog(3, 30)}
	down := []types.Log{depLog(4, 20), depLog(3, 30)}
	for name, logs := range map[string][]types.Log{"same log": sameLog, "same id": sameID, "ids going down": down} {
		_, _, m := pair(100, logs...)
		got, err := m.Deposits(ctx, vaultAddr, 0, 100, 5000)
		if !errors.Is(err, ErrBadData) || got != nil {
			t.Fatal(name, got, err)
		}
	}
	// The same id in two windows.
	_, _, m := pair(100, sameID...)
	_, err := m.Deposits(ctx, vaultAddr, 0, 100, 25)
	wantErr(t, err, ErrBadData)
}

func TestDepositsBlockHash(t *testing.T) {
	// Both sources report a log of a block that is not the one they have.
	l := depLog(3, 20)
	l.BlockHash = common.HexToHash("0xdead")
	_, _, m := pair(100, l)
	_, err := m.Deposits(ctx, vaultAddr, 0, 100, 5000)
	wantErr(t, err, ErrDisagree)
	// The sources agree on the logs, not on the block.
	_, b, m := pair(100, three()...)
	b.forkAt(20)
	_, err = m.Deposits(ctx, vaultAddr, 0, 100, 5000)
	wantErr(t, err, ErrDisagree)
	// They differ on the end of the range.
	_, b, m = pair(100)
	b.forkAt(100)
	_, err = m.Deposits(ctx, vaultAddr, 0, 100, 5000)
	wantErr(t, err, ErrDisagree)
	// A source that does not have the end of the range cannot answer "no logs".
	_, b, m = pair(100)
	b.head = 99
	_, err = m.Deposits(ctx, vaultAddr, 0, 100, 5000)
	wantErr(t, err, ErrUnavailable)
}

func TestDepositsWindowed(t *testing.T) {
	logs := []types.Log{depLog(1, 0), depLog(2, 4999), depLog(3, 5000), depLog(4, 10000), depLog(5, 12000)}
	a, b, m := pair(12000, logs...)
	got, err := m.Deposits(ctx, vaultAddr, 0, 12000, 5000)
	if err != nil || len(got) != 5 {
		t.Fatal(got, err)
	}
	for _, f := range []*fakeSource{a, b} {
		var r [][2]uint64
		for _, q := range f.queries {
			r = append(r, [2]uint64{q.FromBlock.Uint64(), q.ToBlock.Uint64()})
		}
		if len(r) != 3 || r[0] != [2]uint64{0, 4999} || r[1] != [2]uint64{5000, 9999} || r[2] != [2]uint64{10000, 12000} {
			t.Fatal(r)
		}
	}
}

func TestDepositsBounds(t *testing.T) {
	_, _, m := pair(100)
	if _, err := m.Deposits(ctx, vaultAddr, 0, 100, 0); err == nil {
		t.Fatal("window 0")
	}
	if _, err := m.Deposits(ctx, vaultAddr, 101, 100, 5); err == nil {
		t.Fatal("from above to")
	}
	if got, err := m.Deposits(ctx, vaultAddr, 100, 100, math.MaxUint64); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	a, b := fake(math.MaxUint64), fake(math.MaxUint64)
	if _, err := newMulti(a, b).Deposits(ctx, vaultAddr, math.MaxUint64-3, math.MaxUint64, 3); err != nil || len(a.queries) != 2 {
		t.Fatal(a.queries, err)
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	_, err := m.Deposits(c, vaultAddr, 0, 100, 5)
	wantErr(t, err, context.Canceled)
}

func TestLogs(t *testing.T) {
	q := ethereum.FilterQuery{FromBlock: big.NewInt(0), ToBlock: big.NewInt(100), Addresses: []common.Address{vaultAddr}}
	_, _, m := pair(100, three()...)
	got, err := m.Logs(ctx, q)
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	h := common.HexToHash("0x1")
	for name, bad := range map[string]ethereum.FilterQuery{
		"latest from": {ToBlock: q.ToBlock, Addresses: q.Addresses},
		"latest to":   {FromBlock: q.FromBlock, Addresses: q.Addresses},
		"tag":         {FromBlock: q.FromBlock, ToBlock: big.NewInt(-3), Addresses: q.Addresses},
		"no address":  {FromBlock: q.FromBlock, ToBlock: q.ToBlock},
		"block hash":  {BlockHash: &h, Addresses: q.Addresses},
		"inverted":    {FromBlock: big.NewInt(2), ToBlock: big.NewInt(1), Addresses: q.Addresses},
	} {
		if _, err := m.Logs(ctx, bad); err == nil {
			t.Fatal(name)
		}
	}
	q.Topics = [][]common.Hash{{h}}
	_, err = m.Logs(ctx, q)
	wantErr(t, err, ErrBadData)
}

func TestCallIdentical(t *testing.T) {
	a, b, m := pair(10)
	a.callOut, b.callOut = []byte{1, 2}, []byte{1, 2}
	got, err := m.Call(ctx, ethereum.CallMsg{}, big.NewInt(5))
	if err != nil || string(got) != "\x01\x02" {
		t.Fatal(got, err)
	}
	b.callOut = []byte{1, 3}
	got, err = m.Call(ctx, ethereum.CallMsg{}, big.NewInt(5))
	wantErr(t, err, ErrDisagree)
	if got != nil {
		t.Fatal(got)
	}
	b.callOut = nil
	_, err = m.Call(ctx, ethereum.CallMsg{}, big.NewInt(5))
	wantErr(t, err, ErrDisagree)
	b.err["call"] = errors.New("boom")
	_, err = m.Call(ctx, ethereum.CallMsg{}, big.NewInt(5))
	wantErr(t, err, ErrUnavailable)
	for _, n := range []*big.Int{nil, big.NewInt(-1)} {
		if _, err := m.Call(ctx, ethereum.CallMsg{}, n); err == nil {
			t.Fatal("latest accepted", n)
		}
	}
	delete(b.err, "call")
	a.callOut, b.callOut = make([]byte, 2<<20), make([]byte, 2<<20)
	_, err = m.Call(ctx, ethereum.CallMsg{}, big.NewInt(5))
	wantErr(t, err, ErrBadData)
}

func TestContiguousFrom(t *testing.T) {
	deps := func(ids ...uint64) (out []Deposit) {
		for _, id := range ids {
			out = append(out, Deposit{ID: id})
		}
		return
	}
	for _, in := range [][]Deposit{deps(5, 6, 8), deps(6, 7), deps(4, 6)} {
		got, err := ContiguousFrom(in, 5)
		wantErr(t, err, ErrGap)
		if got != nil {
			t.Fatal(got)
		}
	}
	got, err := ContiguousFrom(deps(4, 5, 6), 5)
	if err != nil || len(got) != 2 || got[0].ID != 5 || got[1].ID != 6 {
		t.Fatal(got, err)
	}
	got, err = ContiguousFrom(deps(6, 5), 5)
	if err != nil || len(got) != 2 || got[0].ID != 5 {
		t.Fatal(got, err)
	}
	for _, in := range [][]Deposit{nil, deps(1, 2)} {
		if got, err := ContiguousFrom(in, 5); err != nil || len(got) != 0 {
			t.Fatal(got, err)
		}
	}
	_, err = ContiguousFrom(deps(5, 5, 6), 5)
	wantErr(t, err, ErrBadData)
}

func TestHeaderAtOrBefore(t *testing.T) {
	a, b, m := pair(100000)
	hi := header(100000)
	for _, c := range []struct{ ts, want uint64 }{
		{t0, 0}, {t0 + 1, 0}, {t0 + 3, 1}, {t0 + 3*40 + 2, 40},
		{t0 + 3*99999 + 1, 99999}, {t0 + 3*100000, 100000}, {t0 + 3*77777, 77777},
	} {
		h, err := m.HeaderAtOrBefore(ctx, c.ts, hi)
		if err != nil || h.Number.Uint64() != c.want {
			t.Fatal(c, h, err)
		}
	}
	// Past hi the answer is not decided yet.
	_, err := m.HeaderAtOrBefore(ctx, t0+3*100000+1, hi)
	wantErr(t, err, ErrNotFinal)
	if _, err := m.HeaderAtOrBefore(ctx, t0-1, hi); err == nil {
		t.Fatal("before the chain")
	}
	if _, err := m.HeaderAtOrBefore(ctx, t0, nil); err == nil {
		t.Fatal("nil hi")
	}
	b.forkAt(100000)
	_, err = m.HeaderAtOrBefore(ctx, t0+30, hi)
	wantErr(t, err, ErrDisagree)
	delete(b.forks, 100000)
	b.forkAt(40)
	_, err = m.HeaderAtOrBefore(ctx, t0+3*40, hi)
	wantErr(t, err, ErrDisagree)
	delete(b.forks, 40)
	// Times that go backwards are refused.
	late := header(99999)
	late.Time = t0 + 1<<40
	a.forks[99999], b.forks[99999] = late, late
	_, err = m.HeaderAtOrBefore(ctx, t0+30, hi)
	wantErr(t, err, ErrBadData)
}

// --- DialSource, against a local fake server only ---

const secret = "sEcReT-api-key"

type rpcReply func(method string, params []json.RawMessage) (result any, rpcErr string)

func rpcServer(t *testing.T, reply rpcReply) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		res, e := reply(req.Method, req.Params)
		out := map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res}
		if e != "" {
			out = map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32005, "message": e}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func headerJSON(h *types.Header, hash common.Hash) map[string]any {
	b, _ := json.Marshal(h)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	m["hash"] = hash
	return m
}

func dial(t *testing.T, u string) Source {
	s, err := DialSource(u + "/v2/" + secret + "?key=" + secret)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func noSecret(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "/v2/") {
		t.Fatal("URL in error: ", err)
	}
}

func TestDialSourceHeaders(t *testing.T) {
	var asked atomic.Value
	u := rpcServer(t, func(m string, p []json.RawMessage) (any, string) {
		if m != "eth_getBlockByNumber" {
			return nil, "unexpected"
		}
		var tag string
		_ = json.Unmarshal(p[0], &tag)
		asked.Store(tag)
		switch tag {
		case "finalized", "0x7":
			return headerJSON(header(7), header(7).Hash()), ""
		case "0x8":
			return headerJSON(header(8), common.HexToHash("0x1234")), ""
		case "0x9":
			return headerJSON(header(7), header(7).Hash()), ""
		}
		return nil, ""
	})
	s := dial(t, u)
	h, err := s.FinalizedHeader(ctx)
	if err != nil || h.Hash() != header(7).Hash() || asked.Load() != "finalized" {
		t.Fatal(h, err, asked.Load())
	}
	h, err = s.HeaderByNumber(ctx, big.NewInt(7))
	if err != nil || h.Number.Uint64() != 7 {
		t.Fatal(h, err)
	}
	_, err = s.HeaderByNumber(ctx, big.NewInt(8)) // reported hash is not the header's
	wantErr(t, err, ErrBadData)
	_, err = s.HeaderByNumber(ctx, big.NewInt(9)) // another block
	wantErr(t, err, ErrBadData)
	_, err = s.HeaderByNumber(ctx, big.NewInt(10))
	wantErr(t, err, ethereum.NotFound)
	for _, n := range []*big.Int{nil, big.NewInt(-2)} {
		if _, err := s.HeaderByNumber(ctx, n); err == nil {
			t.Fatal("tag accepted", n)
		}
	}
}

func TestDialSourceLogsAndCalls(t *testing.T) {
	u := rpcServer(t, func(m string, _ []json.RawMessage) (any, string) {
		switch m {
		case "eth_getLogs":
			return []types.Log{depLog(2, 10)}, ""
		case "eth_call":
			return "0x0102", ""
		case "eth_getBalance":
			return "0x10", ""
		}
		return nil, ""
	})
	s := dial(t, u)
	logs, err := s.FilterLogs(ctx, ethereum.FilterQuery{FromBlock: big.NewInt(0), ToBlock: big.NewInt(20)})
	if err != nil || len(logs) != 1 || logs[0].BlockHash != header(10).Hash() {
		t.Fatal(logs, err)
	}
	out, err := s.CallContract(ctx, ethereum.CallMsg{To: &vaultAddr}, big.NewInt(3))
	if err != nil || len(out) != 2 {
		t.Fatal(out, err)
	}
	bal, err := s.BalanceAt(ctx, vaultAddr, big.NewInt(3))
	if err != nil || bal.Int64() != 16 {
		t.Fatal(bal, err)
	}
	_, _, err = s.TransactionByHash(ctx, common.HexToHash("0x1"))
	wantErr(t, err, ethereum.NotFound)
}

func TestDialSourceHidesURL(t *testing.T) {
	// JSON-RPC error that echoes the key.
	s := dial(t, rpcServer(t, func(string, []json.RawMessage) (any, string) { return nil, "bad key " + secret }))
	_, err := s.FinalizedHeader(ctx)
	noSecret(t, err)
	if !strings.Contains(err.Error(), "127.0.0.1") || !strings.Contains(err.Error(), "-32005") {
		t.Fatal(err)
	}
	// HTTP error that echoes the path.
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no "+r.URL.String(), http.StatusForbidden)
	}))
	defer h.Close()
	_, err = dial(t, h.URL).FilterLogs(ctx, ethereum.FilterQuery{})
	noSecret(t, err)
	if !strings.Contains(err.Error(), "403") {
		t.Fatal(err)
	}
	// Unreachable.
	h2 := httptest.NewServer(nil)
	h2.Close()
	_, err = dial(t, h2.URL).CallContract(ctx, ethereum.CallMsg{}, big.NewInt(1))
	noSecret(t, err)
	// Redirects are not followed.
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer target.Close()
	redir := httptest.NewServer(http.RedirectHandler(target.URL+"/"+secret, http.StatusTemporaryRedirect))
	defer redir.Close()
	_, err = dial(t, redir.URL).FinalizedHeader(ctx)
	noSecret(t, err)
	if hits.Load() != 0 {
		t.Fatal("redirect followed")
	}
	// Bad URLs.
	for _, u := range []string{"", "ws://host/" + secret, "http://%zz/" + secret, "https:///" + secret, secret} {
		_, err := DialSource(u)
		noSecret(t, err)
	}
}

func TestDialSourceBoundsAndContext(t *testing.T) {
	huge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":"0x`)
		chunk := strings.Repeat("00", 1<<19)
		for i := 0; i < 40; i++ {
			if _, err := io.WriteString(w, chunk); err != nil {
				return
			}
		}
		_, _ = io.WriteString(w, `"}`)
	}))
	defer huge.Close()
	_, err := dial(t, huge.URL).CallContract(ctx, ethereum.CallMsg{}, big.NewInt(1))
	noSecret(t, err)
	if !strings.Contains(err.Error(), "too large") {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stop }))
	defer slow.Close()
	defer close(stop)
	c, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	_, err = dial(t, slow.URL).FinalizedHeader(c)
	noSecret(t, err)
	wantErr(t, err, context.DeadlineExceeded)
}
