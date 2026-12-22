package loops

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// The FalseClaim duty (Decision 29): each false claim Custody records is certified to Bonds, which slashes the bond of
// the key, and an appealed slash nobody upheld is returned after 60 days.

const (
	// alarmSlashWithheld: a false claim is older than relay_lag_alarm and Bonds has not taken it.
	alarmSlashWithheld = "slash-withheld"
	// AlarmFalseClaimDiffers: Custody or the archive contradicts a false claim; it is not signed.
	AlarmFalseClaimDiffers = "false-claim-differs"
	falseClaimTurn         = "falseclaim-turn"
	// falseClaimsAStep bounds the records one step looks at, in turn, and returnsAStep the bonds.
	falseClaimsAStep, returnsAStep = 64, 64
	returnMs                       = 60 * 86_400_000
)

type falseTurn struct {
	Next   uint64 `json:"next"`
	Wallet int    `json:"wallet"`
}

// FalseClaimStep signs the FalseClaim of each record of Custody Bonds has not taken, relaying the key's Bind first
// where Bonds lacks it (without it Bonds answers state, and the relay is tried again), and calls returnSlash where the
// appeal ran out. A record Custody evicted comes from the archive, checked by replay. Slashing lowers risk, so no
// watchdog failure stops it.
func FalseClaimStep(ctx context.Context, e *Env) error {
	if e.Ten.Custody == nil || e.Ten.Bonds == nil {
		return nil
	}
	history, err := e.signerHistory(ctx)
	if err != nil {
		return err
	}
	var turn falseTurn
	if err := e.load(falseClaimTurn, &turn); err != nil {
		return err
	}
	errs := []error{e.certifyFalseClaims(ctx, history, &turn)}
	errs = append(errs, e.returnSlashes(ctx, history, &turn), e.save(falseClaimTurn, turn))
	return errors.Join(errs...)
}

func (e *Env) certifyFalseClaims(ctx context.Context, history []contracts.HistoryRec, turn *falseTurn) error {
	// each false claim marks one key of the history, and their ids are sequential
	count := uint64(0)
	for _, h := range history {
		if h.Marked {
			count++
		}
	}
	cursor, err := e.Store.Cursor(store.CurNextFalseClaimToCertify)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if cursor >= count {
		return nil
	}
	if turn.Next < cursor || turn.Next >= count {
		turn.Next = cursor
	}
	var errs []error
	// cursor is the first id Bonds has not taken; it only passes a contiguous run
	for range min(count-cursor, falseClaimsAStep) {
		id := turn.Next
		done, err := e.certifyFalseClaim(ctx, id, history)
		if err != nil {
			errs = append(errs, fmt.Errorf("false claim %d: %w", id, err))
		}
		if done && id == cursor {
			cursor++
			if err := e.Store.SetCursor(store.CurNextFalseClaimToCertify, cursor); err != nil {
				return errors.Join(append(errs, fmt.Errorf("loops: %w", err))...)
			}
		}
		if turn.Next++; turn.Next >= count {
			turn.Next = cursor
		}
		if turn.Next >= count || ctx.Err() != nil {
			break
		}
	}
	return errors.Join(errs...)
}

// falseRecord is record id with a block that already held it; ok is false while it is not at hand.
func (e *Env) falseRecord(ctx context.Context, id uint64) (contracts.FalseClaimRec, int64, bool, error) {
	rec, kept, err := e.Ten.Custody.FalseClaim(ctx, id)
	if err != nil {
		return rec, 0, false, fmt.Errorf("loops: %w", err)
	}
	if kept {
		seq, err := e.seenFalseClaim(ctx, rec)
		return rec, seq, err == nil, err
	}
	if e.Records == nil {
		return rec, 0, false, nil
	}
	a, err := e.Records.Get(ctx, archive.FalseClaims, id)
	switch {
	case errors.Is(err, archive.ErrNotFinal), errors.Is(err, archive.ErrReplaying),
		errors.Is(err, archive.ErrUnverified), errors.Is(err, archive.ErrNotFound):
		e.log().Warn("evicted false claim not at hand", "falseId", id, "error", err)
		return rec, 0, false, nil
	case err != nil:
		return rec, 0, false, e.archiveError(err, id)
	case a.FalseClaim == nil || !a.Final:
		return rec, 0, false, nil
	}
	return *a.FalseClaim, a.Seq, true, nil
}

// seenFalseClaim is the node's head when the record was first read as it is now.
func (e *Env) seenFalseClaim(ctx context.Context, rec contracts.FalseClaimRec) (int64, error) {
	info, err := e.Chain.Sync(ctx)
	if err != nil {
		return 0, fmt.Errorf("loops: %w", err)
	}
	key := "falseclaim-seen/" + strconv.FormatUint(rec.FalseID, 10)
	hash := rec.Fact().StructHash(e.bridge())
	var s seen
	if err := e.load(key, &s); err != nil {
		return 0, err
	}
	if s.Hash != hash || s.Seq <= e.Health.LastUncertain {
		s = seen{info.LastBlock, hash}
		if err := e.save(key, s); err != nil {
			return 0, err
		}
	}
	return s.Seq, nil
}

