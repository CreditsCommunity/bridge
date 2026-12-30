package loops

// The relayers pay the vault's queue (spec 6.3, 7.10): a claim the vault queued is paid by executeQueued or
// executeQueuedFrom, which anyone may call and the gas pool refunds within limits. The submitter sends a call only when an
// eth_call of it says it pays at least one entry. Relayers take turns, in an order of the vault's signers, so that one
// pays and not all.

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// AlarmQueueWaiting is a queued claim that could be paid and has waited more than an hour.
const AlarmQueueWaiting = "queue-waiting"

const (
	// What one run reads of the queue: the first queueFront entries from the head, which the vault reserves from
	// (RESERVE_SCAN), queueNew entries it has not seen yet and queueKept of those it keeps as not paid.
	queueFront, queueNew, queueKept = 16, 32, 32
	// queueBatch is the count of executeQueued: it bounds the gas of one call, and is always the same, so that a
	// payment sent again is the same transaction.
	queueBatch = 16
	// queueTries bounds the simulations of one run that pay nothing.
	queueTries = 4
	// queueTurn is the wait between one relayer's turn and the next, queueTurns the most of them; later ones follow
	// queueLate apart.
	queueTurn, queueTurns, queueLate = 30 * time.Second, 4, 2 * time.Second
	// queueStuck is how long a payable entry waits before the alarm.
	queueStuck = time.Hour
	// a set-aside entry is tried after queueFirstRetry, then at twice the interval, at most queueLastRetry
	queueFirstRetry, queueLastRetry = time.Hour, 24 * time.Hour
	// queueAgain is how long after a send the same entry is not sent for again.
	queueAgain = 2 * time.Minute

	queueReport = "queue/book"
	// updateReport is when the submitter step last found a signed update waiting to be sent, 0 when none was.
	updateReport = "submit/waiting"
	updateFresh  = 5 * time.Minute
)

// queueEntry is a queued claim not paid, as last read. The times are of the relayer's clock in ms.
type queueEntry struct {
	Amount *big.Int
	Unlock uint64
	// Since is since when it has been payable, 0 while it is not.
	Since int64 `json:",omitempty"`
	// Again is when a set-aside entry is tried next, Wait the interval that led there.
	Again, Wait int64 `json:",omitempty"`
	// Sent is when a payment for it was last sent, Tried when a simulation of it last paid nothing.
	Sent, Tried int64 `json:",omitempty"`
}

func (x *queueEntry) aside() bool { return x.Unlock == evm.SetAside }

// queueBook is what is kept of the queue between runs.
type queueBook struct {
	// Next is the first index not read yet, Pos where the reading of the kept entries goes on.
	Next, Pos uint64
	Open      map[uint64]*queueEntry
}

// QueueWaiting is the queued claims not paid that QueuePayStep has read, and their sum in USDC units.
func QueueWaiting(s StoreAPI) (int, *big.Int, error) {
	var book queueBook
	if err := (&Env{Store: s}).loadReport(queueReport, &book); err != nil {
		return 0, nil, err
	}
	sum := new(big.Int)
	for _, x := range book.Open {
		if x != nil && x.Amount != nil {
			sum.Add(sum, x.Amount)
		}
	}
	return len(book.Open), sum, nil
}

// QueueWaiting is QueueWaiting of the Env's store.
func (e *Env) QueueWaiting() (int, *big.Int, error) { return QueueWaiting(e.Store) }

// queueRun is what one QueuePayStep works with.
type queueRun struct {
	state evm.QueueState
	book  queueBook
	// now is the finalized block's time in s, ms the relayer's clock.
	now uint64
	ms  int64
	// min is the smallest amount paid.
	min *big.Int
	// reserve is the amount the oldest unlocked entry near the head keeps free, of index reservedAt.
	reserve    *big.Int
	reservedAt uint64
	// front is the index of the head of the line, if hasFront.
	front    uint64
	hasFront bool
}

