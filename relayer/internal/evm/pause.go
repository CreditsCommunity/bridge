package evm

// The pause path: one independent lane per source. Nothing one source answers
// is merged with what another says, so a lying or silent source spoils its own
// lane only.

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

// PauseLane is what the lane of one source did with a pause.
type PauseLane struct {
	Source int // position in polygon.rpc, from 1
	Nonce  uint64
	Hash   common.Hash // the last transaction offered, or the mined one that is waited for; zero if none
	// Gas is the limit of that transaction, or the one it would have had. At
	// maxPauseGas the account needs MaxCost("pause"): with
	// ErrInsufficientFunds, the submitter needs funds.
	Gas uint64
	// ShortOfFunds: the source refused the full limit for what it can cost (lack of funds or its fee cap), whatever
	// became of the lane after.
	ShortOfFunds bool
	Err          error // nil: the source accepted it, or has it mined
}

// PauseStateStore is a SentLog that keeps the submitter's last agreed answer on pauses, so that it lasts a restart.
type PauseStateStore interface {
	LoadPauseState() (block, whitelistAt uint64, ok bool, err error)
	SavePauseState(block, whitelistAt uint64) error
}

// PauseReading is a submitter that says how old its knowledge of the vault's pause state is.
type PauseReading interface {
	// PauseStateTime is the block time of the last agreed reading, 0 if there was none.
	PauseStateTime() uint64
}

// PauseStateTime implements PauseReading.
func (s *submitter) PauseStateTime() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vaultState.block
}

// Poker applies the vault's matured pending changes, so that a pause stays cheap.
type Poker interface {
	// PokeMatured sends pokePending if a pending cap, daily cap or whitelist has matured, and says whether it did.
	PokeMatured(ctx context.Context) (bool, error)
}

// PauseSubmitter is a Submitter that says what each source made of a pause.
type PauseSubmitter interface {
	// SubmitPause is Submit for the kind "pause", one PauseLane per source.
	// The lanes are nil when the update is refused before they start.
	SubmitPause(ctx context.Context, u SignedUpdate) ([]PauseLane, common.Hash, error)
	// RefreshPauseState reads through every source whether the vault holds a
	// pending change that a pause would have to apply; call it every cycle. It
	// reports whether a pause signed now takes the full limit, also on error,
	// when the last answer stays.
	RefreshPauseState(ctx context.Context) (full bool, err error)
}

// pauseState is the last answer of the vault on what a pause applies.
type pauseState struct {
	block       uint64 // time of the finalized block read, 0: never read
	whitelistAt uint64 // when the pending whitelist matures, 0: none is pending
}

const (
	// changeDelay is CHANGE_DELAY of the vault, in seconds: a change scheduled
	// after a block was read matures at least this long after that block.
	changeDelay = 7 * 24 * 3600
	// pauseHorizon is how far ahead a change must not mature for a pause to
	// take minPauseGas: more than the hour a signed pause can be applied for.
	pauseHorizon = 2 * time.Hour
	// minedWait is how long after its signature a mined pause that is not final keeps its lane from signing another,
	// minedLook how long a lane looks for one.
	minedWait = 5 * time.Minute
	minedLook = 5 * time.Second
)

// RefreshPauseState implements PauseSubmitter.
func (s *submitter) RefreshPauseState(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	next, err := s.readPauseState(ctx)
	if err == nil {
		s.mu.Lock()
		if next.block >= s.vaultState.block { // not an older block
			s.vaultState = next
		}
		kept, store := s.vaultState, s.log
		s.mu.Unlock()
		if p, ok := store.(PauseStateStore); ok {
			err = p.SavePauseState(kept.block, kept.whitelistAt)
		}
	}
	return s.pauseGas(0) == maxPauseGas, err
}

// readPauseState reads the pending whitelist at a finalized block. Pending caps
// are applied by a pause too, but fit in minPauseGas.
func (s *submitter) readPauseState(ctx context.Context) (none pauseState, err error) {
	h, err := s.multi.CommonFinalized(ctx)
	if err != nil {
		return none, err
	}
	const method = "pendingWhitelist"
	data, err := vaultABI.Pack(method)
	if err != nil {
		return none, fmt.Errorf("evm: vault %s: %w", method, err)
	}
	out, err := s.multi.Call(ctx, ethereum.CallMsg{To: &s.vault, Data: data}, h.Number)
	if err != nil {
		return none, fmt.Errorf("evm: vault %s: %w", method, err)
	}
	if values, err := unpack(vaultABI.Methods[method].Outputs, out); err == nil && len(values) == 2 {
		if at, ok := values[1].(uint64); ok {
			return pauseState{block: h.Time, whitelistAt: at}, nil
		}
	}
	return none, fmt.Errorf("%w: vault %s: result does not decode", ErrBadData, method)
}

