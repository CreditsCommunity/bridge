package evm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
)

var (
	traceVault = common.HexToAddress("0xf0000000000000000000000000000000000000aa")
	traceWrap  = common.HexToAddress("0xf0000000000000000000000000000000000000bb")
	traceOther = common.HexToAddress("0xf0000000000000000000000000000000000000cc")
	traceTx    = types.NewTx(&types.LegacyTx{To: &traceWrap, Data: []byte{0xde, 0xad}})
)

// traceFrame is one frame of callTracer's answer.
func traceFrame(typ string, from, to common.Address, input string, more ...string) string {
	s := `{"type":"` + typ + `","from":"` + from.Hex() + `","to":"` + to.Hex() + `","gas":"0x1","gasUsed":"0x1",` +
		`"input":"` + input + `"`
	for _, m := range more {
		s += "," + m
	}
	return s + "}"
}

func calls(f ...string) string { return `"calls":[` + strings.Join(f, ",") + `]` }

func root(more ...string) string { return traceFrame("CALL", traceOther, traceWrap, "0xdead", more...) }

// traceSource answers with a fixed trace; the rest of Source is not asked.
type traceSource struct {
	Source
	raw  string
	err  error
	txno error
	tx   *types.Transaction
}

func (s traceSource) TraceTransaction(_ context.Context, _ common.Hash, read func(*json.Decoder) error) error {
	if s.err != nil {
		return s.err
	}
	return read(json.NewDecoder(strings.NewReader(s.raw)))
}

func (s traceSource) TransactionByHash(context.Context, common.Hash) (*types.Transaction, bool, error) {
	if s.tx != nil {
		return s.tx, false, s.txno
	}
	return traceTx, false, s.txno
}

// noTracer is a source that has no traces at all.
type noTracer struct{ Source }

func (noTracer) TransactionByHash(context.Context, common.Hash) (*types.Transaction, bool, error) {
	return traceTx, false, nil
}

func tracer(trustOne bool, sources ...Source) *Tracer {
	return NewTracer(sources, traceVault, trustOne, nil)
}

// traced asks two sources that give the same answer.
func traced(t *testing.T, raw string) ([]Frame, bool, []string) {
	t.Helper()
	return ask2(t, tracer(false, traceSource{raw: raw}, traceSource{raw: raw}))
}

func ask2(t *testing.T, x *Tracer) ([]Frame, bool, []string) {
	t.Helper()
	f, ok, err := x.Calls(context.Background(), traceTx.Hash())
	if err != nil {
		t.Fatal(err)
	}
	return f, ok, x.Alarms()
}

func got(f []Frame) (out []string) {
	for _, c := range f {
		s := c.Type + " " + common.Bytes2Hex(c.Contract[19:]) + " " + common.Bytes2Hex(c.Input)
		if c.Reverted {
			s += " reverted"
		}
		out = append(out, s)
	}
	return out
}

func want(t *testing.T, f []Frame, ok bool, lines ...string) {
	t.Helper()
	if !ok || !slices.Equal(got(f), lines) {
		t.Fatalf("traced %v: %q", ok, got(f))
	}
}

// hinted is the answer without a trace: the transaction's own input, which attributes nothing.
func hinted(t *testing.T, f []Frame, ok bool) {
	t.Helper()
	if ok || !slices.Equal(got(f), []string{"CALL bb dead"}) {
		t.Fatalf("traced %v: %q", ok, got(f))
	}
}

// Only the calls of the vault that were not undone are kept.
func TestTraceNestedCall(t *testing.T) {
	f, ok, alarms := traced(t, root(calls(
		traceFrame("CALL", traceWrap, traceOther, "0x01", calls(traceFrame("CALL", traceOther, traceVault, "0x03"))),
		traceFrame("STATICCALL", traceWrap, traceVault, "0x04"),
		traceFrame("CALL", traceWrap, traceVault, "0x02"))))
	want(t, f, ok, "CALL aa 03", "CALL aa 02")
	if len(alarms) != 0 {
		t.Fatal(alarms)
	}
}

// A DELEGATECALL or CALLCODE to the vault runs as the caller: it is not a call of the vault.
func TestTraceDelegateCallDecoy(t *testing.T) {
	f, ok, _ := traced(t, root(calls(
		traceFrame("DELEGATECALL", traceWrap, traceVault, "0x01",
			calls(traceFrame("DELEGATECALL", traceWrap, traceOther, "0x02"), traceFrame("CALL", traceWrap, traceVault, "0x03"))),
		traceFrame("CALLCODE", traceWrap, traceVault, "0x04"))))
	want(t, f, ok, "CALL aa 03")
}