// read updates the book with the entries from index from.
func (e *Env) readQueue(ctx context.Context, run *queueRun, from uint64, n int) ([]evm.QueuedClaim, error) {
	entries, _, err := e.Vault.QueueRange(ctx, from, n, e.Finalized.Number.Uint64())
	if err != nil {
		return nil, e.evmError(err)
	}
	for _, q := range entries {
		old := run.book.Open[q.Index]
		if q.Paid || q.Amount == nil {
			delete(run.book.Open, q.Index)
			continue
		}
		if old == nil {
			old = &queueEntry{}
			run.book.Open[q.Index] = old
		}
		old.Amount, old.Unlock = q.Amount, q.UnlockTime
		if old.aside() && old.Again == 0 {
			// set aside: what was seen of it as payable is over
			old.Since, old.Sent, old.Tried = 0, 0, 0
			old.Wait = queueFirstRetry.Milliseconds()
			old.Again = run.ms + old.Wait
		}
	}
	return entries, nil
}

// refreshQueue reads the bounded part of the queue of one run.
func (e *Env) refreshQueue(ctx context.Context, run *queueRun) error {
	q, book := run.state, &run.book
	if q.Head < q.Tail {
		front, err := e.readQueue(ctx, run, q.Head, queueFront)
		if err != nil {
			return err
		}
		headSeen := false
		for _, c := range front {
			if c.Paid || c.Amount == nil {
				continue
			}
			// the head of the line: the first entry not paid and not set aside, locked or not
			if !headSeen && c.UnlockTime != evm.SetAside {
				run.front, run.hasFront, headSeen = c.Index, true, true
			}
			if c.UnlockTime <= run.now && c.Amount.Cmp(q.UserUsdc) <= 0 {
				run.reserve, run.reservedAt = c.Amount, c.Index
				break
			}
		}
	}
	// the kept entries in turn, from the first one at or after the place
	if len(book.Open) > 0 {
		kept := sortedIndexes(book.Open)
		i, _ := slices.BinarySearch(kept, book.Pos)
		from := kept[i%len(kept)]
		if _, err := e.readQueue(ctx, run, from, queueKept); err != nil {
			return err
		}
		book.Pos = from + queueKept
	}
	if book.Next < q.Tail {
		got, err := e.readQueue(ctx, run, book.Next, queueNew)
		if err != nil {
			return err
		}
		book.Next += uint64(len(got))
	}
	return nil
}

func sortedIndexes(m map[uint64]*queueEntry) []uint64 {
	out := make([]uint64, 0, len(m))
	for i := range m {
		out = append(out, i)
	}
	slices.Sort(out)
	return out
}

// fits says whether the vault's window has room for the entry, as executeQueued judges it (spec 6.3).
func (run *queueRun) fits(index uint64, amount *big.Int) bool {
	reserve := run.reserve
	if reserve == nil || index == run.reservedAt {
		reserve = new(big.Int)
	}
	q := run.state
	if amount.Cmp(q.DailyCap) > 0 {
		return q.WindowTotal.Sign() == 0 && reserve.Sign() == 0
	}
	sum := new(big.Int).Add(q.WindowTotal, amount)
	return sum.Add(sum, reserve).Cmp(q.DailyCap) <= 0
}

// worth says whether the entry is one to pay: not dust, within the users' funds and within the window.
func (run *queueRun) worth(index uint64, x *queueEntry) bool {
	return x.Amount.Cmp(run.min) >= 0 && x.Amount.Cmp(run.state.UserUsdc) <= 0 && run.fits(index, x.Amount)
}

// idle ends what was seen as payable.
func (run *queueRun) idle() {
	for _, x := range run.book.Open {
		x.Since = 0
	}
}

// usdcUnits reads a decimal USDC amount.
func usdcUnits(s string) (*big.Int, error) {
	r, ok := new(big.Rat).SetString(s)
	if !ok || r.Sign() < 0 {
		return nil, fmt.Errorf("loops: not a USDC amount: %q", s)
	}
	r.Mul(r, big.NewRat(1_000_000, 1))
	return new(big.Int).Quo(r.Num(), r.Denom()), nil
}