// pauseGas is the limit of a pause with this deadline: minPauseGas only if it is
// known that no pending whitelist matures while it can be applied. Else the
// full limit, also when nothing was ever read, so that no small transaction is
// signed that would run out of gas and displace a good one.
func (s *submitter) pauseGas(deadline uint64) uint64 {
	until := max(uint64(s.now().Add(pauseHorizon).Unix()), deadline)
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.vaultState
	if v.block == 0 || until >= v.block+changeDelay || v.whitelistAt != 0 && v.whitelistAt <= until {
		return maxPauseGas
	}
	return minPauseGas
}

// laneTx is the last transaction a lane's source may hold.
type laneTx struct {
	id [32]byte
	tx *types.Transaction
	at time.Time // when it was signed
}

// PauseSendTime is all the time a lane of SubmitPause takes: the read of its nonce and price, its sends, a second
// read, and after each read the look for a mined pause.
func (s *submitter) PauseSendTime() time.Duration { return 3*s.timeout + 2*minedLook }

// SubmitPause implements PauseSubmitter. A pause waits for no other update: one
// that is not a pause and is not signed yet gives up (ErrPauseFirst).
//
// Each source has a lane, which uses only that source's mined nonce and gas
// price, sends only to it and is answered only by it:
//   - "underpriced" doubles the price, up to the cap;
//   - "nonce too low" reads the nonce again, once.
//
// The gas limit is the same for all, from the vault's state and from no
// source's estimate (see pauseGas): minPauseGas or maxPauseGas. Nothing is
// simulated: a pause that reverts is sent, and costs its gas if mined.
//
// Calling again offers the same bytes, until the source's price rises above
// what they pay, pauseReplaceAfter passes or the limit must be higher; then the
// price rises by a fifth at least, up to the cap (within a tenth of it nothing
// can replace them). A source that answers "underpriced" to bytes it had
// accepted holds something better: the price is not raised for that.
//
// A pause that the lane's source has mined and not final yet is not signed again
// at the next nonce, where the vault would refuse it: see minedPause.
//
// nil means that a source accepted, not that the pause is mined: call again
// until the vault shows it. The vault applies an update once. A transaction
// costs at most its limit times maxPauseGasPrice (8 POL at the full limit), one
// per nonce is mined, and a lane signs for at most two nonces in a call.
func (s *submitter) SubmitPause(ctx context.Context, u SignedUpdate) ([]PauseLane, common.Hash, error) {
	var none common.Hash
	if u.Kind != "pause" {
		return nil, none, fmt.Errorf("%w: not a pause", ErrBadUpdate)
	}
	data, _, err := s.calldata(u)
	if err != nil {
		return nil, none, err
	}
	// the same message signed by another is another update
	q := request{kind: u.Kind, id: crypto.Keccak256Hash(data), data: data}
	q.gas = s.pauseGas(u.Message.(eip712.Pause).Deadline) // calldata checked the type
	s.pausing.Add(1)
	defer s.pausing.Add(-1)
	s.pauses.Add(1)

	lanes := make([]PauseLane, len(s.sources))
	var all sync.WaitGroup
	for i := range s.sources {
		all.Add(1)
		go func() {
			defer all.Done()
			lanes[i] = PauseLane{Source: i + 1, Gas: q.gas}
			s.lane(ctx, q, i, &lanes[i])
		}()
	}
	all.Wait()

	var best *PauseLane // the accepted one with the lowest nonce
	var errs []error
	for i := range lanes {
		switch l := &lanes[i]; {
		case l.Err != nil:
			errs = append(errs, fmt.Errorf("source %d: %w", l.Source, l.Err))
		case best == nil || l.Nonce < best.Nonce:
			best = l
		}
	}
	if best != nil {
		return lanes, best.Hash, nil
	}
	hash, err := s.pending(q, errors.Join(errs...))
	return lanes, hash, err
}

