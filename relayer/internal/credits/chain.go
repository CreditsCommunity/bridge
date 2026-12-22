package credits

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Chain is what the relayer reads of the Credits chain; Node implements it.
// Everything a node returns is checked: a malformed answer is ErrBadResponse.
type Chain interface {
	Sync(ctx context.Context) (SyncInfo, error)
	Block(ctx context.Context, seq int64) (Block, error)
	// Blocks returns at most limit blocks (1 to 100) from block `from` downwards, newest first.
	Blocks(ctx context.Context, from int64, limit int) ([]Block, error)
	Delegations(ctx context.Context, wallet [32]byte) ([]Delegation, error)
	Balance(ctx context.Context, wallet [32]byte) (units.CS, error)
	// ContractTxs returns the transactions of a contract, newest first, skipping
	// the newest offset; limit is 1 to 100.
	ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]ContractTx, error)
}

var _ Chain = (*Node)(nil)

const (
	maxPage       = 100 // the node's page limit (limitPage)
	maxConfidants = 64  // RealTrusted is a 64-bit mask
	keySize       = 32
	hashSize      = 32
)

// SyncInfo is the node's position.
type SyncInfo struct {
	LastBlock int64
	CurrRound int64
}

// Block is a block of the chain. PrevHash and Writer may be empty on block 0 only.
type Block struct {
	Seq         int64
	Hash        []byte
	PrevHash    []byte
	TimeMs      int64
	Writer      [32]byte
	Confidants  [][32]byte
	RealTrusted uint64
}

// RealTrustedWallets are the confidants that took part in the block's consensus.
func (b Block) RealTrustedWallets() [][32]byte {
	var out [][32]byte
	for i, c := range b.Confidants {
		if i < maxConfidants && b.RealTrusted&(1<<uint(i)) != 0 {
			out = append(out, c)
		}
	}
	return out
}

// Delegation is one incoming delegation of a wallet. The times are Unix seconds
// and, like Coeff, 0 when the node does not give them.
type Delegation struct {
	From       [32]byte
	Sum        units.CS
	ValidUntil int64
	FromTime   int64
	Coeff      int8
}

// TxID locates a transaction in the chain.
type TxID struct {
	Seq   int64
	Index int32
}

// ContractTx is a transaction of a contract. Method and Params are empty for one
// that is not a call. FeeCS is the fee counted for this transaction alone.
type ContractTx struct {
	ID     TxID
	Source [32]byte
	Method string
	Params []*general.Variant
	TimeMs int64
	FeeCS  units.CS
}

// Sync reads the node's synchronisation state.
func (n *Node) Sync(ctx context.Context) (SyncInfo, error) {
	var r *api.SyncStateResult_
	err := n.query(ctx, func(c *api.APIClient) (err error) {
		r, err = c.SyncStateGet(context.Background())
		return err
	})
	if err != nil {
		return SyncInfo{}, err
	}
	if err := checkStatus(r.Status); err != nil {
		return SyncInfo{}, err
	}
	if r.LastBlock < 0 || r.CurrRound < 0 {
		return SyncInfo{}, badResponse("negative sync state")
	}
	return SyncInfo{LastBlock: r.LastBlock, CurrRound: r.CurrRound}, nil
}

// Block reads block seq; ErrNotFound if the node does not have it.
func (n *Node) Block(ctx context.Context, seq int64) (Block, error) {
	if seq < 0 {
		return Block{}, fmt.Errorf("credits: block %d", seq)
	}
	var r *api.PoolInfoGetResult_
	err := n.query(ctx, func(c *api.APIClient) (err error) {
		r, err = c.PoolInfoGet(context.Background(), seq, 0)
		return err
	})
	if err != nil {
		return Block{}, err
	}
	if err := checkStatus(r.Status); err != nil {
		return Block{}, err
	}
	if !r.IsFound {
		return Block{}, fmt.Errorf("%w: block %d", ErrNotFound, seq)
	}
	b, err := toBlock(r.Pool)
	if err == nil && b.Seq != seq {
		err = badResponse("block %d for block %d", b.Seq, seq)
	}
	if err != nil {
		return Block{}, err
	}
	return b, nil
}