// QueuePayStep reads a part of the vault's queue and, in this relayer's turn, pays queued claims from the submitter:
// the head with executeQueued, an entry behind it or one set aside by its index. Nothing is sent while the vault is
// paused, while the daily window has no room, while USDC refuses the vault's transfers (the simulation reverts), while
// the watchdog has not passed, while a signed update waits, or with the submitter below min_submitter_pol. With
// queue_payments off the queue is only counted.
func QueuePayStep(ctx context.Context, e *Env) error {
	if e.Vault == nil || e.Finalized == nil {
		return nil
	}
	block := e.Finalized.Number.Uint64()
	state, err := e.Vault.QueueState(ctx, block)
	if err != nil {
		return e.evmError(err)
	}
	run := &queueRun{state: state, now: e.Finalized.Time, ms: e.Clock.Now().UnixMilli()}
	if err := e.loadReport(queueReport, &run.book); err != nil {
		return err
	}
	if run.book.Open == nil {
		if state.Tail == 0 {
			return nil
		}
		run.book.Open = map[uint64]*queueEntry{}
	}
	if err := e.refreshQueue(ctx, run); err != nil {
		return err
	}
	err = e.payQueue(ctx, run)
	waiting := 0
	for _, x := range run.book.Open {
		if x.Since != 0 && run.ms-x.Since > queueStuck.Milliseconds() {
			waiting++
		}
	}
	if waiting > 0 {
		e.alarm(AlarmQueueWaiting, "entries", waiting)
	}
	return errors.Join(err, e.saveReport(queueReport, run.book))
}

