package loops

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	// AlarmBurnDiffers is a burn request and a record of it (Custody's, or the archived one) that are not the same.
	AlarmBurnDiffers = "burn-record-differs"
	// burnScan bounds the ids one BurnStep signs.
	burnScan = 2048
	// StepLimit is the deadline of a step of the cycle.
	StepLimit = 20 * time.Second
	// stepBudget is the time after which BurnStep and WithdrawalStep take on no further record; the rest waits for
	// the next cycle. It leaves a quarter of the step for the record under way.
	stepBudget = StepLimit * 3 / 4
)

// falseBurnTo is the recipient the fault false-cert=Burn signs: the same for all who have it.
var falseBurnTo = common.Address{19: 0xfa}

// BurnStep signs the Burn of each of Token's requests from Custody's next withdrawal on, in order and in every state:
// paused or not and whatever the watchdog says (spec 7.4 step 1). The pipeline relays them to Custody strictly in
// order.
//
// The record is the archive's final one, so its depth counts from the head at which the archive first saw it. That
// is not below the block that made it, so nothing is signed earlier than allowed, and no history has to be read.
func BurnStep(ctx context.Context, e *Env) error {
	if _, ok := e.deepSeq(); !ok || e.Ten.Custody == nil || e.Ten.Token == nil || e.Records == nil {
		return nil
	}
	next, err := e.Ten.Custody.NextWithdrawalID(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	cursor, err := e.Store.Cursor(store.CurNextBurnToCertify)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if cursor, err = e.lift(ctx, store.CurNextBurnToCertify, cursor, next); err != nil {
		return err
	}
	// signing starts at what Custody shows; the cursor passes only what is deep or signed
	from := max(cursor, next)
	advancing := true
	requests := e.burnPages()
	start := e.Clock.Now()
	// a record that left Token may have to be replayed: the budget is checked between them
	for id := from; id-from < burnScan && e.Clock.Now().Sub(start) <= stepBudget; id++ {
		rec, err := e.Records.Get(ctx, archive.Burns, id)
		// one being replayed, or not yet confirmed, is waited for at this id
		if errors.Is(err, archive.ErrNotFound) || errors.Is(err, archive.ErrNotFinal) ||
			errors.Is(err, archive.ErrReplaying) || errors.Is(err, archive.ErrUnverified) {
			return nil
		}
		if err != nil {
			return e.archiveError(err, id)
		}
		if rec.Burn == nil || !e.Health.SafeToSign(rec.Seq) {
			return nil
		}
		b := *rec.Burn
		live, found, err := requests.get(ctx, id)
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		if found && !sameBurn(live, b) {
			e.alarm(AlarmBurnDiffers, "critical", true, "withdrawalId", id, "error", "Token shows another request")
			return nil
		}
		if e.Faults.Arg(faults.FalseCert) == cert.Burn.Name() {
			b.To = falseBurnTo
		}
		f, err := cert.NewBurn(b.ID, b.Kind, b.From, b.To, b.Amount, b.CreditsTo, b.Fallback)
		if err != nil {
			e.alarm(AlarmBurnDiffers, "critical", true, "withdrawalId", id, "error", err)
			return nil
		}
		err = e.Pipe.Sign(ctx, pipeline.Item{Fact: f, Seq: rec.Seq, Targets: []cert.Target{cert.TargetCustody},
			Strict: true})
		switch {
		case errors.Is(err, store.ErrConflict):
			e.alarm(AlarmCertConflict, "withdrawalId", id, "error", err)
			return nil
		case errors.Is(err, pipeline.ErrQueueFull):
			return nil
		case err != nil:
			return fmt.Errorf("loops: burn %d: %w", id, err)
		}
		// a withheld one is not signed: the cursor stays for it
		_, signed, err := e.signed(cert.Burn, strconv.FormatUint(id, 10))
		if err != nil {
			return err
		}
		if advancing = advancing && signed && id == cursor; advancing {
			cursor = id + 1
			if err := e.Store.SetCursor(store.CurNextBurnToCertify, cursor); err != nil {
				return fmt.Errorf("loops: %w", err)
			}
		}
	}
	return nil
}

// sameBurn reports that two requests are the same in every field a certificate or a claim takes.
func sameBurn(a, b contracts.BurnRecord) bool {
	a.TimeMs, b.TimeMs = 0, 0
	return a == b
}

// archiveError raises the critical alarms of an archive that cannot give a record.
func (e *Env) archiveError(err error, id uint64) error {
	switch {
	case errors.Is(err, archive.ErrArchiveGap):
		e.alarm(archive.AlarmArchiveGap, "critical", true, "id", id, "error", err)
	case errors.Is(err, archive.ErrRebuildMismatch):
		e.alarm(archive.AlarmRebuildMismatch, "critical", true, "id", id, "error", err)
	}
	return fmt.Errorf("loops: record %d: %w", id, err)
}
