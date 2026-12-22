package evm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

var (
	traceVault = common.HexToAddress("0x00000000000000000000000000000000000000aa")
	traceWrap  = common.HexToAddress("0x00000000000000000000000000000000000000bb")
	traceOther = common.HexToAddress("0x00000000000000000000000000000000000000cc")
	traceTx    = types.NewTx(&types.LegacyTx{To: &traceWrap, Data: []byte{0xde, 0xad}})
)

// frame is one frame of callTracer's answer.
func frame(typ string, from, to common.Address, input string, more ...string) string {
	s := `{"type":"` + typ + `","from":"` + from.Hex() + `","to":"` + to.Hex() + `","gas":"0x1","gasUsed":"0x1",` +
		`"input":"` + input + `"`
	for _, m := range more {
		s += "," + m
	}
	return s + "}"
}

func calls(f ...string) string { return `"calls":[` + strings.Join(f, ",") + `]` }

func root(more ...string) string { return frame("CALL", traceOther, traceWrap, "0xdead", more...) }

// traceSource answers with a fixed trace; the rest of Source is not asked.
type traceSource struct {
	Source
	raw  string
	err  error
	txno error
}

func (s traceSource) TraceTransaction(context.Context, common.Hash) (json.RawMessage, error) {
	return json.RawMessage(s.raw), s.err
}

func (s traceSource) TransactionByHash(context.Context, common.Hash) (*types.Transaction, bool, error) {
	return traceTx, false, s.txno
}

// noTracer is a source that has no traces at all.
type noTracer struct{ Source }

func (noTracer) TransactionByHash(context.Context, common.Hash) (*types.Transaction, bool, error) {
	return traceTx, false, nil
}

