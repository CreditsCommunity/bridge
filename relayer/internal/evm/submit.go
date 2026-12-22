package evm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rpc"
)

// The submitter spends real POL, so what one transaction can cost is bounded:
// maxGasLimit * maxGasPrice = 8 POL, and maxPauseGas * maxPauseGasPrice = 7 POL
// for a pause, which must get through while the price is high.
const (
	// maxGasLimit is above the largest call, updateSigners replacing 64
	// signers with 64 new ones: about 12.5M of execution, measured with forge.
	maxGasLimit uint64 = 16_000_000
	// maxPauseGas is above a pause (270,000, measured with forge) that also
	// applies a pending 64-entry whitelist and the pending caps (2.8M).
	maxPauseGas uint64 = 3_500_000
	// replaceAfter is how long a transaction waits, not mined, before the same
	// update is signed again at the highest price the sources give; a pause
	// waits pauseReplaceAfter.
	replaceAfter      = 3 * time.Minute
	pauseReplaceAfter = 30 * time.Second
	// submitTimeout bounds what one source takes to answer the submitter.
	submitTimeout = 10 * time.Second
	// nonceSlack is how far above the finalized nonce and the records one
	// source alone is believed.
	nonceSlack = 8
	// gasHeadroom is added to the estimate with a fifth of it.
	gasHeadroom uint64 = 30_000
)

var (
	// maxGasPrice is the vault's initial maxRefundGasPrice (500 gwei): above
	// it the gas pool does not refund in full. A higher price is not paid, and
	// nothing is sent with less than the network asks, which would stay pending.
	maxGasPrice = big.NewInt(500e9)
	// maxPauseGasPrice is for pause alone. The gas pool refunds at most its
	// maxRefundGasPrice; the rest is the price of pausing.
	maxPauseGasPrice = big.NewInt(2_000e9)
	// minGasPrice is Polygon's minimum priority fee.
	minGasPrice = big.NewInt(30e9)
)

var (
	// ErrBadUpdate: the update is refused before anything is sent.
	ErrBadUpdate = errors.New("evm: update refused")
	// ErrReverted: the simulation reverts; nothing is sent.
	ErrReverted = errors.New("evm: the call reverts")
	// ErrTooExpensive: the gas or its price is above the cap; nothing is sent.
	ErrTooExpensive = errors.New("evm: above the gas cap")
	// ErrRejected: every source refused the transaction; it is not pending.
	ErrRejected = errors.New("evm: transaction rejected")
	// ErrUnderpriced is an ErrRejected: the price is below what the source
	// asks, to enter its pool or to replace what it holds.
	ErrUnderpriced = fmt.Errorf("%w: underpriced", ErrRejected)
	// ErrInsufficientFunds is an ErrRejected: the account cannot cover the gas
	// limit at this price.
	ErrInsufficientFunds = fmt.Errorf("%w: insufficient funds", ErrRejected)
	// ErrSendUnknown: matched by a *SendUnknownError.
	ErrSendUnknown = errors.New("evm: outcome of the send unknown")
)

// SendUnknownError: a signed transaction may be on its way. It is not a
// failure. Any one of Hashes, all sent for Nonce, may be the one that lands:
// look for each of them, or for the effect of the update. Hash is the latest.
type SendUnknownError struct {
	Hash   common.Hash
	Hashes []common.Hash
	Nonce  uint64
	cause  error
}

func (e *SendUnknownError) Error() string {
	return fmt.Sprintf("%v: nonce %d, transactions %v: %v", ErrSendUnknown, e.Nonce, e.Hashes, e.cause)
}

// Is matches ErrSendUnknown.
func (e *SendUnknownError) Is(target error) bool { return target == ErrSendUnknown }

// Unwrap returns why the outcome is unknown.
func (e *SendUnknownError) Unwrap() error { return e.cause }

// TxSource is a Source that can also send. Those of DialSource are.
type TxSource interface {
	Source
	PendingNonceAt(ctx context.Context, a common.Address) (uint64, error)
	// NonceAt is the number of transactions of a that are mined at block, or at
	// the latest block if nil: of the submitter's own account only.
	NonceAt(ctx context.Context, a common.Address, block *big.Int) (uint64, error)
	SuggestGasPrice(ctx context.Context) (*big.Int, error)
	// EstimateGas returns ErrReverted when the call reverts.
	EstimateGas(ctx context.Context, msg ethereum.CallMsg) (uint64, error)
	// SendTransaction returns nil when the source has the transaction and
	// ErrRejected when it certainly refused it; any other error leaves the
	// outcome unknown.
	SendTransaction(ctx context.Context, tx *types.Transaction) error
}

// SignedUpdate is a vault message with the signatures that authorize it, in
// ascending signer order. Message is the eip712 value of Kind.
type SignedUpdate struct {
	Kind    string
	Message eip712.Message
	Sigs    [][65]byte
}

