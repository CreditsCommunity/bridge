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
// maxGasLimit * maxGasPrice = 8 POL, and maxPauseGas * maxPauseGasPrice = 7 POL
// for a pause, which must get through while the price is high.
const (
	// maxGasLimit is above the largest call, updateSigners replacing 64
	// signers with 64 new ones: about 12.5M of execution, measured with forge.
	maxGasLimit uint64 = 16_000_000
	// The gas limit of a pause is the highest estimate with headroom, between
	// minPauseGas and maxPauseGas. The floor is above any pause that applies
	// nothing else (270,000, measured with forge); the cap above one that also
	// applies a pending 64-entry whitelist and the pending caps (2.8M). A node
	// asks for limit x price on the account.
	minPauseGas uint64 = 400_000
	maxPauseGas uint64 = 3_500_000
	// replaceAfter is how long a transaction waits, not mined, before the same
	// update is signed again at the highest price the sources give; a pause
	// waits pauseReplaceAfter.
	replaceAfter      = 3 * time.Minute
	pauseReplaceAfter = 30 * time.Second
	// submitTimeout bounds what one source takes to answer the submitter.
	submitTimeout = 10 * time.Second
	// The sources are asked for their nonces so many times, nonceRetryDelay
	// apart, before a disagreement stops the update.
	nonceTries      = 3
	nonceRetryDelay = 2 * time.Second
	// maxCandidates is how many nonces a pause is signed at, unless the sources
	// give more.
	maxCandidates = 4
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
	// (*submitter).Submit.
	Submit(ctx context.Context, u SignedUpdate) (common.Hash, error)
	Address() common.Address
	// Balance is the POL of the submitter at the finalized block.
	Balance(ctx context.Context) (*big.Int, error)
}

