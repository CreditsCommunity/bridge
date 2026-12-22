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
	Hash   common.Hash // the last transaction offered, zero if none
	// Gas is the limit of that transaction, or the one it would have had. At
	// maxPauseGas the account needs MaxCost("pause"): with
	// ErrInsufficientFunds, the submitter needs funds.
	Gas uint64
	// ShortOfFunds: the source refused the full limit for lack of funds, whatever became of the lane after.
	ShortOfFunds bool
	Err          error // nil: the source accepted it
}

// PauseStateStore is a SentLog that keeps the submitter's last agreed answer on pauses, so that it lasts a restart.
type PauseStateStore interface {
	LoadPauseState() (block, whitelistAt uint64, ok bool, err error)
	SavePauseState(block, whitelistAt uint64) error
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

// smallToo reports that the full limit of this deadline is only for want of knowledge: nothing was read, or what was
// read is too old. A whitelist known to mature is no such case.
func (s *submitter) smallToo(deadline uint64) bool {
	until := max(uint64(s.now().Add(pauseHorizon).Unix()), deadline)
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.vaultState
	return (v.block == 0 || until >= v.block+changeDelay) && (v.whitelistAt == 0 || v.whitelistAt > until)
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
// A pause whose vault state is unknown is also offered at minPauseGas to the
// sources that refuse the full limit for its cost: at once while no source ever
// accepted the full one, else pauseReplaceAfter after the first acceptance, for
// a vault still not shown paused, and at no higher price than the full one
// (see smallNow).
//
// Calling again offers the same bytes, until the source's price rises above
// what they pay, pauseReplaceAfter passes or the limit must be higher; then the
// price rises by a fifth at least, up to the cap (within a tenth of it nothing
// can replace them). A source that answers "underpriced" to bytes it had
// accepted holds something better: the price is not raised for that.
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
	deadline := u.Message.(eip712.Pause).Deadline // calldata checked the type
	q.gas = s.pauseGas(deadline)
	q.small = q.gas == maxPauseGas && s.smallToo(deadline)
	s.pausing.Add(1)
	defer s.pausing.Add(-1)
	s.pauses.Add(1)

	lanes := make([]PauseLane, len(s.sources))
	offer := func(q request, which []int) {
		var all sync.WaitGroup
		for _, i := range which {
			all.Add(1)
			go func() {
				defer all.Done()
				short := lanes[i].ShortOfFunds
				lanes[i] = PauseLane{Source: i + 1, Gas: q.gas, ShortOfFunds: short}
				s.lane(ctx, q, i, &lanes[i])
			}()
		}
		all.Wait()
	}
	everyLane := make([]int, len(s.sources))
	for i := range everyLane {
		everyLane[i] = i
	}
	offer(q, everyLane)
	// The small limit is offered only when the full one is just for want of knowledge.
	if q.small && ctx.Err() == nil {
		var refused []int
		for i := range lanes {
			if refusedCost(lanes[i].Err) {
				refused = append(refused, i)
			}
		}
		if len(refused) > 0 && s.smallNow(ctx, q) {
			smaller := q
			smaller.gas, smaller.fallback = minPauseGas, true
			offer(smaller, refused)
		}
	}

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

// smallNow reports whether a pause may be offered at the small limit: at once
// while no source ever accepted the full one. Once one did, it may be mined: the
// small one waits pauseReplaceAfter from the first acceptance, and for the vault
// to show itself not paused. One source can refuse by a lie and one accept and
// drop: a lie delays the pause, and does not stop it.
func (s *submitter) smallNow(ctx context.Context, q request) bool {
	s.mu.Lock()
	sent, err := s.log.Load()
	s.mu.Unlock()
	if err != nil {
		return false
	}
	var first time.Time
	for _, t := range sent {
		if t.ID == q.id && !t.Accepted.IsZero() && (first.IsZero() || t.Accepted.Before(first)) {
			first = t.Accepted
		}
	}
	return first.IsZero() || s.now().Sub(first) >= pauseReplaceAfter && s.unpaused(ctx)
}

// unpaused reports that a source that answers shows the vault not paused at its
// latest block. Only every answer saying paused says it is.
func (s *submitter) unpaused(ctx context.Context) bool {
	const method = "paused"
	data, err := vaultABI.Pack(method)
	if err != nil {
		return false
	}
	answers := make(chan bool, len(s.sources))
	for _, src := range s.sources {
		go func() {
			out, err := within(ctx, s.timeout, func(ctx context.Context) ([]byte, error) {
				return src.CallContract(ctx, ethereum.CallMsg{To: &s.vault, Data: data}, nil)
			})
			values, undecoded := unpack(vaultABI.Methods[method].Outputs, out)
			paused := true
			if err == nil && undecoded == nil && len(values) == 1 {
				if v, ok := values[0].(bool); ok {
					paused = v
				}
			}
			answers <- !paused
		}()
	}
	is := false
	for range s.sources {
		is = <-answers || is
	}
	return is
}

// noteFull keeps, with the record of its nonce, that a source may hold the
// full-limit pause tx, or accepted it. The caller holds mu.
func (s *submitter) noteFull(q request, tx *types.Transaction, accepted bool) {
	sent, err := s.log.Load()
	if err != nil {
		return
	}
	r := records(sent).at(tx.Nonce())
	if r == nil {
		return
	}
	changed := false
	if r.FullPrice == nil || tx.GasPrice().Cmp(r.FullPrice) < 0 {
		r.FullPrice, changed = tx.GasPrice(), true
	}
	if accepted && r.ID == q.id && r.Accepted.IsZero() {
		r.Accepted, changed = s.now(), true
	}
	if changed {
		_ = s.log.Save(*r) // a failure only offers the small limit sooner
	}
}

// ceiling is the highest price of a pause signed at nonce. A small one never
// pays more than the full one that is out there, so that no node replaces that
// one with it.
func (s *submitter) ceiling(q request, nonce uint64) *big.Int {
	if !q.fallback {
		return maxPauseGasPrice
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sent, err := s.log.Load()
	if err != nil {
		return maxPauseGasPrice
	}
	if r := records(sent).at(nonce); r != nil && r.FullPrice != nil {
		return atMost(r.FullPrice, maxPauseGasPrice)
	}
	return maxPauseGasPrice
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

// lane runs the lane of source i and fills out.
func (s *submitter) lane(ctx context.Context, q request, i int, out *PauseLane) {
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
		case last.id == q.id && (last.tx.Gas() >= q.gas || q.small) && !(q.fallback && last.tx.Gas() > q.gas) && (want == nil || raisedPrice(paid).Cmp(maxPauseGasPrice) > 0 ||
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
			if tx, before, err = s.signPause(q, nonce, atMost(price, s.ceiling(q, nonce))); err != nil {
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
			if tx.Gas() == maxPauseGas {
				s.noteFull(q, tx, err == nil)
			}
		}
		if fresh {
			s.landed(tx, before)
		}
		s.mu.Unlock()
		if err == nil {
			return
		}
		held = held || may
		if tx.Gas() == maxPauseGas && errors.Is(err, ErrInsufficientFunds) {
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
			nonce = n
		// no need to outbid what may be our own
		case errors.Is(err, ErrUnderpriced) && fresh && price.Cmp(s.ceiling(q, nonce)) < 0:
			price = atMost(new(big.Int).Lsh(price, 1), s.ceiling(q, nonce))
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
	// bytes recorded with an acceptance, perhaps of a process before this one: a source may hold them, whatever it
	// answers now
	if before != nil && !before.Accepted.IsZero() && slices.Contains(before.Hashes, tx.Hash()) {
		s.taken[tx.Hash()] = true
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