// updateMethods maps a kind to its vault function and message type.
var updateMethods = map[string]struct{ method, message string }{
	"signerset":            {"updateSigners", "eip712.SignerSet"},
	"founderremoval":       {"requestFounderRemoval", "eip712.FounderRemoval"},
	"founderremovalcancel": {"cancelFounderRemoval", "eip712.FounderRemovalCancel"},
	"whitelist":            {"setWhitelist", "eip712.Whitelist"},
	"cap":                  {"setCap", "eip712.Cap"},
	"pause":                {"pause", "eip712.Pause"},
	"unpause":              {"unpause", "eip712.Unpause"},
	"block":                {"permanentBlock", "eip712.Block"},
	"migration":            {"setMigration", "eip712.Migration"},
	"gasparams":            {"setGasParams", "eip712.GasParams"},
	"mindeposit":           {"setMinDeposit", "eip712.MinDeposit"},
	"claim":                {"claim", "eip712.Claim"},
}

// Submitter sends signed updates to the vault and pays their gas.
type Submitter interface {
	// Submit sends the update and returns the transaction's hash, also with a
	// *SendUnknownError. It may replace a pending transaction: see
	// (*submitter).Submit.
	Submit(ctx context.Context, u SignedUpdate) (common.Hash, error)
	Address() common.Address
	// Balance is the POL of the submitter at the finalized block.
	Balance(ctx context.Context) (*big.Int, error)
}

type submitter struct {
	mu      sync.Mutex // one transaction at a time takes a nonce
	alarmMu sync.Mutex
	alarm   error
	timeout time.Duration
	log     SentLog
	now     func() time.Time
	sources []TxSource
	multi   *Multi
	reader  *vaultReader
	chainID *big.Int
	vault   common.Address
	key     *keys.ECKey
}

// NewSubmitter needs at least 2 sources that can send, like NewMulti. It keeps
// what it sent in memory: see NewMemorySentLog.
func NewSubmitter(rpc []Source, chainID uint64, vault common.Address, key *keys.ECKey) (Submitter, error) {
	return NewSubmitterWithLog(rpc, chainID, vault, key, NewMemorySentLog())
}

// NewSubmitterWithLog is NewSubmitter keeping what it sent in log.
func NewSubmitterWithLog(rpc []Source, chainID uint64, vault common.Address, key *keys.ECKey, log SentLog) (Submitter, error) {
	m, err := NewMulti(rpc)
	if err != nil {
		return nil, err
	}
	if chainID == 0 || vault == (common.Address{}) || key == nil || log == nil {
		return nil, errors.New("evm: submitter needs a chain id, the vault and a key")
	}
	sources := make([]TxSource, len(rpc))
	for i, s := range rpc {
		var ok bool
		if sources[i], ok = s.(TxSource); !ok {
			return nil, fmt.Errorf("evm: source %d cannot send transactions", i+1)
		}
	}
	return &submitter{timeout: submitTimeout, log: log, now: time.Now, sources: sources, multi: m, reader: &vaultReader{m: m, vault: vault},
		chainID: new(big.Int).SetUint64(chainID), vault: vault, key: key}, nil
}

func (s *submitter) Address() common.Address { return s.key.Address() }

func (s *submitter) Balance(ctx context.Context) (*big.Int, error) {
	h, err := s.multi.CommonFinalized(ctx)
	if err != nil {
		return nil, err
	}
	all, err := ask(ctx, s.multi, "balance", func(ctx context.Context, src Source) (*big.Int, error) {
		return src.BalanceAt(ctx, s.key.Address(), new(big.Int).Set(h.Number))
	})
	if err != nil {
		return nil, err
	}
	for i, b := range all {
		if b == nil || b.Sign() < 0 {
			return nil, fmt.Errorf("%w: balance (source %d)", ErrBadData, i+1)
		}
		if b.Cmp(all[0]) != 0 {
			return nil, fmt.Errorf("%w: balance at block %v, sources 1 and %d", ErrDisagree, h.Number, i+1)
		}
	}
	return new(big.Int).Set(all[0]), nil
}

// messageDigest is eip712.Digest, which panics on an integer no one may sign.
func messageDigest(d eip712.Domain, m eip712.Message) (digest [32]byte, err error) {
	defer func() {
		if recover() != nil {
			err = fmt.Errorf("%w: message with a missing or out of range integer", ErrBadUpdate)
		}
	}()
	return eip712.Digest(d, m), nil
}

