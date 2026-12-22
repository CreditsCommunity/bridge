package evm

// The pause path: one independent lane per source. Nothing one source answers
// is merged with what another says, so a lying or silent source spoils its own
// lane only.

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

// PauseLane is what the lane of one source did with a pause.
type PauseLane struct {
	Source int // position in polygon.rpc, from 1
	Nonce  uint64
	Hash   common.Hash // the last transaction offered, zero if none
	Err    error       // nil: the source accepted it
}

// PauseSubmitter is a Submitter that says what each source made of a pause.
type PauseSubmitter interface {
	// SubmitPause is Submit for the kind "pause", one PauseLane per source.
	// The lanes are nil when the update is refused before they start.
	SubmitPause(ctx context.Context, u SignedUpdate) ([]PauseLane, common.Hash, error)
}

// laneTx is the last transaction a lane's source may hold.
type laneTx struct {
	id [32]byte
	tx *types.Transaction
	at time.Time // when it was signed
}

// SubmitPause implements PauseSubmitter. A pause waits for no other update: one
// that is not a pause and is not signed yet gives up (ErrPauseFirst).
//
// Each source has a lane, which uses only that source's mined nonce, gas
// estimate and gas price, and is answered only by that source:
//   - "underpriced" doubles the price, up to the cap;
//   - "nonce too low" reads the nonce again, once;
//   - any other error is followed by one offer with a limit of minPauseGas.
//
// The bytes a source accepted are then offered to the others too, once their
// own lane is done. No lane waits for another to sign or send its own, and each
// has its own time limit.
//
// Calling again offers the same bytes, until the source's price rises above
// what they pay or pauseReplaceAfter passes; then the price rises by a fifth at
// least, up to the cap (within a tenth of it nothing can replace them). A source that answers "underpriced" to bytes it had
// accepted holds something better: the price is not raised for that.
//
// nil means that a source accepted, not that the pause is mined: call again
// until the vault shows it. The vault applies an update once. A transaction
// costs at most its limit times maxPauseGasPrice (7 POL), one per nonce is
// mined, and a lane signs for at most two nonces in a call.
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
	s.pausing.Add(1)
	defer s.pausing.Add(-1)
	s.pauses.Add(1)

	lanes := make([]PauseLane, len(s.sources))
	done := make([]chan struct{}, len(s.sources))
	for i := range done {
		done[i] = make(chan struct{})
	}
	var all sync.WaitGroup
	for i := range s.sources {
		all.Add(1)
		go func() {
			defer all.Done()
			lanes[i] = PauseLane{Source: i + 1}
			if tx := s.lane(ctx, q, i, &lanes[i], done[i]); tx != nil {
				s.relay(ctx, tx, i, done)
			}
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

// lane runs the lane of source i, fills out and closes done. It returns the
// transaction its source accepted.
func (s *submitter) lane(ctx context.Context, q request, i int, out *PauseLane, done chan struct{}) (accepted *types.Transaction) {
	defer close(done)
	defer func() {
		if recover() != nil { // it may have been sent
			out.Err = fmt.Errorf("%w: lane panicked", ErrSendUnknown)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 3*s.timeout)
	defer cancel()
	src := s.sources[i]
	readNonce := func() (uint64, error) {
		return within(ctx, s.timeout, func(ctx context.Context) (uint64, error) {
			return src.NonceAt(ctx, s.key.Address(), nil)
		})
	}

	var nonce, estimate uint64
	var suggested *big.Int
	var nonceErr, gasErr, priceErr error
	var reads sync.WaitGroup
	for _, read := range []func(){
		func() { nonce, nonceErr = readNonce() },
		func() {
			estimate, gasErr = within(ctx, s.timeout, func(ctx context.Context) (uint64, error) {
				return src.EstimateGas(ctx, s.callMsg(q))
			})
		},
		func() { suggested, priceErr = within(ctx, s.timeout, src.SuggestGasPrice) },
	} {
		reads.Add(1)
		go func() {
			defer reads.Done()
			read()
		}()
	}
	reads.Wait()
	switch {
	case nonceErr != nil:
		out.Err = fmt.Errorf("%w: nonce: %w", ErrUnavailable, nonceErr)
	case errors.Is(gasErr, ErrReverted):
		out.Err = gasErr
	}
	if out.Err != nil {
		return nil
	}
	gas := maxPauseGas // no usable estimate
	if gasErr == nil && estimate <= maxPauseGas {
		gas = min(max(estimate+estimate/5+gasHeadroom, minPauseGas), maxPauseGas)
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
		case last.id == q.id && (want == nil || raisedPrice(paid).Cmp(maxPauseGasPrice) > 0 ||
			want.Cmp(paid) <= 0 && s.now().Sub(last.at) < pauseReplaceAfter):
			reoffer = last.tx
		case want != nil: // stuck, or another pause
			if bumped := atMost(aFifthMore(paid), maxPauseGasPrice); bumped.Cmp(price) > 0 {
				price = bumped
			}
		}
	}
	if reoffer == nil && price == nil {
		out.Err = priceErr
		return nil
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
			if tx, before, err = s.signPause(q, nonce, price, gas); err != nil {
				out.Err = err
				return nil
			}
		}
		price, reoffer = tx.GasPrice(), nil
		err := ctx.Err()
		if err == nil {
			out.Nonce, out.Hash = nonce, tx.Hash()
			_, err = within(ctx, s.timeout, func(ctx context.Context) (struct{}, error) {
				return struct{}{}, src.SendTransaction(ctx, tx)
			})
			// any other error leaves the outcome unknown: it may be held
			if !errors.Is(err, ErrRejected) {
				// it was recorded before it went: a failure here loses nothing
				_ = s.took(q, i, tx)
				if err == nil {
					out.Err = nil
					return tx
				}
				held = true
			}
		} else if fresh {
			s.mu.Lock()
			s.drop(tx, before) // nothing left
			s.mu.Unlock()
			out.Err = err
			return nil
		}
		out.Err = err
		if errors.Is(err, ErrRejected) && fresh {
			s.mu.Lock()
			s.drop(tx, before)
			s.mu.Unlock()
		}
		if ctx.Err() != nil {
			return nil
		}
		switch {
		case errors.Is(err, ErrNonceTooLow):
			if reread {
				return nil
			}
			reread = true
			n, e := readNonce()
			if e != nil || n == nonce {
				return nil
			}
			nonce = n
		case errors.Is(err, ErrUnderpriced):
			// no need to outbid what may be our own
			if held || price.Cmp(maxPauseGasPrice) >= 0 {
				return nil
			}
			price = atMost(new(big.Int).Lsh(price, 1), maxPauseGasPrice)
		default:
			if tx.Gas() <= minPauseGas {
				return nil
			}
			gas = minPauseGas
		}
	}
}

// signPause signs a pause and records it; before is what was at the nonce.
func (s *submitter) signPause(q request, nonce uint64, price *big.Int, gas uint64) (*types.Transaction, *SentTx, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.signTx(q, nonce, price, gas)
	if err != nil {
		return nil, nil, err
	}
	before, err := s.record(q, tx)
	return tx, before, err
}

// took notes that source i may hold tx: it stays recorded whatever any other
// lane is told about the same bytes.
func (s *submitter) took(q request, i int, tx *types.Transaction) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.taken[tx.Hash()] = true
	if last, ok := s.lanes[i]; !ok || last.tx.Hash() != tx.Hash() {
		s.lanes[i] = laneTx{id: q.id, tx: tx, at: s.now()}
	}
	_, err := s.record(q, tx)
	return err
}

// relay offers what source i accepted to every other one, after that one's own
// lane, so that it never stands in its way. Best effort: what a source that
// accepts and drops hides, the others still get.
func (s *submitter) relay(ctx context.Context, tx *types.Transaction, i int, done []chan struct{}) {
	var all sync.WaitGroup
	for j, src := range s.sources {
		if j == i {
			continue
		}
		all.Add(1)
		go func() {
			defer all.Done()
			select {
			case <-done[j]:
			case <-ctx.Done():
				return
			}
			_, _ = within(ctx, s.timeout, func(ctx context.Context) (struct{}, error) {
				return struct{}{}, src.SendTransaction(ctx, tx)
			})
		}()
	}
	all.Wait()
}
