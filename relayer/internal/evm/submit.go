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
	"sync/atomic"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rpc"
)

// The submitter spends real POL, so what one transaction can cost is bounded:
// maxGasLimit * maxGasPrice = 8 POL, and maxPauseGas * maxPauseGasPrice = 8 POL
// for a pause, which must get through while the price is high.
const (
	// maxGasLimit is above the largest call, updateSigners replacing 64
	// signers with 64 new ones: about 12.5M of execution, measured with forge.
	maxGasLimit uint64 = 16_000_000
	// A pause takes one of two gas limits (see pauseGas). Measured with forge,
	// refund and intrinsic gas included: an ordinary pause needs 312,000, one
	// that applies pending caps 343,000, one that applies a pending whitelist
	// up to 3,589,000 (64 entries over none, with the caps).
	minPauseGas uint64 = 400_000
	maxPauseGas uint64 = 4_000_000
	// replaceAfter is how long a transaction waits, not mined, before the same
	// update is signed again at the highest price the sources give; a pause
	// waits pauseReplaceAfter (see SubmitPause).
	replaceAfter      = 3 * time.Minute
	pauseReplaceAfter = 30 * time.Second
	// submitTimeout bounds what one source takes to answer the submitter.
	submitTimeout = 10 * time.Second
	// The sources are asked for their nonces so many times, nonceRetryDelay
	// apart, before a disagreement stops the update.
	nonceTries      = 3
	nonceRetryDelay = 2 * time.Second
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
	// ErrNonceTooLow is an ErrRejected: the source has the nonce as used.
	ErrNonceTooLow = fmt.Errorf("%w: nonce too low", ErrRejected)
	// ErrInsufficientFunds is an ErrRejected: the account cannot cover the gas
	// limit at this price.
	ErrInsufficientFunds = fmt.Errorf("%w: insufficient funds", ErrRejected)
	// ErrPauseFirst: a pause was asked for while this update, of another kind,
	// was not signed yet. Nothing is sent; try again.
	ErrPauseFirst = errors.New("evm: not sent: a pause goes first")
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
	// (*submitter).Submit and PauseSubmitter.
	Submit(ctx context.Context, u SignedUpdate) (common.Hash, error)
	Address() common.Address
	// Balance is the POL of the submitter at the finalized block.
	Balance(ctx context.Context) (*big.Int, error)
}

