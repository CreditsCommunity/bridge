package loops

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	// AlarmShortfalls stands while Token refuses the debit range at its next id for a shortfall (Decision 16).
	AlarmShortfalls = "shortfalls"
	// AlarmExchangeDiffers is a credit or debit whose contract shows other data than the archived record.
	AlarmExchangeDiffers = "exchange-record-differs"

	// creditWindow is the ids from the lowest credit Exchange has not applied that it takes.
	creditWindow = 256
	// creditsPassed bounds the applied credits one CreditStep passes.
	creditsPassed = 1024
	// debitRange is the most debits of one certificate.
	debitRange = 64
	// debitWindowMs closes a range: it holds the debits made within this time of its first one. The ids, the times and
	// this constant alone fix the range, so that relayers looking at different moments sign the same certificate; it
	// must be the same for all of them.
	debitWindowMs = 30_000

	// falseCreditAmount is what the fault false-cert=ExchangeCredit signs, above every cap of Exchange.
	falseCreditAmount = units.CsUSDC(500_000_000_000)
)

// falseDebitWallet is where the fault false-cert=ExchangeDebits pays: the same for all who have it.
var falseDebitWallet = [32]byte{31: 0xfd}

// CreditStep signs ExchangeCredit for each credit record of Token that Exchange has not applied, once it is deep and
// within Exchange's window, and queues the depositors of the conversions for delivery.
func CreditStep(ctx context.Context, e *Env) error {
	if _, ok := e.deepSeq(); !ok || e.Ten.Exchange == nil || e.Ten.Token == nil || e.Records == nil ||
		!e.CanSign(cert.ExchangeCredit, false) {
		return nil
	}
	cursor, err := e.Store.Cursor(store.CurNextCreditToCertify)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	// the lowest credit Exchange has not applied is what its window counts from. The stored cursor passes only what was
	// read applied at depth.
	shown := cursor
	reads := creditReads{donePagesOf(e.Ten.Exchange, cert.ExchangeCredit), e.creditPages()}
	for ; shown-cursor < creditsPassed; shown++ {
		applied, err := reads.applied(ctx, shown)
		if err != nil {
			return err
		}
		if !applied {
			break
		}
	}
	if _, err := e.lift(ctx, store.CurNextCreditToCertify, cursor, shown); err != nil {
		return err
	}
	var errs []error
	start := e.Clock.Now()
	for id := shown; id-shown < creditWindow && e.Clock.Now().Sub(start) <= stepBudget; id++ {
		stop, err := e.credit(ctx, id, reads)
		if err != nil {
			errs = append(errs, err)
		}
		if stop {
			break
		}
	}
	return errors.Join(errs...)
}

// creditReads are what one CreditStep read: Exchange's answers and Token's records.
type creditReads struct {
	done    *donePages
	records *paged[contracts.CreditRecord]
}

func (r creditReads) applied(ctx context.Context, id uint64) (bool, error) {
	cd, err := r.done.done(ctx, id)
	if err != nil {
		return false, fmt.Errorf("loops: credit %d: %w", id, err)
	}
	return cd.State != "none", nil
}

// credit signs credit id; stop ends the step, for this one and every later one wait.
func (e *Env) credit(ctx context.Context, id uint64, reads creditReads) (stop bool, err error) {
	if _, signed, err := e.signed(cert.ExchangeCredit, strconv.FormatUint(id, 10)); err != nil || signed {
		return err != nil, err
	}
	if applied, err := reads.applied(ctx, id); err != nil || applied {
		return err != nil, err
	}
	rec, err := e.Records.Get(ctx, archive.Credits, id)
	switch {
	case errors.Is(err, archive.ErrNotFound), errors.Is(err, archive.ErrNotFinal):
		return true, nil
	case errors.Is(err, archive.ErrArchiveGap), errors.Is(err, archive.ErrRebuildMismatch):
		// ids are apart from each other in Exchange: one that cannot be read does not hold the later ones
		return false, e.archiveError(err, id)
	case err != nil:
		return true, fmt.Errorf("loops: credit %d: %w", id, err)
	case rec.Credit == nil || !e.Health.SafeToSign(rec.Seq):
		return true, nil
	}
	c := *rec.Credit
	live, found, err := reads.records.get(ctx, id)
	if err != nil {
		return true, fmt.Errorf("loops: %w", err)
	}
	if found && (live.ID != c.ID || live.Kind != c.Kind || live.Wallet != c.Wallet || live.Amount != c.Amount ||
		live.Price != c.Price) {
		e.alarm(AlarmExchangeDiffers, "critical", true, "creditId", id)
		return false, nil
	}
	if e.Faults.Arg(faults.FalseCert) == cert.ExchangeCredit.Name() {
		c.Amount = falseCreditAmount
	}
	f, err := cert.NewExchangeCredit(c.ID, c.Kind, c.Wallet, c.Amount, c.Price)
	if err != nil {
		e.alarm(AlarmExchangeDiffers, "critical", true, "creditId", id, "error", err)
		return false, nil
	}
	// the depositor is queued before the credit is signed: a signed credit is not looked at again. An entry whose credit
	// is not applied waits and sends nothing.
	if c.Kind == 1 {
		if err := e.changeDeliveries(func(b *deliveryBook) { b.queue(c.Wallet, id) }); err != nil {
			return true, err
		}
	}
	err = e.Pipe.Sign(ctx, pipeline.Item{Fact: f, Seq: rec.Seq, Targets: []cert.Target{cert.TargetExchange}})
	switch {
	case errors.Is(err, store.ErrConflict):
		e.alarm(AlarmCertConflict, "creditId", id, "error", err)
		return false, nil
	case errors.Is(err, pipeline.ErrQueueFull):
		return true, nil
	case err != nil:
		return true, fmt.Errorf("loops: credit %d: %w", id, err)
	}
	return false, nil
}