// Nothing under a frame that failed counts, whatever it looks like.
func TestTraceRevertedParent(t *testing.T) {
	f, ok, _ := traced(t, root(calls(
		traceFrame("CALL", traceWrap, traceOther, "0x01", `"error":"execution reverted"`, calls(
			traceFrame("CALL", traceOther, traceVault, "0x02"),
			traceFrame("CALL", traceVault, traceVault, "0x05"),
			`{"type":"MAGIC"}`)),
		`{"type":"CREATE","from":"`+traceWrap.Hex()+`","input":"0x60","error":"out of gas"}`,
		traceFrame("CALL", traceWrap, traceVault, "0x04"))))
	want(t, f, ok, "CALL aa 04")
}

// SELFDESTRUCT and precompile frames are nothing to read.
func TestTraceFramesThatAreIgnored(t *testing.T) {
	f, ok, _ := traced(t, root(calls(
		`{"type":"SELFDESTRUCT"}`,
		`{"type":"STATICCALL","to":"0x0000000000000000000000000000000000000001"}`,
		traceFrame("CALL", traceWrap, traceVault, "0x02"))))
	want(t, f, ok, "CALL aa 02")
}

// A contract that claims while it is created: the root is a CREATE of the transaction's input.
func TestTraceOfACreation(t *testing.T) {
	tx := types.NewTx(&types.LegacyTx{Data: []byte{0x60, 0x80}})
	raw := traceFrame("CREATE", traceOther, traceWrap, "0x6080", calls(traceFrame("CALL", traceWrap, traceVault, "0x02")))
	source := traceSource{raw: raw, tx: tx}
	x := tracer(false, source, source)
	f, ok, err := x.Calls(context.Background(), tx.Hash())
	if err != nil {
		t.Fatal(err)
	}
	want(t, f, ok, "CALL aa 02")
}

// Padding frames and depth do not make a trace unusable.
func TestTraceDeepAndWide(t *testing.T) {
	deep := traceFrame("CALL", traceWrap, traceVault, "0x07")
	for range 1000 {
		deep = traceFrame("CALL", traceWrap, traceWrap, "0x", calls(deep))
	}
	pad := strings.Repeat(traceFrame("CALL", traceWrap, traceOther, "0x01")+",", 6000)
	f, ok, _ := traced(t, root(`"calls":[`+pad+deep+`]`))
	want(t, f, ok, "CALL aa 07")
}

func TestTraceThatIsNotOne(t *testing.T) {
	whole := root(calls(traceFrame("CALL", traceWrap, traceVault, "0x01")))
	deep := traceFrame("CALL", traceWrap, traceWrap, "0x")
	for range maxTraceDepth + 1 {
		deep = traceFrame("CALL", traceWrap, traceWrap, "0x", calls(deep))
	}
	for name, raw := range map[string]string{
		"truncated":      whole[:len(whole)-20],
		"no type":        root(calls(`{"from":"` + traceWrap.Hex() + `","to":"` + traceVault.Hex() + `","input":"0x01"}`)),
		"unknown type":   root(calls(traceFrame("MAGIC", traceWrap, traceVault, "0x01"))),
		"no to":          root(calls(`{"type":"CALL","input":"0x01"}`)),
		"no input":       root(calls(`{"type":"CALL","to":"` + traceVault.Hex() + `"}`)),
		"null frame":     root(calls(`null`)),
		"not the tx":     traceFrame("CALL", traceOther, traceWrap, "0xbeef"),
		"not its callee": traceFrame("CALL", traceOther, traceVault, "0xdead"),
		"failed root":    root(`"error":"execution reverted"`),
		"another caller": root(calls(traceFrame("CALL", traceOther, traceVault, "0x01"))),
		"null":           "null",
		"too deep":       root(calls(deep)),
		"too many":       root(`"calls":[` + strings.Repeat(traceFrame("CALL", traceWrap, traceVault, "0x01")+",", maxVaultCalls) + traceFrame("CALL", traceWrap, traceVault, "0x01") + `]`),
	} {
		t.Run(name, func(t *testing.T) {
			f, ok, _ := traced(t, raw)
			hinted(t, f, ok)
		})
	}
}

