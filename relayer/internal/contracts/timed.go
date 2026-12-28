package contracts

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// TimedGetters are the getters that read the block time and so fail as plain getters on a real node (plan Decision 31):
// getTime of every contract and those below. "getCertDone:BandDay" is Exchange's getCertDone for the type BandDay only.
// getTime is never read (Common.Time answers the last block's time).
var TimedGetters = map[cert.Target][]string{
	cert.TargetToken:    {"getTime"},
	cert.TargetCustody:  {"getTime"},
	cert.TargetExchange: {"getTime", "getBandDay", "getCreditWindow", "getEpoch", "getCertDone:BandDay"},
	cert.TargetRegistry: {"getTime"},
	cert.TargetAttest:   {"getTime", "getConditions", "getTrust", "getReportDays"},
	cert.TargetTally:    {"getTime", "getApplication"},
	cert.TargetGov:      {"getTime", "getProposal", "getSlash"},
	cert.TargetBonds:    {"getTime"},
	cert.TargetMint:     {"getTime"},
	cert.TargetRewards:  {"getTime"},
}

func isTimed(t cert.Target, method string) bool { return slices.Contains(TimedGetters[t], method) }

const dayMs = 86_400_000

// ErrTimedBudget refuses a timed read once the day's budget is used; an essential read is still made.
var ErrTimedBudget = errors.New("contracts: the day's budget of timed reads is used")

// ErrNoTimedReader is a timed getter called on an adapter made without WithTimed.
var ErrNoTimedReader = errors.New("contracts: no timed reader")

// AlarmTimedReads is the alarm raised at the budget.
const AlarmTimedReads = "timed-reads"

// OperatorShare is the most of a day's budget that the operator's commands (control.API: ctl and the console) may use,
// so that they never take the relayer's own reads; a smaller budget gives them a fifth.
const OperatorShare = 100

// operatorReads marks, in the number of a day, the count of the operator's reads, which are in the day's count too.
const operatorReads = uint64(1) << 62

type operatorKey struct{}

// Operator marks the reads made with ctx as the operator's.
func Operator(ctx context.Context) context.Context {
	return context.WithValue(ctx, operatorKey{}, true)
}

// IsOperator says whether ctx carries that mark.
func IsOperator(ctx context.Context) bool { return ctx.Value(operatorKey{}) != nil }

// TimedStore keeps the count of a day's timed reads and their fees; store.Store is one.
type TimedStore interface {
	TimedReads(day uint64) (count int, feeCS units.CS, err error)
	AddTimedRead(day uint64, feeCS units.CS) (count int, err error)
}

// TimedReader makes the paid reads of the timed getters, at most budget a day (Decision 31). The day is that of the
// node's last block.
type TimedReader struct {
	node   *credits.Node
	key    credits.Signer
	maxFee uint16
	store  TimedStore
	budget int
	alarm  func(name string)
	mu     sync.Mutex // the non-essential reads, one at a time for the budget
}

// NewTimedReader is a reader of budget reads a day; alarm (may be nil) is called with AlarmTimedReads.
func NewTimedReader(n *credits.Node, key credits.Signer, maxFee uint16, st TimedStore, budget int,
	alarm func(name string)) *TimedReader {
	checkFee(maxFee)
	return &TimedReader{node: n, key: key, maxFee: maxFee, store: st, budget: budget, alarm: alarm}
}

// read runs a getter as a paid call. An essential read has a count of its own: it takes nothing of the others' budget,
// and one as large only raises the alarm, never refusing it. It is an urgent call of the wallet and waits for no other
// read. No getter the relayer reads is essential since getPause is free (spec 9.30).
// A read that was handed to the node counts, whatever it
// answered.
func (t *TimedReader) read(ctx context.Context, contract [32]byte, method string, essential bool,
	params ...*general.Variant) (*general.Variant, error) {
	if essential {
		ctx = credits.Urgent(ctx)
	} else {
		t.mu.Lock()
		defer t.mu.Unlock()
	}
	now, err := blockTime(ctx, t.node)
	if err != nil {
		return nil, err
	}
	day := uint64(now / dayMs)
	if essential {
		day |= units.EssentialReads
	}
	count, _, err := t.store.TimedReads(day)
	if err != nil {
		return nil, fmt.Errorf("contracts: timed reads: %w", err)
	}
	if count >= t.budget {
		if t.alarm != nil {
			t.alarm(AlarmTimedReads)
		}
		if !essential {
			return nil, fmt.Errorf("%w: %d today, %s not read", ErrTimedBudget, count, method)
		}
	}
	operator := !essential && IsOperator(ctx)
	if operator {
		used, _, err := t.store.TimedReads(day | operatorReads)
		if err != nil {
			return nil, fmt.Errorf("contracts: timed reads: %w", err)
		}
		if share := min(OperatorShare, t.budget/5); used >= share {
			return nil, fmt.Errorf("%w: the operator's share (%d a day, for ctl and the console) is used up, %s not read",
				ErrTimedBudget, share, method)
		}
	}
	v, res, err := t.node.ReadSigned(ctx, t.key, contract, method, t.maxFee, params...)
	handed := err == nil || errors.Is(err, credits.ErrRefused) || errors.Is(err, credits.ErrGetterFailed) ||
		errors.Is(err, credits.ErrBadResponse) || errors.Is(err, credits.ErrOutcomeUnknown)
	if handed {
		if _, e := t.store.AddTimedRead(day, max(res.FeeCS, 0)); e != nil {
			return nil, fmt.Errorf("contracts: timed reads: %w", errors.Join(e, err))
		}
		if operator {
			// the fee is counted once, above
			if _, e := t.store.AddTimedRead(day|operatorReads, 0); e != nil {
				return nil, fmt.Errorf("contracts: timed reads: %w", errors.Join(e, err))
			}
		}
	}
	if errors.Is(err, credits.ErrRefused) {
		return nil, refused(res.Code, res.Message)
	}
	return v, err
}

// blockTime is the time of the node's last block.
func blockTime(ctx context.Context, n *credits.Node) (int64, error) {
	s, err := n.Sync(ctx)
	if err != nil {
		return 0, err
	}
	b, err := n.Block(ctx, s.LastBlock)
	if err != nil {
		return 0, err
	}
	return b.TimeMs, nil
}