// calldata checks the update and encodes its call.
func (s *submitter) calldata(u SignedUpdate) (data []byte, digest [32]byte, err error) {
	refuse := func(why string) ([]byte, [32]byte, error) {
		return nil, [32]byte{}, fmt.Errorf("%w: %s", ErrBadUpdate, why)
	}
	kind, ok := updateMethods[u.Kind]
	if !ok {
		return refuse("unknown kind")
	}
	// the type also excludes a nil message and a pointer
	if fmt.Sprintf("%T", u.Message) != kind.message {
		return refuse("message does not fit kind " + u.Kind)
	}
	if len(u.Sigs) == 0 || len(u.Sigs) > maxSigs {
		return refuse(fmt.Sprintf("%d signatures", len(u.Sigs)))
	}
	if u.Kind == "pause" && len(u.Sigs) != 1 {
		return refuse("pause takes exactly one signature")
	}
	if digest, err = messageDigest(eip712.VaultDomain(s.chainID, s.vault), u.Message); err != nil {
		return nil, digest, err
	}
	var last common.Address
	sigs := make([][]byte, len(u.Sigs))
	for i, sig := range u.Sigs {
		signer, err := eip712.Recover(digest, sig)
		if err != nil {
			return refuse(fmt.Sprintf("signature %d: %v", i, err))
		}
		if i > 0 && bytes.Compare(signer[:], last[:]) <= 0 {
			return refuse("signers not sorted or repeated")
		}
		last, sigs[i] = signer, slices.Clone(sig[:])
	}
	var message any = u.Message
	if c, ok := u.Message.(eip712.Claim); ok {
		message = claimTuple{c.WithdrawalID, c.Kind, c.To, c.Amount, c.CreditsTo, c.Fallback}
	}
	var second any = sigs
	if u.Kind == "pause" {
		second = sigs[0]
	}
	if data, err = vaultABI.Pack(kind.method, message, second); err != nil {
		return refuse("does not encode: " + err.Error())
	}
	return data, digest, nil
}

// majority refuses a signer set with fewer signatures than updateSigners asks:
// floor(N/2)+1 of the current set, not threshold() (C-3).
func (s *submitter) majority(ctx context.Context, have int) error {
	h, err := s.multi.CommonFinalized(ctx)
	if err != nil {
		return err
	}
	set, err := s.reader.signers(ctx, h.Number.Uint64())
	if err != nil {
		return err
	}
	if need := len(set)/2 + 1; have < need {
		return fmt.Errorf("%w: %d signatures, a set of %d needs %d", ErrBadUpdate, have, len(set), need)
	}
	return nil
}

// result is one source's answer.
type result[T any] struct {
	v   T
	err error
}

// each asks every source at once, so that a slow or silent one delays no other,
// and waits for all of them at most s.timeout. The answers are in source order.
func each[T any](ctx context.Context, s *submitter, f func(context.Context, int, TxSource) (T, error)) []result[T] {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	type numbered struct {
		i int
		result[T]
	}
	ch := make(chan numbered, len(s.sources)) // a source deaf to ctx does not block
	for i, src := range s.sources {
		go func() {
			a := numbered{i: i}
			defer func() {
				if recover() != nil {
					a.err = errors.New("source panicked")
				}
				ch <- a
			}()
			a.v, a.err = f(ctx, i, src)
		}()
	}
	out, have := make([]result[T], len(s.sources)), make([]bool, len(s.sources))
	take := func(a numbered) { out[a.i], have[a.i] = a.result, true }
	for range s.sources {
		select {
		case a := <-ch:
			take(a)
		case <-ctx.Done():
			for len(ch) > 0 {
				take(<-ch)
			}
			for i := range out {
				if !have[i] {
					out[i].err = ctx.Err()
				}
			}
			return out
		}
	}
	return out
}

// failures joins what the sources that did not answer said.
func failures[T any](what string, answers []result[T]) error {
	var errs []error
	for i, a := range answers {
		if a.err != nil {
			errs = append(errs, fmt.Errorf("%w: %s, source %d: %w", ErrUnavailable, what, i+1, a.err))
		}
	}
	if errs == nil {
		return fmt.Errorf("%w: %s: no usable answer", ErrBadData, what)
	}
	return errors.Join(errs...)
}

// estimate simulates the call. A pause goes out if any source can estimate it;
// any other kind is stopped by one revert. The gas is the highest estimate
// within the cap; least is the lowest, for a pause the account cannot otherwise
// cover.
func (s *submitter) estimate(ctx context.Context, msg ethereum.CallMsg, kind string, gasCap uint64) (gas, least uint64, err error) {
	answers := each(ctx, s, func(ctx context.Context, _ int, src TxSource) (uint64, error) {
		return src.EstimateGas(ctx, msg)
	})
	var over uint64
	var reverted error
	for _, a := range answers {
		switch {
		case errors.Is(a.err, ErrReverted):
			reverted = a.err
		case a.err != nil:
		case a.v > gasCap:
			over = a.v
		default:
			gas = max(gas, a.v)
			if least == 0 || a.v < least {
				least = a.v
			}
		}
	}
	switch {
	case reverted != nil && (kind != "pause" || gas == 0):
		return 0, 0, reverted
	case gas > 0:
		return gas, least, nil
	case over > 0:
		return 0, 0, fmt.Errorf("%w: %s needs %d gas, at most %d", ErrTooExpensive, kind, over, gasCap)
	}
	return 0, 0, failures("simulation", answers)
}

