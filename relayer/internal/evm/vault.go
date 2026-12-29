package evm

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"math/big"
	"slices"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

// vaultJSON is the ABI of UsdcVault, written by `make abi`.
//
//go:embed vaultabi/vault.json
var vaultJSON []byte

var vaultABI = func() abi.ABI {
	a, err := abi.JSON(bytes.NewReader(vaultJSON))
	if err != nil {
		panic("evm: embedded vault ABI: " + err.Error())
	}
	return a
}()

// The kinds of Nonce: the vault's MsgKind.
const (
	KindFounderRemoval       uint8 = 0
	KindWhitelist            uint8 = 1
	KindCap                  uint8 = 2
	KindUnpause              uint8 = 3
	KindBlock                uint8 = 4
	KindMigration            uint8 = 5
	KindGasParams            uint8 = 6
	KindMinDeposit           uint8 = 7
	KindFounderRemovalCancel uint8 = 8
)

const (
	maxSigs      = 64        // MAX_SIGNERS of the vault
	maxClaimData = 128 << 10 // a whole Polygon transaction
	// maxQueue bounds the entries Queue reads, one call each.
	maxQueue = 10_000
)

// ClaimEvent is a claim the vault paid or queued. Claim is nil when it cannot
// be known (a kind 1 claim made through another contract). Sigs are those of
// the claim call, nil when the calldata is not available; they are not verified.
type ClaimEvent struct {
	ID     uint64
	Kind   uint8
	Paid   common.Address // zero when queued; for kind 1 the target or the fallback
	Amount *big.Int
	Claim  *eip712.Claim
	Sigs   [][65]byte
	// Undecoded: the transaction called claim on the vault but its signatures
	// could not be read from the calldata. Its signers are unknown, not none.
	Undecoded bool
	Queued    bool
	TxHash    common.Hash
	Block     uint64
}

// SetAside is the UnlockTime of a queued claim the vault set aside after its payout was refused (spec 6.3): unpaid,
// passed by the queue's head, paid only by a call of executeQueuedFrom that names its index.
const SetAside = ^uint64(0)

// QueuedClaim is an entry of the vault's queue.
type QueuedClaim struct {
	Index                 uint64
	ID                    uint64
	Kind                  uint8
	Delayed, Paid         bool
	UnlockTime, FirstSeen uint64
	To, Fallback          common.Address
	Amount                *big.Int
	CreditsTo             [32]byte
}

// Claim is the claim the entry was made from.
func (q QueuedClaim) Claim() eip712.Claim {
	return eip712.Claim{WithdrawalID: q.ID, Kind: q.Kind, To: q.To, Amount: q.Amount, CreditsTo: q.CreditsTo, Fallback: q.Fallback}
}

// VaultReader reads the vault. Every block is a finalized block number.
type VaultReader interface {
	Values(ctx context.Context, block uint64) (cert.VaultValues, error)
	Signers(ctx context.Context, block uint64) (nonce uint64, signers []common.Address, err error)
	Claimed(ctx context.Context, id, block uint64) (bool, error)
	// Whitelist is the stored whitelist: a claim with more than half of its keys that are signers is paid without the
	// limit on claims without a whitelist majority (spec 6.3).
	Whitelist(ctx context.Context, block uint64) ([]common.Address, error)
	// ClaimEvents are those of blocks from to to (inclusive) in chain order;
	// the caller bounds the range by its log window.
	ClaimEvents(ctx context.Context, from, to uint64) ([]ClaimEvent, error)
	// Queue is the unpaid entries from the queue's head, oldest first. An entry the vault set aside (a refused payout:
	// UnlockTime is SetAside) is unpaid and may be behind the head: QueueRange reads it.
	Queue(ctx context.Context, block uint64) ([]QueuedClaim, error)
	// QueueRange is at most n entries from index from, paid ones included, also behind the queue's head, where an
	// entry set aside is still unpaid; tail is the index after the last entry.
	QueueRange(ctx context.Context, from uint64, n int, block uint64) (entries []QueuedClaim, tail uint64, err error)
	QueueState(ctx context.Context, block uint64) (QueueState, error)
	Nonce(ctx context.Context, kind uint8, block uint64) (uint64, error)
	PauseNonce(ctx context.Context, signer common.Address, block uint64) (uint64, error)
	LastPauseByNodeWallet(ctx context.Context, nodeWallet [32]byte, block uint64) (uint64, error)
	// Thresholds are threshold() and unpauseThreshold().
	Thresholds(ctx context.Context, block uint64) (t, u int, err error)
	// PauseBannedUntil is pauseBannedUntilNodeWallet, 0 if never banned.
	PauseBannedUntil(ctx context.Context, node [32]byte, block uint64) (uint64, error)
	// EpisodePausers are the node wallets that paused in the episode under way.
	EpisodePausers(ctx context.Context, block uint64) ([][32]byte, error)
	Paused(ctx context.Context, block uint64) (paused, full bool, err error)
	MigrationTime(ctx context.Context, block uint64) (uint64, error)
	// Actions are the vault's events of its Gov-approved actions of blocks from to to (inclusive), in chain order.
	Actions(ctx context.Context, from, to uint64) ([]ActionEvent, error)
	// Founders are the founders not removed, whether in the set or not.
	Founders(ctx context.Context, block uint64) ([]common.Address, error)
	// PendingCaps are the raises that wait for CHANGE_DELAY; an At of 0 is none.
	PendingCaps(ctx context.Context, block uint64) (p PendingCaps, err error)
	// HasCode reports whether a holds a contract.
	HasCode(ctx context.Context, a common.Address, block uint64) (bool, error)
}

