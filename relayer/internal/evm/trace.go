// Traced calls (spec 5.6.3): a claim sent through another contract is known only from the trace of its transaction.

package evm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rpc"
)

// Frame is one call of a transaction: a trace's, or the transaction itself.
type Frame struct {
	Type string
	// Contract is the one the frame runs as: of a DELEGATECALL or CALLCODE the caller's own.
	Contract common.Address
	Input    []byte
	// Reverted: the frame, or one above it, did not succeed.
	Reverted bool
}

// The alarms of a Tracer.
const (
	// AlarmTracesUnavailable: no source gives traces. A claim sent through another contract that matches no record
	// then blocks the bond release of the vault set that signed it.
	AlarmTracesUnavailable = "traces-unavailable"
	// AlarmTraceDisagree: two sources trace one transaction differently.
	AlarmTraceDisagree = "trace-disagree"
)

// ErrNoTrace is a source's answer that it gives no trace.
var ErrNoTrace = errors.New("evm: the source gives no trace")

const (
	maxTraceBytes  = 4 << 20
	maxTraceDepth  = 128
	maxTraceFrames = 4096
)

type traceable interface {
	TraceTransaction(ctx context.Context, tx common.Hash) (json.RawMessage, error)
}

// TraceTransaction is the callTracer answer for tx.
func (s *rpcSource) TraceTransaction(ctx context.Context, tx common.Hash) (json.RawMessage, error) {
	var raw json.RawMessage
	err := s.rpc.CallContext(ctx, &raw, "debug_traceTransaction", tx, map[string]string{"tracer": "callTracer"})
	var (
		status rpc.HTTPError
		coded  rpc.Error
	)
	switch {
	case err == nil:
		return raw, nil
	case errors.Is(err, errTooLarge):
		return nil, fmt.Errorf("%w: trace too large", ErrBadData)
	// a refusal stays one; a limit or a fault of the server passes
	case errors.As(err, &status) && status.StatusCode/100 == 4 && status.StatusCode != http.StatusTooManyRequests &&
		status.StatusCode != http.StatusRequestTimeout,
		errors.As(err, &coded) && coded.ErrorCode() != -32005:
		return nil, fmt.Errorf("%w: %w", ErrNoTrace, s.clean("trace", err))
	}
	return nil, s.clean("trace", err)
}

// Tracer reads the calls of transactions from whichever sources trace them.
type Tracer struct {
	sources []Source

	mu     sync.Mutex
	alarms map[string]bool
}

// NewTracer is a Tracer over the RPC sources.
func NewTracer(sources []Source) *Tracer {
	return &Tracer{sources: slices.Clone(sources), alarms: map[string]bool{}}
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

// Calls are the calls of the successful transaction tx. traced: they are those of a trace, which every source that
// gave one agrees on. Else the one frame is the transaction itself, whose input only hints at what was called. An
// error says to ask again later.
func (x *Tracer) Calls(ctx context.Context, hash common.Hash) ([]Frame, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	tx, err := x.transaction(ctx, hash)
	if err != nil {
		return nil, false, err
	}
	hint := []Frame{{Type: "CALL", Input: tx.Data()}}
	if to := tx.To(); to != nil {
		hint[0].Contract = *to
	}

	type answer struct {
		frames []Frame
		err    error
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
			raw, err := t.TraceTransaction(ctx, hash)
			if err == nil {
				answers[i].frames, err = parseTrace(raw, tx)
			}
			answers[i].err = err
		}()
	}
	wg.Wait()

	var found []Frame
	var malformed, failed error
	differ := false
	for _, a := range answers {
		switch {
		case errors.Is(a.err, ErrNoTrace):
		case errors.Is(a.err, ErrBadData):
			malformed = a.err
		case a.err != nil:
			failed = a.err
		case found == nil:
			found = a.frames
		case !slices.EqualFunc(found, a.frames, sameFrame):
			differ = true
		}
	}
	x.set(AlarmTraceDisagree, differ)
	switch {
	case differ || malformed != nil: // never a guess
		return hint, false, nil
	case found != nil:
		x.set(AlarmTracesUnavailable, false)
		return found, true, nil
	case failed != nil:
		return nil, false, fmt.Errorf("evm: trace: %w", failed)
	}
	x.set(AlarmTracesUnavailable, true)
	return hint, false, nil
}

func sameFrame(a, b Frame) bool {
	return a.Type == b.Type && a.Contract == b.Contract && a.Reverted == b.Reverted && bytes.Equal(a.Input, b.Input)
}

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

type rawFrame struct {
	Type  string            `json:"type"`
	From  *common.Address   `json:"from"`
	To    *common.Address   `json:"to"`
	Input *hexutil.Bytes    `json:"input"`
	Error string            `json:"error"`
	Calls []json.RawMessage `json:"calls"`
}

// parseTrace is the frames of a callTracer answer for tx, the outer call first and each before those it made.
// Anything it does not understand is ErrBadData.
func parseTrace(raw json.RawMessage, tx *types.Transaction) ([]Frame, error) {
	bad := func(why string) ([]Frame, error) { return nil, fmt.Errorf("%w: trace: %s", ErrBadData, why) }
	if len(raw) > maxTraceBytes {
		return bad("too large")
	}
	if !json.Valid(raw) {
		return bad("not JSON")
	}
	var out []Frame
	var walk func(raw json.RawMessage, parent *Frame, depth int) error
	walk = func(raw json.RawMessage, parent *Frame, depth int) error {
		var f *rawFrame
		if depth > maxTraceDepth || len(out) >= maxTraceFrames || json.Unmarshal(raw, &f) != nil || f == nil {
			return errors.New("too deep, too long or not a frame")
		}
		x := Frame{Type: f.Type, Reverted: f.Error != "" || parent != nil && parent.Reverted}
		switch f.Type {
		case "CALL", "STATICCALL", "DELEGATECALL", "CALLCODE":
			if f.To == nil || f.Input == nil {
				return errors.New("a call without its callee or input")
			}
			x.Contract, x.Input = *f.To, *f.Input
		case "CREATE", "CREATE2", "SELFDESTRUCT":
			if f.To != nil {
				x.Contract = *f.To
			}
			if f.Input != nil {
				x.Input = *f.Input
			}
		default:
			return errors.New("a frame of no known type")
		}
		if parent == nil {
			if f.Type != "CALL" || tx.To() == nil || x.Contract != *tx.To() || !bytes.Equal(x.Input, tx.Data()) {
				return errors.New("not the transaction asked for")
			}
		} else {
			// the caller is the contract the frame above runs as
			if f.From != nil && *f.From != parent.Contract {
				return errors.New("a frame called from another contract")
			}
			if f.Type == "DELEGATECALL" || f.Type == "CALLCODE" {
				x.Contract = parent.Contract
			}
		}
		out = append(out, x)
		for _, child := range f.Calls {
			if err := walk(child, &x, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(raw, nil, 0); err != nil {
		return bad(err.Error())
	}
	return out, nil
}