// prices are the lowest and highest gas price the sources give. The lowest is
// paid first, so that one source cannot raise it; the highest once a
// transaction is stuck, so that one source cannot keep it there.
func (s *submitter) prices(ctx context.Context) (low, high *big.Int, err error) {
	answers := each(ctx, s, func(ctx context.Context, _ int, src TxSource) (*big.Int, error) {
		return src.SuggestGasPrice(ctx)
	})
	for _, a := range answers {
		if a.err != nil || a.v == nil || a.v.Sign() < 0 {
			continue
		}
		if low == nil || a.v.Cmp(low) < 0 {
			low = a.v
		}
		if high == nil || a.v.Cmp(high) > 0 {
			high = a.v
		}
	}
	if low == nil {
		return nil, nil, failures("gas price", answers)
	}
	return low, high, nil
}

// anchor is the nonce at the common finalized block.
type anchor struct {
	nonce uint64
	known bool // every source that answered says the same
	all   bool // and every source answered
	err   error
}

func (s *submitter) anchorNonce(ctx context.Context) anchor {
	heads := each(ctx, s, func(ctx context.Context, _ int, src TxSource) (*types.Header, error) {
		h, err := src.FinalizedHeader(ctx)
		if err == nil {
			err = checkHeader(h)
		}
		return h, err
	})
	var block *big.Int
	for _, h := range heads {
		if h.err == nil && (block == nil || h.v.Number.Cmp(block) < 0) {
			block = h.v.Number
		}
	}
	if block == nil {
		return anchor{err: failures("finalized header", heads)}
	}
	answers := each(ctx, s, func(ctx context.Context, i int, src TxSource) (uint64, error) {
		if heads[i].err != nil {
			return 0, heads[i].err
		}
		return src.NonceAt(ctx, s.key.Address(), new(big.Int).Set(block))
	})
	out := anchor{all: true}
	for _, a := range answers {
		switch {
		case a.err != nil:
			out.all = false
		case out.known && a.v != out.nonce:
			return anchor{err: fmt.Errorf("%w: nonce at finalized block %v", ErrDisagree, block)}
		default:
			out.nonce, out.known = a.v, true
		}
	}
	if !out.known {
		out.err = failures("finalized nonce", answers)
	}
	return out
}

// nonces is what the sources say of the account and what of it is believed.
type nonces struct {
	anchor
	latest, pending []uint64 // the believable answers, ascending
	records         []SentTx // of the nonces not finalized, ascending
	pendingErr      error    // why no pending nonce is believed
}

func (n *nonces) record(nonce uint64) *SentTx {
	for i := range n.records {
		if n.records[i].Nonce == nonce {
			return &n.records[i]
		}
	}
	return nil
}

// nonces reads the anchor, the sources and the log. A value of one source is
// believed from the finalized nonce up to nonceSlack above it and the records;
// further only when every source gives as much. Records are forgotten below the
// finalized nonce all sources agree on, and beyond the bound.
func (s *submitter) nonces(ctx context.Context) (nonces, error) {
	n := nonces{anchor: s.anchorNonce(ctx)}
	read := func(block bool) []result[uint64] {
		return each(ctx, s, func(ctx context.Context, _ int, src TxSource) (uint64, error) {
			if block {
				return src.NonceAt(ctx, s.key.Address(), nil)
			}
			return src.PendingNonceAt(ctx, s.key.Address())
		})
	}
	latest, pending := read(true), read(false)
	all, err := s.log.Load()
	if err != nil {
		return n, fmt.Errorf("evm: sent log: %w", err)
	}
	ceiling := n.nonce + nonceSlack
	for _, t := range all {
		if t.Nonce >= n.nonce && t.Nonce <= ceiling {
			ceiling++
		}
	}
	var alarm error
	if errors.Is(n.err, ErrDisagree) {
		alarm = n.err
	}
	trusted := func(answers []result[uint64]) (out []uint64) {
		var values []uint64
		for _, a := range answers {
			if a.err == nil {
				values = append(values, a.v)
			}
		}
		if len(values) == 0 {
			return nil
		}
		slices.Sort(values)
		top := ceiling
		if len(values) == len(answers) {
			top = max(top, values[0])
		}
		for _, v := range values {
			if !n.known || v >= n.nonce && v <= top {
				out = append(out, v)
			} else {
				alarm = fmt.Errorf("%w: a source gives nonce %d, the finalized one is %d", ErrDisagree, v, n.nonce)
			}
		}
		return slices.Compact(out)
	}
	n.latest, n.pending = trusted(latest), trusted(pending)
	if len(n.pending) == 0 {
		n.pendingErr = failures("nonce", pending)
	}
	s.setAlarm(alarm)
	if len(n.pending) > 0 {
		ceiling = max(ceiling, n.pending[len(n.pending)-1])
	}
	for _, t := range all {
		// only what every source confirms makes a record go
		if n.all && (t.Nonce < n.nonce || t.Nonce > ceiling) {
			if err := s.log.Delete(t.Nonce); err != nil {
				return n, fmt.Errorf("evm: sent log: %w", err)
			}
		} else if !n.known || t.Nonce >= n.nonce && t.Nonce <= ceiling {
			n.records = append(n.records, t)
		}
	}
	if n.err != nil && len(n.latest)+len(n.pending) == 0 || !n.known && len(n.latest) == 0 {
		return n, errors.Join(n.err, failures("nonce", append(latest, pending...)))
	}
	return n, nil
}