type vaultReader struct {
	m     *Multi
	vault common.Address
}

// NewVaultReader reads the vault at the given address through all sources of m.
func NewVaultReader(m *Multi, vault common.Address) VaultReader {
	return &vaultReader{m: m, vault: vault}
}

// unpack decodes ABI data from outside: bad data is an error, never a panic.
func unpack(args abi.Arguments, data []byte) (out []any, err error) {
	defer func() {
		if recover() != nil {
			out, err = nil, errors.New("undecodable")
		}
	}()
	return args.Unpack(data)
}

// call reads one view; T is the Go type of its only output.
func call[T any](ctx context.Context, r *vaultReader, block uint64, method string, args ...any) (T, error) {
	var zero T
	data, err := vaultABI.Pack(method, args...)
	if err != nil {
		return zero, fmt.Errorf("evm: vault %s: %w", method, err)
	}
	out, err := r.m.Call(ctx, ethereum.CallMsg{To: &r.vault, Data: data}, new(big.Int).SetUint64(block))
	if err != nil {
		return zero, fmt.Errorf("evm: vault %s: %w", method, err)
	}
	values, err := unpack(vaultABI.Methods[method].Outputs, out)
	if err != nil || len(values) != 1 {
		return zero, fmt.Errorf("%w: vault %s: result does not decode", ErrBadData, method)
	}
	v, ok := values[0].(T)
	if !ok {
		return zero, fmt.Errorf("%w: vault %s: result of another type", ErrBadData, method)
	}
	return v, nil
}

// reads collects the first error of several reads of one block.
type reads struct {
	ctx   context.Context
	r     *vaultReader
	block uint64
	err   error
}

func read[T any](s *reads, method string, args ...any) (v T) {
	if s.err == nil {
		v, s.err = call[T](s.ctx, s.r, s.block, method, args...)
	}
	return v
}

func (s *reads) amount(method string) units.CsUSDC {
	v := read[*big.Int](s, method)
	if s.err != nil {
		return 0
	}
	a, err := units.CsUSDCFromUnits(v)
	if err != nil {
		s.err = fmt.Errorf("%w: vault %s: %w", ErrBadData, method, err)
	}
	return a
}

func (r *vaultReader) Values(ctx context.Context, block uint64) (cert.VaultValues, error) {
	s := &reads{ctx: ctx, r: r, block: block}
	v := cert.VaultValues{
		UserUsdc:         s.amount("userUsdc"),
		Cap:              s.amount("cap"),
		DailyCap:         s.amount("dailyCap"),
		NextDepositID:    read[uint64](s, "nextDepositId"),
		SignerNonce:      read[uint64](s, "signerNonce"),
		BlockedDepositID: read[uint64](s, "blockedDepositId"),
		WithdrawOnly:     read[bool](s, "withdrawOnly"),
	}
	if s.err != nil {
		return cert.VaultValues{}, s.err
	}
	return v, nil
}

func (r *vaultReader) signers(ctx context.Context, block uint64) ([]common.Address, error) {
	set, err := call[[]common.Address](ctx, r, block, "signers")
	if err == nil && len(set) > maxSigs {
		set, err = nil, fmt.Errorf("%w: vault has %d signers", ErrBadData, len(set))
	}
	return set, err
}

