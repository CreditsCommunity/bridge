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
	// replaceAfter is how long a transaction of another kind than pause waits
	// before the same update is signed again with a higher price.
	replaceAfter = 3 * time.Minute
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
	// NonceAt is the number of transactions of a that are mined, at the latest
	// block: of the submitter's own account only.
	NonceAt(ctx context.Context, a common.Address) (uint64, error)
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
	return &submitter{log: log, now: time.Now, sources: sources, multi: m, reader: &vaultReader{m: m, vault: vault},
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

// first asks the sources one after the other and takes the first answer. A
// revert is an answer.
func first[T any](ctx context.Context, s *submitter, what string, f func(context.Context, TxSource) (T, error)) (v T, err error) {
	for i, src := range s.sources {
		c, cancel := context.WithTimeout(ctx, callTimeout)
		v, err = f(c, src)
		cancel()
		if err == nil || errors.Is(err, ErrReverted) {
			return v, err
		}
		err = fmt.Errorf("%w: %s, source %d: %w", ErrUnavailable, what, i+1, err)
	}
	return v, err
}

// highest is the highest nonce the sources give. A source that lags would have
// the new transaction take the nonce of an earlier one.
func (s *submitter) highest(ctx context.Context, what string,
	f func(TxSource, context.Context, common.Address) (uint64, error)) (nonce uint64, err error) {
	answered := false
	for i, src := range s.sources {
		c, cancel := context.WithTimeout(ctx, callTimeout)
		n, e := f(src, c, s.key.Address())
		cancel()
		if e != nil {
			err = fmt.Errorf("%w: %s, source %d: %w", ErrUnavailable, what, i+1, e)
			continue
		}
		answered, nonce = true, max(nonce, n)
	}
	if answered {
		return nonce, nil
	}
	return 0, err
}

// slot is where the next transaction goes. prior is the record of that nonce,
// which the transaction would replace; behind are records of lower nonces that
// no source counts.
type slot struct {
	nonce  uint64
	prior  *SentTx
	behind []SentTx
}

// slot picks the nonce (see Submit) and forgets the mined ones.
func (s *submitter) slot(ctx context.Context, kind string, id [32]byte) (slot, error) {
	latest, err := s.highest(ctx, "mined nonce", TxSource.NonceAt)
	if err != nil {
		return slot{}, err
	}
	pending, err := s.highest(ctx, "nonce", TxSource.PendingNonceAt)
	if err != nil {
		return slot{}, err
	}
	pending = max(pending, latest)
	all, err := s.log.Load()
	if err != nil {
		return slot{}, fmt.Errorf("evm: sent log: %w", err)
	}
	var live []SentTx
	for _, t := range all {
		if t.Nonce >= latest {
			live = append(live, t)
		} else if err := s.log.Delete(t.Nonce); err != nil {
			return slot{}, fmt.Errorf("evm: sent log: %w", err)
		}
	}
	at := func(n uint64) *SentTx {
		for i := range live {
			if live[i].Nonce == n {
				return &live[i]
			}
		}
		return nil
	}
	// a pause goes first
	if kind == "pause" {
		return slot{nonce: latest, prior: at(latest)}, nil
	}
	for i := range live {
		if live[i].ID == id {
			return slot{nonce: live[i].Nonce, prior: &live[i]}, nil
		}
	}
	out := slot{nonce: pending}
	for _, t := range live {
		if t.Nonce >= pending {
			out.behind = append(out.behind, t)
			out.nonce = t.Nonce + 1
		}
	}
	return out, nil
}

// Submit simulates the call, then signs it at the pending nonce, or:
//
// A pause takes the first nonce not mined and replaces what waits there. The
// same pause again is offered unchanged unless the network now asks more, or
// replaceAfter has passed.
//
// Any other kind replaces only its own transaction for the same update, after
// replaceAfter (before, the same bytes are offered again); else it queues
// behind what is pending.
//
// A replacement raises the price by a tenth at least, within the cap of its
// kind. The vault's transactions are legacy ones: the one price is both the fee
// cap and the tip cap.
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
	gasCap, priceCap := maxGasLimit, maxGasPrice
	if u.Kind == "pause" {
		gasCap, priceCap = maxPauseGas, maxPauseGasPrice
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	notSent := func(err error) (common.Hash, error) { return none, fmt.Errorf("evm: %s not sent: %w", u.Kind, err) }

	msg := ethereum.CallMsg{From: s.key.Address(), To: &s.vault, Data: data}
	gas, err := first(ctx, s, "simulation", func(ctx context.Context, src TxSource) (uint64, error) {
		return src.EstimateGas(ctx, msg)
	})
	if err != nil {
		return notSent(err)
	}
	if gas > gasCap {
		return none, fmt.Errorf("%w: %s needs %d gas, at most %d", ErrTooExpensive, u.Kind, gas, gasCap)
	}
	at, err := s.slot(ctx, u.Kind, id)
	if err != nil {
		return notSent(err)
	}
	// a pause the sources do not count is offered again, or the rest would
	// wait behind a hole; whether it arrives does not concern this update
	for _, t := range at.behind {
		s.send(ctx, t.Tx)
	}
	prior := at.prior
	same := prior != nil && prior.ID == id
	early := same && s.now().Sub(prior.At) < replaceAfter
	if early && u.Kind != "pause" {
		hash, _, err := s.again(ctx, prior)
		return hash, err
	}
	suggested, err := first(ctx, s, "gas price", func(ctx context.Context, src TxSource) (*big.Int, error) {
		return src.SuggestGasPrice(ctx)
	})
	if err != nil {
		return notSent(err)
	}
	if suggested == nil || suggested.Sign() < 0 || suggested.Cmp(priceCap) > 0 {
		return none, fmt.Errorf("%w: gas price %v wei, at most %v for %s", ErrTooExpensive, suggested, priceCap, u.Kind)
	}
	// a fifth more, so that a rising base fee does not leave it pending
	price := new(big.Int).Div(new(big.Int).Mul(suggested, big.NewInt(6)), big.NewInt(5))
	price = atMost(price, priceCap)
	if price.Cmp(minGasPrice) < 0 {
		price.Set(minGasPrice)
	}
	if early && price.Cmp(prior.Tx.GasPrice()) <= 0 {
		hash, underpriced, err := s.again(ctx, prior)
		if !underpriced {
			return hash, err
		}
		price = atMost(new(big.Int).Lsh(prior.Tx.GasPrice(), 1), priceCap)
	}
	if prior != nil {
		// a tenth more, rounded up: what a pool asks to replace
		least := new(big.Int).Mul(prior.Tx.GasPrice(), big.NewInt(11))
		least.Div(least.Add(least, big.NewInt(9)), big.NewInt(10))
		if least.Cmp(priceCap) > 0 {
			return none, fmt.Errorf("%w: replacing the transaction at nonce %d needs %v wei, at most %v for %s",
				ErrTooExpensive, prior.Nonce, least, priceCap, u.Kind)
		}
		if price.Cmp(least) < 0 {
			price = least
		}
	}

	record := SentTx{Nonce: at.nonce, Kind: u.Kind, ID: id}
	if prior != nil {
		record.Hashes = slices.Clone(prior.Hashes)
	}
	var unknown error
	for {
		tx, err := types.SignNewTx(s.key.Private(), types.NewEIP155Signer(s.chainID), &types.LegacyTx{
			Nonce: at.nonce, GasPrice: price, Gas: min(gas+gas/5+gasHeadroom, gasCap), To: &s.vault, Data: data,
		})
		if err != nil {
			return none, errors.New("evm: cannot sign the transaction")
		}
		before := record
		record.Tx, record.At = tx, s.now()
		record.Hashes = append(slices.Clone(before.Hashes), tx.Hash())
		if err := s.log.Save(record); err != nil {
			return notSent(fmt.Errorf("sent log: %w", err))
		}
		got := s.send(ctx, tx)
		switch {
		case got.accepted:
			return tx.Hash(), nil
		case got.unknown != nil:
			if unknown == nil {
				unknown = got.unknown
			}
		default: // no source has it: the record goes back to what it was
			record = before
			if record.Tx == nil && prior != nil {
				record = *prior
			}
			// a failure leaves a record of a transaction nobody has: harmless
			if record.Tx == nil {
				_ = s.log.Delete(at.nonce)
			} else {
				_ = s.log.Save(record)
			}
		}
		// a pause climbs to the price the sources ask; after a restart this
		// is how it finds what it must replace
		if u.Kind == "pause" && got.underpriced && price.Cmp(priceCap) < 0 && ctx.Err() == nil {
			price = atMost(new(big.Int).Lsh(price, 1), priceCap)
			continue
		}
		switch {
		case unknown != nil:
		case same: // this one is refused, an earlier one may still be mined
			unknown = fmt.Errorf("replacement refused: %v", got.refused)
		default:
			return none, fmt.Errorf("evm: not sent: %w", got.refused)
		}
		return unknownOutcome(at.nonce, record.Hashes, unknown)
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
		return t.Tx.Hash(), false, nil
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
	accepted, underpriced bool
	unknown, refused      error
}

// send offers one signed transaction to the sources in turn, until one takes
// it: the same bytes are safe to send twice.
func (s *submitter) send(ctx context.Context, tx *types.Transaction) (r sendResult) {
	for i, src := range s.sources {
		if err := ctx.Err(); err != nil {
			if i == 0 {
				r.refused = err
			}
			break
		}
		c, cancel := context.WithTimeout(ctx, callTimeout)
		err := src.SendTransaction(c, tx)
		cancel()
		switch {
		case err == nil:
			r.accepted = true
			return r
		case errors.Is(err, ErrRejected):
			r.refused = err
			r.underpriced = r.underpriced || errors.Is(err, ErrUnderpriced)
		case r.unknown == nil:
			r.unknown = err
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
	"nonce too low", "insufficient funds", "intrinsic gas too low", "exceeds block gas limit",
	"invalid sender", "less than block base fee", "exceeds the configured cap",
}

func (s *rpcSource) PendingNonceAt(ctx context.Context, a common.Address) (uint64, error) {
	n, err := s.eth.PendingNonceAt(ctx, a)
	return n, s.clean("nonce", err)
}

func (s *rpcSource) NonceAt(ctx context.Context, a common.Address) (uint64, error) {
	n, err := s.eth.NonceAt(ctx, a, nil)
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
