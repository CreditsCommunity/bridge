// Package evm is the Polygon side of the relayer. What Multi returns is what
// gets minted, so it takes nothing from one source alone: RPC answers are
// untrusted, only finalized blocks are read, and every error stops the cycle.
package evm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/CreditsCommunity/bridge/relayer/internal/meter"
)

// Source is one Polygon RPC provider.
type Source interface {
	FinalizedHeader(ctx context.Context) (*types.Header, error)
	HeaderByNumber(ctx context.Context, n *big.Int) (*types.Header, error)
	FilterLogs(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error)
	CallContract(ctx context.Context, msg ethereum.CallMsg, block *big.Int) ([]byte, error)
	BalanceAt(ctx context.Context, a common.Address, block *big.Int) (*big.Int, error)
	CodeAt(ctx context.Context, a common.Address, block *big.Int) ([]byte, error)
	TransactionByHash(ctx context.Context, h common.Hash) (*types.Transaction, bool, error)
}

const (
	httpTimeout = 30 * time.Second
	maxResponse = 16 << 20 // bytes of one HTTP answer
)

var errTooLarge = errors.New("response too large")

// rpcSource is a Source over HTTP JSON-RPC. Its errors name the host only: the
// URL may carry an API key, and the server may echo it.
type rpcSource struct {
	host string
	url  string
	http *http.Client
	rpc  *rpc.Client
	eth  *ethclient.Client
}

// DialSource makes a Source for an http(s) URL; nothing is sent yet.
func DialSource(rawURL string) (Source, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, errors.New("evm: RPC URL is not an http(s) URL")
	}
	hc := &http.Client{
		Timeout:   httpTimeout,
		Transport: limitTransport{http.DefaultTransport},
		// A redirect would send the request, and maybe the key, elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	c, err := rpc.DialOptions(context.Background(), rawURL, rpc.WithHTTPClient(hc))
	if err != nil {
		return nil, fmt.Errorf("evm: cannot set up the RPC client for %s", u.Host)
	}
	// traces are read as they come, without the limit of the other answers
	traces := &http.Client{Timeout: httpTimeout, CheckRedirect: hc.CheckRedirect}
	return &rpcSource{host: u.Host, url: rawURL, http: traces, rpc: c, eth: ethclient.NewClient(c)}, nil
}

type limitTransport struct{ next http.RoundTripper }

func (t limitTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer meter.Read(r.Context(), [32]byte{}, "evm", time.Now())
	resp, err := t.next.RoundTrip(r)
	if err == nil {
		resp.Body = &limitBody{resp.Body, maxResponse}
	}
	return resp, err
}

type limitBody struct {
	io.ReadCloser
	left int64
}

func (b *limitBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		return 0, errTooLarge
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.ReadCloser.Read(p)
	b.left -= int64(n)
	return n, err
}

// stateGone says whether a node answers that it keeps an old state no more: no code says it, so its words do.
func stateGone(text string) bool {
	text = strings.ToLower(text)
	return strings.Contains(text, "missing trie node") || strings.Contains(text, "pruned") ||
		strings.Contains(text, "historical state") || strings.Contains(text, "due to pruning") ||
		strings.Contains(text, "blockoutofrange")
}

// clean replaces err by one that carries nothing the client library or the
// server wrote, keeping what callers test with errors.Is.
func (s *rpcSource) clean(op string, err error) error {
	if err == nil {
		return nil
	}
	var (
		status rpc.HTTPError
		coded  rpc.Error
		netErr net.Error
	)
	var cause error
	switch {
	case errors.Is(err, ethereum.NotFound):
		cause = ethereum.NotFound
	case errors.Is(err, context.Canceled):
		cause = context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		cause = context.DeadlineExceeded
	case errors.Is(err, errTooLarge):
		cause = errTooLarge
	case errors.Is(err, ErrBadData):
		cause = err // made by this package
	case errors.As(err, &status):
		cause = fmt.Errorf("HTTP status %d", status.StatusCode)
	case errors.As(err, &coded):
		cause = fmt.Errorf("JSON-RPC error %d", coded.ErrorCode())
		if stateGone(coded.Error()) {
			cause = fmt.Errorf("JSON-RPC error %d: %w", coded.ErrorCode(), ErrNoState)
		}
	case errors.As(err, &netErr):
		cause = errors.New("request failed")
	default:
		cause = errors.New("invalid response")
	}
	return fmt.Errorf("evm: %s %s: %w", s.host, op, cause)
}

