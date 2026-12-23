package loops

import (
	"context"
	"errors"
	"fmt"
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

// checkDebits is the part of I23 that Token alone cannot show (spec 7.5: every applied debit matches an Exchange
// record). Token keeps no applied debit, only the `debits` end of the channel, which folds them one by one (spec
// 7.11): this relayer folds what Exchange recorded, from the archive, up to a counter it read at Token and compares
// there, so that an archive some records behind still compares. A void or short debit is compared as it was certified,
// not as it was paid. An id Token applied that Exchange does not have is the same failure.
//
// A difference is listed as the range since the last comparison, and the fold goes on from Token's end of it, so that a
// later false debit is a range of its own. The check fails while a range is listed; only a replaced block, seen as
// Token standing below what was compared or holding another end at it, has all compared again.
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
	if applied < l.DebitGood || applied == l.DebitGood && acc != l.DebitGoodAcc ||
		l.DebitAim != nil && applied < l.DebitAim.N {
		l.DebitNext, l.DebitAcc, l.DebitGood, l.DebitGoodAcc, l.DebitAim = 0, [32]byte{}, 0, [32]byte{}, nil
		clear(l.BadDebits)
	}
	var errs error
	// two ends at most: the one aimed at, then the present one
	for range 2 {
		if applied == l.DebitGood {
			l.DebitAim = nil
			break
		}
		now := r.h.HeadTimeMs
		switch a := l.DebitAim; {
		case a == nil:
			l.DebitAim = &debitAim{applied, acc, r.h.Head, now}
		case r.h.LastUncertain >= a.Head: // what was read then may be gone
			a.N, a.Acc, a.Head = applied, acc, r.h.Head
		}
		aim := *l.DebitAim
		if applied > recorded {
			r.differs(applied, acc, recorded, "Exchange has no debit from "+dec(recorded))
			continue
		}
		if errs = r.foldDebits(ctx, aim.N); errs != nil || l.DebitNext < aim.N {
			if since := time.Duration(now-aim.SinceMs) * time.Millisecond; errs == nil && since > debitLag {
				errs = fmt.Errorf("%w: debits at %d of %d", errNotYet, l.DebitNext, aim.N)
			}
			break
		}
		if l.DebitAcc != aim.Acc {
			r.differs(aim.N, aim.Acc, recorded, "not what Exchange recorded")
			continue
		}
		l.DebitGood, l.DebitGoodAcc, l.DebitAim = aim.N, aim.Acc, nil
	}
	var details map[string]string
	if len(l.BadDebits) > 0 {
		details = map[string]string{"ids": idList(l.BadDebits), "type": cert.ExchangeDebits.Name()}
		for first, why := range l.BadDebits {
			details[dec(first)] = why
		}
	}
	out, verr := r.verdictAt("debit-record-differs", true, details)
	return out, errors.Join(errs, verr)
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

// differs lists the range up to Token's counter n as differing and goes on from Token's end there.
func (r *wdRun) differs(n uint64, acc [32]byte, recorded uint64, why string) {
	l := &r.l
	if len(l.BadDebits) < wdBad {
		l.BadDebits[l.DebitGood] = fmt.Sprintf("to %d: %s (exchangeNext %d, tokenAcc %s)", n-1, why, recorded,
			hexHash(acc))
	}
	l.DebitNext, l.DebitAcc, l.DebitGood, l.DebitGoodAcc, l.DebitAim = n, acc, n, acc, nil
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