// NonceAlarmer is a Submitter that reports a source whose nonces it did not
// believe: an error matching ErrDisagree, nil while the last Submit saw none.
type NonceAlarmer interface{ NonceAlarm() error }

// NonceAlarm implements NonceAlarmer.
func (s *submitter) NonceAlarm() error {
	s.alarmMu.Lock()
	defer s.alarmMu.Unlock()
	return s.alarm
}

func (s *submitter) setAlarm(err error) {
	s.alarmMu.Lock()
	defer s.alarmMu.Unlock()
	s.alarm = err
}

// MaxCost is the most one transaction of the kind can cost, in wei.
func MaxCost(kind string) *big.Int {
	gas, price := caps(kind)
	return new(big.Int).Mul(price, new(big.Int).SetUint64(gas))
}

func caps(kind string) (uint64, *big.Int) {
	if kind == "pause" {
		return maxPauseGas, maxPauseGasPrice
	}
	return maxGasLimit, maxGasPrice
}

// request is one checked update on its way.
type request struct {
	kind     string
	id       [32]byte
	data     []byte
	gas      uint64 // the highest and lowest estimate within the cap
	least    uint64
	gasCap   uint64
	priceCap *big.Int
	low      *big.Int // the lowest and highest price the sources give
	high     *big.Int
}

// Submit simulates the call, signs it and offers it to every source. It was
// sent if any source took it.
//
// A pause takes the first nonce not mined and replaces what waits there; if the
// sources give different mined nonces it is signed at each of them. Any other
// kind takes the first nonce that no record and no source holds, or the one of
// its own earlier transaction, and is not signed while the sources disagree on
// the finalized nonce.
//
// The same update again is offered unchanged until replaceAfter (a pause:
// pauseReplaceAfter, or at once if the lowest price rose above what it pays),
// and then signed at the highest price given. A replacement raises the price by
// a tenth at least; at the cap of the kind the recorded bytes are offered
// again. The vault's transactions are legacy ones: the one price is both the
// fee cap and the tip cap.
//
// Every signed transaction passes through SentLog.Save before it is sent:
// SentTx.MaxCost is what it can cost, for a budget.
func (s *submitter) Submit(ctx context.Context, u SignedUpdate) (common.Hash, error) {
	var none common.Hash
	data, id, err := s.calldata(u)
	if err != nil {
		return none, err
	}
	if u.Kind == "signerset" {
		if err := s.majority(ctx, len(u.Sigs)); err != nil {
			return none, err
		}
	}
	q := request{kind: u.Kind, id: id, data: data}
	q.gasCap, q.priceCap = caps(u.Kind)
	s.mu.Lock()
	defer s.mu.Unlock()
	notSent := func(err error) (common.Hash, error) { return none, fmt.Errorf("evm: %s not sent: %w", u.Kind, err) }

	msg := ethereum.CallMsg{From: s.key.Address(), To: &s.vault, Data: data}
	if q.gas, q.least, err = s.estimate(ctx, msg, u.Kind, q.gasCap); err != nil {
		return notSent(err)
	}
	n, err := s.nonces(ctx)
	if err != nil {
		return notSent(err)
	}
	// the price is checked where it is used: a recorded transaction can be
	// offered again without one
	low, high, priceErr := s.prices(ctx)
	q.low, q.high = low, high
	if u.Kind == "pause" {
		return s.submitPause(ctx, q, n, priceErr)
	}
	if !n.known {
		return notSent(n.err)
	}
	return s.submitOther(ctx, q, n, priceErr)
}

// submitPause signs the pause at every mined nonce the sources give: at the
// true one it goes first, and elsewhere it is refused or costs nothing while it
// is not reached.
func (s *submitter) submitPause(ctx context.Context, q request, n nonces, priceErr error) (common.Hash, error) {
	at := n.latest
	if len(at) == 0 {
		at = []uint64{n.nonce}
	}
	var sent, last common.Hash
	var hashes []common.Hash
	var unknown *SendUnknownError
	var failed error
	for _, nonce := range at {
		hash, err := s.pauseAt(ctx, q, n, nonce, priceErr)
		var u *SendUnknownError
		switch {
		case err == nil:
			if sent == (common.Hash{}) {
				sent = hash
			}
		case errors.As(err, &u):
			if unknown == nil {
				unknown = u
			}
			hashes, last = append(hashes, u.Hashes...), u.Hash
		case failed == nil:
			failed = err
		}
	}
	switch {
	case sent != (common.Hash{}):
		return sent, nil
	case unknown != nil:
		return last, &SendUnknownError{Hash: last, Hashes: hashes, Nonce: unknown.Nonce, cause: unknown.cause}
	}
	return common.Hash{}, failed
}

