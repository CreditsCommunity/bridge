// Traced calls (spec 5.6.3): a claim sent through another contract, or from a constructor, is known only from the trace
// of its transaction. All that is read from a trace is the calls of the vault that were not undone.

package evm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
)

// Frame is one call of a transaction: a traced one of the vault, or the transaction itself.
type Frame struct {
	Type     string
	Contract common.Address
	Input    []byte
	// Reverted: the frame, or one above it, did not succeed. Such frames of a trace are dropped.
	Reverted bool
}

// The alarms of a Tracer.
const (
	// AlarmTracesUnavailable: fewer than two sources give traces (one, when the operator trusts it). A claim sent
	// through another contract that matches no record then blocks the bond release of the vault set that signed it.
	AlarmTracesUnavailable = "traces-unavailable"
	// AlarmTraceDisagree: two sources trace one transaction differently.
	AlarmTraceDisagree = "trace-disagree"
	// AlarmTraceTooLarge: a trace is larger than what is read; the log names the transaction.
	AlarmTraceTooLarge = "trace-too-large"
	// AlarmTraceTimeout: a trace does not come in the time of a reading; the log names the transaction.
	AlarmTraceTimeout = "trace-timeout"
)

var (
	// ErrNoTrace is a source's answer that it gives no trace.
	ErrNoTrace = errors.New("evm: the source gives no trace")
	// ErrTraceTooLarge is a trace over maxTraceBytes.
	ErrTraceTooLarge = errors.New("evm: the trace is too large")
	// ErrTraceTimeout is a trace that did not come in the time of a reading.
	ErrTraceTimeout = fmt.Errorf("evm: the trace did not come in time: %w", context.DeadlineExceeded)
)

// maxTraceBytes bounds one answer to what can be read in time: a block of ordinary calls traces to a few MB.
// maxTraceValue bounds each value that is held; the others are dropped as they come.
var (
	maxTraceBytes int64 = 64 << 20
	maxTraceValue       = 8 << 20
)

const (
	maxTraceDepth = 1024 // the EVM's
	// maxVaultCalls bounds what is kept of a trace: a claim costs over 50,000 gas, so a block has fewer.
	maxVaultCalls = 1024
	// traceTries bounds how often the trace of one transaction is read and found too large, or not come in time,
	// before it is read only once every traceRetry.
	traceTries = 3
	traceRetry = time.Hour
)

// traceFails are the readings of one transaction's trace that failed.
type traceFails struct {
	large, late int
	next        time.Time // once one of them reached traceTries, the next reading
	alarm       string    // of the last one
}

type traceable interface {
	// TraceTransaction hands read the decoder standing at the result of debug_traceTransaction with callTracer.
	TraceTransaction(ctx context.Context, tx common.Hash, read func(*json.Decoder) error) error
}

