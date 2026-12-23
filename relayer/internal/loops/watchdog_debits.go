package loops

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// debitLag is how long an archive behind Token is lag only; after it the run is not complete.
const debitLag = 10 * time.Minute

// debitAim is Token's `debits` end as a run read it, at the head of that time; SinceMs is the first run that did not
// reach a counter it aimed at.
type debitAim struct {
	N       uint64   `json:"n"`
	Acc     [32]byte `json:"acc"`
	Head    int64    `json:"head"`
	SinceMs int64    `json:"sinceMs"`
}

// badRange is a range of debits that differed, to its last id.
type badRange struct {
	To  uint64 `json:"to"`
	Why string `json:"why"`
}

// checkDebits is the part of I23 that Token alone cannot show (spec 7.5: every applied debit matches an Exchange
// record). Token keeps no applied debit, only the `debits` end of the channel, which folds them one by one (spec
// 7.11): this relayer folds what Exchange recorded, from the archive, up to a counter it read at Token and compares
// there, so that an archive some records behind still compares. A void or short debit is compared as it was certified,
// not as it was paid. An id Token applied that Exchange does not have is the same failure.
//
// A difference is listed as the range since the last comparison, and the fold goes on from Token's end of it, so that a
// later false debit is a range of its own. The check fails while a range is listed. A range leaves only when a new fold
// that covers its ids was compared at depth and agreed: a replaced block resets where the fold stands, not the list. A
// counter below one already read, with no uncertain block since, is a node that lags: nothing changes and the run is
// not complete.
//
// A relayer always has an archive (relayer.New makes it from the configuration it runs with); without one, or without
// Token or Exchange, there is nothing to compare.
func (r *wdRun) checkDebits(ctx context.Context) ([]Failure, error) {
	e := r.e
	if e.Ten.Token == nil || e.Ten.Exchange == nil || e.Records == nil {
		return nil, nil
	}
	ends, err := e.Ten.Token.Channels(ctx)
	if err != nil {
		return nil, fmt.Errorf("loops: watchdog: channels of Token: %w", err)
	}
	var applied uint64
	var acc [32]byte
	found := false
	for _, x := range ends {
		if x.Channel == "debits" && x.Role == "target" {
			applied, acc, found = x.Counter, x.Acc, true
		}
	}
	if !found {
		return nil, errors.New("loops: watchdog: no channel debits")
	}
	// read after Token's: Exchange records a debit before Token can apply it
	recorded, err := e.Ten.Exchange.NextDebitID(ctx)
	if err != nil {
		return nil, err
	}
	l := &r.l
	replaced := r.h.LastUncertain >= l.DebitSeenHead && l.DebitSeenHead > 0
	var suspect map[uint64]badRange // differences not yet at depth
	var errs error
	if applied < l.DebitSeen && !replaced {
		errs = fmt.Errorf("%w: Token's debit counter went back from %d to %d", errNotYet, l.DebitSeen, applied)
	} else {
		if applied < l.DebitSeen || applied < l.DebitGood || applied == l.DebitGood && acc != l.DebitGoodAcc {
			l.DebitNext, l.DebitAcc, l.DebitFrom, l.DebitGood, l.DebitGoodAcc, l.DebitAim = 0, [32]byte{}, 0, 0, [32]byte{},
				nil
		}
		l.DebitSeen, l.DebitSeenHead = applied, r.h.Head
		suspect, errs = r.compareDebits(ctx, applied, acc, recorded)
	}
	var details map[string]string
	if len(l.BadDebits)+len(suspect) > 0 {
		all := maps.Clone(l.BadDebits)
		maps.Copy(all, suspect)
		details = map[string]string{"ids": idList(all), "type": cert.ExchangeDebits.Name()}
		for first, x := range all {
			details[dec(first)] = fmt.Sprintf("to %d: %s", x.To, x.Why)
		}
	}
	out, verr := r.verdictAt("debit-record-differs", true, details)
	return out, errors.Join(errs, verr)
}