// pauseAt sends the pause at nonce, or behind pauses that are past their
// deadline and at the price cap, which no transaction can replace.
func (s *submitter) pauseAt(ctx context.Context, q request, n nonces, nonce uint64, priceErr error) (common.Hash, error) {
	for {
		prior := n.record(nonce)
		if prior != nil && prior.ID != q.id && prior.Kind == "pause" && !q.replaces(prior.Tx.GasPrice()) {
			hash, _, err := s.again(ctx, prior)
			if deadline, ok := pauseDeadline(prior.Tx); ok && deadline >= uint64(s.now().Unix()) {
				// it still pauses the vault; this update is not sent
				if err == nil {
					_, err = unknownOutcome(nonce, prior.Hashes, errors.New("at the price cap: an earlier pause was offered again"))
				}
				return hash, err
			}
			nonce++ // offered to use up its nonce
			continue
		}
		return s.at(ctx, q, nonce, prior, priceErr)
	}
}

// replaces reports whether a price within the cap can replace old.
func (q request) replaces(old *big.Int) bool { return raisedPrice(old).Cmp(q.priceCap) <= 0 }

// raisedPrice is a tenth more, rounded up: what a pool asks to replace.
func raisedPrice(old *big.Int) *big.Int {
	v := new(big.Int).Mul(old, big.NewInt(11))
	return v.Div(v.Add(v, big.NewInt(9)), big.NewInt(10))
}

func pauseDeadline(tx *types.Transaction) (deadline uint64, ok bool) {
	method := vaultABI.Methods["pause"]
	data := tx.Data()
	if len(data) < 4 || !bytes.Equal(data[:4], method.ID) {
		return 0, false
	}
	values, err := unpack(method.Inputs, data[4:])
	if err != nil || len(values) != 2 {
		return 0, false
	}
	p := *abi.ConvertType(values[0], new(eip712.Pause)).(*eip712.Pause)
	return p.Deadline, true
}

// submitOther takes the nonce of this update's own transaction, or the first
// free one. A record above a hole is not reached and does not count.
func (s *submitter) submitOther(ctx context.Context, q request, n nonces, priceErr error) (common.Hash, error) {
	// without a pending nonce, what waits could be replaced unseen
	if len(n.pending) == 0 {
		return common.Hash{}, fmt.Errorf("evm: %s not sent: %w", q.kind, n.pendingErr)
	}
	low := n.nonce
	if len(n.latest) > 0 {
		low = n.latest[len(n.latest)-1]
	}
	pendingLow := n.pending[0]
	pendingHigh := max(n.pending[len(n.pending)-1], low)
	var prior *SentTx
	nonce := pendingHigh
	for i, t := range n.records {
		if t.ID == q.id && t.Nonce >= low && t.Nonce < pendingHigh {
			prior, nonce = &n.records[i], t.Nonce
			break
		}
	}
	for prior == nil {
		t := n.record(nonce)
		if t == nil {
			break
		}
		if t.ID == q.id {
			prior = t
		} else {
			nonce++
		}
	}
	// stuck above a hole by the lowest source's count: one source may have
	// pushed it there, so it goes into the hole
	if prior != nil && s.now().Sub(prior.At) >= replaceAfter {
		for m := max(low, pendingLow); m < nonce; m++ {
			if n.record(m) == nil {
				prior, nonce = nil, m
				break
			}
		}
	}
	// what a source does not count is offered again, or the rest would wait
	// behind a hole; whether it arrives does not concern this update
	for _, t := range n.records {
		if t.Nonce >= pendingLow && t.Nonce < nonce {
			s.send(ctx, t.Tx)
		}
	}
	return s.at(ctx, q, nonce, prior, priceErr)
}

