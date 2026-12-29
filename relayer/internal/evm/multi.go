package evm

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

var (
	// ErrDisagree: the sources do not tell the same story.
	ErrDisagree = errors.New("evm: sources disagree")
	// ErrBadData: a source answered something that cannot be true. It matches
	// ErrDisagree too, so that it raises the same alarm.
	ErrBadData = fmt.Errorf("evm: invalid answer (%w)", ErrDisagree)
	// ErrUnavailable: a source did not answer. Nothing is concluded.
	ErrUnavailable = errors.New("evm: source unavailable")
	// ErrGap: a deposit id is missing; retry, never skip.
	ErrGap = errors.New("evm: gap in deposit ids")
	// ErrNotFinal: the time asked for is past the finalized block given.
	ErrNotFinal = errors.New("evm: not finalized yet")
	// ErrNoState: the source no longer serves the state of an old block.
	ErrNoState = errors.New("evm: the source no longer has that state")
)

// DepositTopic is topic 0 of
// Deposit(uint64 indexed id, address indexed from, uint256 amount, bytes32 creditsTo, uint64 maxCsPrice).
var DepositTopic = crypto.Keccak256Hash([]byte("Deposit(uint64,address,uint256,bytes32,uint64)"))

const (
	callTimeout = 45 * time.Second // one question to all sources
	maxLogs     = 10_000           // of one query
	maxTopics   = 4
	maxLogData  = 4 << 10
	maxCallData = 1 << 20
)

// Multi asks every source and accepts only what all of them agree on.
type Multi struct {
	sources []Source
	timeout time.Duration
}

// NewMulti needs at least 2 sources; that they are independent providers is up
// to the operator.
func NewMulti(s []Source) (*Multi, error) {
	if len(s) < 2 {
		return nil, errors.New("evm: need at least 2 sources")
	}
	if slices.Contains(s, nil) {
		return nil, errors.New("evm: nil source")
	}
	return &Multi{sources: slices.Clone(s), timeout: callTimeout}, nil
}

