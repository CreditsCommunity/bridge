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

	// What one row of a contract's history may hold. A transaction of the network is
	// at most 100 KiB, so no accepted one is over these.
	maxRowBytes  = 1 << 17 // of the method and the arguments, and of the user fields
	maxRowValues = 1 << 14 // variants of the arguments, nested ones included
	maxReturn    = 256     // of a call's answer that is kept: a batch call answers a line for each of 16 entries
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

// TxKind is what a transaction of a contract's history is.
type TxKind int

// The kinds. KindUnknown is also every row that is Malformed.
const (
	KindUnknown  TxKind = iota
	KindCall            // a method call, a token transfer included
	KindDeploy          // a deployment
	KindTransfer        // a CS transfer, a payment to a payable contract included
	KindState           // a new state the network wrote for the contract after a call
)

// TxState is the outcome of a call or of a payment to a payable contract.
type TxState int

// The states. The node keeps them in memory and turns a pending one into a failed
// one after about 100 blocks; the state row of the chain, where there is one, wins.
const (
	StatePending TxState = iota
	StateSuccess
	StateFailed
)

// ContractTx is a transaction of a contract. Method and Params are empty for one
// that is not a call. Amount is exact and UserFields are what the node gives (the
// data a payable receives). State and StateTx (zero when unknown) are those of a
// call or payment: the contract's state changes in the block of StateTx, not in
// that of the call. Success and StartTx are those of a state row. FeeCS is the fee
// counted for this transaction alone.
//
// A Malformed row is one whose content, which its sender chose, cannot be read
// or is out of bounds: it has no Method, Params or UserFields and is of
// KindUnknown, so that no reader takes it for a call.
type ContractTx struct {
	ID             TxID
	Kind           TxKind
	Source, Target [32]byte
	Method         string
	Params         []*general.Variant
	Malformed      bool
	Amount         general.Amount
	UserFields     []byte
	State          TxState
	StateTx        TxID
	Success        bool
	StartTx        TxID
	// Return, of a state row, is what the call answered, if it is a string of at most 256 bytes; else empty.
	Return string
	TimeMs int64
	FeeCS  units.CS
}

// Succeeded is a call known to have succeeded, with the block it took effect in.
func (t ContractTx) Succeeded() bool {
	return t.Kind == KindCall && !t.Malformed && t.State == StateSuccess && t.StateTx != TxID{}
}

// Sync reads the node's synchronisation state.
func (n *Node) Sync(ctx context.Context) (SyncInfo, error) {
	since := n.raised()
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
	n.saw(r.LastBlock, since)
	return SyncInfo{LastBlock: r.LastBlock, CurrRound: r.CurrRound}, nil
}

// raised counts the times latest was raised.
func (n *Node) raised() uint64 {
	n.syncMu.Lock()
	defer n.syncMu.Unlock()
	return n.raises
}

// saw takes a head the node answered to a Sync that began when latest had been raised since times. A head below latest
// may be of another chain: every answer kept, and every one being read, is dropped. Not when latest was raised after
// that Sync began: two under way may answer out of order. latest is never lowered, so that no mark is lowered by an
// older answer: after a real step back nothing is confirmed until the node passes it again.
func (n *Node) saw(head int64, since uint64) {
	n.syncMu.Lock()
	defer n.syncMu.Unlock()
	switch latest := n.latest.Load(); {
	case head > latest:
		n.latest.Store(head)
		n.raises++
	case head < latest && since == n.raises && n.cache != nil:
		n.cache.drop()
	}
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
	return contractTxs(contract, r.Transactions)
}

// contractTxs reads a page of the history of contract. A call whose state row is in
// the page takes its outcome from that row, which is on the chain.
func contractTxs(contract [32]byte, rows []*api.SealedTransaction) ([]ContractTx, error) {
	out := make([]ContractTx, 0, len(rows))
	states := map[TxID]ContractTx{} // by the call each one is the state of
	for _, s := range rows {
		t, err := toContractTx(s)
		if err != nil {
			return nil, err
		}
		if t.Kind == KindState {
			// only the network writes a state, with the contract as source and target
			if t.Source != contract || t.Target != contract {
				t.Kind, t.Success, t.StartTx, t.Return = KindUnknown, false, TxID{}, ""
			} else {
				states[t.StartTx] = t
			}
		}
		out = append(out, t)
	}
	for i, t := range out {
		if st, ok := states[t.ID]; ok && t.Kind != KindState {
			out[i].State, out[i].StateTx = StateFailed, st.ID
			if st.Success {
				out[i].State = StateSuccess
			}
		}
	}
	return out, nil
}

