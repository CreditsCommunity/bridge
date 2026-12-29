// Package rpcproxy stands between the relayer and Anvil in the end-to-end tests (plan Decision 22). Anvil has no
// Polygon finality, so the tag "finalized" is answered as the block `latest - lag`; and a test can make one source lie,
// with SetFault. It is a test tool: no limits beyond the size of a message, no access control.
package rpcproxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

const maxMessage = 16 << 20

// Fault is one lie of the source.
type Fault interface{ isFault() }

// DropDepositLog leaves the Deposit event of id ID out of logs and receipts.
type DropDepositLog struct{ ID uint64 }

// AlterDepositLog reports the amount of the Deposit of id ID as one unit more.
type AlterDepositLog struct{ ID uint64 }

// AlterBlockHash serves another block number N: its extra data, and with it its hash, differs, consistently in the
// block, its logs and its receipts, so that only a second source can tell.
type AlterBlockHash struct{ N uint64 }

// HoldFinalized keeps the finalized block at At or below, however far the chain goes: what comes after it can still be
// replaced.
type HoldFinalized struct{ At uint64 }

// Down answers every request with an error, as a source that is away does.
type Down struct{}

func (Down) isFault()            {}
func (HoldFinalized) isFault()   {}
func (DropDepositLog) isFault()  {}
func (AlterDepositLog) isFault() {}
func (AlterBlockHash) isFault()  {}

// Proxy is an http.Handler of Ethereum JSON-RPC in front of one upstream.
type Proxy struct {
	upstream string
	lag      uint64
	client   http.Client

	mu     sync.Mutex
	faults []Fault
	real   map[common.Hash]common.Hash // altered block hash -> the upstream's
}

// New makes a proxy of upstream (a URL) whose finalized block is finalityLag below the latest.
func New(upstream string, finalityLag uint64) *Proxy {
	return &Proxy{upstream: upstream, lag: finalityLag, client: http.Client{Timeout: 30 * time.Second},
		real: map[common.Hash]common.Hash{}}
}

// SetFault adds a fault; it holds until ClearFaults.
func (p *Proxy) SetFault(f Fault) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.faults = append(p.faults, f)
}

// ClearFaults makes the source honest again.
func (p *Proxy) ClearFaults() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.faults = nil
}

type object = map[string]json.RawMessage

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// ServeHTTP forwards one request or batch.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if slices.Contains(p.active(), Fault(Down{})) {
		http.Error(w, "the source is down", http.StatusServiceUnavailable)
		return
	}
	out, err := p.forward(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(out)
}

func (p *Proxy) forward(r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxMessage))
	if err != nil {
		return nil, err
	}
	batch := bytes.HasPrefix(bytes.TrimSpace(body), []byte("["))
	var requests []request
	if batch {
		err = json.Unmarshal(body, &requests)
	} else {
		requests = make([]request, 1)
		err = json.Unmarshal(body, &requests[0])
	}
	if err != nil {
		return nil, fmt.Errorf("rpcproxy: request: %w", err)
	}
	finalized := ""
	for i := range requests {
		if bytes.Contains(requests[i].Params, []byte(`"finalized"`)) {
			if finalized == "" {
				if finalized, err = p.finalized(); err != nil {
					return nil, err
				}
			}
			requests[i].Params = bytes.ReplaceAll(requests[i].Params, []byte(`"finalized"`), []byte(`"`+finalized+`"`))
		}
		p.mu.Lock()
		for altered, real := range p.real {
			requests[i].Params = bytes.ReplaceAll(requests[i].Params, []byte(altered.Hex()), []byte(real.Hex()))
		}
		p.mu.Unlock()
	}

	var answers []object
	if batch {
		err = p.post(requests, &answers)
	} else {
		answers = make([]object, 1)
		err = p.post(requests[0], &answers[0])
	}
	if err != nil {
		return nil, err
	}
	methods := map[string]string{}
	for _, q := range requests {
		methods[string(q.ID)] = q.Method
	}
	for _, a := range answers {
		result, ok := a["result"]
		if !ok || string(result) == "null" {
			continue
		}
		if a["result"], err = p.rewrite(methods[string(a["id"])], result); err != nil {
			return nil, err
		}
	}
	if batch {
		return json.Marshal(answers)
	}
	return json.Marshal(answers[0])
}

func (p *Proxy) post(in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	resp, err := p.client.Post(p.upstream, "application/json", bytes.NewReader(body))
	if err != nil {
		return errors.New("rpcproxy: upstream unreachable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("rpcproxy: upstream status %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxMessage)).Decode(out)
}

// ask is one request of the proxy's own.
func (p *Proxy) ask(method, params string, result any) error {
	var a struct {
		Result json.RawMessage `json:"result"`
	}
	q := request{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: method, Params: json.RawMessage(params)}
	if err := p.post(q, &a); err != nil {
		return err
	}
	if len(a.Result) == 0 || string(a.Result) == "null" {
		return fmt.Errorf("rpcproxy: upstream has no answer to %s", method)
	}
	return json.Unmarshal(a.Result, result)
}

func (p *Proxy) finalized() (string, error) {
	var latest hexutil.Uint64
	if err := p.ask("eth_blockNumber", "[]", &latest); err != nil {
		return "", err
	}
	n := uint64(latest)
	n -= min(n, p.lag)
	for _, f := range p.active() {
		if hold, ok := f.(HoldFinalized); ok {
			n = min(n, hold.At)
		}
	}
	return hexutil.EncodeUint64(n), nil
}

