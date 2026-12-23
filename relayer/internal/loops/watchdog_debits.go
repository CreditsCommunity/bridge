package loops

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strconv"

	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// checkDebits is the part of I23 that Token alone cannot show (spec 7.5: every applied debit matches an Exchange
// record). Token keeps no applied debit, only the `debits` end of the channel, which folds them one by one (spec
// 7.11): this relayer folds what Exchange recorded, from the archive, up to Token's counter and compares. A void or
// short debit is compared as it was certified, not as it was paid. An id Token applied that Exchange does not have is
// the same failure. It stays until the two accumulators agree again, which only a replaced block brings.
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
		return nil, nil
	}
	// read after Token's: Exchange records a debit before Token can apply it
	recorded, err := e.Ten.Exchange.NextDebitID(ctx)
	if err != nil {
		return nil, err
	}
	l := &r.l
	if applied < l.DebitNext { // a block was replaced
		l.DebitNext, l.DebitAcc, l.DebitGood = 0, [32]byte{}, 0
	}
	var errs []error
	for n := 0; l.DebitNext < min(applied, recorded) && n < wdPerRun; n++ {
		rec, err := e.Records.Get(ctx, archive.Debits, l.DebitNext)
		if errors.Is(err, archive.ErrNotFinal) {
			break
		}
		if err == nil && rec.Debit == nil {
			err = errors.New("empty archive record")
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: watchdog: debit %d: %w", l.DebitNext, err))
			break
		}
		if !e.Health.SafeToSign(rec.Seq) {
			break
		}
		l.DebitAcc = foldChannel(l.DebitAcc, "debits", strconv.FormatUint(l.DebitNext, 10), rec.Debit.Leaf())
		l.DebitNext++
	}
	switch {
	case l.DebitNext == applied && l.DebitAcc == acc:
		l.DebitGood, l.BadDebits = applied, nil
	case l.DebitNext == applied || applied > recorded && l.DebitNext == recorded:
		if l.BadDebits == nil {
			l.BadDebits = map[string]string{"ids": dec(l.DebitGood) + "-" + dec(applied-1), "exchangeNext": dec(recorded),
				"tokenAcc": hexHash(acc), "exchangeAcc": hexHash(l.DebitAcc), "type": cert.ExchangeDebits.Name()}
		}
	}
	out, verr := r.verdictAt("debit-record-differs", true, l.BadDebits)
	return out, errors.Join(errors.Join(errs...), verr)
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
