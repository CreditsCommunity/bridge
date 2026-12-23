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

// debitMark is Token's `debits` end as a run read it, at the head of that time.
type debitMark struct {
	N    uint64   `json:"n"`
	Acc  [32]byte `json:"acc"`
	Head int64    `json:"head"`
}

// badRange is a range of debits that differed, to its last id: Token's end after it, and this relayer's fold of
// Exchange's records up to there, zero where Exchange has no record that far.
type badRange struct {
	To    uint64   `json:"to"`
	Why   string   `json:"why"`
	Token [32]byte `json:"tokenAcc"`
	Own   [32]byte `json:"exchangeAcc"`
}

// checkDebits is the part of I23 that Token alone cannot show (spec 7.5: every applied debit matches an Exchange
// record). Token keeps no applied debit, only the `debits` end of the channel, which folds them one by one (spec
// 7.11): this relayer folds what Exchange recorded, from the archive, up to a counter it read at Token and compares
// there, so that an archive some records behind still compares. A void or short debit is compared as it was certified,
// not as it was paid. An id Token applied that Exchange does not have is the same failure.
//
// The state is in the ledger (BadDebits, DebitAim, DebitFrom):
//
//	nothing    no range listed, nothing left to compare
//	lagging    no range listed; an end of Token (DebitAim) the fold has not reached. Complete for debitLag from
//	           DebitSince, the first run that had it to compare, after that not. Only a comparison ends DebitSince
//	suspected  a range listed, from DebitFrom on: it differed, not yet at depth, or the fold was reset below it. The run
//	           is not complete; at depth from the first sight it is the failure
//	listed     a range below DebitFrom: it differed at depth, and the fold went on from Token's end of it. The run fails,
//	           unless the operator accepted the range (incidents.go): exactly its ids and both accumulators
//
// What moves it:
//
//	nothing, lagging -> suspected  the fold reaches the aim and differs, or Token applied an id Exchange does not have
//	nothing <-> lagging            the fold does not reach the aim; it reaches it and agrees
//	suspected -> listed            it still differs at an aim at depth
//	listed -> suspected            a replaced block resets the fold below the range, so that it is compared again
//	suspected, listed -> nothing   a comparison at depth that covers the range's ids (the fold is this relayer's own
//	                               from below its first) agrees; or, after a replaced block, its ids stay at or above
//	                               Token's end for a confirmation depth, so that they are not applied. Nothing else
//	                               removes a range
//
// A replaced block is an uncertain block since Token was last read, or Token holding another end at the counter
// compared. It resets where the fold stands, never the list: to the checkpoint (DebitCheck, the last end that agreed at
// depth) where that is below the uncertain block and Token's end is neither below it nor different at it, to 0
// otherwise. So ranges below the checkpoint are not compared again. A counter below one already read with no uncertain
// block is a node that lags: the state stays and the run is not complete. While a range is listed there is no grace: a
// fold short of its aim is not complete at once.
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
	var errs error
	if applied < l.DebitSeen && !replaced {
		errs = fmt.Errorf("%w: Token's debit counter went back from %d to %d", errNotYet, l.DebitSeen, applied)
	} else {
		if c := l.DebitCand; c != nil && r.h.LastUncertain >= c.Head {
			l.DebitCand = nil
		} else if c != nil && r.h.Head-c.Head >= e.Cfg.Credits.Confirmations {
			l.DebitCheck, l.DebitCand = c, nil
		}
		if replaced || applied == l.DebitGood && acc != l.DebitGoodAcc {
			r.resetDebits(applied, acc, replaced)
		}
		r.dropUnapplied(applied)
		l.DebitSeen, l.DebitSeenHead = applied, r.h.Head
		errs = r.compareDebits(ctx, applied, acc, recorded)
	}
	var details map[string]string
	if bad := unaccepted(r, "debit-record-differs", l.BadDebits); len(bad) > 0 {
		details = summary(bad, func(ids map[uint64]bool) map[string]string {
			out := map[string]string{"ids": idList(ids), "type": cert.ExchangeDebits.Name()}
			for first := range ids {
				out[dec(first)] = fmt.Sprintf("to %d: %s", l.BadDebits[first].To, l.BadDebits[first].Why)
			}
			return out
		})
	}
	out, verr := r.verdictAt("debit-record-differs", true, details)
	return out, errors.Join(errs, verr)
}