func (p *Proxy) active() []Fault {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.faults)
}

func (p *Proxy) rewrite(method string, result json.RawMessage) (json.RawMessage, error) {
	faults := p.active()
	if len(faults) == 0 {
		return result, nil
	}
	switch method {
	case "eth_getBlockByNumber", "eth_getBlockByHash":
		return p.block(faults, result)
	case "eth_getLogs":
		return p.logs(faults, result)
	case "eth_getTransactionReceipt":
		return p.receipt(faults, result)
	case "eth_getBlockReceipts":
		var list []json.RawMessage
		if err := json.Unmarshal(result, &list); err != nil {
			return nil, err
		}
		for i := range list {
			out, err := p.receipt(faults, list[i])
			if err != nil {
				return nil, err
			}
			list[i] = out
		}
		return json.Marshal(list)
	}
	return result, nil
}

func altersBlock(faults []Fault, n uint64) bool {
	return slices.Contains(faults, Fault(AlterBlockHash{N: n}))
}

// alter changes the header of the block object b and returns its new hash.
func (p *Proxy) alter(b object, raw json.RawMessage) (common.Hash, error) {
	var h types.Header
	var reported struct {
		Hash common.Hash `json:"hash"`
	}
	if err := errors.Join(json.Unmarshal(raw, &h), json.Unmarshal(raw, &reported)); err != nil {
		return common.Hash{}, fmt.Errorf("rpcproxy: header: %w", err)
	}
	real := reported.Hash
	if real == (common.Hash{}) {
		real = h.Hash()
	}
	h.Extra = append(h.Extra, 1)
	altered := h.Hash()
	b["extraData"], _ = json.Marshal(hexutil.Bytes(h.Extra))
	b["hash"], _ = json.Marshal(altered)
	p.mu.Lock()
	p.real[altered] = real
	p.mu.Unlock()
	return altered, nil
}

func (p *Proxy) alteredHash(n uint64) (common.Hash, error) {
	var raw json.RawMessage
	if err := p.ask("eth_getBlockByNumber", `["`+hexutil.EncodeUint64(n)+`",false]`, &raw); err != nil {
		return common.Hash{}, err
	}
	return p.alter(object{}, raw)
}

func (p *Proxy) block(faults []Fault, result json.RawMessage) (json.RawMessage, error) {
	var b object
	var number struct {
		Number *hexutil.Big `json:"number"`
	}
	if err := errors.Join(json.Unmarshal(result, &b), json.Unmarshal(result, &number)); err != nil {
		return nil, fmt.Errorf("rpcproxy: block: %w", err)
	}
	if number.Number == nil || !altersBlock(faults, (*big.Int)(number.Number).Uint64()) {
		return result, nil
	}
	if _, err := p.alter(b, result); err != nil {
		return nil, err
	}
	return json.Marshal(b)
}

// log returns the log as the faults have it, or nil when it is dropped.
func (p *Proxy) log(faults []Fault, l object) (object, error) {
	var topics []common.Hash
	var data hexutil.Bytes
	var number hexutil.Uint64
	if err := errors.Join(json.Unmarshal(l["topics"], &topics), json.Unmarshal(l["data"], &data),
		json.Unmarshal(l["blockNumber"], &number)); err != nil {
		return nil, fmt.Errorf("rpcproxy: log: %w", err)
	}
	if len(topics) > 1 && topics[0] == evm.DepositTopic && topics[1].Big().IsUint64() {
		id := topics[1].Big().Uint64()
		if slices.Contains(faults, Fault(DropDepositLog{ID: id})) {
			return nil, nil
		}
		if slices.Contains(faults, Fault(AlterDepositLog{ID: id})) && len(data) >= 32 {
			amount := new(big.Int).SetBytes(data[:32])
			amount.Add(amount, big.NewInt(1)).FillBytes(data[:32])
			l["data"], _ = json.Marshal(data)
		}
	}
	if altersBlock(faults, uint64(number)) {
		h, err := p.alteredHash(uint64(number))
		if err != nil {
			return nil, err
		}
		l["blockHash"], _ = json.Marshal(h)
	}
	return l, nil
}

func (p *Proxy) logs(faults []Fault, result json.RawMessage) (json.RawMessage, error) {
	var in []object
	if err := json.Unmarshal(result, &in); err != nil {
		return nil, fmt.Errorf("rpcproxy: logs: %w", err)
	}
	out := []object{}
	for _, l := range in {
		l, err := p.log(faults, l)
		if err != nil {
			return nil, err
		}
		if l != nil {
			out = append(out, l)
		}
	}
	return json.Marshal(out)
}

func (p *Proxy) receipt(faults []Fault, result json.RawMessage) (json.RawMessage, error) {
	var r object
	var number struct {
		BlockNumber *hexutil.Uint64 `json:"blockNumber"`
	}
	if err := errors.Join(json.Unmarshal(result, &r), json.Unmarshal(result, &number)); err != nil {
		return nil, fmt.Errorf("rpcproxy: receipt: %w", err)
	}
	logs, err := p.logs(faults, r["logs"])
	if err != nil {
		return nil, err
	}
	r["logs"] = logs
	if number.BlockNumber != nil && altersBlock(faults, uint64(*number.BlockNumber)) {
		h, err := p.alteredHash(uint64(*number.BlockNumber))
		if err != nil {
			return nil, err
		}
		r["blockHash"], _ = json.Marshal(h)
	}
	return json.Marshal(r)
}