func TestTraceSourcesThatDiffer(t *testing.T) {
	a := traceSource{raw: root(calls(traceFrame("CALL", traceWrap, traceVault, "0x01")))}
	b := traceSource{raw: root(calls(traceFrame("CALL", traceWrap, traceVault, "0x02")))}
	f, ok, alarms := ask2(t, tracer(false, a, b))
	hinted(t, f, ok)
	if !slices.Equal(alarms, []string{AlarmTraceDisagree}) {
		t.Fatal(alarms)
	}
	// sources without traces change nothing
	f, ok, alarms = ask2(t, tracer(false, a, a, noTracer{}, traceSource{err: ErrNoTrace}))
	want(t, f, ok, "CALL aa 01")
	if len(alarms) != 0 {
		t.Fatal(alarms)
	}
}

// One source that answers with a trace that cannot be read makes the transaction "not traced": that is an alarm.
func TestTraceSourceWithAMalformedTraceIsAnAlarm(t *testing.T) {
	good := traceSource{raw: root(calls(traceFrame("CALL", traceWrap, traceVault, "0x01")))}
	bad := traceSource{raw: `{"calls": 7}`}
	f, ok, alarms := ask2(t, tracer(false, good, good, bad))
	hinted(t, f, ok)
	if !slices.Equal(alarms, []string{AlarmTraceDisagree}) {
		t.Fatal(alarms)
	}
}

func TestTraceNeedsTwoSources(t *testing.T) {
	one := traceSource{raw: root(calls(traceFrame("CALL", traceWrap, traceVault, "0x01")))}
	for _, sources := range [][]Source{{noTracer{}, traceSource{err: ErrNoTrace}}, {one, noTracer{}}} {
		f, ok, alarms := ask2(t, tracer(false, sources...))
		hinted(t, f, ok)
		if !slices.Equal(alarms, []string{AlarmTracesUnavailable}) {
			t.Fatal(alarms)
		}
	}
	// the operator trusts one
	f, ok, alarms := ask2(t, tracer(true, one, noTracer{}))
	want(t, f, ok, "CALL aa 01")
	if len(alarms) != 0 {
		t.Fatal(alarms)
	}
}

// A source that does not answer is asked again later: nothing is concluded.
func TestTraceSourceThatDoesNotAnswer(t *testing.T) {
	down := errors.New("request failed")
	one := traceSource{raw: root()}
	for _, x := range []*Tracer{tracer(false, one, traceSource{err: down}), tracer(false, noTracer{}, traceSource{err: down}),
		tracer(false, traceSource{err: ErrNoTrace, txno: down})} {
		if _, _, err := x.Calls(context.Background(), traceTx.Hash()); err == nil || len(x.Alarms()) != 0 {
			t.Fatal(err, x.Alarms())
		}
	}
	// two that agree are enough
	f, ok, _ := ask2(t, tracer(false, traceSource{err: down}, one, one))
	if !ok || len(f) != 0 {
		t.Fatal(ok, got(f))
	}
}

func TestRPCSourceTraceAnswers(t *testing.T) {
	answer := `{"jsonrpc":"2.0","id":1,"result":` + root() + `}`
	for name, c := range map[string]struct {
		status int
		body   string
		limit  int64
		want   error
	}{
		"the trace":        {200, answer, 0, nil},
		"cut short":        {200, answer[:len(answer)-30], 0, ErrBadData},
		"too large":        {200, answer, 40, ErrTraceTooLarge},
		"method not found": {200, `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"no such method"}}`, 0, ErrNoTrace},
		"forbidden":        {403, ``, 0, ErrNoTrace},
		"rate limit":       {429, ``, 0, errPassing},
		"limit code":       {200, `{"jsonrpc":"2.0","id":1,"error":{"code":-32005,"message":"limit"}}`, 0, errPassing},
		"server down":      {502, ``, 0, errPassing},
	} {
		t.Run(name, func(t *testing.T) {
			if c.limit > 0 {
				defer func(n int64) { maxTraceBytes = n }(maxTraceBytes)
				maxTraceBytes = c.limit
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(c.status)
				w.Write([]byte(c.body))
			}))
			defer srv.Close()
			s, err := DialSource(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			x := []Frame{}
			err = s.(traceable).TraceTransaction(context.Background(), common.Hash{1}, func(d *json.Decoder) (err error) {
				x, err = parseTrace(d, traceTx, traceVault)
				return err
			})
			switch c.want {
			case nil:
				if err != nil || len(x) != 0 {
					t.Fatal(err, x)
				}
			case errPassing:
				if err == nil || errors.Is(err, ErrNoTrace) || errors.Is(err, ErrBadData) {
					t.Fatal(err)
				}
			default:
				if !errors.Is(err, c.want) {
					t.Fatal(err)
				}
			}
		})
	}
}