// payQueue marks what is payable and sends at most one payment.
func (e *Env) payQueue(ctx context.Context, run *queueRun) error {
	payer, ok := e.Submitter.(evm.QueuePayer)
	if !ok || !e.Cfg.Polygon.QueuePayments {
		run.idle()
		return nil
	}
	block := e.Finalized.Number.Uint64()
	paused, _, err := e.Vault.Paused(ctx, block)
	if err != nil {
		return e.evmError(err)
	}
	if paused {
		run.idle()
		return nil
	}
	if run.min, err = usdcUnits(e.Cfg.Polygon.QueueMinUSDC); err != nil {
		return err
	}
	var ready, aside []uint64
	for _, i := range sortedIndexes(run.book.Open) {
		x := run.book.Open[i]
		switch {
		case x.aside():
			// whether it is payable, the simulation says
			if !run.worth(i, x) {
				x.Since = 0
			} else if x.Since != 0 || run.ms >= x.Again {
				aside = append(aside, i)
			}
		case x.Unlock <= run.now && run.worth(i, x):
			if x.Since == 0 {
				x.Since = run.ms
			}
			ready = append(ready, i)
		default:
			x.Since = 0
		}
	}
	// those a simulation has not refused first, then the longest ago
	slices.SortStableFunc(ready, func(a, b uint64) int {
		return cmp.Compare(run.book.Open[a].Tried, run.book.Open[b].Tried)
	})
	head := run.hasFront && slices.Contains(ready, run.front)
	if head {
		ready = append([]uint64{run.front}, slices.DeleteFunc(ready, func(i uint64) bool { return i == run.front })...)
	}
	ready = append(ready, aside...)
	if len(ready) == 0 || !e.mayRelease() {
		return nil
	}
	if waits, err := e.updateWaiting(); err != nil || waits {
		return err
	}
	least, ok := polWei(e.Cfg.Polygon.MinSubmitterPOL)
	balance, err := e.Submitter.Balance(ctx)
	if err != nil {
		return e.evmError(err)
	}
	if ok && balance.Cmp(least) < 0 {
		return nil
	}
	_, set, err := e.Vault.Signers(ctx, block)
	if err != nil {
		return e.evmError(err)
	}
	tries := 0
	for n, i := range ready {
		x := run.book.Open[i]
		isHead := head && n == 0
		from := x.Since
		if x.aside() && from == 0 {
			from = x.Again
		}
		if x.Sent != 0 && run.ms-x.Sent < queueAgain.Milliseconds() ||
			run.ms-from < queueDelay(set, e.Self.Signer, i).Milliseconds() {
			// the head goes first: the entries behind it wait for its turn
			if isHead {
				return nil
			}
			continue
		}
		if tries == queueTries {
			break
		}
		call := evm.QueueCall{ByIndex: true, From: i, Count: 1}
		if isHead {
			call = evm.QueueCall{Count: queueBatch}
		}
		// looked at again right before it is sent, on the latest state: another relayer may have paid it
		paid, err := payer.SimulateQueued(ctx, call)
		if err != nil && !errors.Is(err, evm.ErrReverted) {
			return e.evmError(err)
		}
		tried := func() { // an entry set aside waits twice as long after each attempt
			if x.aside() {
				x.Wait = min(2*x.Wait, queueLastRetry.Milliseconds())
				x.Again = run.ms + x.Wait
			}
		}
		if err != nil {
			tried()
			// the whole call is refused: the token refuses the vault's transfers, or the vault is paused by now
			e.log().Warn("queue: the vault would not pay", "error", err)
			run.idle()
			return nil
		}
		if paid == 0 {
			tried()
			x.Since, x.Tried = 0, run.ms
			tries++
			continue
		}
		if x.Since == 0 {
			x.Since = run.ms
		}
		// the watchdog runs beside this step: a queued claim may be what it has just found
		if !e.releaseNow() {
			return nil // no attempt: the wait of an entry set aside stays
		}
		tried()
		hash, err := payer.SubmitQueued(ctx, call)
		switch {
		case errors.Is(err, evm.ErrPauseFirst):
			return nil
		case errors.Is(err, evm.ErrReverted), errors.Is(err, evm.ErrTooExpensive):
			e.log().Warn("queue: payment not sent", "index", i, "error", err)
			return nil
		case errors.Is(err, evm.ErrSendUnknown):
			e.log().Warn("queue: payment", "index", i, "error", err)
		case err != nil:
			return fmt.Errorf("loops: queue payment: %w", err)
		default:
			e.log().Info("queue: payment sent", "index", i, "byIndex", call.ByIndex, "pays", paid, "tx", hash)
		}
		x.Sent = run.ms
		return nil
	}
	return nil
}

// updateWaiting says whether the submitter step holds a signed update that has not been sent: it goes first.
func (e *Env) updateWaiting() (bool, error) {
	var at int64
	if err := e.loadReport(updateReport, &at); err != nil {
		return false, err
	}
	return at != 0 && e.Clock.Now().UnixMilli()-at < updateFresh.Milliseconds(), nil
}

// queueDelay is how long after an entry became payable self's turn for it comes: the vault's signers in address order,
// from a start that the index moves. One that is no signer comes last.
func queueDelay(set []common.Address, self common.Address, index uint64) time.Duration {
	sorted := slices.Clone(set)
	slices.SortFunc(sorted, func(a, b common.Address) int { return a.Cmp(b) })
	n := uint64(len(sorted))
	d := n
	if at := slices.Index(sorted, self); at >= 0 {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], index)
		start := binary.BigEndian.Uint64(crypto.Keccak256([]byte("queue"), b[:])) % n
		d = (uint64(at) + n - start) % n
	}
	return time.Duration(min(d, queueTurns))*queueTurn + time.Duration(max(d, queueTurns)-queueTurns)*queueLate
}

// USDC is an amount of USDC units in USDC.
func USDC(units *big.Int) string {
	s := new(big.Rat).SetFrac(units, big.NewInt(1_000_000)).FloatString(6)
	return strings.TrimRight(strings.TrimRight(s, "0"), ".")
}
