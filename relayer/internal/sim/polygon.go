package sim

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// Polygon: virtual blocks like Credits', finalized FinalityLag behind the head, and the vault's logs.

const polygonBase = uint64(50_000_000) // the head at Start

// Fault is what one source does wrong; a zero field is no fault. Each names a block.
type Fault struct {
	GapAt          uint64 // the source lacks the logs of the block
	ForkLogAt      uint64 // the source reports the block's logs with another data
	HashDisagreeAt uint64 // the source has another hash for the block
}

// SourceFault sets the faults of source i; the zero Fault clears them.
func (w *World) SourceFault(i int, f Fault) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.faults[i] = f
}

type reorg struct{ from, to uint64 }

// PolygonReorg replaces the newest depth blocks: only blocks above the finalized one, so depth is at most
// FinalityLag. Their transactions stay in the same blocks under new hashes.
func (w *World) PolygonReorg(depth uint64) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if depth == 0 || depth > w.opts.FinalityLag {
		return fmt.Errorf("sim: a reorg of %d blocks would reach the finalized block", depth)
	}
	head := w.polyHead()
	w.reorgs = append(w.reorgs, reorg{head - depth + 1, head})
	return nil
}

func (w *World) polyHead() uint64 {
	d := w.Clock.Now().Sub(w.start)
	if d < 0 {
		d = 0
	}
	return polygonBase + uint64(d/w.opts.PolygonBlock)
}

func (w *World) polyFinalized() uint64 { return w.polyHead() - w.opts.FinalityLag }

// polyTime is the time of block n in seconds.
func (w *World) polyTime(n uint64) uint64 {
	t := w.start.Add(time.Duration(int64(n)-int64(polygonBase)) * w.opts.PolygonBlock)
	return uint64(max(t.Unix(), 0))
}

func (w *World) polyHeader(source int, n uint64) *types.Header {
	variant := uint32(0)
	for _, r := range w.reorgs {
		if n >= r.from && n <= r.to {
			variant++
		}
	}
	var num [8]byte
	binary.BigEndian.PutUint64(num[:], n)
	extra := binary.BigEndian.AppendUint32(nil, variant)
	if w.faults[source].HashDisagreeAt == n && n != 0 {
		extra = append(extra, 0xbd, byte(source))
	}
	return &types.Header{Number: new(big.Int).SetUint64(n), Time: w.polyTime(n), Difficulty: big.NewInt(1),
		ParentHash: crypto.Keccak256Hash([]byte("polygon block"), num[:]), Extra: extra}
}

type source struct {
	w *World
	i int
}

var _ evm.Source = source{}

// Source is RPC source i (from 0) of the simulated Polygon.
func (w *World) Source(i int) evm.Source { return source{w, i} }

func (s source) FinalizedHeader(context.Context) (*types.Header, error) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	return s.w.polyHeader(s.i, s.w.polyFinalized()), nil
}

func (s source) HeaderByNumber(_ context.Context, n *big.Int) (*types.Header, error) {
	if n == nil || n.Sign() < 0 || !n.IsUint64() {
		return nil, errors.New("sim: header needs a block number")
	}
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if n.Uint64() > s.w.polyHead() {
		return nil, ethereum.NotFound
	}
	return s.w.polyHeader(s.i, n.Uint64()), nil
}

func (s source) FilterLogs(_ context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if q.FromBlock == nil || q.ToBlock == nil {
		return nil, errors.New("sim: log query needs a range")
	}
	f := s.w.faults[s.i]
	var out []types.Log
	for _, l := range s.w.logs {
		if l.BlockNumber < q.FromBlock.Uint64() || l.BlockNumber > q.ToBlock.Uint64() || l.BlockNumber == f.GapAt ||
			len(q.Addresses) > 0 && !slices.Contains(q.Addresses, l.Address) || !topicsMatch(q.Topics, l.Topics) {
			continue
		}
		l.Topics = slices.Clone(l.Topics)
		l.Data = slices.Clone(l.Data)
		if l.BlockNumber == f.ForkLogAt && len(l.Data) > 0 {
			l.Data[31] ^= 1
		}
		l.BlockHash = s.w.polyHeader(s.i, l.BlockNumber).Hash()
		out = append(out, l)
	}
	return out, nil
}

func topicsMatch(filter [][]common.Hash, topics []common.Hash) bool {
	for i, alternatives := range filter {
		if len(alternatives) > 0 && (i >= len(topics) || !slices.Contains(alternatives, topics[i])) {
			return false
		}
	}
	return true
}

func (s source) CallContract(context.Context, ethereum.CallMsg, *big.Int) ([]byte, error) {
	return nil, errors.New("sim: contract calls are not modelled, use VaultReader")
}

func (s source) BalanceAt(_ context.Context, a common.Address, _ *big.Int) (*big.Int, error) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	return s.w.polBalance(a), nil
}

func (s source) CodeAt(_ context.Context, a common.Address, _ *big.Int) ([]byte, error) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	if !s.w.noCode[a] {
		return []byte{1}, nil
	}
	return nil, nil
}

func (s source) TransactionByHash(context.Context, common.Hash) (*types.Transaction, bool, error) {
	return nil, false, ethereum.NotFound
}

// SetPOL sets the POL (in wei) of an account; an account never set has 10 POL.
func (w *World) SetPOL(a common.Address, wei *big.Int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pol[a] = new(big.Int).Set(wei)
}

func (w *World) polBalance(a common.Address) *big.Int {
	if v, ok := w.pol[a]; ok {
		return new(big.Int).Set(v)
	}
	return new(big.Int).Mul(big.NewInt(10), big.NewInt(1e18))
}

// addLog appends a log of the vault in the head block.
func (w *World) addLog(topics []common.Hash, data []byte) common.Hash {
	n := w.polyHead()
	var seq [8]byte
	binary.BigEndian.PutUint64(seq[:], uint64(len(w.logs)))
	tx := crypto.Keccak256Hash([]byte("polygon tx"), seq[:])
	index := uint(0)
	for i := len(w.logs) - 1; i >= 0 && w.logs[i].BlockNumber == n; i-- {
		index++
	}
	w.logs = append(w.logs, types.Log{Address: w.vaultAddr, Topics: topics, Data: data, BlockNumber: n, TxHash: tx,
		Index: index, TxIndex: index})
	return tx
}