type submitter struct {
	// mu guards the log, and with it the choice of a nonce. It is never held
	// across a call to a source or a sleep.
	mu sync.Mutex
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
	return &submitter{turn: make(chan struct{}, 1), timeout: submitTimeout, retryDelay: nonceRetryDelay, log: log, now: time.Now, sources: sources, multi: m, reader: &vaultReader{m: m, vault: vault},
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

// estimate simulates the call and gives its gas limit. A pause is stopped only
// if every source says it reverts; no answer takes its limit under the floor,
// and with no estimate at all it is the cap. Any other kind is stopped by one
// revert, and takes the highest estimate within the cap.
func (s *submitter) estimate(ctx context.Context, msg ethereum.CallMsg, kind string) (uint64, error) {
	answers := each(ctx, s, func(ctx context.Context, _ int, src TxSource) (uint64, error) {
		return src.EstimateGas(ctx, msg)
	})
	gasCap, _ := caps(kind)
	var gas, over uint64
	var reverted error
	reverts := 0
	for _, a := range answers {
		switch {
		case errors.Is(a.err, ErrReverted):
			reverted, reverts = a.err, reverts+1
		case a.err != nil:
		case a.v > gasCap:
			over = a.v
		default:
			gas = max(gas, a.v)
		}
	}
	limit := min(gas+gas/5+gasHeadroom, gasCap)
	switch {
	case kind == "pause" && reverts < len(answers):
		if gas == 0 {
			return maxPauseGas, nil
		}
		return max(limit, minPauseGas), nil
	case reverted != nil:
		return 0, reverted
	case gas > 0:
		return limit, nil
	case over > 0:
		return 0, fmt.Errorf("%w: %s needs %d gas, at most %d", ErrTooExpensive, kind, over, gasCap)
	}
	return 0, failures("simulation", answers)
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

// finalizedNonce is the nonce at the lowest finalized block of the sources, if
// every one of them answers and they agree on it.
func (s *submitter) finalizedNonce(ctx context.Context) (nonce uint64, ok bool) {
	heads := each(ctx, s, func(ctx context.Context, _ int, src TxSource) (*types.Header, error) {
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
	return agreed(each(ctx, s, func(ctx context.Context, _ int, src TxSource) (uint64, error) {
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
	return each(ctx, s, func(ctx context.Context, _ int, src TxSource) (uint64, error) {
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
		waiting := each(ctx, s, func(ctx context.Context, _ int, src TxSource) (uint64, error) {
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
	gas      uint64 // the gas limit
	priceCap *big.Int
	low      *big.Int // the lowest and highest price the sources give
	high     *big.Int
}

// Submit simulates the call, signs it and offers it to every source. It was
// sent if any source took it.
//
// A pause must get through with any one source wrong: it is signed at every
// candidate nonce (see candidates), where it replaces whatever is recorded, and
// each is offered on its own. The vault applies it once; the others are
// refused, wait, or revert. It waits for no other update: one that is not a
// pause and is not signed yet gives up (ErrPauseFirst).
//
// Any other kind is signed only while every source gives the same mined and
// pending nonce: at that of its own pending transaction, else at the pending
// one, or behind recorded pauses there.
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
	_, q.priceCap = caps(u.Kind)
	if u.Kind == "pause" {
		s.pausing.Add(1)
		defer s.pausing.Add(-1)
		s.pauses.Add(1)
		return s.submitPause(ctx, q)
	}
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return none, fmt.Errorf("evm: %s not sent: %w", u.Kind, ctx.Err())
	}
	return s.submitOther(ctx, q, s.pauses.Load())
}

// callMsg is the call that is simulated.
func (s *submitter) callMsg(q request) ethereum.CallMsg {
	return ethereum.CallMsg{From: s.key.Address(), To: &s.vault, Data: q.data}
}

// candidates are the nonces a pause is signed at, ascending: every mined nonce
// a source gives, so that the true one is among them, and up to maxCandidates
// the finalized one and those of recorded pauses, lowest first.
func (s *submitter) candidates(mined []result[uint64], more []uint64, sent records) ([]uint64, error) {
	var out []uint64
	for _, a := range mined {
		if a.err == nil {
			out = append(out, a.v)
		}
	}
	// only a full agreement, on the pending nonce too, ends the alarm
	if _, ok := agreed(mined); !ok {
		s.setAlarm(disagreement("mined", mined))
	}
	for _, t := range sent {
		if t.Kind == "pause" {
			more = append(more, t.Nonce)
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	slices.Sort(more)
	for _, n := range more {
		if len(out) < maxCandidates && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return nil, failures("nonce", mined)
	}
	slices.Sort(out)
	return out, nil
}

// submitPause asks the sources everything at once, records a transaction at
// every candidate and then delivers each on its own.
func (s *submitter) submitPause(ctx context.Context, q request) (common.Hash, error) {
	var none common.Hash
	var gas uint64
	var low, high *big.Int
	var gasErr, priceErr error
	var finalized uint64
	var known bool
	var mined []result[uint64]
	var reads sync.WaitGroup
	for _, read := range []func(){
		func() { gas, gasErr = s.estimate(ctx, s.callMsg(q), q.kind) },
		func() { low, high, priceErr = s.prices(ctx) },
		func() { finalized, known = s.finalizedNonce(ctx) },
		func() { mined = s.minedNonces(ctx) },
	} {
		reads.Add(1)
		go func() {
			defer reads.Done()
			read()
		}()
	}
	reads.Wait()
	q.gas, q.low, q.high = gas, low, high
	if gasErr != nil {
		return none, fmt.Errorf("evm: pause not sent: %w", gasErr)
	}

	s.mu.Lock()
	var steps []step
	var stuck []*types.Transaction
	var failed error
	sent, err := s.sentRecords(finalized, known)
	var at []uint64
	if err == nil {
		var more []uint64
		if known {
			more = append(more, finalized)
		}
		at, err = s.candidates(mined, more, sent)
	}
	// Every nonce a source reports as mined may be the true one and gets the
	// whole limit, since any of them may be the lie; the extras get the floor.
	reported := map[uint64]bool{}
	for _, a := range mined {
		if a.err == nil {
			reported[a.v] = true
		}
	}
	whole := map[uint64]bool{} // by the nonce to sign at
	for _, candidate := range at {
		nonce := candidate
		// a pause at the cap cannot be replaced: it is offered again and this
		// one goes behind it
		for t := sent.at(nonce); t != nil && t.Kind == "pause" && t.ID != q.id && !q.replaces(t.Tx.GasPrice()); t = sent.at(nonce) {
			stuck = append(stuck, t.Tx)
			nonce++
		}
		whole[nonce] = whole[nonce] || reported[candidate] || reported[nonce]
	}
	var nonces []uint64
	for nonce := range whole {
		nonces = append(nonces, nonce)
	}
	slices.Sort(nonces)
	for _, nonce := range nonces {
		c := q
		if !whole[nonce] {
			c.gas = minPauseGas
		}
		st, e := s.prepare(c, nonce, sent.at(nonce), sent.at(nonce), priceErr)
		if e == nil {
			steps = append(steps, st)
		} else if failed == nil {
			failed = e
		}
	}
	s.mu.Unlock()
	if err != nil {
		return none, fmt.Errorf("evm: pause not sent: %w", err)
	}

	hashes := make([]common.Hash, len(steps))
	errs := make([]error, len(steps))
	var deliveries sync.WaitGroup
	for _, tx := range stuck {
		deliveries.Add(1)
		go func() {
			defer deliveries.Done()
			defer func() { _ = recover() }() // an extra offer: nothing to report
			s.send(ctx, tx)
		}()
	}
	for i, st := range steps {
		deliveries.Add(1)
		go func() {
			defer deliveries.Done()
			defer func() {
				if recover() != nil { // it may have been sent
					hashes[i], errs[i] = unknownOutcome(st.nonce, st.hashes, errors.New("delivery panicked"))
				}
			}()
			hashes[i], errs[i] = s.deliver(ctx, st)
		}()
	}
	deliveries.Wait()
	var last common.Hash
	var all []common.Hash
	var unknown *SendUnknownError
	for i, err := range errs {
		var u *SendUnknownError
		switch {
		case err == nil:
			return hashes[i], nil // the lowest nonce that was taken
		case errors.As(err, &u):
			if unknown == nil {
				unknown = u
			}
			all, last = append(all, u.Hashes...), u.Hash
		case failed == nil:
			failed = err
		}
	}
	if unknown != nil {
		return last, &SendUnknownError{Hash: last, Hashes: all, Nonce: unknown.Nonce, cause: unknown.cause}
	}
	return none, failed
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

// replaces reports whether a price within the cap can replace old.
func (q request) replaces(old *big.Int) bool { return raisedPrice(old).Cmp(q.priceCap) <= 0 }

// raisedPrice is a tenth more, rounded up: what a pool asks to replace.
func raisedPrice(old *big.Int) *big.Int {
	v := new(big.Int).Mul(old, big.NewInt(11))
	return v.Div(v.Add(v, big.NewInt(9)), big.NewInt(10))
}

// step is one transaction to deliver: signed and recorded now, or a recorded
// one to offer again.
type step struct {
	q      request
	nonce  uint64
	tx     *types.Transaction
	before *SentTx // the record a new tx went over
	fresh  bool    // signed now
	same   bool    // an earlier transaction of this update may be mined
	hashes []common.Hash
}

// prepare decides what goes to nonce. prior is what it replaces, at a higher
// price; old is what is recorded there, whose hashes may still be mined. The
// caller holds mu.
func (s *submitter) prepare(q request, nonce uint64, prior, old *SentTx, priceErr error) (step, error) {
	same := prior != nil && prior.ID == q.id
	wait := replaceAfter
	if q.kind == "pause" {
		wait = pauseReplaceAfter
	}
	early := same && s.now().Sub(prior.At) < wait
	offer := func() (step, error) {
		return step{q: q, nonce: nonce, tx: prior.Tx, same: true, hashes: prior.Hashes}, nil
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
			return step{}, fmt.Errorf("evm: %s not sent: %w", q.kind, priceErr)
		}
		return step{}, fmt.Errorf("%w: gas price %v wei, at most %v for %s", ErrTooExpensive, q.low, q.priceCap, q.kind)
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
		return offer()
	}
	if prior != nil {
		if !q.replaces(prior.Tx.GasPrice()) {
			if same {
				return offer()
			}
			return step{}, fmt.Errorf("%w: replacing the transaction at nonce %d needs %v wei, at most %v for %s",
				ErrTooExpensive, nonce, raisedPrice(prior.Tx.GasPrice()), q.priceCap, q.kind)
		}
		if least := raisedPrice(prior.Tx.GasPrice()); price.Cmp(least) < 0 {
			price = least
		}
	}
	st, err := s.sign(q, nonce, price, q.gas, old)
	st.same = same
	return st, err
}

// sign makes a transaction and records it over old. The caller holds mu.
func (s *submitter) sign(q request, nonce uint64, price *big.Int, gas uint64, old *SentTx) (step, error) {
	tx, err := types.SignNewTx(s.key.Private(), types.NewEIP155Signer(s.chainID), &types.LegacyTx{
		Nonce: nonce, GasPrice: price, Gas: gas, To: &s.vault, Data: q.data,
	})
	if err != nil {
		return step{}, errors.New("evm: cannot sign the transaction")
	}
	record := SentTx{Nonce: nonce, Kind: q.kind, ID: q.id, Tx: tx, At: s.now(), Hashes: []common.Hash{tx.Hash()}}
	if old != nil {
		record.Hashes = append(slices.Clone(old.Hashes), tx.Hash())
	}
	if err := s.log.Save(record); err != nil {
		return step{}, fmt.Errorf("evm: %s not sent: sent log: %w", q.kind, err)
	}
	return step{q: q, nonce: nonce, tx: tx, before: old, fresh: true, hashes: record.Hashes}, nil
}

// resign signs over what is recorded at the step's nonce now.
func (s *submitter) resign(st step, price *big.Int, gas uint64) (step, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sent, err := s.log.Load()
	if err != nil {
		return step{}, fmt.Errorf("evm: sent log: %w", err)
	}
	next, err := s.sign(st.q, st.nonce, price, gas, records(sent).at(st.nonce))
	next.same = st.same
	return next, err
}

// drop takes a transaction no source has out of the record. A failure leaves a
// record of a transaction nobody has: harmless.
func (s *submitter) drop(st step) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sent, err := s.log.Load()
	if err != nil {
		return
	}
	record := records(sent).at(st.nonce)
	if record == nil {
		return
	}
	mine := st.tx.Hash()
	others := slices.DeleteFunc(slices.Clone(record.Hashes), func(h common.Hash) bool { return h == mine })
	switch {
	case len(others) == 0:
		_ = s.log.Delete(st.nonce)
		return
	case record.Tx.Hash() != mine:
		record.Hashes = others
	case st.before != nil && slices.Contains(others, st.before.Tx.Hash()):
		record.Kind, record.ID, record.Tx, record.At = st.before.Kind, st.before.ID, st.before.Tx, st.before.At
		record.Hashes = others
	}
	// else the record keeps this transaction and its hash: there is no earlier
	// one to go back to
	_ = s.log.Save(*record)
}

// offer sends one step to every source.
func (s *submitter) offer(ctx context.Context, st step) sendResult {
	got := s.send(ctx, st.tx)
	if st.fresh && !got.accepted && got.unknown == nil {
		s.drop(st)
	}
	return got
}

// deliver offers the step's transaction. A pause goes on: with the floor as its
// limit while a source says the account cannot cover more, and at twice the
// price while one says the price is too low (where every source says the nonce
// is used, none does).
func (s *submitter) deliver(ctx context.Context, st step) (common.Hash, error) {
	q := st.q
	var taken common.Hash
	var unknown error
	for {
		got := s.offer(ctx, st)
		if got.accepted {
			taken = st.tx.Hash()
		} else if unknown == nil {
			unknown = got.unknown
		}
		hashes := st.hashes
		if !got.accepted && got.unknown == nil && st.fresh && len(hashes) > 0 {
			hashes = hashes[:len(hashes)-1]
		}
		if q.kind == "pause" && got.unfunded && st.tx.Gas() > minPauseGas && ctx.Err() == nil {
			low, err := s.resign(st, st.tx.GasPrice(), minPauseGas)
			if err != nil {
				return common.Hash{}, err
			}
			floor := s.offer(ctx, low)
			if floor.accepted || floor.unknown != nil {
				hashes = low.hashes
			}
			if floor.accepted && taken == (common.Hash{}) {
				taken = low.tx.Hash()
			}
			if unknown == nil {
				unknown = floor.unknown
			}
			// where the whole limit was taken, the floor's refusal says nothing
			if !got.accepted {
				got, st = floor, low
			}
		}
		price := st.tx.GasPrice()
		if q.kind == "pause" && got.underpriced && price.Cmp(q.priceCap) < 0 &&
			(st.fresh || q.replaces(price)) && ctx.Err() == nil {
			next, err := s.resign(st, atMost(new(big.Int).Lsh(price, 1), q.priceCap), q.gas)
			if err != nil {
				return common.Hash{}, err
			}
			st = next
			continue
		}
		switch {
		case taken != (common.Hash{}):
			return taken, nil
		case unknown != nil:
		case st.same: // this one is refused, an earlier one may still be mined
			unknown = fmt.Errorf("offered or replaced and refused: %v", got.refused)
		default:
			return common.Hash{}, fmt.Errorf("evm: not sent: %w", got.refused)
		}
		return unknownOutcome(st.nonce, hashes, unknown)
	}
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