// resetDebits puts the fold back to the checkpoint, or to 0.
func (r *wdRun) resetDebits(applied uint64, acc [32]byte, replaced bool) {
	l := &r.l
	c := l.DebitCheck
	if c == nil || replaced && c.Head >= r.h.LastUncertain || applied < c.N || applied == c.N && acc != c.Acc {
		c, l.DebitCheck = &debitMark{}, nil
	}
	l.DebitNext, l.DebitAcc, l.DebitFrom, l.DebitGood, l.DebitGoodAcc, l.DebitCand = c.N, c.Acc, c.N, c.N, c.Acc, nil
}

// dropUnapplied removes from the listed ranges the ids at or above Token's end, once it has stood below them for a
// confirmation depth with no uncertain block: they are not applied any more.
func (r *wdRun) dropUnapplied(applied uint64) {
	l := &r.l
	beyond := func(_ uint64, x badRange) bool { return x.To >= applied }
	switch {
	case !anyRange(l.BadDebits, beyond):
		l.DebitShort = 0
	case l.DebitShort == 0 || r.h.LastUncertain >= l.DebitShort:
		l.DebitShort = r.h.Head
	case r.h.Head-l.DebitShort >= r.e.Cfg.Credits.Confirmations:
		for first, x := range l.BadDebits {
			if first >= applied {
				delete(l.BadDebits, first)
			} else if x.To >= applied {
				x.To = applied - 1
				l.BadDebits[first] = x
			}
		}
		l.DebitShort = 0
	}
}

// compareDebits folds towards Token's end as aimed at and compares there, then at the present one.
func (r *wdRun) compareDebits(ctx context.Context, applied uint64, acc [32]byte, recorded uint64) error {
	e, l := r.e, &r.l
	now := r.h.HeadTimeMs
	// two ends at most: the one aimed at, then the present one
	for range 2 {
		if applied == l.DebitGood {
			l.DebitAim, l.DebitSince = nil, 0
			break
		}
		switch a := l.DebitAim; {
		case a == nil:
			l.DebitAim = &debitMark{applied, acc, r.h.Head}
		case r.h.LastUncertain >= a.Head || applied < a.N: // what was read then may be gone
			a.N, a.Acc, a.Head = applied, acc, r.h.Head
		}
		if l.DebitSince == 0 {
			l.DebitSince = now
		}
		aim := *l.DebitAim
		deep := r.h.Head-aim.Head >= e.Cfg.Credits.Confirmations
		var why string
		var own [32]byte
		if aim.N > recorded {
			why = "Exchange has no debit from " + dec(recorded)
		} else {
			if err := r.foldDebits(ctx, aim.N); err != nil {
				return err
			}
			if l.DebitNext < aim.N {
				// no grace while ranges are listed that nobody accepted
				if time.Duration(now-l.DebitSince)*time.Millisecond > debitLag ||
					len(unaccepted(r, "debit-record-differs", l.BadDebits)) > 0 {
					return fmt.Errorf("%w: debits at %d of %d", errNotYet, l.DebitNext, aim.N)
				}
				break
			}
			own = l.DebitAcc
			if own != aim.Acc {
				why = "not what Exchange recorded"
			}
		}
		l.DebitSince = 0 // compared
		bad := badRange{To: aim.N - 1, Own: own, Token: aim.Acc,
			Why: why + " (exchangeNext " + dec(recorded) + ", tokenAcc " + hexHash(aim.Acc) + ")"}
		switch {
		case why != "": // listed at first sight; the fold moves only at depth
			l.BadDebits[l.DebitGood] = bad // every range is kept: what goes out is bounded
			if !deep {
				return nil
			}
			// on from Token's end of the difference
			l.DebitFrom = aim.N
		default:
			covered := func(first uint64, x badRange) bool { return first >= l.DebitFrom && x.To < aim.N }
			if !deep && anyRange(l.BadDebits, covered) {
				return nil
			}
			maps.DeleteFunc(l.BadDebits, covered)
			if deep {
				l.DebitCheck, l.DebitCand = &aim, nil
			} else if l.DebitCand == nil {
				l.DebitCand = &aim
			}
		}
		l.DebitNext, l.DebitAcc, l.DebitGood, l.DebitGoodAcc, l.DebitAim = aim.N, aim.Acc, aim.N, aim.Acc, nil
	}
	return nil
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
