package loops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	// The hard caps of Token on an order (spec 5.5.3), in 10^-6 csUSDC; its fee is at most maxOrderFee plus 1 %
	// of the order.
	maxOrderFee   = 2_000_000
	maxConversion = 100_000_000
	// orderScan bounds the ids one MintOrderStep looks at.
	orderScan    = 4096
	orderPage    = 100
	historyPages = 100
)

// MintOrderStep signs each of Mint's order records once it is deep, exactly as Mint shows it (plan Decision 26), and
// relays it to Token through the pipeline, which holds it while Token is paused and while the id is beyond Token's
// window. Every order is archived at first deep sight; one Mint no longer holds is signed from there.
func MintOrderStep(ctx context.Context, e *Env) error {
	deep, ok := e.deepSeq()
	if !ok || e.Ten.Mint == nil || e.Ten.Token == nil {
		return nil
	}
	next, err := e.Store.Cursor(store.CurNextOrderToCertify)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	applied, err := e.Ten.Token.OrdersApplied(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	// credited: nobody needs a signature for these. The cursor passes them once that reading is deep.
	if next, err = e.lift(ctx, store.CurNextOrderToCertify, next, applied.MintedBelow); err != nil {
		return err
	}
	first := max(next, applied.MintedBelow)
	below, err := e.Ten.Mint.MintedBelow(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	end := min(below+depositWindow, first+orderScan)
	held := map[uint64]contracts.OrderRecord{}
	for from := first; from < end; from += orderPage {
		page, err := e.Ten.Mint.OrdersFrom(ctx, from, orderPage)
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		for _, o := range page {
			held[o.DepositID] = o
		}
	}

	// the orders to sign: not signed yet, archived or with their block found now
	var open []uint64
	var search []uint64
	signed := map[uint64]bool{}
	// recovered are the blocks of the orders Mint evicted, as the archive has them
	recovered := map[uint64]int64{}
	records := e.mintPages()
	for id := first; id < end; id++ {
		if _, ok, err := e.signed(cert.MintOrder, strconv.FormatUint(id, 10)); err != nil {
			return err
		} else if ok {
			signed[id] = true
			continue
		}
		_, _, final, archived, err := e.Store.Record("orders", id)
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		_, have := held[id]
		switch {
		case archived && final:
			open = append(open, id)
		case have:
			open = append(open, id)
			search = append(search, id)
		case id < below:
			// either not minted or evicted before this relayer saw it
			rec, err := records.record(ctx, id)
			if err != nil {
				return fmt.Errorf("loops: %w", err)
			}
			if rec.Status == 0 {
				continue
			}
			o, seq, err := e.evictedOrder(ctx, id)
			switch {
			case errors.Is(err, errWait):
			case err != nil:
				return err
			case o != nil:
				held[id], recovered[id] = *o, seq
				open = append(open, id)
			}
		}
	}
	blocks, err := e.mintBlocks(ctx, search)
	if err != nil {
		return err
	}
	maps.Copy(blocks, recovered)
	for _, id := range open {
		o, have := held[id]
		done, stop, err := e.order(ctx, id, o, have, blocks[id], deep)
		if err != nil {
			return err
		}
		if stop {
			break
		}
		signed[id] = done
	}
	cursor := next
	for signed[cursor] {
		cursor++
	}
	if cursor > next {
		if err := e.Store.SetCursor(store.CurNextOrderToCertify, cursor); err != nil {
			return fmt.Errorf("loops: %w", err)
		}
	}
	return nil
}

// evictedOrder is the archived order of a deposit whose order Mint no longer lists (plan Decision 26), and a block at
// which Mint held it. errWait: the archive is still finding or confirming it. nil with no error: there is none, and
// order-missing stands.
func (e *Env) evictedOrder(ctx context.Context, id uint64) (*contracts.OrderRecord, int64, error) {
	if e.Records != nil {
		rec, err := e.Records.Get(ctx, archive.Orders, id)
		switch {
		case errors.Is(err, archive.ErrReplaying), errors.Is(err, archive.ErrUnverified),
			errors.Is(err, archive.ErrNotFinal):
			return nil, 0, errWait
		case errors.Is(err, archive.ErrNotFound):
		case err != nil:
			return nil, 0, fmt.Errorf("loops: archived order %d: %w", id, err)
		case rec.Order != nil && rec.Order.DepositID == id && rec.Final:
			return rec.Order, rec.Seq, nil
		}
	}
	e.alarm(AlarmOrderMissing, "depositId", id)
	return nil, 0, nil
}

// mintBlocks finds, for each deposit id of ids, the block of the state transaction of its successful mint call (plan
// Decision 8). An id without one is left out: it waits.
//
// Strangers can put as many rows as they like above a mint. Half of the pages read the newest rows; the others go on,
// call after call, from where the last one stopped. New rows push the old ones down, so none is passed over.
func (e *Env) mintBlocks(ctx context.Context, ids []uint64) (map[uint64]int64, error) {
	out := map[uint64]int64{}
	offset, short := int64(0), false
	// the answers of state rows whose call is below what was read: kept while the search goes on from where it stopped
	if e.mintOffset == 0 || e.mintAnswers == nil || len(e.mintAnswers) > historyPages*orderPage {
		e.mintAnswers = map[credits.TxID]string{}
	}
	read := func(pages int) error {
		for ; pages > 0 && !short && len(out) < len(ids); pages-- {
			rows, err := e.Chain.ContractTxs(ctx, e.mintAddress(), offset, orderPage)
			if err != nil {
				return fmt.Errorf("loops: history of Mint: %w", err)
			}
			for _, r := range rows {
				// a batch call's answer says which of its entries it applied, and only its state row carries it; that
				// row is the newer one and is read first
				if r.Kind == credits.KindState {
					if r.Success && r.Return != "" {
						e.mintAnswers[r.StartTx] = r.Return
					}
					continue
				}
				answer := e.mintAnswers[r.ID]
				delete(e.mintAnswers, r.ID)
				for _, x := range contracts.AppliedEntries(cert.TargetMint, r, answer) {
					if x.Type != cert.Mint || x.Report {
						continue
					}
					if id, err := strconv.ParseUint(x.ID, 10, 64); err == nil && slices.Contains(ids, id) {
						out[id] = r.StateTx.Seq
					}
				}
			}
			offset += int64(len(rows))
			short = len(rows) < orderPage
		}
		return nil
	}
	if err := read(historyPages / 2); err != nil {
		return nil, err
	}
	offset = max(offset, e.mintOffset)
	if err := read(historyPages - historyPages/2); err != nil {
		return nil, err
	}
	e.mintOffset = offset
	if short || len(out) == len(ids) {
		e.mintOffset = 0
	}
	return out, nil
}

// order archives and signs the order of id: o as Mint holds it (have), else as archived. done means it is signed;
// stop that the pipeline takes no more.
func (e *Env) order(ctx context.Context, id uint64, o contracts.OrderRecord, have bool, seq, deep int64) (done,
	stop bool, err error) {
	raw, archivedSeq, final, archived, err := e.Store.Record("orders", id)
	if err != nil {
		return false, false, fmt.Errorf("loops: %w", err)
	}
	if archived && final {
		var old contracts.OrderRecord
		if err := json.Unmarshal(raw, &old); err != nil || old.DepositID != id {
			return false, false, fmt.Errorf("loops: archived order %d: %w", id, errors.Join(store.ErrCorrupt, err))
		}
		if have && old != o {
			e.alarm(AlarmOrderDiffers, "depositId", id, "error", "not the order archived")
			return false, false, nil
		}
		o, seq = old, archivedSeq
	} else if !have || seq == 0 {
		return false, false, nil
	}
	if seq > deep || !e.Health.SafeToSign(seq) {
		return false, false, nil
	}
	if !(archived && final) {
		data, err := json.Marshal(o)
		if err != nil {
			return false, false, fmt.Errorf("loops: %w", err)
		}
		if err := e.Store.PutRecord("orders", id, data, seq, true); err != nil {
			return false, false, fmt.Errorf("loops: %w", err)
		}
	}
	// while two data are claimed for the id, its order is not signed
	if m := e.View.MintMismatch; !e.CanSign(cert.MintOrder, false) || m != nil && m.DepositID == id {
		return false, false, nil
	}
	raw, ok, err := e.Store.Report(depositReport(id))
	if err != nil {
		return false, false, fmt.Errorf("loops: %w", err)
	}
	if !ok {
		return false, false, nil // the deposit is not final here yet
	}
	var d deposit
	if err := json.Unmarshal(raw, &d); err != nil {
		return false, false, fmt.Errorf("loops: deposit %d: %w", id, errors.Join(store.ErrCorrupt, err))
	}
	if why := orderDiffers(o, d); why != "" {
		e.alarm(AlarmOrderDiffers, "depositId", id, "error", why)
		return false, false, nil
	}
	f, err := cert.NewMintOrder(o.DepositID, o.To, o.Net, o.Fee, o.Conversion, o.MaxCsPrice)
	if err != nil {
		e.alarm(AlarmOrderDiffers, "depositId", id, "error", err)
		return false, false, nil
	}
	err = e.Pipe.Sign(ctx, pipeline.Item{Fact: f, Seq: seq, Targets: []cert.Target{cert.TargetToken}})
	switch {
	case errors.Is(err, store.ErrConflict):
		e.alarm(AlarmCertConflict, "depositId", id, "error", err)
		return false, false, nil
	case errors.Is(err, pipeline.ErrQueueFull):
		return false, true, nil
	case err != nil:
		return false, false, fmt.Errorf("loops: mint order %d: %w", id, err)
	}
	// a withheld one is not signed: the cursor stays for it
	_, done, err = e.signed(cert.MintOrder, f.Key())
	return done, false, err
}

// orderDiffers is why the order cannot be that of the deposit, "" if it can: the parts add up to the amount, stay
// within Token's hard caps, and go to the depositor's creditsTo at its price.
func orderDiffers(o contracts.OrderRecord, d deposit) string {
	amount, err1 := strconv.ParseInt(d.Amount, 10, 64)
	price, err2 := strconv.ParseUint(d.MaxCsPrice, 10, 64)
	net, fee, conv := int64(o.Net), int64(o.Fee), int64(o.Conversion)
	switch {
	case err1 != nil || err2 != nil || amount <= 0 || amount > maxDeposit:
		return "deposit " + d.Amount
	case net < 0 || net > maxDeposit || fee < 0 || fee > maxOrderFee+amount/100 || conv < 0 || conv > maxConversion:
		return "a part above its cap"
	case net+fee+conv != amount: // cannot overflow: each part is bounded
		return "the parts do not add up to " + d.Amount
	case o.To != d.CreditsTo || o.To == [32]byte{}:
		return "another recipient"
	case o.MaxCsPrice != cert.ClampMaxPrice(price):
		return "another maxCsPrice"
	}
	return ""
}