// certifyFalseClaim signs record id when it is due; done: Bonds has taken it.
func (e *Env) certifyFalseClaim(ctx context.Context, id uint64, history []contracts.HistoryRec) (bool, error) {
	key := strconv.FormatUint(id, 10)
	taken, err := e.Ten.Bonds.CertDone(ctx, cert.FalseClaim, key)
	if err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	if taken.State != "none" {
		return true, nil
	}
	rec, seq, ok, err := e.falseRecord(ctx, id)
	if err != nil || !ok {
		return false, err
	}
	if rec.FalseID != id {
		e.alarm(AlarmFalseClaimDiffers, "critical", true, "falseId", id, "answered", rec.FalseID)
		return false, nil
	}
	if e.View.NowMs-int64(rec.ProvedAt) >= e.Cfg.Relayer.RelayLagAlarm.Duration.Milliseconds() {
		e.alarm(alarmSlashWithheld, "critical", true, "falseId", id, "signer", rec.Signer)
	}
	if _, signed, err := e.signed(cert.FalseClaim, key); err != nil || signed {
		return false, err
	}
	recorded, found, err := e.Ten.Custody.FalseClaimOf(ctx, rec.Signer)
	if err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	if !found || recorded != id {
		e.alarm(AlarmFalseClaimDiffers, "critical", true, "falseId", id, "signer", rec.Signer, "recorded", recorded)
		return false, nil
	}
	if deep, ok := e.deepSeq(); !ok || seq > deep {
		return false, nil
	}
	// a Bind that cannot be relayed does not hold the certificate back: Bonds answers state and is asked again
	bindErr := e.bindSigner(ctx, history, rec)
	err = e.Pipe.Sign(ctx, pipeline.Item{Fact: rec.Fact(), Seq: seq, Targets: []cert.Target{cert.TargetBonds}})
	if errors.Is(err, store.ErrConflict) {
		e.alarm(AlarmCertConflict, "falseId", id, "error", err)
		return false, bindErr
	}
	return false, errors.Join(bindErr, err)
}

// bindSigner relays to Bonds the Bind of rec's key, where Registry has one and Bonds lacks it.
func (e *Env) bindSigner(ctx context.Context, history []contracts.HistoryRec, rec contracts.FalseClaimRec) error {
	i := slices.IndexFunc(history, func(h contracts.HistoryRec) bool { return h.Signer == rec.Signer })
	if i < 0 {
		return nil
	}
	if _, bound, err := e.Ten.Bonds.Key(ctx, rec.Signer); err != nil || bound {
		return err
	}
	b, err := e.findBind(ctx, history[i].NodeWallet, rec.Signer)
	if err != nil || b == nil {
		if err != nil {
			err = fmt.Errorf("loops: Bind of 0x%s: %w", hex.EncodeToString(rec.Signer[:]), err)
		}
		return err
	}
	return e.relayBind(ctx, b.relayer, b.index)
}

type foundBind struct {
	relayer contracts.Relayer
	index   int
	rec     contracts.BindRec
}

// findBind is the Bind Registry keeps of signer for node wallet, nil when it keeps none.
func (e *Env) findBind(ctx context.Context, wallet [32]byte, signer [20]byte) (*foundBind, error) {
	if e.Ten.Registry == nil {
		return nil, errors.New("no Registry")
	}
	relayers, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range relayers {
		if r.NodeWallet != wallet {
			continue
		}
		for k := min(r.Keys, maxRecordKeys) - 1; k >= 0; k-- {
			b, ok, err := e.Ten.Registry.Bind(ctx, r.ID, k)
			if err != nil {
				return nil, err
			}
			if ok && b.EvmSigner == signer {
				return &foundBind{r, k, b}, nil
			}
		}
	}
	return nil, nil
}

// returnSlashes calls returnSlash on the appealed slashes nobody upheld in 60 days, a bounded number of bonds in turn.
func (e *Env) returnSlashes(ctx context.Context, history []contracts.HistoryRec, turn *falseTurn) error {
	var wallets [][32]byte
	for _, h := range history {
		if !slices.Contains(wallets, h.NodeWallet) {
			wallets = append(wallets, h.NodeWallet)
		}
		// Bonds may hold the key on another wallet than the sets named
		if h.Marked {
			k, ok, err := e.Ten.Bonds.Key(ctx, h.Signer)
			if err != nil {
				return fmt.Errorf("loops: %w", err)
			}
			if ok && !slices.Contains(wallets, k.NodeWallet) {
				wallets = append(wallets, k.NodeWallet)
			}
		}
	}
	if len(wallets) == 0 {
		return nil
	}
	var errs []error
	for range min(len(wallets), returnsAStep) {
		turn.Wallet %= len(wallets)
		errs = append(errs, e.returnSlash(ctx, wallets[turn.Wallet]))
		turn.Wallet++
		if ctx.Err() != nil {
			break
		}
	}
	return errors.Join(errs...)
}

func (e *Env) returnSlash(ctx context.Context, wallet [32]byte) error {
	bond, ok, err := e.Ten.Bonds.Bond(ctx, wallet)
	if err != nil || !ok || bond.SlashID < 0 {
		return err
	}
	id := uint64(bond.SlashID)
	s, ok, err := e.Ten.Bonds.Slash(ctx, id)
	// an upheld slash's appealAt is the uphold's time, so Upheld is read first
	if err != nil || !ok || s.Upheld || s.AppealAt == 0 || s.ReserveLeft <= 0 ||
		e.View.NowMs < int64(s.AppealAt)+returnMs {
		return err
	}
	return e.attempt("returnslash/"+strconv.FormatUint(id, 10), func() error {
		return e.Ten.Bonds.ReturnSlash(ctx, id)
	})
}