func (r *vaultReader) Signers(ctx context.Context, block uint64) (uint64, []common.Address, error) {
	nonce, err := call[uint64](ctx, r, block, "signerNonce")
	if err != nil {
		return 0, nil, err
	}
	set, err := r.signers(ctx, block)
	if err != nil {
		return 0, nil, err
	}
	return nonce, set, nil
}

func (r *vaultReader) Whitelist(ctx context.Context, block uint64) ([]common.Address, error) {
	list, err := call[[]common.Address](ctx, r, block, "whitelist")
	if err == nil && len(list) > maxSigs {
		list, err = nil, fmt.Errorf("%w: vault whitelist has %d keys", ErrBadData, len(list))
	}
	return list, err
}

func (r *vaultReader) Claimed(ctx context.Context, id, block uint64) (bool, error) {
	return call[bool](ctx, r, block, "claimed", id)
}

func (r *vaultReader) Nonce(ctx context.Context, kind uint8, block uint64) (uint64, error) {
	if kind > KindFounderRemovalCancel {
		return 0, fmt.Errorf("evm: no vault nonce of kind %d", kind)
	}
	return call[uint64](ctx, r, block, "nonces", kind)
}

func (r *vaultReader) PauseNonce(ctx context.Context, signer common.Address, block uint64) (uint64, error) {
	return call[uint64](ctx, r, block, "pauseNonces", signer)
}

func (r *vaultReader) LastPauseByNodeWallet(ctx context.Context, nodeWallet [32]byte, block uint64) (uint64, error) {
	return call[uint64](ctx, r, block, "lastPauseByNodeWallet", nodeWallet)
}

func (r *vaultReader) Thresholds(ctx context.Context, block uint64) (int, int, error) {
	s := &reads{ctx: ctx, r: r, block: block}
	t, u := read[*big.Int](s, "threshold"), read[*big.Int](s, "unpauseThreshold")
	if s.err != nil {
		return 0, 0, s.err
	}
	if !t.IsUint64() || !u.IsUint64() || t.Uint64() < 2 || u.Uint64() < t.Uint64() || u.Uint64() > maxSigs {
		return 0, 0, fmt.Errorf("%w: vault thresholds %v and %v", ErrBadData, t, u)
	}
	return int(t.Uint64()), int(u.Uint64()), nil
}

func (r *vaultReader) Paused(ctx context.Context, block uint64) (bool, bool, error) {
	s := &reads{ctx: ctx, r: r, block: block}
	paused, full := read[bool](s, "paused"), read[bool](s, "isFullyPaused")
	if s.err != nil {
		return false, false, s.err
	}
	return paused, full, nil
}

// PausedLatest is Paused at the latest block every source has: not final, so never a fact to act on alone.
func (r *vaultReader) PausedLatest(ctx context.Context) (bool, bool, error) {
	block, err := r.m.CommonLatest(ctx)
	if err != nil {
		return false, false, err
	}
	return r.Paused(ctx, block)
}

// PauseNonceLatest is PauseNonce at the latest block every source has: not final, as PausedLatest.
func (r *vaultReader) PauseNonceLatest(ctx context.Context, signer common.Address) (uint64, error) {
	block, err := r.m.CommonLatest(ctx)
	if err != nil {
		return 0, err
	}
	return r.PauseNonce(ctx, signer, block)
}

func (r *vaultReader) MigrationTime(ctx context.Context, block uint64) (uint64, error) {
	return call[uint64](ctx, r, block, "migrationTime")
}

// entry reads queued(index). The ABI output is a tuple, decoded by position.
func (r *vaultReader) entry(ctx context.Context, index *big.Int, block uint64) (QueuedClaim, error) {
	data, err := vaultABI.Pack("queued", index)
	if err != nil {
		return QueuedClaim{}, fmt.Errorf("evm: vault queued: %w", err)
	}
	out, err := r.m.Call(ctx, ethereum.CallMsg{To: &r.vault, Data: data}, new(big.Int).SetUint64(block))
	if err != nil {
		return QueuedClaim{}, fmt.Errorf("evm: vault queued: %w", err)
	}
	values, err := unpack(vaultABI.Methods["queued"].Outputs, out)
	if err != nil || len(values) != 1 {
		return QueuedClaim{}, fmt.Errorf("%w: vault queued: result does not decode", ErrBadData)
	}
	t := *abi.ConvertType(values[0], new(vaultEntry)).(*vaultEntry)
	return QueuedClaim{
		Index: index.Uint64(), ID: t.WithdrawalId, Kind: t.Kind, Delayed: t.Delayed, Paid: t.Paid,
		UnlockTime: t.UnlockTime, FirstSeen: t.FirstSeen, To: t.To, Fallback: t.FallbackTo,
		Amount: t.Amount, CreditsTo: t.CreditsTo,
	}, nil
}