// at sends the update at nonce, where prior is what is recorded there.
func (s *submitter) at(ctx context.Context, q request, nonce uint64, prior *SentTx, priceErr error) (common.Hash, error) {
	var none common.Hash
	same := prior != nil && prior.ID == q.id
	wait := replaceAfter
	if q.kind == "pause" {
		wait = pauseReplaceAfter
	}
	early := same && s.now().Sub(prior.At) < wait
	offer := func() (common.Hash, error) {
		hash, _, err := s.again(ctx, prior)
		return hash, err
	}
	if early && q.kind != "pause" {
		return offer()
	}
	if priceErr != nil || q.low.Cmp(q.priceCap) > 0 {
		// it cannot be priced: what is recorded for this update is still good
		if same {
			return offer()
		}
		if priceErr != nil {
			return none, fmt.Errorf("evm: %s not sent: %w", q.kind, priceErr)
		}
		return none, fmt.Errorf("%w: gas price %v wei, at most %v for %s", ErrTooExpensive, q.low, q.priceCap, q.kind)
	}
	suggested := q.low
	if same && !early {
		suggested = q.high // stuck
	}
	// a fifth more, so that a rising base fee does not leave it pending
	price := new(big.Int).Div(new(big.Int).Mul(suggested, big.NewInt(6)), big.NewInt(5))
	price = atMost(price, q.priceCap)
	if price.Cmp(minGasPrice) < 0 {
		price.Set(minGasPrice)
	}
	if early && price.Cmp(prior.Tx.GasPrice()) <= 0 {
		hash, underpriced, err := s.again(ctx, prior)
		if !underpriced || !q.replaces(prior.Tx.GasPrice()) {
			return hash, err
		}
		price = atMost(new(big.Int).Lsh(prior.Tx.GasPrice(), 1), q.priceCap)
	}
	if prior != nil {
		if !q.replaces(prior.Tx.GasPrice()) {
			if same {
				return offer()
			}
			return none, fmt.Errorf("%w: replacing the transaction at nonce %d needs %v wei, at most %v for %s",
				ErrTooExpensive, nonce, raisedPrice(prior.Tx.GasPrice()), q.priceCap, q.kind)
		}
		if least := raisedPrice(prior.Tx.GasPrice()); price.Cmp(least) < 0 {
			price = least
		}
	}

	record := SentTx{Nonce: nonce}
	if prior != nil {
		record = *prior
	}
	var accepted common.Hash
	var unknown error
	for {
		tx, err := types.SignNewTx(s.key.Private(), types.NewEIP155Signer(s.chainID), &types.LegacyTx{
			Nonce: nonce, GasPrice: price, Gas: min(q.gas+q.gas/5+gasHeadroom, q.gasCap), To: &s.vault, Data: q.data,
		})
		if err != nil {
			return none, errors.New("evm: cannot sign the transaction")
		}
		before := record
		record = SentTx{Nonce: nonce, Kind: q.kind, ID: q.id, Tx: tx, At: s.now(),
			Hashes: append(slices.Clone(before.Hashes), tx.Hash())}
		if err := s.log.Save(record); err != nil {
			return none, fmt.Errorf("evm: %s not sent: sent log: %w", q.kind, err)
		}
		got := s.send(ctx, tx)
		switch {
		case got.accepted:
			accepted = tx.Hash()
		case got.unknown != nil:
			if unknown == nil {
				unknown = got.unknown
			}
		default: // no source has it: the record goes back to what it was
			record = before
			// a failure leaves a record of a transaction nobody has: harmless
			if record.Tx == nil {
				_ = s.log.Delete(nonce)
			} else {
				_ = s.log.Save(record)
			}
		}
		// the highest estimate may be one source's, asking for more POL than
		// there is
		if q.kind == "pause" && !got.accepted && got.unfunded && q.gas > q.least && ctx.Err() == nil {
			q.gas = q.least
			continue
		}
		// a pause climbs to the price the sources ask, even when one of them
		// says yes; after a restart this is how it finds what it must replace
		if q.kind == "pause" && got.underpriced && price.Cmp(q.priceCap) < 0 && ctx.Err() == nil {
			price = atMost(new(big.Int).Lsh(price, 1), q.priceCap)
			continue
		}
		switch {
		case accepted != (common.Hash{}):
			return accepted, nil
		case unknown != nil:
		case same: // this one is refused, an earlier one may still be mined
			unknown = fmt.Errorf("replacement refused: %v", got.refused)
		default:
			return none, fmt.Errorf("evm: not sent: %w", got.refused)
		}
		return unknownOutcome(nonce, record.Hashes, unknown)
	}
}

func atMost(v, limit *big.Int) *big.Int {
	if v.Cmp(limit) > 0 {
		return new(big.Int).Set(limit)
	}
	return v
}

func unknownOutcome(nonce uint64, hashes []common.Hash, cause error) (common.Hash, error) {
	last := hashes[len(hashes)-1]
	return last, &SendUnknownError{Hash: last, Hashes: slices.Clone(hashes), Nonce: nonce, cause: cause}
}

// again offers the recorded transaction once more. It reports whether a source
// found its price too low.
func (s *submitter) again(ctx context.Context, t *SentTx) (hash common.Hash, underpriced bool, err error) {
	got := s.send(ctx, t.Tx)
	if got.accepted {
		return t.Tx.Hash(), got.underpriced, nil
	}
	cause := got.unknown
	if cause == nil { // refused now, yet sent before: it may be mined
		cause = fmt.Errorf("offered again and refused: %v", got.refused)
	}
	hash, err = unknownOutcome(t.Nonce, t.Hashes, cause)
	return hash, got.underpriced, err
}

// sendResult is what the sources made of one transaction.
type sendResult struct {
	accepted, underpriced, unfunded bool
	unknown, refused                error
}