// Blocks implements Chain.
func (n *Node) Blocks(ctx context.Context, from int64, limit int) ([]Block, error) {
	if from < 0 || limit <= 0 || limit > maxPage {
		return nil, fmt.Errorf("credits: blocks from %d, limit %d", from, limit)
	}
	var r *api.PoolListGetResult_
	err := n.query(ctx, func(c *api.APIClient) (err error) {
		r, err = c.PoolListGetStable(context.Background(), from, int64(limit))
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := checkStatus(r.Status); err != nil {
		return nil, err
	}
	if len(r.Pools) > limit {
		return nil, badResponse("%d blocks, %d asked", len(r.Pools), limit)
	}
	out := make([]Block, 0, len(r.Pools))
	next := from
	for _, p := range r.Pools {
		b, err := toBlock(p)
		if err != nil {
			return nil, err
		}
		if b.Seq > next {
			return nil, badResponse("block %d out of order", b.Seq)
		}
		next = b.Seq - 1
		out = append(out, b)
	}
	return out, nil
}

// Delegations implements Chain.
func (n *Node) Delegations(ctx context.Context, wallet [32]byte) ([]Delegation, error) {
	var r *api.WalletDataGetResult_
	err := n.query(ctx, func(c *api.APIClient) (err error) {
		r, err = c.WalletDataGet(context.Background(), wallet[:])
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := checkStatus(r.Status); err != nil {
		return nil, err
	}
	if r.WalletData == nil {
		return nil, badResponse("no wallet data")
	}
	if r.WalletData.Delegated == nil {
		return nil, nil
	}
	out := make([]Delegation, 0, len(r.WalletData.Delegated.Donors))
	for _, item := range r.WalletData.Delegated.Donors {
		if item == nil {
			return nil, badResponse("nil delegation")
		}
		var d Delegation
		if d.From, err = toKey(item.Wallet); err != nil {
			return nil, err
		}
		if d.Sum, err = toCS(item.Sum); err != nil {
			return nil, err
		}
		if item.ValidUntil != nil {
			d.ValidUntil = *item.ValidUntil
		}
		if item.FromTime != nil {
			d.FromTime = *item.FromTime
		}
		if item.Coeff != nil {
			d.Coeff = *item.Coeff
		}
		out = append(out, d)
	}
	return out, nil
}

// Balance implements Chain. A wallet the node does not know has 0.
func (n *Node) Balance(ctx context.Context, wallet [32]byte) (units.CS, error) {
	var r *api.WalletBalanceGetResult_
	err := n.query(ctx, func(c *api.APIClient) (err error) {
		r, err = c.WalletBalanceGet(context.Background(), wallet[:])
		return err
	})
	if err != nil {
		return 0, err
	}
	if err := checkStatus(r.Status); err != nil {
		return 0, err
	}
	return toCS(r.Balance)
}

// ContractTxs implements Chain.
func (n *Node) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]ContractTx, error) {
	if offset < 0 || limit <= 0 || limit > maxPage {
		return nil, fmt.Errorf("credits: transactions from offset %d, limit %d", offset, limit)
	}
	var r *api.TransactionsGetResult_
	err := n.query(ctx, func(c *api.APIClient) (err error) {
		r, err = c.TransactionsGet(context.Background(), contract[:], offset, limit)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := checkStatus(r.Status); err != nil {
		return nil, err
	}
	if int64(len(r.Transactions)) > limit {
		return nil, badResponse("%d transactions, %d asked", len(r.Transactions), limit)
	}
	out := make([]ContractTx, 0, len(r.Transactions))
	for _, s := range r.Transactions {
		t, err := toContractTx(s)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

func toContractTx(s *api.SealedTransaction) (t ContractTx, err error) {
	if s == nil || s.ID == nil || s.Trxn == nil || s.Trxn.Fee == nil {
		return t, badResponse("incomplete transaction")
	}
	if t.ID, err = toTxID(s.ID); err != nil {
		return t, err
	}
	if t.Source, err = toKey(s.Trxn.Source); err != nil {
		return t, err
	}
	fee := decodeFee(uint16(s.Trxn.Fee.Commission))
	// below 1e12 CS the units fit in 64 bits
	if !(fee >= 0 && fee < 1e12) {
		return t, badResponse("fee %g CS", fee)
	}
	t.FeeCS = units.CS(math.Floor(fee * 1e6))
	t.TimeMs = int64(s.Trxn.TimeCreation)
	if sc := s.Trxn.SmartContract; sc != nil {
		for _, p := range sc.Params {
			if err := checkVariant(p); err != nil {
				return t, badResponse("parameter: %v", err)
			}
		}
		t.Method, t.Params = sc.Method, sc.Params
	}
	return t, nil
}

func toBlock(p *api.Pool) (b Block, err error) {
	if p == nil {
		return b, badResponse("no block")
	}
	b.Seq = int64(p.PoolNumber)
	b.TimeMs = int64(p.Time)
	if b.Seq < 0 || b.TimeMs < 0 {
		return b, badResponse("block %d with time %d", b.Seq, b.TimeMs)
	}
	// the first block has no previous one and may have no writer
	absent := func(v []byte) bool { return b.Seq == 0 && len(v) == 0 }
	if len(p.Hash) != hashSize || len(p.PrevHash) != hashSize && !absent(p.PrevHash) {
		return b, badResponse("block %d: hash of %d bytes, previous of %d", b.Seq, len(p.Hash), len(p.PrevHash))
	}
	b.Hash, b.PrevHash = p.Hash, p.PrevHash
	if !absent(p.Writer) {
		if b.Writer, err = toKey(p.Writer); err != nil {
			return b, err
		}
	}
	if len(p.Confidants) > maxConfidants {
		return b, badResponse("%d confidants", len(p.Confidants))
	}
	for _, c := range p.Confidants {
		k, err := toKey(c)
		if err != nil {
			return b, err
		}
		b.Confidants = append(b.Confidants, k)
	}
	b.RealTrusted = uint64(p.RealTrusted)
	return b, nil
}

func toKey(v []byte) (k [32]byte, err error) {
	if len(v) != keySize {
		return k, badResponse("key of %d bytes", len(v))
	}
	copy(k[:], v)
	return k, nil
}

func toTxID(id *api.TransactionId) (TxID, error) {
	if id.PoolSeq < 0 || id.Index < 0 {
		return TxID{}, badResponse("transaction id %d.%d", id.PoolSeq, id.Index)
	}
	return TxID{Seq: id.PoolSeq, Index: id.Index}, nil
}

// toCS is units.CSFromAmount for an amount of a node: never negative, never a panic.
func toCS(a *general.Amount) (units.CS, error) {
	if a == nil {
		return 0, badResponse("no amount")
	}
	if a.Integral < 0 || a.Fraction < 0 || a.Fraction >= 1_000_000_000_000_000_000 {
		return 0, badResponse("amount %d, %d", a.Integral, a.Fraction)
	}
	return units.CSFromAmount(a.Integral, a.Fraction), nil
}

func badResponse(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrBadResponse}, a...)...)
}

func checkStatus(s *general.APIResponse) error {
	switch {
	case s == nil:
		return badResponse("no status")
	case s.Code == 0:
		return nil
	case s.Code == statusNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, s.Message)
	}
	return fmt.Errorf("%w: status %d: %s", ErrRefused, s.Code, s.Message)
}

// The errors of the client.
var (
	ErrNotFound     = errors.New("credits: not found")
	ErrUnreachable  = errors.New("credits: node unreachable")
	ErrGetterFailed = errors.New("credits: getter failed")
	ErrRefused      = errors.New("credits: refused by the node")
	ErrBadResponse  = errors.New("credits: malformed answer of the node")
	ErrMaxFee       = errors.New("credits: max fee below 0.03 CS")
	// ErrOutcomeUnknown is a transaction that may or may not have landed.
	ErrOutcomeUnknown = errors.New("credits: outcome of the transaction unknown")
)