// vaultEntry is IUsdcVault.QueuedClaim as the ABI names its fields.
type vaultEntry struct {
	WithdrawalId uint64
	Kind         uint8
	Delayed      bool
	Paid         bool
	UnlockTime   uint64
	FirstSeen    uint64
	To           common.Address
	FallbackTo   common.Address
	Amount       *big.Int
	CreditsTo    [32]byte
}

func (r *vaultReader) Queue(ctx context.Context, block uint64) ([]QueuedClaim, error) {
	s := &reads{ctx: ctx, r: r, block: block}
	head, tail := read[*big.Int](s, "queueHead"), read[*big.Int](s, "queueTail")
	if s.err != nil {
		return nil, s.err
	}
	if !head.IsUint64() || !tail.IsUint64() || head.Uint64() > tail.Uint64() {
		return nil, fmt.Errorf("%w: vault queue from %v to %v", ErrBadData, head, tail)
	}
	if n := tail.Uint64() - head.Uint64(); n > maxQueue {
		return nil, fmt.Errorf("evm: vault queue has %d entries, more than %d", n, maxQueue)
	}
	var out []QueuedClaim
	for i := head.Uint64(); i < tail.Uint64(); i++ {
		q, err := r.entry(ctx, new(big.Int).SetUint64(i), block)
		if err != nil {
			return nil, err
		}
		if !q.Paid {
			out = append(out, q)
		}
	}
	return out, nil
}

func (r *vaultReader) QueueRange(ctx context.Context, from uint64, n int, block uint64) ([]QueuedClaim, uint64, error) {
	s := &reads{ctx: ctx, r: r, block: block}
	head, tail := read[*big.Int](s, "queueHead"), read[*big.Int](s, "queueTail")
	if s.err != nil {
		return nil, 0, s.err
	}
	if !head.IsUint64() || !tail.IsUint64() || head.Uint64() > tail.Uint64() {
		return nil, 0, fmt.Errorf("%w: vault queue from %v to %v", ErrBadData, head, tail)
	}
	var out []QueuedClaim
	for i := from; i < tail.Uint64() && len(out) < n; i++ {
		q, err := r.entry(ctx, new(big.Int).SetUint64(i), block)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, q)
	}
	return out, tail.Uint64(), nil
}

// claimTuple is VaultTypes.Claim as the ABI names its fields.
type claimTuple struct {
	WithdrawalId uint64
	Kind         uint8
	To           common.Address
	Amount       *big.Int
	CreditsTo    [32]byte
	FallbackTo   common.Address
}

// DecodeClaimCall reads the calldata of claim(Claim, bytes[]). The data is a
// stranger's: it says nothing unless the transaction called the vault. Bytes
// after the arguments are ignored, as the vault ignores them.
func DecodeClaimCall(data []byte) (eip712.Claim, [][65]byte, error) {
	if len(data) > maxClaimData {
		return eip712.Claim{}, nil, errors.New("evm: claim call: not a claim")
	}
	return DecodeVaultCall(data)
}

// DecodeVaultCall reads the arguments of a call the vault ran as claim: the selector at the start, then the arguments as
// the vault decodes them, whatever follows. It has no limit of length, which the vault has none of.
func DecodeVaultCall(data []byte) (eip712.Claim, [][65]byte, error) {
	bad := func(why string) (eip712.Claim, [][65]byte, error) {
		return eip712.Claim{}, nil, fmt.Errorf("evm: claim call: %s", why)
	}
	method := vaultABI.Methods["claim"]
	if len(data) < 4 || !bytes.Equal(data[:4], method.ID) {
		return bad("not a claim")
	}
	values, err := unpack(method.Inputs, data[4:])
	if err != nil || len(values) != 2 {
		return bad("arguments do not decode")
	}
	raw, ok := values[1].([][]byte)
	if !ok || len(raw) > maxSigs {
		return bad("too many signatures")
	}
	sigs := make([][65]byte, len(raw))
	for i, s := range raw {
		if len(s) != 65 {
			return bad("signature of another length")
		}
		sigs[i] = [65]byte(s)
	}
	t := *abi.ConvertType(values[0], new(claimTuple)).(*claimTuple)
	return eip712.Claim{WithdrawalID: t.WithdrawalId, Kind: t.Kind, To: t.To, Amount: t.Amount,
		CreditsTo: t.CreditsTo, Fallback: t.FallbackTo}, sigs, nil
}