func traced(t *testing.T, sources ...Source) ([]Frame, bool, []string) {
	t.Helper()
	x := NewTracer(sources)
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

func TestTraceNestedCall(t *testing.T) {
	inner := frame("CALL", traceWrap, traceVault, "0x02")
	f, ok, alarms := traced(t, traceSource{raw: root(calls(
		frame("CALL", traceWrap, traceOther, "0x01", calls(frame("STATICCALL", traceOther, traceVault, "0x03"))), inner))})
	want(t, f, ok, "CALL bb dead", "CALL cc 01", "STATICCALL aa 03", "CALL aa 02")
	if len(alarms) != 0 {
		t.Fatal(alarms)
	}
}

// A DELEGATECALL or CALLCODE to the vault runs as the caller: it is not a call of the vault.
func TestTraceDelegateCallDecoy(t *testing.T) {
	f, ok, _ := traced(t, traceSource{raw: root(calls(
		frame("DELEGATECALL", traceWrap, traceVault, "0x01",
			calls(frame("DELEGATECALL", traceWrap, traceOther, "0x02"), frame("CALL", traceWrap, traceVault, "0x03"))),
		frame("CALLCODE", traceWrap, traceVault, "0x04")))})
	want(t, f, ok, "CALL bb dead", "DELEGATECALL bb 01", "DELEGATECALL bb 02", "CALL aa 03", "CALLCODE bb 04")
}

func TestTraceRevertedParent(t *testing.T) {
	f, ok, _ := traced(t, traceSource{raw: root(calls(
		frame("CALL", traceWrap, traceOther, "0x01", `"error":"execution reverted"`,
			calls(frame("CALL", traceOther, traceVault, "0x02", calls(frame("CALL", traceVault, traceOther, "0x03"))))),
		frame("CALL", traceWrap, traceVault, "0x04")))})
	want(t, f, ok, "CALL bb dead", "CALL cc 01 reverted", "CALL aa 02 reverted", "CALL cc 03 reverted", "CALL aa 04")
}

func TestTraceThatIsNotOne(t *testing.T) {
	whole := root(calls(frame("CALL", traceWrap, traceVault, "0x01")))
	deep := frame("CALL", traceWrap, traceWrap, "0x")
	for range maxTraceDepth {
		deep = frame("CALL", traceWrap, traceWrap, "0x", calls(deep))
	}
	for name, raw := range map[string]string{
		"truncated":       whole[:len(whole)-20],
		"no type":         root(calls(`{"from":"` + traceWrap.Hex() + `","to":"` + traceVault.Hex() + `","input":"0x01"}`)),
		"unknown type":    root(calls(frame("MAGIC", traceWrap, traceVault, "0x01"))),
		"no to":           root(calls(`{"type":"CALL","input":"0x01"}`)),
		"no input":        root(calls(`{"type":"CALL","to":"` + traceVault.Hex() + `"}`)),
		"null frame":      root(calls(`null`)),
		"not the tx":      frame("CALL", traceOther, traceWrap, "0xbeef"),
		"not its callee":  frame("CALL", traceOther, traceVault, "0xdead"),
		"another caller":  root(calls(frame("CALL", traceOther, traceVault, "0x01"))),
		"null":            "null",
		"too deep":        root(calls(deep)),
		"too large":       root(`"output":"0x` + strings.Repeat("00", maxTraceBytes/2) + `"`),
		"trailing answer": whole + whole,
	} {
		t.Run(name, func(t *testing.T) {
			f, ok, _ := traced(t, traceSource{raw: raw})
			hinted(t, f, ok)
		})
	}
}

func TestTraceSourcesThatDiffer(t *testing.T) {
	a := traceSource{raw: root(calls(frame("CALL", traceWrap, traceVault, "0x01")))}
	b := traceSource{raw: root(calls(frame("CALL", traceWrap, traceVault, "0x02")))}
	f, ok, alarms := traced(t, a, b)
	hinted(t, f, ok)
	if !slices.Equal(alarms, []string{AlarmTraceDisagree}) {
		t.Fatal(alarms)
	}
	// a second source that says the same, or has none, changes nothing
	f, ok, alarms = traced(t, a, a, noTracer{}, traceSource{err: ErrNoTrace})
	want(t, f, ok, "CALL bb dead", "CALL aa 01")
	if len(alarms) != 0 {
		t.Fatal(alarms)
	}
}

func TestTraceNoSourceHasOne(t *testing.T) {
	x := NewTracer([]Source{noTracer{}, traceSource{err: ErrNoTrace}})
	f, ok, err := x.Calls(context.Background(), traceTx.Hash())
	if err != nil {
		t.Fatal(err)
	}
	hinted(t, f, ok)
	if !slices.Equal(x.Alarms(), []string{AlarmTracesUnavailable}) {
		t.Fatal(x.Alarms())
	}
}

// A source that does not answer is asked again later: nothing is concluded.
func TestTraceSourceThatDoesNotAnswer(t *testing.T) {
	down := errors.New("request failed")
	x := NewTracer([]Source{noTracer{}, traceSource{err: down}})
	if _, _, err := x.Calls(context.Background(), traceTx.Hash()); err == nil || len(x.Alarms()) != 0 {
		t.Fatal(err, x.Alarms())
	}
	x = NewTracer([]Source{traceSource{err: ErrNoTrace, txno: down}})
	if _, _, err := x.Calls(context.Background(), traceTx.Hash()); err == nil {
		t.Fatal("no transaction, and no error")
	}
	raw := root()
	f, ok, _ := traced(t, traceSource{err: down}, traceSource{raw: raw})
	want(t, f, ok, "CALL bb dead")
}

func TestRPCSourceTraceAnswers(t *testing.T) {
	for name, c := range map[string]struct {
		status  int
		body    string
		noTrace bool
	}{
		"method not found": {200, `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"the method does not exist"}}`, true},
		"forbidden":        {403, ``, true},
		"rate limit":       {429, ``, false},
		"limit code":       {200, `{"jsonrpc":"2.0","id":1,"error":{"code":-32005,"message":"limit"}}`, false},
		"server down":      {502, ``, false},
	} {
		t.Run(name, func(t *testing.T) {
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
			_, err = s.(traceable).TraceTransaction(context.Background(), common.Hash{1})
			if err == nil || errors.Is(err, ErrNoTrace) != c.noTrace {
				t.Fatal(err)
			}
		})
	}
}