// toContractTx reads one row. An error is for what only a broken node answers;
// what the sender of the transaction chose makes the row Malformed, never the page
// an error.
func toContractTx(s *api.SealedTransaction) (t ContractTx, err error) {
	if s == nil || s.ID == nil || s.Trxn == nil || s.Trxn.Fee == nil || s.Trxn.Amount == nil {
		return t, badResponse("incomplete transaction")
	}
	x := s.Trxn
	if t.ID, err = toTxID(s.ID); err != nil {
		return t, err
	}
	if t.Source, err = toKey(x.Source); err != nil {
		return t, err
	}
	if t.Target, err = toKey(x.Target); err != nil {
		return t, err
	}
	fee := decodeFee(uint16(x.Fee.Commission))
	// below 1e12 CS the units fit in 64 bits
	if !(fee >= 0 && fee < 1e12) {
		return t, badResponse("fee %g CS", fee)
	}
	t.FeeCS = units.CS(math.Floor(fee * 1e6))
	t.TimeMs = int64(x.TimeCreation)
	if _, err := toCS(x.Amount); err != nil {
		t.Malformed = true
	} else {
		t.Amount = *x.Amount
	}
	if len(x.UserFields) > maxRowBytes {
		t.Malformed = true
	} else {
		t.UserFields = x.UserFields
	}
	if t.State, t.StateTx, err = nodeState(x.SmartInfo); err != nil {
		return t, err
	}

	switch x.Type {
	case api.TransactionType_TT_ContractCall, api.TransactionType_TT_TokenTransfer:
		t.Kind = KindCall
		if sc := x.SmartContract; sc == nil || sc.Method == "" || checkRow(sc.Method, sc.Params) != nil {
			t.Malformed = true
		} else {
			t.Method, t.Params = sc.Method, sc.Params
		}
	case api.TransactionType_TT_ContractDeploy, api.TransactionType_TT_TokenDeploy:
		t.Kind = KindDeploy
	case api.TransactionType_TT_Transfer, api.TransactionType_TT_ContractReplenish,
		api.TransactionType_TT_ContractEmitted, api.TransactionType_TT_Delegation,
		api.TransactionType_TT_RevokeDelegation, api.TransactionType_TT_Release:
		t.Kind = KindTransfer
	case api.TransactionType_TT_ContractState:
		t.Kind = KindState
		var st *api.SmartStateTransInfo
		if x.SmartInfo != nil {
			st = x.SmartInfo.VSmartState
		}
		if st == nil || st.StartTransaction == nil {
			t.Malformed = true
		} else if start, err := toTxID(st.StartTransaction); err != nil {
			t.Malformed = true
		} else {
			t.Success, t.StartTx = st.Success, start
			if v := st.ReturnValue; v != nil && v.VString != nil && len(*v.VString) <= maxReturn {
				t.Return = *v.VString
			}
		}
	}
	if t.Malformed {
		t.Kind, t.Method, t.Params, t.UserFields, t.Success, t.StartTx = KindUnknown, "", nil, nil, false, TxID{}
		t.Return = ""
	}
	return t, nil
}

// nodeState is the outcome the node holds in memory for a call, a deployment or a
// payment to a payable contract.
func nodeState(info *api.SmartTransInfo) (TxState, TxID, error) {
	var (
		state api.SmartOperationState
		id    *api.TransactionId
	)
	switch {
	case info == nil:
	case info.VSmartExecution != nil:
		state, id = info.VSmartExecution.State, info.VSmartExecution.StateTransaction
	case info.VTokenTransfer != nil:
		state, id = info.VTokenTransfer.State, info.VTokenTransfer.StateTransaction
	case info.VSmartDeploy != nil:
		state, id = info.VSmartDeploy.State, info.VSmartDeploy.StateTransaction
	case info.VTokenDeploy != nil:
		state, id = info.VTokenDeploy.State, info.VTokenDeploy.StateTransaction
	}
	var stateTx TxID
	if id != nil {
		var err error
		if stateTx, err = toTxID(id); err != nil {
			return StatePending, TxID{}, err
		}
	}
	switch state {
	case api.SmartOperationState_SOS_Success:
		return StateSuccess, stateTx, nil
	case api.SmartOperationState_SOS_Failed:
		return StateFailed, stateTx, nil
	}
	return StatePending, stateTx, nil
}

// checkRow wants well formed arguments within the bounds of one row.
func checkRow(method string, params []*general.Variant) error {
	bytes, values := len(method), 0
	var measure func(v *general.Variant) bool
	measure = func(v *general.Variant) bool {
		values++
		for _, s := range []*string{v.VNull, v.VString, v.VBigDecimal} {
			if s != nil {
				bytes += len(*s)
			}
		}
		bytes += len(v.VByteArray)
		if o := v.VObject; o != nil {
			bytes += len(o.NameClass) + len(o.Instance)
		}
		if values > maxRowValues || bytes > maxRowBytes {
			return false
		}
		for _, list := range [][]*general.Variant{v.VArray, v.VList, v.VSet} {
			for _, e := range list {
				if !measure(e) {
					return false
				}
			}
		}
		for key, value := range v.VMap {
			if !measure(key) || !measure(value) {
				return false
			}
		}
		return true
	}
	for _, p := range params {
		if err := checkVariant(p); err != nil {
			return err
		}
		if !measure(p) {
			return errors.New("arguments too large")
		}
	}
	if bytes > maxRowBytes {
		return errors.New("method too long")
	}
	return nil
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