func equalClaims(a, b eip712.Claim) bool {
	return a.WithdrawalID == b.WithdrawalID && a.Kind == b.Kind && a.To == b.To && a.Amount.Cmp(b.Amount) == 0 &&
		a.CreditsTo == b.CreditsTo && a.Fallback == b.Fallback
}

// txCall is what a transaction calls.
type txCall struct {
	To    *common.Address
	Input []byte
}

// callSource reads a transaction of any type; without it TransactionByHash is
// used, which refuses the types this go-ethereum does not know.
type callSource interface {
	TransactionCall(ctx context.Context, h common.Hash) (txCall, error)
}

// txCall returns the call of transaction h, the same from every source.
func (m *Multi) txCall(ctx context.Context, h common.Hash) (txCall, error) {
	all, err := ask(ctx, m, "transaction", func(ctx context.Context, s Source) (txCall, error) {
		if c, ok := s.(callSource); ok {
			return c.TransactionCall(ctx, h)
		}
		tx, _, err := s.TransactionByHash(ctx, h)
		if err != nil {
			return txCall{}, err
		}
		if tx == nil || tx.Hash() != h {
			return txCall{}, fmt.Errorf("%w: another transaction", ErrBadData)
		}
		return txCall{To: tx.To(), Input: tx.Data()}, nil
	})
	if err != nil {
		return txCall{}, err
	}
	same := func(a, b txCall) bool {
		return (a.To == nil) == (b.To == nil) && (a.To == nil || *a.To == *b.To) && bytes.Equal(a.Input, b.Input)
	}
	for i, c := range all {
		if !same(c, all[0]) {
			return txCall{}, fmt.Errorf("%w: transaction %s, sources 1 and %d", ErrDisagree, h, i+1)
		}
	}
	return all[0], nil
}

func topicID(h common.Hash) (uint64, bool) {
	v := new(big.Int).SetBytes(h[:])
	return v.Uint64(), v.IsUint64()
}

func (r *vaultReader) ClaimEvents(ctx context.Context, from, to uint64) ([]ClaimEvent, error) {
	claimed, queued, paidFromQueue := vaultABI.Events["Claimed"].ID, vaultABI.Events["ClaimQueued"].ID,
		vaultABI.Events["QueuedClaimPaid"].ID
	logs, err := r.m.Logs(ctx, ethereum.FilterQuery{
		FromBlock: new(big.Int).SetUint64(from),
		ToBlock:   new(big.Int).SetUint64(to),
		Addresses: []common.Address{r.vault},
		Topics:    [][]common.Hash{{claimed, queued, paidFromQueue}},
	})
	if err != nil {
		return nil, err
	}
	indexes := map[payout]*big.Int{}
	calls := map[common.Hash]txCall{}
	// calldata is the claim call that transaction h made to the vault, if it did;
	// errUndecoded when it did and the call cannot be read.
	calldata := func(h common.Hash) (*eip712.Claim, [][65]byte, error) {
		c, ok := calls[h]
		if !ok {
			var err error
			if c, err = r.m.txCall(ctx, h); err != nil {
				return nil, nil, err
			}
			calls[h] = c
		}
		if c.To == nil || *c.To != r.vault {
			return nil, nil, nil
		}
		claim, sigs, err := DecodeClaimCall(c.Input)
		if err != nil {
			if method := vaultABI.Methods["claim"]; bytes.HasPrefix(c.Input, method.ID) {
				return nil, nil, errUndecoded
			}
			return nil, nil, nil // another function of the vault
		}
		return &claim, sigs, nil
	}
	var out []ClaimEvent
	for _, l := range logs {
		if err := r.claimLog(ctx, l, to, &out, indexes, calldata); err != nil {
			return nil, err
		}
	}
	return out, nil
}

var errUndecoded = errors.New("evm: claim call does not decode")

// payout names one payment from the queue: QueuedClaimPaid comes before the
// Claimed of the same transaction and gives its queue index.
type payout struct {
	tx common.Hash
	id uint64
}