// compareDebits folds towards Token's end as aimed at and compares there, then at the present one.
func (r *wdRun) compareDebits(ctx context.Context, applied uint64, acc [32]byte, recorded uint64) (
	suspect map[uint64]badRange, _ error) {
	e, l := r.e, &r.l
	now := r.h.HeadTimeMs
	// two ends at most: the one aimed at, then the present one
	for range 2 {
		if applied == l.DebitGood {
			l.DebitAim = nil
			break
		}
		switch a := l.DebitAim; {
		case a == nil:
			l.DebitAim = &debitAim{applied, acc, r.h.Head, now}
		case r.h.LastUncertain >= a.Head || applied < a.N: // what was read then may be gone
			a.N, a.Acc, a.Head = applied, acc, r.h.Head
		}
		aim := *l.DebitAim
		deep := r.h.Head-aim.Head >= e.Cfg.Credits.Confirmations
		var why string
		if aim.N > recorded {
			why = "Exchange has no debit from " + dec(recorded)
		} else {
			if err := r.foldDebits(ctx, aim.N); err != nil {
				return nil, err
			}
			if l.DebitNext < aim.N {
				// no grace while ranges are listed
				if time.Duration(now-aim.SinceMs)*time.Millisecond > debitLag || len(l.BadDebits) > 0 {
					return nil, fmt.Errorf("%w: debits at %d of %d", errNotYet, l.DebitNext, aim.N)
				}
				break
			}
			if l.DebitAcc != aim.Acc {
				why = "not what Exchange recorded"
			}
		}
		bad := badRange{aim.N - 1, why + " (exchangeNext " + dec(recorded) + ", tokenAcc " + hexHash(aim.Acc) + ")"}
		switch {
		case why != "" && !deep:
			return map[uint64]badRange{l.DebitGood: bad}, nil
		case why != "":
			if len(l.BadDebits) < wdBad {
				l.BadDebits[l.DebitGood] = bad
			}
			// on from Token's end of the difference
			l.DebitFrom = aim.N
		default:
			covered := func(first uint64, x badRange) bool { return first >= l.DebitFrom && x.To < aim.N }
			if !deep && anyRange(l.BadDebits, covered) {
				return nil, nil
			}
			maps.DeleteFunc(l.BadDebits, covered)
		}
		l.DebitNext, l.DebitAcc, l.DebitGood, l.DebitGoodAcc, l.DebitAim = aim.N, aim.Acc, aim.N, aim.Acc, nil
	}
	return nil, nil
}

func anyRange(m map[uint64]badRange, f func(uint64, badRange) bool) bool {
	for first, x := range m {
		if f(first, x) {
			return true
		}
	}
	return false
}

// foldDebits folds Exchange's deep records from DebitNext up to n, a bounded part a run.
func (r *wdRun) foldDebits(ctx context.Context, n uint64) error {
	e, l := r.e, &r.l
	for i := 0; l.DebitNext < n && i < wdPerRun; i++ {
		rec, err := e.Records.Get(ctx, archive.Debits, l.DebitNext)
		if errors.Is(err, archive.ErrNotFinal) {
			return nil
		}
		if err == nil && rec.Debit == nil {
			err = errors.New("empty archive record")
		}
		if err != nil {
			return fmt.Errorf("loops: watchdog: debit %d: %w", l.DebitNext, err)
		}
		if !e.Health.SafeToSign(rec.Seq) {
			return nil
		}
		l.DebitAcc = foldChannel(l.DebitAcc, "debits", strconv.FormatUint(l.DebitNext, 10), rec.Debit.Leaf())
		l.DebitNext++
	}
	return nil
}

// foldChannel adds a record to the accumulator of a channel end, as lib/Chan.java does: acc + keccak(keccak(name) ||
// keccak(key) || recordHash) mod 2^256.
func foldChannel(acc [32]byte, name, key string, record [32]byte) (out [32]byte) {
	term := crypto.Keccak256(crypto.Keccak256([]byte(name)), crypto.Keccak256([]byte(key)), record[:])
	sum := new(big.Int).Add(new(big.Int).SetBytes(acc[:]), new(big.Int).SetBytes(term))
	sum.SetBit(sum, 256, 0)
	sum.FillBytes(out[:])
	return out
}