// header reads one block header and checks that the hash computed from its
// fields is the one the provider reports for it.
func (s *rpcSource) header(ctx context.Context, tag string) (*types.Header, error) {
	var raw json.RawMessage
	if err := s.rpc.CallContext(ctx, &raw, "eth_getBlockByNumber", tag, false); err != nil {
		return nil, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, ethereum.NotFound
	}
	var h types.Header
	var reported struct {
		Hash common.Hash `json:"hash"`
	}
	if json.Unmarshal(raw, &h) != nil || json.Unmarshal(raw, &reported) != nil {
		return nil, fmt.Errorf("%w: header does not decode", ErrBadData)
	}
	if h.Hash() != reported.Hash {
		return nil, fmt.Errorf("%w: header does not hash to the reported block hash", ErrBadData)
	}
	return &h, nil
}

func (s *rpcSource) FinalizedHeader(ctx context.Context) (*types.Header, error) {
	h, err := s.header(ctx, "finalized")
	return h, s.clean("finalized header", err)
}

// LatestNumber is the number of the latest block, not yet final.
func (s *rpcSource) LatestNumber(ctx context.Context) (uint64, error) {
	n, err := s.eth.BlockNumber(ctx)
	return n, s.clean("block number", err)
}

// HeaderByNumber takes a block number only: nil and the negative tags of
// go-ethereum would read unfinalized blocks.
func (s *rpcSource) HeaderByNumber(ctx context.Context, n *big.Int) (*types.Header, error) {
	if n == nil || n.Sign() < 0 || !n.IsUint64() {
		return nil, errors.New("evm: header needs a block number")
	}
	h, err := s.header(ctx, "0x"+n.Text(16))
	if err == nil && (h.Number == nil || h.Number.Cmp(n) != 0) {
		h, err = nil, fmt.Errorf("%w: header of another block", ErrBadData)
	}
	return h, s.clean("header", err)
}

func (s *rpcSource) FilterLogs(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	logs, err := s.eth.FilterLogs(ctx, q)
	return logs, s.clean("logs", err)
}

func (s *rpcSource) CallContract(ctx context.Context, msg ethereum.CallMsg, block *big.Int) ([]byte, error) {
	out, err := s.eth.CallContract(ctx, msg, block)
	var coded rpc.Error
	if errors.As(err, &coded) && (coded.ErrorCode() == 3 || strings.Contains(coded.Error(), "revert")) {
		return nil, fmt.Errorf("evm: %s call: %w%s", s.host, ErrReverted, vaultError(err))
	}
	return out, s.clean("call", err)
}

func (s *rpcSource) BalanceAt(ctx context.Context, a common.Address, block *big.Int) (*big.Int, error) {
	b, err := s.eth.BalanceAt(ctx, a, block)
	return b, s.clean("balance", err)
}

func (s *rpcSource) CodeAt(ctx context.Context, a common.Address, block *big.Int) ([]byte, error) {
	code, err := s.eth.CodeAt(ctx, a, block)
	return code, s.clean("code", err)
}

func (s *rpcSource) TransactionByHash(ctx context.Context, h common.Hash) (*types.Transaction, bool, error) {
	tx, pending, err := s.eth.TransactionByHash(ctx, h)
	if err == nil && tx.Hash() != h {
		tx, err = nil, fmt.Errorf("%w: another transaction", ErrBadData)
	}
	return tx, pending, s.clean("transaction", err)
}