// DebitStep signs the ExchangeDebits that starts at Token's next debit id, once its range is closed: 64 debits, a
// payload of 4,096 bytes, or a later debit (or none) debitWindowMs after its first. The pipeline relays it to Token,
// not under a full pause, and after a shortfall only once a voidShortfall applied.
func DebitStep(ctx context.Context, e *Env) error {
	if _, ok := e.deepSeq(); !ok || e.Ten.Exchange == nil || e.Ten.Token == nil || e.Records == nil {
		return nil
	}
	state, err := e.Ten.Token.Debits(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	next := state.Next
	cursor, err := e.Store.Cursor(store.CurNextDebitToCertify)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if _, err := e.lift(ctx, store.CurNextDebitToCertify, cursor, next); err != nil {
		return err
	}
	short, err := e.Ten.Token.Shortfalls(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if short.Count > 0 && short.FromID >= 0 && uint64(short.FromID) == next {
		e.alarm(AlarmShortfalls, "critical", true, "fromId", next, "debitId", short.DebitID)
	}
	if !e.CanSign(cert.ExchangeDebits, false) {
		return nil
	}
	if _, signed, err := e.signed(cert.ExchangeDebits, strconv.FormatUint(next, 10)); err != nil || signed {
		return err
	}
	f, seq, ok, err := e.debitRange(ctx, next)
	if err != nil || !ok {
		return err
	}
	err = e.Pipe.Sign(ctx, pipeline.Item{Fact: f, Seq: seq, Targets: []cert.Target{cert.TargetToken}, Strict: true})
	switch {
	case errors.Is(err, store.ErrConflict):
		e.alarm(AlarmCertConflict, "fromId", next, "error", err)
	case errors.Is(err, pipeline.ErrQueueFull):
	case err != nil:
		return fmt.Errorf("loops: debits from %d: %w", next, err)
	}
	return nil
}

// debitRange is the certificate of the range that starts at next; ok is false while it may still grow or a debit of
// it is not final.
func (e *Env) debitRange(ctx context.Context, next uint64) (f cert.Fact, seq int64, ok bool, err error) {
	// read before the records: a debit made after this is later than every deep time
	end, err := e.Ten.Exchange.NextDebitID(ctx)
	if err != nil || end <= next {
		return f, 0, false, err
	}
	deepMs, deep, err := e.deepTimeMs(ctx)
	if err != nil || !deep {
		return f, 0, false, err
	}
	kept, err := e.Ten.Exchange.DebitsFrom(ctx, next, debitRange)
	if err != nil {
		return f, 0, false, fmt.Errorf("loops: %w", err)
	}
	live := map[uint64]contracts.DebitRecord{}
	for _, d := range kept {
		live[d.ID] = d
	}
	var list []cert.Debit
	var cutoff int64
	for id := next; id < next+debitRange; id++ {
		rec, err := e.Records.Get(ctx, archive.Debits, id)
		switch {
		case errors.Is(err, archive.ErrNotFound):
			return f, seq, len(list) > 0 && id >= end && cutoff < deepMs, nil
		case errors.Is(err, archive.ErrNotFinal):
			return f, 0, false, nil
		case err != nil:
			return f, 0, false, e.archiveError(err, id)
		case rec.Debit == nil || !e.Health.SafeToSign(rec.Seq):
			return f, 0, false, nil
		}
		d := *rec.Debit
		if l, found := live[id]; found {
			l.TimeMs = d.TimeMs
			if l != d {
				e.alarm(AlarmExchangeDiffers, "critical", true, "debitId", id)
				return f, 0, false, nil
			}
		}
		if len(list) == 0 {
			cutoff = rec.Debit.TimeMs + debitWindowMs
		} else if d.TimeMs > cutoff {
			return f, seq, true, nil
		}
		if e.Faults.Arg(faults.FalseCert) == cert.ExchangeDebits.Name() {
			d.Wallet = falseDebitWallet
		}
		list = append(list, cert.Debit{ID: d.ID, CreditID: d.CreditID, Kind: d.Kind, Wallet: d.Wallet, Amount: d.Amount})
		longer, err := cert.NewExchangeDebits(next, id, list)
		if err != nil {
			if len(list) == 1 {
				e.alarm(AlarmExchangeDiffers, "critical", true, "debitId", id, "error", err)
				return f, 0, false, nil
			}
			return f, seq, true, nil // the payload is full
		}
		f, seq = longer, max(seq, rec.Seq)
	}
	return f, seq, true, nil
}