// claimLog adds the event of one log to out.
func (r *vaultReader) claimLog(ctx context.Context, l types.Log, block uint64, out *[]ClaimEvent,
	indexes map[payout]*big.Int,
	calldata func(common.Hash) (*eip712.Claim, [][65]byte, error)) error {
	bad := func() error { return fmt.Errorf("%w: malformed claim log in block %d", ErrBadData, l.BlockNumber) }
	e := ClaimEvent{TxHash: l.TxHash, Block: l.BlockNumber}
	var ok bool
	switch l.Topics[0] {
	case vaultABI.Events["QueuedClaimPaid"].ID:
		if len(l.Topics) != 3 || len(l.Data) != 0 {
			return bad()
		}
		id, ok := topicID(l.Topics[2])
		if !ok {
			return bad()
		}
		indexes[payout{l.TxHash, id}] = new(big.Int).SetBytes(l.Topics[1][:])
		return nil
	case vaultABI.Events["ClaimQueued"].ID:
		if len(l.Topics) != 2 || len(l.Data) != 96 {
			return bad()
		}
		if e.ID, ok = topicID(l.Topics[1]); !ok {
			return bad()
		}
		// the entry stays in the vault after it is paid
		q, err := r.entry(ctx, new(big.Int).SetBytes(l.Data[:32]), block)
		if err != nil {
			return err
		}
		if q.ID != e.ID || q.Amount.Sign() == 0 {
			return fmt.Errorf("%w: queued entry of claim %d holds another", ErrBadData, e.ID)
		}
		claim := q.Claim()
		e.Queued, e.Kind, e.Amount, e.Claim = true, q.Kind, q.Amount, &claim
		data, sigs, err := calldata(l.TxHash)
		undecoded := errors.Is(err, errUndecoded)
		if err != nil && !undecoded {
			return err
		}
		switch {
		case data != nil && equalClaims(*data, claim):
			e.Sigs = sigs
		case data != nil || undecoded:
			e.Undecoded = true
		}
	default: // Claimed
		if len(l.Topics) != 3 || len(l.Data) != 64 || slices.ContainsFunc(l.Topics[2][:12], func(b byte) bool { return b != 0 }) {
			return bad()
		}
		if e.ID, ok = topicID(l.Topics[1]); !ok {
			return bad()
		}
		kind := new(big.Int).SetBytes(l.Data[:32])
		if !kind.IsUint64() || kind.Uint64() > 1 {
			return bad()
		}
		e.Kind = uint8(kind.Uint64())
		e.Paid = common.BytesToAddress(l.Topics[2][:])
		e.Amount = new(big.Int).SetBytes(l.Data[32:])
		// fits: the claim c is the one this payment is of
		fits := func(c eip712.Claim) bool {
			return c.WithdrawalID == e.ID && c.Kind == e.Kind && c.Amount.Cmp(e.Amount) == 0 &&
				(c.To == e.Paid || e.Kind == 1 && c.Fallback == e.Paid)
		}
		if index := indexes[payout{l.TxHash, e.ID}]; index != nil {
			q, err := r.entry(ctx, index, block)
			if err != nil {
				return err
			}
			claim := q.Claim()
			if !fits(claim) {
				return fmt.Errorf("%w: queued entry of claim %d does not match its payment", ErrBadData, e.ID)
			}
			e.Claim = &claim
			break
		}
		data, sigs, err := calldata(l.TxHash)
		undecoded := errors.Is(err, errUndecoded)
		if err != nil && !undecoded {
			return err
		}
		if data != nil && fits(*data) {
			e.Claim, e.Sigs = data, sigs
			break
		}
		e.Undecoded = undecoded || data != nil
		if e.Kind == 0 { // the vault allows no creditsTo and no fallback
			e.Claim = &eip712.Claim{WithdrawalID: e.ID, To: e.Paid, Amount: new(big.Int).Set(e.Amount)}
		}
	}
	*out = append(*out, e)
	return nil
}

func (r *vaultReader) PauseBannedUntil(ctx context.Context, nodeWallet [32]byte, block uint64) (uint64, error) {
	return call[uint64](ctx, r, block, "pauseBannedUntilNodeWallet", nodeWallet)
}

func (r *vaultReader) EpisodePausers(ctx context.Context, block uint64) ([][32]byte, error) {
	return call[[][32]byte](ctx, r, block, "episodePauserNodeWallets")
}