// send offers one signed transaction to every source: the same bytes are safe
// to send twice, and one source's yes proves nothing.
func (s *submitter) send(ctx context.Context, tx *types.Transaction) (r sendResult) {
	if err := ctx.Err(); err != nil {
		r.refused = err // nothing left
		return r
	}
	answers := each(ctx, s, func(ctx context.Context, _ int, src TxSource) (struct{}, error) {
		return struct{}{}, src.SendTransaction(ctx, tx)
	})
	for _, a := range answers {
		switch {
		case a.err == nil:
			r.accepted = true
		case errors.Is(a.err, ErrRejected):
			r.refused = a.err
			r.underpriced = r.underpriced || errors.Is(a.err, ErrUnderpriced)
			r.unfunded = r.unfunded || errors.Is(a.err, ErrInsufficientFunds)
		case r.unknown == nil:
			r.unknown = a.err
		}
	}
	return r
}

// SetSubmitterCalldata is the call by which a relayer's Polygon wallet
// registers account as its submitter.
func SetSubmitterCalldata(account common.Address) []byte {
	data, err := vaultABI.Pack("setSubmitter", account)
	if err != nil {
		panic("evm: setSubmitter: " + err.Error()) // the ABI is embedded
	}
	return data
}

// ---------------------------------------------------------- the send side of
// the HTTP source. As in source.go, no error carries what the server wrote.

// rejections are the answers that say a transaction did not enter the pool.
var rejections = []string{
	"nonce too low", "intrinsic gas too low", "exceeds block gas limit",
	"invalid sender", "less than block base fee", "exceeds the configured cap",
}

func (s *rpcSource) PendingNonceAt(ctx context.Context, a common.Address) (uint64, error) {
	n, err := s.eth.PendingNonceAt(ctx, a)
	return n, s.clean("nonce", err)
}

func (s *rpcSource) NonceAt(ctx context.Context, a common.Address, block *big.Int) (uint64, error) {
	n, err := s.eth.NonceAt(ctx, a, block)
	return n, s.clean("mined nonce", err)
}

func (s *rpcSource) SuggestGasPrice(ctx context.Context) (*big.Int, error) {
	p, err := s.eth.SuggestGasPrice(ctx)
	return p, s.clean("gas price", err)
}

func (s *rpcSource) EstimateGas(ctx context.Context, msg ethereum.CallMsg) (uint64, error) {
	n, err := s.eth.EstimateGas(ctx, msg)
	var coded rpc.Error
	if errors.As(err, &coded) && (coded.ErrorCode() == 3 || strings.Contains(coded.Error(), "revert")) {
		return 0, fmt.Errorf("evm: %s estimate: %w%s", s.host, ErrReverted, vaultError(err))
	}
	return n, s.clean("estimate", err)
}

// vaultError names the vault's error in the revert data of err, if it is one.
// Only the name of our own ABI is returned.
func vaultError(err error) string {
	var de rpc.DataError
	if !errors.As(err, &de) {
		return ""
	}
	text, _ := de.ErrorData().(string)
	data, decodeErr := hexutil.Decode(text)
	if decodeErr != nil || len(data) < 4 {
		return ""
	}
	for name, e := range vaultABI.Errors {
		if bytes.Equal(e.ID[:4], data[:4]) {
			return " with " + name
		}
	}
	return ""
}

func (s *rpcSource) SendTransaction(ctx context.Context, tx *types.Transaction) error {
	err := s.eth.SendTransaction(ctx, tx)
	var coded rpc.Error
	if errors.As(err, &coded) {
		text := strings.ToLower(coded.Error())
		if strings.Contains(text, "already known") || strings.Contains(text, "already imported") {
			return nil
		}
		if strings.Contains(text, "underpriced") {
			return fmt.Errorf("evm: %s send: %w", s.host, ErrUnderpriced)
		}
		if strings.Contains(text, "insufficient funds") {
			return fmt.Errorf("evm: %s send: %w", s.host, ErrInsufficientFunds)
		}
		for _, r := range rejections {
			if strings.Contains(text, r) {
				return fmt.Errorf("evm: %s send: %w: %s", s.host, ErrRejected, r)
			}
		}
	}
	return s.clean("send", err)
}

// TransactionCall reads what transaction h calls, whatever its type.
func (s *rpcSource) TransactionCall(ctx context.Context, h common.Hash) (txCall, error) {
	var got *struct {
		Hash  common.Hash     `json:"hash"`
		To    *common.Address `json:"to"`
		Input hexutil.Bytes   `json:"input"`
	}
	err := s.rpc.CallContext(ctx, &got, "eth_getTransactionByHash", h)
	switch {
	case err != nil:
	case got == nil:
		err = ethereum.NotFound
	case got.Hash != h:
		err = fmt.Errorf("%w: another transaction", ErrBadData)
	default:
		return txCall{To: got.To, Input: got.Input}, nil
	}
	return txCall{}, s.clean("transaction", err)
}