// ask puts one question to every source at the same time. Any error, panic or
// silence of any of them fails it.
func ask[T any](ctx context.Context, m *Multi, what string, f func(context.Context, Source) (T, error)) ([]T, error) {
	unavailable := func(source int, err error) error {
		if errors.Is(err, ErrBadData) {
			return fmt.Errorf("evm: %s, source %d: %w", what, source, err)
		}
		return fmt.Errorf("%w: %s, source %d: %w", ErrUnavailable, what, source, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("evm: %s: %w", what, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	type answer struct {
		i   int
		v   T
		err error
	}
	ch := make(chan answer, len(m.sources)) // a source deaf to ctx does not block
	for i, s := range m.sources {
		go func() {
			a := answer{i: i}
			defer func() {
				if recover() != nil {
					a.err = errors.New("source panicked")
				}
				ch <- a
			}()
			a.v, a.err = f(ctx, s)
		}()
	}
	out := make([]T, len(m.sources))
	var failed error
	for range m.sources {
		select {
		case a := <-ch:
			if a.err != nil && failed == nil {
				failed = unavailable(a.i+1, a.err)
			}
			out[a.i] = a.v
		case <-ctx.Done():
			if failed != nil {
				return nil, failed
			}
			return nil, fmt.Errorf("%w: %s: %w", ErrUnavailable, what, ctx.Err())
		}
	}
	if failed != nil {
		return nil, failed
	}
	return out, nil
}

func checkHeader(h *types.Header) error {
	if h == nil || h.Number == nil || !h.Number.IsUint64() {
		return fmt.Errorf("%w: header without a block number", ErrBadData)
	}
	return nil
}

// header returns block n if every source has it with the same hash.
func (m *Multi) header(ctx context.Context, n uint64) (*types.Header, error) {
	hs, err := ask(ctx, m, "header", func(ctx context.Context, s Source) (*types.Header, error) {
		return s.HeaderByNumber(ctx, new(big.Int).SetUint64(n))
	})
	if err != nil {
		return nil, err
	}
	for i, h := range hs {
		if err := checkHeader(h); err != nil {
			return nil, err
		}
		if h.Number.Uint64() != n {
			return nil, fmt.Errorf("%w: source %d returned block %d for %d", ErrBadData, i+1, h.Number.Uint64(), n)
		}
		if h.Hash() != hs[0].Hash() {
			return nil, fmt.Errorf("%w: hash of block %d, sources 1 and %d", ErrDisagree, n, i+1)
		}
	}
	return types.CopyHeader(hs[0]), nil
}

// CommonFinalized returns the lowest of the sources' finalized blocks, if all of
// them have it with the same hash.
func (m *Multi) CommonFinalized(ctx context.Context) (*types.Header, error) {
	hs, err := ask(ctx, m, "finalized header", func(ctx context.Context, s Source) (*types.Header, error) {
		return s.FinalizedHeader(ctx)
	})
	if err != nil {
		return nil, err
	}
	low := uint64(math.MaxUint64)
	for _, h := range hs {
		if err := checkHeader(h); err != nil {
			return nil, err
		}
		low = min(low, h.Number.Uint64())
	}
	agreed, err := m.header(ctx, low)
	if err != nil {
		return nil, err
	}
	for i, h := range hs {
		if h.Number.Uint64() == low && h.Hash() != agreed.Hash() {
			return nil, fmt.Errorf("%w: finalized hash of block %d, source %d", ErrDisagree, low, i+1)
		}
	}
	return agreed, nil
}

// latestSource is a Source that also says which block is its latest, final or not.
type latestSource interface {
	LatestNumber(ctx context.Context) (uint64, error)
}

// CommonLatest is the latest block number every source has. Nothing read at it is final: it only says what may be on
// its way (the order of pauses).
func (m *Multi) CommonLatest(ctx context.Context) (uint64, error) {
	all, err := ask(ctx, m, "block number", func(ctx context.Context, s Source) (uint64, error) {
		l, ok := s.(latestSource)
		if !ok {
			return 0, errors.New("evm: the source does not say its latest block")
		}
		return l.LatestNumber(ctx)
	})
	if err != nil {
		return 0, err
	}
	return slices.Min(all), nil
}

// HeaderAtOrBefore returns the last block with a time not after tsSec, among
// those up to the finalized block hi. A time after hi's is ErrNotFinal: a later
// block could still be the answer. The search starts at hi and goes back, so it
// reads old blocks only for old times.
func (m *Multi) HeaderAtOrBefore(ctx context.Context, tsSec uint64, hi *types.Header) (*types.Header, error) {
	if err := checkHeader(hi); err != nil {
		return nil, err
	}
	upper, err := m.header(ctx, hi.Number.Uint64())
	if err != nil {
		return nil, err
	}
	if upper.Hash() != hi.Hash() {
		return nil, fmt.Errorf("%w: hash of block %d", ErrDisagree, hi.Number.Uint64())
	}
	if upper.Time == tsSec {
		return upper, nil
	}
	if upper.Time < tsSec {
		return nil, ErrNotFinal
	}
	// read checks that times grow with block numbers below upper.
	read := func(n uint64) (*types.Header, error) {
		h, err := m.header(ctx, n)
		if err == nil && h.Time > upper.Time {
			err = fmt.Errorf("%w: block %d is later than a block above it", ErrBadData, n)
		}
		return h, err
	}
	var lower *types.Header
	for step := uint64(1); lower == nil; step *= 2 {
		n := upper.Number.Uint64()
		if n == 0 {
			return nil, errors.New("evm: time is before the first block")
		}
		h, err := read(n - min(step, n))
		if err != nil {
			return nil, err
		}
		if h.Time <= tsSec {
			lower = h
		} else {
			upper = h
		}
	}
	for upper.Number.Uint64()-lower.Number.Uint64() > 1 {
		lo, up := lower.Number.Uint64(), upper.Number.Uint64()
		h, err := read(lo + (up-lo)/2)
		if err != nil {
			return nil, err
		}
		if h.Time < lower.Time {
			return nil, fmt.Errorf("%w: block %d is earlier than a block below it", ErrBadData, h.Number.Uint64())
		}
		if h.Time <= tsSec {
			lower = h
		} else {
			upper = h
		}
	}
	return lower, nil
}

// Logs returns the logs of q that every source reports identically, each in a
// block that every source has under the log's block hash. q needs explicit
// from and to block numbers (both finalized: see CommonFinalized) and at least
// one address.
func (m *Multi) Logs(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	number := func(n *big.Int) bool { return n != nil && n.Sign() >= 0 && n.IsUint64() }
	if q.BlockHash != nil || !number(q.FromBlock) || !number(q.ToBlock) || q.FromBlock.Cmp(q.ToBlock) > 0 {
		return nil, errors.New("evm: log query needs a range of block numbers")
	}
	if len(q.Addresses) == 0 {
		return nil, errors.New("evm: log query needs an address")
	}
	// A source that lacks the range must not pass for one with no logs in it.
	end, err := m.header(ctx, q.ToBlock.Uint64())
	if err != nil {
		return nil, err
	}
	all, err := ask(ctx, m, "logs", func(ctx context.Context, s Source) ([]types.Log, error) {
		return s.FilterLogs(ctx, q)
	})
	if err != nil {
		return nil, err
	}
	for i, logs := range all {
		if all[i], err = checkLogs(q, logs); err != nil {
			return nil, fmt.Errorf("%w (source %d)", err, i+1)
		}
	}
	first := all[0]
	for i, logs := range all[1:] {
		if !slices.EqualFunc(first, logs, sameLog) {
			return nil, fmt.Errorf("%w: logs of blocks %v to %v, sources 1 and %d (%d and %d logs)",
				ErrDisagree, q.FromBlock, q.ToBlock, i+2, len(first), len(logs))
		}
	}
	block := end
	for _, l := range first {
		if block.Number.Uint64() != l.BlockNumber {
			if block, err = m.header(ctx, l.BlockNumber); err != nil {
				return nil, err
			}
		}
		if l.BlockHash != block.Hash() {
			return nil, fmt.Errorf("%w: a log is not from block %d as the sources have it", ErrDisagree, l.BlockNumber)
		}
	}
	return first, nil
}

// checkLogs validates one source's answer and returns it in chain order.
func checkLogs(q ethereum.FilterQuery, logs []types.Log) ([]types.Log, error) {
	bad := func(why string) ([]types.Log, error) { return nil, fmt.Errorf("%w: log %s", ErrBadData, why) }
	if len(logs) > maxLogs {
		return bad("list too long")
	}
	for _, l := range logs {
		switch {
		case !slices.Contains(q.Addresses, l.Address):
			return bad("of another contract")
		case len(l.Topics) > maxTopics || !matches(q.Topics, l.Topics):
			return bad("with other topics")
		case l.BlockNumber < q.FromBlock.Uint64() || l.BlockNumber > q.ToBlock.Uint64():
			return bad("outside the range")
		case l.Removed:
			return bad("marked removed")
		case l.BlockHash == (common.Hash{}) || l.TxHash == (common.Hash{}):
			return bad("without block or transaction hash")
		case len(l.Data) > maxLogData:
			return bad("data too long")
		}
	}
	out := slices.Clone(logs)
	order := func(a, b types.Log) int {
		return cmp.Or(cmp.Compare(a.BlockNumber, b.BlockNumber), cmp.Compare(a.Index, b.Index))
	}
	slices.SortFunc(out, order)
	for i := 1; i < len(out); i++ {
		if order(out[i-1], out[i]) == 0 {
			return bad("repeated")
		}
	}
	return out, nil
}

func matches(filter [][]common.Hash, topics []common.Hash) bool {
	for i, wanted := range filter {
		if len(wanted) > 0 && (i >= len(topics) || !slices.Contains(wanted, topics[i])) {
			return false
		}
	}
	return true
}

// sameLog compares what a log says. The index is left out: it only orders the
// logs, and providers are not all known to number them alike.
func sameLog(a, b types.Log) bool {
	return a.Address == b.Address && slices.Equal(a.Topics, b.Topics) && bytes.Equal(a.Data, b.Data) &&
		a.BlockNumber == b.BlockNumber && a.BlockHash == b.BlockHash && a.TxHash == b.TxHash
}

// Call makes an eth_call at block n, a finalized block number, that every source
// must answer with the same bytes.
func (m *Multi) Call(ctx context.Context, msg ethereum.CallMsg, n *big.Int) ([]byte, error) {
	if n == nil || n.Sign() < 0 || !n.IsUint64() {
		return nil, errors.New("evm: call needs a block number")
	}
	out, err := ask(ctx, m, "call", func(ctx context.Context, s Source) ([]byte, error) {
		return s.CallContract(ctx, msg, new(big.Int).Set(n))
	})
	if err != nil {
		return nil, err
	}
	for i, b := range out {
		if len(b) > maxCallData {
			return nil, fmt.Errorf("%w: call result too long (source %d)", ErrBadData, i+1)
		}
		if !bytes.Equal(b, out[0]) {
			return nil, fmt.Errorf("%w: call result at block %v, sources 1 and %d", ErrDisagree, n, i+1)
		}
	}
	return bytes.Clone(out[0]), nil
}

// Deposit is one Deposit event of the vault. Amount is as large as the chain
// says: check it before converting it to units.
type Deposit struct {
	ID         uint64
	From       common.Address
	Amount     *big.Int
	CreditsTo  [32]byte
	MaxCsPrice *big.Int // a uint64
	TxHash     common.Hash
	Block      uint64
}

// Deposits returns the vault's deposits of blocks fromBlock to toBlock
// (inclusive, toBlock finalized), queried window blocks at a time. Ids increase
// along the chain; gaps are for ContiguousFrom to find. On an error nothing is
// returned.
func (m *Multi) Deposits(ctx context.Context, vault common.Address, fromBlock, toBlock, window uint64) ([]Deposit, error) {
	if window == 0 {
		return nil, errors.New("evm: log window is 0")
	}
	if fromBlock > toBlock {
		return nil, fmt.Errorf("evm: deposits from block %d, after the last block %d", fromBlock, toBlock)
	}
	var out []Deposit
	for from := fromBlock; ; {
		to := from + min(window-1, toBlock-from)
		logs, err := m.Logs(ctx, ethereum.FilterQuery{
			FromBlock: new(big.Int).SetUint64(from),
			ToBlock:   new(big.Int).SetUint64(to),
			Addresses: []common.Address{vault},
			Topics:    [][]common.Hash{{DepositTopic}},
		})
		if err != nil {
			return nil, err
		}
		for _, l := range logs {
			d, err := decodeDeposit(l)
			if err != nil {
				return nil, err
			}
			if len(out) > 0 && d.ID <= out[len(out)-1].ID {
				return nil, fmt.Errorf("%w: deposit id %d after %d", ErrBadData, d.ID, out[len(out)-1].ID)
			}
			out = append(out, d)
		}
		if to == toBlock {
			return out, nil
		}
		from = to + 1
	}
}

// decodeDeposit reads a log whose address and topic 0 were checked. Padding
// must be zero: a value wider than its type is refused, never cut.
func decodeDeposit(l types.Log) (Deposit, error) {
	zero := func(b []byte) bool { return !slices.ContainsFunc(b, func(c byte) bool { return c != 0 }) }
	if len(l.Topics) != 3 || len(l.Data) != 96 ||
		!zero(l.Topics[1][:24]) || !zero(l.Topics[2][:12]) || !zero(l.Data[64:88]) {
		return Deposit{}, fmt.Errorf("%w: malformed Deposit log in block %d", ErrBadData, l.BlockNumber)
	}
	return Deposit{
		ID:         new(big.Int).SetBytes(l.Topics[1][:]).Uint64(),
		From:       common.BytesToAddress(l.Topics[2][:]),
		Amount:     new(big.Int).SetBytes(l.Data[:32]),
		CreditsTo:  [32]byte(l.Data[32:64]),
		MaxCsPrice: new(big.Int).SetBytes(l.Data[64:]),
		TxHash:     l.TxHash,
		Block:      l.BlockNumber,
	}, nil
}

// ContiguousFrom returns the deposits from id next on, in id order, or ErrGap if
// one of those ids is missing below the highest.
func ContiguousFrom(ds []Deposit, next uint64) ([]Deposit, error) {
	var out []Deposit
	for _, d := range ds {
		if d.ID >= next {
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b Deposit) int { return cmp.Compare(a.ID, b.ID) })
	for i, d := range out {
		want := next + uint64(i)
		if d.ID < want {
			return nil, fmt.Errorf("%w: deposit id %d twice", ErrBadData, d.ID)
		}
		if d.ID > want {
			return nil, fmt.Errorf("%w: deposit %d is missing", ErrGap, want)
		}
	}
	return out, nil
}