type submitter struct {
	// mu guards the log, and with it the choice of a nonce, lanes and taken. It
	// is never held across a call to a source or a sleep.
	mu    sync.Mutex
	lanes map[int]laneTx // by source
	// taken are the pause transactions a source may hold, flying counts the
	// lanes sending each
	taken  map[common.Hash]bool
	flying map[common.Hash]int
	// displaced are, by nonce, the records of other kinds a pause wrote over
	displaced  map[uint64]SentTx
	vaultState pauseState
	// turn is taken by one update other than a pause at a time
	turn    chan struct{}
	pausing atomic.Int64  // pauses under way
	pauses  atomic.Uint64 // pauses asked for
	alarmMu sync.Mutex
	alarm   error
	timeout time.Duration
	// retryDelay is nonceRetryDelay
	retryDelay time.Duration
	log        SentLog
	now        func() time.Time
	sources    []TxSource
	multi      *Multi
	reader     *vaultReader
	chainID    *big.Int
	vault      common.Address
	key        *keys.ECKey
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
	var kept pauseState
	if p, ok := log.(PauseStateStore); ok {
		block, at, found, err := p.LoadPauseState()
		if err != nil {
			return nil, fmt.Errorf("evm: pause state: %w", err)
		}
		if found {
			kept = pauseState{block: block, whitelistAt: at}
		}
	}
	// what a process before this one sent may be at a source, whatever it answers to the same bytes now
	sent, err := log.Load()
	if err != nil {
		return nil, fmt.Errorf("evm: sent log: %w", err)
	}
	taken := map[common.Hash]bool{}
	for _, t := range sent {
		for _, h := range t.Hashes {
			taken[h] = true
		}
	}
	return &submitter{vaultState: kept, lanes: map[int]laneTx{}, taken: taken,
		flying: map[common.Hash]int{}, displaced: map[uint64]SentTx{}, turn: make(chan struct{}, 1), timeout: submitTimeout, retryDelay: nonceRetryDelay, log: log, now: time.Now, sources: sources, multi: m, reader: &vaultReader{m: m, vault: vault},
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

// within runs f with a time limit, also over a source deaf to its context.
func within[T any](ctx context.Context, limit time.Duration, f func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	ch := make(chan result[T], 1) // a late answer does not block
	go func() {
		var a result[T]
		defer func() {
			if recover() != nil {
				a.err = errors.New("source panicked")
			}
			ch <- a
		}()
		a.v, a.err = f(ctx)
	}()
	select {
	case a := <-ch:
		return a.v, a.err
	case <-ctx.Done():
		select {
		case a := <-ch:
			return a.v, a.err
		default:
			var zero T
			return zero, ctx.Err()
		}
	}
}

// each asks every source at once, so that a slow or silent one delays no other,
// and waits for all of them at most s.timeout. The answers are in source order.
func each[T any](ctx context.Context, s *submitter, f func(context.Context, TxSource) (T, error)) []result[T] {
	out := make([]result[T], len(s.sources))
	var all sync.WaitGroup
	for i, src := range s.sources {
		all.Add(1)
		go func() {
			defer all.Done()
			out[i].v, out[i].err = within(ctx, s.timeout, func(ctx context.Context) (T, error) { return f(ctx, src) })
		}()
	}
	all.Wait()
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

// estimate simulates a call other than a pause and gives its gas limit: one
// revert stops it, else the highest estimate within the cap is taken.
func (s *submitter) estimate(ctx context.Context, msg ethereum.CallMsg, kind string) (uint64, error) {
	answers := each(ctx, s, func(ctx context.Context, src TxSource) (uint64, error) {
		return src.EstimateGas(ctx, msg)
	})
	var gas, over uint64
	for _, a := range answers {
		switch {
		case errors.Is(a.err, ErrReverted):
			return 0, a.err
		case a.err != nil:
		case a.v > maxGasLimit:
			over = a.v
		default:
			gas = max(gas, a.v)
		}
	}
	switch {
	case gas > 0:
		var extra uint64
		if kind == claimPayKind {
			extra = claimQueueGas
		}
		return min(gas+gas/5+gasHeadroom+extra, maxGasLimit), nil
	case over > 0:
		return 0, fmt.Errorf("%w: %s needs %d gas, at most %d", ErrTooExpensive, kind, over, maxGasLimit)
	}
	return 0, failures("simulation", answers)
}

// prices are the lowest and highest gas price the sources give. The lowest is
// paid first, so that one source cannot raise it; the highest once a
// transaction is stuck, so that one source cannot keep it there.
func (s *submitter) prices(ctx context.Context) (low, high *big.Int, err error) {
	answers := each(ctx, s, func(ctx context.Context, src TxSource) (*big.Int, error) {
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

// finalizedNonce is the nonce at the lowest finalized block of the sources, if
// every one of them answers and they agree on it.
func (s *submitter) finalizedNonce(ctx context.Context) (nonce uint64, ok bool) {
	heads := each(ctx, s, func(ctx context.Context, src TxSource) (*types.Header, error) {
		h, err := src.FinalizedHeader(ctx)
		if err == nil {
			err = checkHeader(h)
		}
		return h, err
	})
	var block *big.Int
	for _, h := range heads {
		if h.err != nil {
			return 0, false
		}
		if block == nil || h.v.Number.Cmp(block) < 0 {
			block = h.v.Number
		}
	}
	return agreed(each(ctx, s, func(ctx context.Context, src TxSource) (uint64, error) {
		return src.NonceAt(ctx, s.key.Address(), new(big.Int).Set(block))
	}))
}

// agreed is the value every source gave, if they all gave the same.
func agreed(answers []result[uint64]) (uint64, bool) {
	for _, a := range answers {
		if a.err != nil || a.v != answers[0].v {
			return 0, false
		}
	}
	return answers[0].v, true
}

func (s *submitter) minedNonces(ctx context.Context) []result[uint64] {
	return each(ctx, s, func(ctx context.Context, src TxSource) (uint64, error) {
		return src.NonceAt(ctx, s.key.Address(), nil)
	})
}

// disagreement says what each source gave: the one that goes on differing is
// for the operator to replace.
func disagreement(what string, answers []result[uint64]) error {
	var said []string
	var errs []error
	for i, a := range answers {
		if a.err != nil {
			said = append(said, fmt.Sprintf("source %d no answer", i+1))
			errs = append(errs, a.err)
		} else {
			said = append(said, fmt.Sprintf("source %d %d", i+1, a.v))
		}
	}
	err := fmt.Errorf("%w: %s nonce: %s", ErrDisagree, what, strings.Join(said, ", "))
	return errors.Join(append([]error{err}, errs...)...)
}

// agreedNonces are the mined and pending nonces every source gives.
func (s *submitter) agreedNonces(ctx context.Context) (latest, pending uint64, err error) {
	for try := 1; ; try++ {
		mined := s.minedNonces(ctx)
		waiting := each(ctx, s, func(ctx context.Context, src TxSource) (uint64, error) {
			return src.PendingNonceAt(ctx, s.key.Address())
		})
		latest, ok := agreed(mined)
		pending, ok2 := agreed(waiting)
		if ok && ok2 {
			s.setAlarm(nil)
			return latest, pending, nil
		}
		if !ok {
			err = disagreement("mined", mined)
		} else {
			err = disagreement("pending", waiting)
		}
		if try == nonceTries || ctx.Err() != nil {
			s.setAlarm(err)
			return 0, 0, err
		}
		select {
		case <-ctx.Done():
		case <-time.After(s.retryDelay):
		}
	}
}

// records are what was sent, by nonce.
type records []SentTx

// sentRecords is what was sent at nonces not finalized; the rest is forgotten.
// The caller holds mu.
func (s *submitter) sentRecords(finalized uint64, known bool) (out records, err error) {
	all, err := s.log.Load()
	if err != nil {
		return nil, fmt.Errorf("evm: sent log: %w", err)
	}
	for _, t := range all {
		if !known || t.Nonce >= finalized {
			out = append(out, t)
		} else if err := s.log.Delete(t.Nonce); err != nil {
			return nil, fmt.Errorf("evm: sent log: %w", err)
		}
	}
	return out, nil
}

// minedBefore reports a recorded transaction of the update id at a nonce below latest: that nonce has been mined.
func (s *submitter) minedBefore(id [32]byte, latest uint64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.log.Load()
	if err != nil {
		return false, fmt.Errorf("evm: sent log: %w", err)
	}
	return slices.ContainsFunc(all, func(t SentTx) bool { return t.ID == id && t.Nonce < latest }), nil
}

func (r records) at(nonce uint64) *SentTx {
	for i := range r {
		if r[i].Nonce == nonce {
			return &r[i]
		}
	}
	return nil
}

// NonceAlarmer is a Submitter that reports sources that differ on its nonces:
// an error matching ErrDisagree that says what each gave, nil after an update
// other than a pause found them agreed. While it lasts no such update is sent.
// A pause compares nothing, and neither sets nor ends it.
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
	kind string
	id   [32]byte
	data []byte
	gas  uint64   // the gas limit, not of a pause
	low  *big.Int // the lowest and highest price the sources give, likewise
	high *big.Int
}

// Submit simulates the call, signs it and offers it to the sources. It was sent
// if any source took it.
//
// A pause must get through with any one source wrong: see SubmitPause, which
// this calls.
//
// Any other kind is signed only while every source gives the same mined and
// pending nonce: at that of its own pending transaction, else at the pending
// one, or behind recorded pauses there.
//
// The same update again is offered unchanged until replaceAfter, and then
// signed at the highest price given. A replacement raises the price by a tenth
// at least; at the cap the recorded bytes are offered again. The vault's
// transactions are legacy ones: the one price is both the fee cap and the tip
// cap.
//
// Every signed transaction passes through SentLog.Save before it is sent:
// SentTx.MaxCost is what it can cost, for a budget.
func (s *submitter) Submit(ctx context.Context, u SignedUpdate) (common.Hash, error) {
	var none common.Hash
	if u.Kind == "pause" {
		_, hash, err := s.SubmitPause(ctx, u)
		return hash, err
	}
	data, id, err := s.calldata(u)
	if err != nil {
		return none, err
	}
	if u.Kind == "signerset" {
		if err := s.majority(ctx, len(u.Sigs)); err != nil {
			return none, err
		}
	}
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return none, fmt.Errorf("evm: %s not sent: %w", u.Kind, ctx.Err())
	}
	return s.submitOther(ctx, request{kind: u.Kind, id: id, data: data}, s.pauses.Load())
}

// callMsg is the call that is simulated.
func (s *submitter) callMsg(q request) ethereum.CallMsg {
	return ethereum.CallMsg{From: s.key.Address(), To: &s.vault, Data: q.data}
}

// submitOther takes the nonce of this update's own pending transaction, or the
// pending nonce. A nonce with a recorded pause is never taken: the pause is
// offered again. Any other record there is of a transaction no source has.
func (s *submitter) submitOther(ctx context.Context, q request, pauses uint64) (common.Hash, error) {
	var none common.Hash
	notSent := func(err error) (common.Hash, error) { return none, fmt.Errorf("evm: %s not sent: %w", q.kind, err) }
	gas, err := s.estimate(ctx, s.callMsg(q), q.kind)
	if err != nil {
		return notSent(err)
	}
	q.gas = gas
	latest, pending, err := s.agreedNonces(ctx)
	if err != nil {
		return notSent(err)
	}
	// The estimate was taken before the nonces were read, and a slow source makes that long. If a nonce this update
	// was sent at has been mined since, the estimate may be of the time before its own transaction: it is asked
	// again, and fails when the update is applied, so that no second transaction is signed for it.
	if mined, err := s.minedBefore(q.id, latest); err != nil {
		return notSent(err)
	} else if mined {
		if q.gas, err = s.estimate(ctx, s.callMsg(q), q.kind); err != nil {
			return notSent(err)
		}
	}
	finalized, known := s.finalizedNonce(ctx)
	var priceErr error
	q.low, q.high, priceErr = s.prices(ctx)

	s.mu.Lock()
	if s.pausing.Load() > 0 || s.pauses.Load() != pauses {
		s.mu.Unlock()
		return none, ErrPauseFirst
	}
	sent, err := s.sentRecords(finalized, known)
	if err != nil {
		s.mu.Unlock()
		return notSent(err)
	}
	nonce, own := pending, false
	for _, t := range sent {
		if t.ID == q.id && t.Nonce >= latest && t.Nonce < pending {
			nonce, own = t.Nonce, true
			break
		}
	}
	// a queue or claim payment that is not mined gives its nonce to an update: nobody waits behind it
	if !own && !yields(q.kind) {
		for _, t := range sent {
			if yields(t.Kind) && t.Nonce >= latest && t.Nonce < pending {
				nonce = t.Nonce
				break
			}
		}
	}
	// A queue or claim payment that stayed unmined for long is taken over by the next one, at a raised price: the one
	// it carried may have been paid by another relayer, and then nobody would price it again, with all that was sent
	// after it waiting behind. If it is still wanted it is sent again, at a nonce of its own.
	if yields(q.kind) {
		var stale *SentTx
		for i, t := range sent {
			if yields(t.Kind) && t.Nonce >= latest && t.Nonce < pending && s.now().Sub(t.At) >= replaceAfter &&
				(stale == nil || t.Nonce < stale.Nonce) {
				stale = &sent[i]
			}
		}
		if stale != nil && (!own || stale.Nonce < nonce) {
			nonce, own = stale.Nonce, stale.ID == q.id
		}
	}
	var held []*types.Transaction
	for t := sent.at(nonce); !own && t != nil && t.Kind == "pause"; t = sent.at(nonce) {
		held = append(held, t.Tx)
		nonce++
	}
	prior := sent.at(nonce)
	if prior != nil && prior.ID != q.id {
		prior = nil
	}
	st, err := s.prepare(q, nonce, prior, sent.at(nonce), priceErr)
	s.mu.Unlock()
	for _, tx := range held {
		s.send(ctx, tx)
	}
	if err != nil {
		return none, err
	}
	return s.deliver(ctx, st)
}

// raisedPrice is a tenth more, rounded up: what a pool asks to replace.
func raisedPrice(old *big.Int) *big.Int {
	v := new(big.Int).Mul(old, big.NewInt(11))
	return v.Div(v.Add(v, big.NewInt(9)), big.NewInt(10))
}

func aFifthMore(v *big.Int) *big.Int {
	return new(big.Int).Div(new(big.Int).Mul(v, big.NewInt(6)), big.NewInt(5))
}

// step is one transaction of an update other than a pause to deliver: signed
// and recorded now, or a recorded one to offer again.
type step struct {
	nonce  uint64
	tx     *types.Transaction
	before *SentTx // the record a new tx went over
	fresh  bool    // signed now
	same   bool    // an earlier transaction of this update may be mined
	hashes []common.Hash
}

// prepare decides what goes to nonce. prior is the record of this same update
// that it replaces, at a higher price; old is what is recorded there, whose
// hashes may still be mined. The caller holds mu.
func (s *submitter) prepare(q request, nonce uint64, prior, old *SentTx, priceErr error) (step, error) {
	offer := func() (step, error) {
		return step{nonce: nonce, tx: prior.Tx, same: true, hashes: prior.Hashes}, nil
	}
	if prior != nil && s.now().Sub(prior.At) < replaceAfter {
		return offer()
	}
	if priceErr != nil || q.low.Cmp(maxGasPrice) > 0 {
		// it cannot be priced: what is recorded for this update is still good
		if prior != nil {
			return offer()
		}
		if priceErr != nil {
			return step{}, fmt.Errorf("evm: %s not sent: %w", q.kind, priceErr)
		}
		return step{}, fmt.Errorf("%w: gas price %v wei, at most %v for %s", ErrTooExpensive, q.low, maxGasPrice, q.kind)
	}
	suggested := q.low
	if prior != nil {
		suggested = q.high // stuck
	}
	// a fifth more, so that a rising base fee does not leave it pending
	price := atMost(aFifthMore(suggested), maxGasPrice)
	if price.Cmp(minGasPrice) < 0 {
		price.Set(minGasPrice)
	}
	// over a queue or claim payment the price is raised, as a pool asks of a replacement
	if prior == nil && old != nil && yields(old.Kind) {
		if least := atMost(raisedPrice(old.Tx.GasPrice()), maxGasPrice); price.Cmp(least) < 0 {
			price = new(big.Int).Set(least)
		}
	}
	if prior != nil {
		least := raisedPrice(prior.Tx.GasPrice())
		if least.Cmp(maxGasPrice) > 0 {
			return offer()
		}
		if price.Cmp(least) < 0 {
			price = least
		}
	}
	tx, err := s.signTx(q, nonce, price, q.gas)
	if err != nil {
		return step{}, err
	}
	before, err := s.record(q, tx)
	if err != nil {
		return step{}, err
	}
	st := step{nonce: nonce, tx: tx, before: before, fresh: true, same: prior != nil, hashes: []common.Hash{tx.Hash()}}
	if old != nil {
		st.hashes = append(slices.Clone(old.Hashes), tx.Hash())
	}
	return st, nil
}

func (s *submitter) signTx(q request, nonce uint64, price *big.Int, gas uint64) (*types.Transaction, error) {
	tx, err := types.SignNewTx(s.key.Private(), types.NewEIP155Signer(s.chainID), &types.LegacyTx{
		Nonce: nonce, GasPrice: price, Gas: gas, To: &s.vault, Data: q.data,
	})
	if err != nil {
		return nil, errors.New("evm: cannot sign the transaction")
	}
	return tx, nil
}

// record writes tx over the record of its nonce, which it returns, keeping that
// one's hashes. The caller holds mu.
func (s *submitter) record(q request, tx *types.Transaction) (before *SentTx, err error) {
	all, err := s.log.Load()
	if err != nil {
		return nil, fmt.Errorf("evm: sent log: %w", err)
	}
	next := SentTx{Nonce: tx.Nonce(), Kind: q.kind, ID: q.id, Tx: tx, At: s.now()}
	if before = records(all).at(tx.Nonce()); before != nil {
		if before.ID == q.id && slices.Contains(before.Hashes, tx.Hash()) {
			return before, nil // there already
		}
		if q.kind == "pause" && before.Kind != "pause" {
			s.displaced[before.Nonce] = *before
		}
		next.Hashes = slices.DeleteFunc(slices.Clone(before.Hashes), func(h common.Hash) bool { return h == tx.Hash() })
	}
	next.Hashes = append(next.Hashes, tx.Hash())
	if err := s.log.Save(next); err != nil {
		return nil, fmt.Errorf("evm: %s not sent: sent log: %w", q.kind, err)
	}
	return before, nil
}

// drop takes a transaction no source has out of the record, unless a source
// may hold the same bytes; before is what it was written over. A failure leaves
// a record of a transaction nobody has: harmless. The caller holds mu.
func (s *submitter) drop(tx *types.Transaction, before *SentTx) {
	mine := tx.Hash()
	sent, err := s.log.Load()
	if err != nil || s.taken[mine] {
		return
	}
	record := records(sent).at(tx.Nonce())
	if record == nil {
		return
	}
	others := slices.DeleteFunc(slices.Clone(record.Hashes), func(h common.Hash) bool { return h == mine })
	if len(others) == 0 {
		_ = s.log.Delete(tx.Nonce())
		return
	}
	if record.Tx.Hash() == mine {
		// back to what it was written over, or past that one if it was dropped
		// too to the update a pause displaced; else the record keeps this
		// transaction: there is no earlier one to go back to
		under := before
		if under == nil || !slices.Contains(others, under.Tx.Hash()) {
			if d, ok := s.displaced[tx.Nonce()]; ok && slices.Contains(others, d.Tx.Hash()) {
				under = &d
			}
		}
		if under != nil && slices.Contains(others, under.Tx.Hash()) {
			record.Kind, record.ID, record.Tx, record.At = under.Kind, under.ID, under.Tx, under.At
		}
	}
	record.Hashes = others
	_ = s.log.Save(*record)
}

// deliver offers the step's transaction to every source.
func (s *submitter) deliver(ctx context.Context, st step) (common.Hash, error) {
	got := s.send(ctx, st.tx)
	hashes, unknown := st.hashes, got.unknown
	switch {
	case got.accepted:
		return st.tx.Hash(), nil
	case st.fresh && unknown == nil:
		s.mu.Lock()
		s.drop(st.tx, st.before)
		s.mu.Unlock()
		hashes = hashes[:len(hashes)-1]
	}
	switch {
	case unknown != nil:
	case st.same: // this one is refused, an earlier one may still be mined
		unknown = fmt.Errorf("offered or replaced and refused: %v", got.refused)
	default:
		return common.Hash{}, fmt.Errorf("evm: not sent: %w", got.refused)
	}
	return unknownOutcome(st.nonce, hashes, unknown)
}

func atMost(v, limit *big.Int) *big.Int {
	if v.Cmp(limit) > 0 {
		return new(big.Int).Set(limit)
	}
	return v
}

func unknownOutcome(nonce uint64, hashes []common.Hash, cause error) (common.Hash, error) {
	var last common.Hash // a record of the store could hold none
	if len(hashes) > 0 {
		last = hashes[len(hashes)-1]
	}
	return last, &SendUnknownError{Hash: last, Hashes: slices.Clone(hashes), Nonce: nonce, cause: cause}
}

// sendResult is what the sources made of one transaction.
type sendResult struct {
	accepted         bool
	unknown, refused error
}

// send offers one signed transaction to every source: the same bytes are safe
// to send twice, and one source's yes proves nothing.
func (s *submitter) send(ctx context.Context, tx *types.Transaction) (r sendResult) {
	if err := ctx.Err(); err != nil {
		r.refused = err // nothing left
		return r
	}
	answers := each(ctx, s, func(ctx context.Context, src TxSource) (struct{}, error) {
		return struct{}{}, src.SendTransaction(ctx, tx)
	})
	for _, a := range answers {
		switch {
		case a.err == nil:
			r.accepted = true
		case errors.Is(a.err, ErrRejected):
			r.refused = a.err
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
	"intrinsic gas too low", "exceeds block gas limit",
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
		if strings.Contains(text, "nonce too low") {
			return fmt.Errorf("evm: %s send: %w", s.host, ErrNonceTooLow)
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