// errPassing marks a case of an error that passes: the source is asked again.
var errPassing = errors.New("passing")

// traceServer answers debug_traceTransaction with write, and counts the requests.
func traceServer(t *testing.T, write func(w http.ResponseWriter, r *http.Request)) (traceable, *atomic.Int32) {
	t.Helper()
	asked := new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		write(w, r)
	}))
	t.Cleanup(srv.Close)
	s, err := DialSource(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return s.(traceable), asked
}

func readTrace(ctx context.Context, s traceable) ([]Frame, error) {
	var out []Frame
	err := s.TraceTransaction(ctx, common.Hash{1}, func(d *json.Decoder) (err error) {
		out, err = parseTrace(d, traceTx, traceVault)
		return err
	})
	return out, err
}

// What is not read is dropped as it comes; what is read has its own limit.
func TestTraceValuesAreLimitedAndTheRestSkipped(t *testing.T) {
	defer func(n int) { maxTraceValue = n }(maxTraceValue)
	maxTraceValue = 1000
	long := "0x" + strings.Repeat("ab", 2000)
	for name, c := range map[string]struct {
		result string
		want   error
	}{
		"output":      {root(`"output":"`+long+`"`, `"revertReason":"a \" quote `+long+`"`), nil},
		"other value": {root(`"logs":[{"data":"` + long + `","topics":["0x01"]}]`), nil},
		"input":       {root(calls(traceFrame("CALL", traceWrap, traceVault, long))), ErrTraceTooLarge},
		"a long list": {root(`"logs":["` + long + `"]`), ErrTraceTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := traceServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":` + c.result + `}`))
			})
			if _, err := readTrace(context.Background(), s); !errors.Is(err, c.want) || (err == nil) != (c.want == nil) {
				t.Fatal(err)
			}
		})
	}
}

// A body that does not arrive in time is a timeout, not a trace too large, and it is asked for 3 times in a row at most.
func TestTraceThatDoesNotArriveInTime(t *testing.T) {
	release := make(chan struct{})
	s, asked := traceServer(t, holdBody(release))
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := readTrace(ctx, s); errors.Is(err, ErrTraceTooLarge) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	asked.Store(0)
	x := tracer(false, slowSource{traceable: s}, slowSource{traceable: s})
	x.timeout = 200 * time.Millisecond
	for range 5 {
		f, ok, alarms := ask2(t, x)
		hinted(t, f, ok)
		if !slices.Equal(alarms, []string{"trace-timeout"}) {
			t.Fatal(alarms)
		}
	}
	if n := asked.Load(); n != 6 { // two sources, three tries
		t.Fatal("asked", n)
	}
}

// holdBody starts an answer and does not end it.
func holdBody(release chan struct{}) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"calls":[`))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}
}

// slowSource is a traceServer's source with the transaction of the tests.
type slowSource struct {
	traceable
	Source
}

func (slowSource) TransactionByHash(context.Context, common.Hash) (*types.Transaction, bool, error) {
	return traceTx, false, nil
}

// The answers of Anvil for a claim that did not go straight to the vault (testdata/trace, anvil_test.go).
func TestTracesOfAnvil(t *testing.T) {
	// the vault of anvil_test.go's deployment
	vault := common.HexToAddress("0x5fc8d32690cc91d4c39d9d3abcbd16989f875707")
	for _, c := range []struct {
		name  string
		calls int
	}{
		{"wrapper", 1},      // through a contract: the vault executes it
		{"delegatecall", 0}, // the vault's code on another contract's storage pays nothing of the vault's
		{"reverted", 0},     // only the parent carries the error: its whole subtree is undone
	} {
		t.Run(c.name, func(t *testing.T) {
			raw, err := os.ReadFile("testdata/trace/" + c.name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var root struct {
				To    common.Address
				Input hexutil.Bytes
			}
			if err := json.Unmarshal(raw, &root); err != nil {
				t.Fatal(err)
			}
			s := traceSource{raw: string(raw), tx: types.NewTx(&types.LegacyTx{To: &root.To, Data: root.Input})}
			f, ok, alarms := ask2(t, NewTracer([]Source{s, s}, vault, false, nil))
			if !ok || len(alarms) != 0 || len(f) != c.calls {
				t.Fatal("traced", ok, alarms, got(f))
			}
			if c.calls == 1 && (f[0].Type != "CALL" || f[0].Contract != vault || f[0].Reverted ||
				!strings.HasPrefix(hexutil.Encode(f[0].Input), "0x24756277")) {
				t.Fatal(got(f))
			}
		})
	}
}