// pending is the error of a pause no source accepted: a *SendUnknownError with
// every hash of its nonces if a source may hold it.
func (s *submitter) pending(q request, cause error) (common.Hash, error) {
	s.mu.Lock()
	sent, err := s.log.Load()
	s.mu.Unlock()
	var hashes []common.Hash
	var nonce uint64
	for _, t := range sent {
		if t.ID == q.id && len(t.Hashes) > 0 {
			hashes, nonce = append(hashes, t.Hashes...), t.Nonce
		}
	}
	if len(hashes) == 0 {
		return common.Hash{}, fmt.Errorf("evm: pause not sent: %w", errors.Join(cause, err))
	}
	return unknownOutcome(nonce, hashes, cause)
}

// minedPause is the transaction of the pause q that src has mined below nonce and not final yet, nil if there is none.
// Anything src does not answer, a transaction signed more than minedWait ago and one with less gas than the pause takes
// now are none: a doubt holds no pause back. A first pause asks src nothing.
func (s *submitter) minedPause(ctx context.Context, q request, src TxSource, nonce uint64) *types.Transaction {
	s.mu.Lock()
	sent, err := s.log.Load()
	s.mu.Unlock()
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, min(minedLook, s.timeout))
	defer cancel()
	for _, t := range sent {
		if t.ID != q.id || t.Nonce >= nonce || s.now().Sub(t.At) > minedWait {
			continue
		}
		hashes := slices.Clone(t.Hashes)
		slices.Reverse(hashes) // the newest pays the most
		for _, h := range hashes {
			tx, err := within(ctx, minedLook, func(ctx context.Context) (*types.Transaction, error) {
				tx, pending, err := src.TransactionByHash(ctx, h)
				if pending {
					return nil, err
				}
				return tx, err
			})
			// the hashes of a nonce may carry other updates too
			if err != nil || tx == nil || tx.Hash() != h || crypto.Keccak256Hash(tx.Data()) != q.id || tx.Gas() < q.gas {
				continue
			}
			final, err := within(ctx, minedLook, func(ctx context.Context) (uint64, error) {
				b, err := src.FinalizedHeader(ctx)
				if err == nil {
					err = checkHeader(b)
				}
				if err != nil {
					return 0, err
				}
				return src.NonceAt(ctx, s.key.Address(), b.Number)
			})
			if err != nil || final > t.Nonce {
				return nil
			}
			return tx
		}
	}
	return nil
}