// TraceTransaction reads the answer as it comes, without holding it.
func (s *rpcSource) TraceTransaction(ctx context.Context, tx common.Hash, read func(*json.Decoder) error) error {
	fail := func(why string) error { return fmt.Errorf("evm: %s trace: %s", s.host, why) }
	body := `{"jsonrpc":"2.0","id":1,"method":"debug_traceTransaction","params":["` + tx.Hex() +
		`",{"tracer":"callTracer"}]}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, strings.NewReader(body))
	if err != nil {
		return fail("request not made")
	}
	req.Header.Set("Content-Type", "application/json")
	// no error of the client is passed on: the URL may carry a key
	resp, err := s.http.Do(req)
	if err != nil {
		return fail("request failed")
	}
	defer resp.Body.Close()
	switch code := resp.StatusCode; {
	case code == http.StatusTooManyRequests || code == http.StatusRequestTimeout:
		return fail(resp.Status)
	case code/100 == 4: // a refusal stays one
		return fmt.Errorf("%w: %s", ErrNoTrace, resp.Status)
	case code != http.StatusOK:
		return fail(resp.Status)
	}
	dec := json.NewDecoder(&skimmer{r: bufio.NewReader(&limitBody{resp.Body, maxTraceBytes})})
	err = readAnswer(dec, read)
	switch {
	// the body did not come in time
	case err != nil && (errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)):
		return ErrTraceTimeout
	case err == nil || errors.Is(err, ErrNoTrace) || errors.Is(err, ErrBadData) || errors.Is(err, errPassingRPC):
		return err
	case errors.Is(err, errTooLarge) || errors.Is(err, ErrTraceTooLarge):
		return ErrTraceTooLarge
	case cutShort(err):
		return fmt.Errorf("%w: trace cut short or not JSON", ErrBadData)
	}
	return fail("answer not read")
}

// skimmer passes a JSON text on, with the string values that are not read left empty, so that they are never held.
// A value or a name longer than maxTraceValue ends it with ErrTraceTooLarge.
type skimmer struct {
	r                 *bufio.Reader
	in, escaped, skip bool
	name              bool // the string read is not a value after a colon: it may be a member's name
	last              byte // the last byte outside a string that is not space
	key               []byte
	length            int
}

func (s *skimmer) Read(p []byte) (n int, err error) {
	for n < len(p) {
		if n > 0 && s.r.Buffered() == 0 {
			return n, nil
		}
		c, err := s.r.ReadByte()
		if err != nil {
			return n, err
		}
		switch {
		case s.in && !s.escaped && c == '"':
			s.in, s.skip, s.last = false, false, c
		case s.in:
			s.escaped = !s.escaped && c == '\\'
			if s.skip {
				continue
			}
			if s.length++; s.length > maxTraceValue {
				return n, ErrTraceTooLarge
			}
			if s.name && len(s.key) < 16 {
				s.key = append(s.key, c)
			}
		case c == '"':
			s.in, s.length, s.name = true, 0, s.last != ':'
			switch string(s.key) {
			case "type", "from", "to", "input", "error", "jsonrpc", "message":
				s.skip = false
			default:
				s.skip = !s.name
			}
			if s.name {
				s.key = s.key[:0]
			}
		case c != ' ' && c != '\t' && c != '\n' && c != '\r':
			s.last = c
		}
		p[n] = c
		n++
	}
	return n, nil
}

// cutShort says that the answer ended early or is not JSON.
func cutShort(err error) bool {
	var syntax *json.SyntaxError
	var typed *json.UnmarshalTypeError
	return errors.As(err, &syntax) || errors.As(err, &typed) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF)
}

var errPassingRPC = errors.New("evm: the source cannot answer now")

// readAnswer reads a JSON-RPC answer, giving its result to read.
func readAnswer(dec *json.Decoder, read func(*json.Decoder) error) error {
	if err := delim(dec, '{'); err != nil {
		return err
	}
	answered := false
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		switch key {
		case "result":
			if err := read(dec); err != nil {
				return err
			}
			answered = true
		case "error":
			var e struct {
				Code int `json:"code"`
			}
			if err := dec.Decode(&e); err != nil {
				return err
			}
			if e.Code == -32005 { // a limit
				return errPassingRPC
			}
			return fmt.Errorf("%w: JSON-RPC error %d", ErrNoTrace, e.Code)
		default:
			if err := dec.Decode(new(json.RawMessage)); err != nil {
				return err
			}
		}
	}
	if err := delim(dec, '}'); err != nil {
		return err
	}
	if !answered {
		return fmt.Errorf("%w: no result", ErrBadData)
	}
	return nil
}

func delim(dec *json.Decoder, want json.Delim) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	if t != want {
		return fmt.Errorf("%w: trace: not what was expected", ErrBadData)
	}
	return nil
}

// Tracer reads the calls of the vault in transactions from the sources that trace them.
type Tracer struct {
	sources []Source
	vault   common.Address
	// trustOne takes one source's trace without a second: a lying one can hide a call, and frame nobody.
	trustOne bool
	log      *slog.Logger
	// timeout bounds one reading of a trace.
	timeout time.Duration
	// now paces the readings of a trace that failed 3 times.
	now func() time.Time

	mu     sync.Mutex
	fails  map[common.Hash]traceFails
	alarms map[string]bool
}

// NewTracer is a Tracer of vault's calls over the RPC sources.
func NewTracer(sources []Source, vault common.Address, trustOne bool, log *slog.Logger) *Tracer {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Tracer{sources: slices.Clone(sources), vault: vault, trustOne: trustOne, log: log, timeout: callTimeout,
		now: time.Now, fails: map[common.Hash]traceFails{}, alarms: map[string]bool{}}
}

// Alarms are the alarms that stand: each until a later transaction no longer gives its cause.
func (x *Tracer) Alarms() (out []string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for name, on := range x.alarms {
		if on {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func (x *Tracer) set(name string, on bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.alarms[name] = on
}

// Calls are the calls of the successful transaction tx. traced: they are the vault's, not undone, as two sources give
// them alike. Else the one frame is the transaction itself, whose input only hints at what was called. An error says to
// ask again later.
func (x *Tracer) Calls(ctx context.Context, hash common.Hash) ([]Frame, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, x.timeout)
	defer cancel()
	tx, err := x.transaction(ctx, hash)
	if err != nil {
		return nil, false, err
	}
	hint := []Frame{{Type: "CALL", Input: tx.Data()}}
	if to := tx.To(); to != nil {
		hint[0].Contract = *to
	}

	x.mu.Lock()
	before := x.fails[hash]
	x.mu.Unlock()
	if (before.large >= traceTries || before.late >= traceTries) && x.now().Before(before.next) {
		x.set(before.alarm, true)
		return hint, false, nil
	}
	type answer struct {
		calls []Frame
		err   error
	}
	answers := make([]answer, len(x.sources))
	var wg sync.WaitGroup
	for i, s := range x.sources {
		t, ok := s.(traceable)
		if !ok {
			answers[i].err = ErrNoTrace
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i].err = t.TraceTransaction(ctx, hash, func(dec *json.Decoder) (err error) {
				answers[i].calls, err = parseTrace(dec, tx, x.vault)
				return err
			})
		}()
	}
	wg.Wait()

	var found []Frame
	var given int
	var malformed, large, late, failed error
	differ := false
	for _, a := range answers {
		switch {
		case errors.Is(a.err, ErrNoTrace):
		case errors.Is(a.err, ErrTraceTooLarge):
			large = a.err
		case errors.Is(a.err, ErrTraceTimeout):
			late = a.err
		case errors.Is(a.err, ErrBadData):
			malformed = a.err
		case a.err != nil:
			failed = a.err
		default:
			if given > 0 && !slices.EqualFunc(found, a.calls, sameFrame) {
				differ = true
			}
			found = a.calls
			given++
		}
	}
	// a source whose trace cannot be read is one that gives another answer: without the alarm it could keep every
	// claim made through a contract "not traced" and nobody would know
	if malformed != nil {
		x.log.Error("alarm "+AlarmTraceDisagree, "tx", hash, "error", malformed)
	}
	x.set(AlarmTraceDisagree, differ || malformed != nil)
	enough := given >= 2 || given == 1 && x.trustOne
	switch {
	case differ || malformed != nil: // never a guess
		return hint, false, nil
	case enough:
		x.set(AlarmTracesUnavailable, false)
		x.set(AlarmTraceTooLarge, false)
		x.set(AlarmTraceTimeout, false)
		x.mu.Lock()
		delete(x.fails, hash)
		x.mu.Unlock()
		return found, true, nil
	case failed != nil:
		return nil, false, fmt.Errorf("evm: trace: %w", failed)
	case large != nil || late != nil:
		x.mu.Lock()
		f := x.fails[hash]
		tries := 0
		if large != nil {
			f.large, f.alarm = f.large+1, AlarmTraceTooLarge
			tries = f.large
		} else {
			f.late, f.alarm = f.late+1, AlarmTraceTimeout
			tries = f.late
		}
		f.next = x.now().Add(traceRetry)
		x.fails[hash] = f
		x.mu.Unlock()
		x.log.Error("alarm "+f.alarm, "tx", hash, "try", tries)
		x.set(f.alarm, true)
		return hint, false, nil
	}
	x.set(AlarmTracesUnavailable, true)
	return hint, false, nil
}

func sameFrame(a, b Frame) bool { return a.Contract == b.Contract && bytes.Equal(a.Input, b.Input) }

func (x *Tracer) transaction(ctx context.Context, hash common.Hash) (*types.Transaction, error) {
	err := errors.New("no source")
	for _, s := range x.sources {
		tx, _, e := s.TransactionByHash(ctx, hash)
		if e == nil && tx != nil {
			return tx, nil
		}
		err = e
	}
	return nil, fmt.Errorf("evm: transaction of a claim: %w", err)
}

// traceNode is what is known of a frame once it is read to its end.
type traceNode struct {
	from      *common.Address
	calls     []Frame // of the vault, in it and under it
	malformed string  // of it or under it; nothing under a failed frame counts
}

// parseTrace is the calls of vault that were not undone in a callTracer answer for tx, in order. Anything it does not
// understand, outside a failed frame, is ErrBadData. The answer is read as it comes: a frame's type and error may
// follow the calls it made.
func parseTrace(dec *json.Decoder, tx *types.Transaction, vault common.Address) ([]Frame, error) {
	var frame func(depth int) (traceNode, error)
	frame = func(depth int) (out traceNode, err error) {
		var f struct {
			typ, errText string
			to           *common.Address
			input        *hexutil.Bytes
		}
		var froms []common.Address
		if depth > maxTraceDepth {
			return out, fmt.Errorf("%w: trace too deep", ErrBadData)
		}
		if err := delim(dec, '{'); err != nil {
			return out, err
		}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return out, err
			}
			var into any
			switch key {
			case "type":
				into = &f.typ
			case "error":
				into = &f.errText
			case "from":
				into = &out.from
			case "to":
				into = &f.to
			case "input":
				into = &f.input
			case "calls":
				if err := delim(dec, '['); err != nil {
					return out, err
				}
				for dec.More() {
					child, err := frame(depth + 1)
					if err != nil {
						return out, err
					}
					if child.from != nil {
						froms = append(froms, *child.from)
					}
					out.calls = append(out.calls, child.calls...)
					if child.malformed != "" {
						out.malformed = child.malformed
					}
					if len(out.calls) > maxVaultCalls {
						return out, fmt.Errorf("%w: trace with too many calls of the vault", ErrBadData)
					}
				}
				if err := delim(dec, ']'); err != nil {
					return out, err
				}
				continue
			}
			if into == nil {
				err = skip(dec)
			} else {
				err = dec.Decode(into)
			}
			if err != nil {
				return out, err
			}
		}
		if err := delim(dec, '}'); err != nil {
			return out, err
		}
		if f.errText != "" { // undone, and all under it
			if depth == 0 {
				return out, fmt.Errorf("%w: trace of a failed transaction", ErrBadData)
			}
			return traceNode{from: out.from}, nil
		}
		if f.to != nil && precompile(*f.to) || f.typ == "SELFDESTRUCT" {
			return traceNode{}, nil
		}
		var callee common.Address
		var input []byte
		if f.to != nil {
			callee = *f.to
		}
		if f.input != nil {
			input = *f.input
		}
		switch f.typ {
		case "CALL", "STATICCALL", "DELEGATECALL", "CALLCODE", "CREATE", "CREATE2":
			if f.to == nil || f.input == nil {
				out.malformed = "a frame without its callee or input"
			}
		default:
			out.malformed = "a frame of no known type"
		}
		// the caller of a frame is the contract the one above runs as, which of a delegated call is not its callee
		if f.typ != "DELEGATECALL" && f.typ != "CALLCODE" && slices.ContainsFunc(froms,
			func(a common.Address) bool { return a != callee }) {
			out.malformed = "a frame called from another contract"
		}
		if depth == 0 {
			to, create := tx.To(), f.typ == "CREATE" || f.typ == "CREATE2"
			if !bytes.Equal(input, tx.Data()) || to == nil && !create || to != nil && (f.typ != "CALL" || callee != *to) {
				out.malformed = "not the transaction asked for"
			}
		}
		if f.typ == "CALL" && callee == vault {
			out.calls = append([]Frame{{Type: "CALL", Contract: vault, Input: input}}, out.calls...)
		}
		return out, nil
	}
	root, err := frame(0)
	if err != nil {
		if cutShort(err) {
			err = fmt.Errorf("%w: trace cut short or not JSON", ErrBadData)
		}
		return nil, err
	}
	if root.malformed != "" {
		return nil, fmt.Errorf("%w: trace: %s", ErrBadData, root.malformed)
	}
	if len(root.calls) > maxVaultCalls {
		return nil, fmt.Errorf("%w: trace with too many calls of the vault", ErrBadData)
	}
	return root.calls, nil
}

// skip reads past one value a token at a time.
func skip(dec *json.Decoder) error {
	for depth := 0; ; {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		switch t {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth <= 0 {
			return nil
		}
	}
}

// precompile says that a is one of the chain's built-in contracts (0x01 to 0x1ff).
func precompile(a common.Address) bool {
	return [18]byte(a[:18]) == [18]byte{} && a[18] <= 1 && (a[18] != 0 || a[19] != 0)
}