// lane runs the lane of source i and fills out.
func (s *submitter) lane(ctx context.Context, q request, i int, out *PauseLane) {
	defer func() {
		if recover() != nil { // it may have been sent
			out.Err = fmt.Errorf("%w: lane panicked", ErrSendUnknown)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, s.PauseSendTime())
	defer cancel()
	src := s.sources[i]
	readNonce := func() (uint64, error) {
		return within(ctx, s.timeout, func(ctx context.Context) (uint64, error) {
			return src.NonceAt(ctx, s.key.Address(), nil)
		})
	}

	var nonce uint64
	var suggested *big.Int
	var nonceErr, priceErr error
	var reads sync.WaitGroup
	reads.Add(2)
	go func() {
		defer reads.Done()
		nonce, nonceErr = readNonce()
	}()
	go func() {
		defer reads.Done()
		suggested, priceErr = within(ctx, s.timeout, src.SuggestGasPrice)
	}()
	reads.Wait()
	if nonceErr != nil {
		out.Err = fmt.Errorf("%w: nonce: %w", ErrUnavailable, nonceErr)
		return
	}
	// waits reports a pause mined below nonce that is waited for
	waits := func() bool {
		tx := s.minedPause(ctx, q, src, nonce)
		if tx != nil {
			out.Nonce, out.Hash, out.Gas, out.Err = tx.Nonce(), tx.Hash(), tx.Gas(), nil
		}
		return tx != nil
	}
	if waits() {
		return
	}
	var want *big.Int // what the source asks, plus a fifth
	switch {
	case priceErr != nil || suggested == nil || suggested.Sign() < 0:
		priceErr = fmt.Errorf("%w: gas price: %w", ErrUnavailable, errors.Join(ErrBadData, priceErr))
	case suggested.Cmp(maxPauseGasPrice) > 0:
		priceErr = fmt.Errorf("%w: gas price %v wei, at most %v for pause", ErrTooExpensive, suggested, maxPauseGasPrice)
	default:
		want = atMost(aFifthMore(suggested), maxPauseGasPrice)
		if want.Cmp(minGasPrice) < 0 {
			want = minGasPrice
		}
	}

	// reoffer is what the source accepted before and is offered again unchanged
	var reoffer *types.Transaction
	price := want
	s.mu.Lock()
	last, ok := s.lanes[i]
	s.mu.Unlock()
	if ok && last.tx.Nonce() == nonce {
		paid := last.tx.GasPrice()
		switch {
		case last.id == q.id && last.tx.Gas() >= q.gas && (want == nil || raisedPrice(paid).Cmp(maxPauseGasPrice) > 0 ||
			want.Cmp(paid) <= 0 && s.now().Sub(last.at) < pauseReplaceAfter):
			reoffer = last.tx
		case want != nil: // stuck, too small, or another pause
			if bumped := atMost(aFifthMore(paid), maxPauseGasPrice); bumped.Cmp(price) > 0 {
				price = bumped
			}
		}
	}
	if reoffer == nil && price == nil {
		out.Err = priceErr
		return
	}

	// held: the source may have an earlier transaction of this pause
	reread, held := false, reoffer != nil
	defer func() {
		if held && out.Err != nil {
			out.Err = fmt.Errorf("%w: %w", ErrSendUnknown, out.Err)
		}
	}()
	for {
		tx, fresh := reoffer, reoffer == nil
		var before *SentTx
		if fresh {
			var err error
			if tx, before, err = s.signPause(q, nonce, price); err != nil {
				out.Err = err
				return
			}
		}
		price, reoffer = tx.GasPrice(), nil
		err := ctx.Err()
		sent := err == nil
		if sent {
			out.Nonce, out.Hash, out.Gas = nonce, tx.Hash(), tx.Gas()
			_, err = within(ctx, s.timeout, func(ctx context.Context) (struct{}, error) {
				return struct{}{}, src.SendTransaction(ctx, tx)
			})
		}
		out.Err = err
		// any error that is not a refusal leaves the outcome unknown
		may := sent && !errors.Is(err, ErrRejected)
		s.mu.Lock()
		if may {
			// it was recorded before it went: a failure here loses nothing
			_ = s.took(q, i, tx)
		}
		if fresh {
			s.landed(tx, before)
		}
		s.mu.Unlock()
		if err == nil {
			return
		}
		held = held || may
		if tx.Gas() == maxPauseGas && refusedCost(err) {
			out.ShortOfFunds = true
		}
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, ErrNonceTooLow) && !reread:
			reread = true
			n, e := readNonce()
			if e != nil || n == nonce {
				return
			}
			if nonce = n; waits() {
				return
			}
		// no need to outbid what may be our own
		case errors.Is(err, ErrUnderpriced) && fresh && price.Cmp(maxPauseGasPrice) < 0:
			price = atMost(new(big.Int).Lsh(price, 1), maxPauseGasPrice)
		default:
			return
		}
	}
}

// refusedCost reports a source that refused a transaction for what it can cost: the account's funds or the fee cap
// of the RPC.
func refusedCost(err error) bool {
	return errors.Is(err, ErrInsufficientFunds) ||
		errors.Is(err, ErrRejected) && strings.Contains(err.Error(), "exceeds the configured cap")
}

// signPause signs a pause and records it; before is what was at the nonce. The
// transaction is in flight until landed.
func (s *submitter) signPause(q request, nonce uint64, price *big.Int) (*types.Transaction, *SentTx, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.signTx(q, nonce, price, q.gas)
	if err != nil {
		return nil, nil, err
	}
	before, err := s.record(q, tx)
	if err != nil {
		return nil, nil, err
	}
	s.flying[tx.Hash()]++
	return tx, before, nil
}

// landed ends a flight: a transaction no source took and no lane is sending
// leaves the record. The caller holds mu.
func (s *submitter) landed(tx *types.Transaction, before *SentTx) {
	h := tx.Hash()
	if s.flying[h]--; s.flying[h] <= 0 {
		delete(s.flying, h)
		s.drop(tx, before)
	}
}

// took notes that source i may hold tx: it stays recorded whatever any other
// lane is told about the same bytes. The caller holds mu.
func (s *submitter) took(q request, i int, tx *types.Transaction) error {
	s.taken[tx.Hash()] = true
	if last, ok := s.lanes[i]; !ok || last.tx.Hash() != tx.Hash() {
		s.lanes[i] = laneTx{id: q.id, tx: tx, at: s.now()}
	}
	_, err := s.record(q, tx)
	return err
}
