package loops

// The checks of the money (spec 7.5): I1, the claims against the records, the burns, the mints, the orders, the
// slashes and what this relayer signed.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	watchdogLedger = "watchdog/ledger"
	// wdPage is one page of a list getter.
	wdPage = 100
	// wdWindows bounds the log windows one run scans; a scan goes on from there in the next one.
	wdWindows = 200
	// wdPerRun bounds the single getter calls of one walk in one run.
	wdPerRun = 500
	// wdBad bounds the ids a failure names, and the entries of the bad lists that clear by themselves. Those that can
	// be accepted have no limit: each took a certificate to make.
	wdBad = 16
	// wdAged bounds the suspicions aged by id; when full, the oldest stay. Mint takes up to 4,096 ids above the vault
	// view at once, more than this: I1 is not judged while the applied mints of unseen deposits are more than the
	// lists take off.
	wdAged = 1024
	// signedKept is how long what this relayer signed is looked for. One run takes up four pages of signedPerRun records
	// of its store, one cap over certificates and claims, the newest and the older ones.
	signedKeptMs = 7 * 24 * 3_600_000
	signedPerRun = 50
	// signedStop is how many items in a row that cannot be read end a walk for the run: the node is not answering.
	signedStop = 3
	// signedUnreadFor is how long an item may stay unread before the check is incomplete.
	signedUnreadFor = 10 * time.Minute
	// queuePerRun bounds the new queue entries one run compares: far more than can be queued in a cycle.
	queuePerRun = 500
	queueChunk  = 50
	checkBeyond = "mint-beyond-deposits"
)

// wdLedger is what the money checks keep between runs.
type wdLedger struct {
	// NextRecord is Custody's next id to take up; Open are its records the vault has not paid.
	NextRecord uint64              `json:"nextRecord,omitempty"`
	Open       map[uint64]openRec  `json:"open,omitempty"`
	BadRecords map[uint64]falseRec `json:"badRecords,omitempty"` // of each of BadBurns
	BadBurns   map[uint64]string   `json:"badBurns,omitempty"`
	// SignAgain are the ids found good, or gone, whose claim the signing has to come back to. They are saved with that
	// correction and dropped once the cursor has moved back (signBack).
	SignAgain map[uint64]bool  `json:"signAgain,omitempty"`
	Evicted   map[uint64]int64 `json:"evicted,omitempty"` // amounts of unrecorded requests that have left Token
	// ClaimBlock is the next Polygon block of the claim events; BadClaims are claims without their record.
	ClaimBlock uint64              `json:"claimBlock,omitempty"`
	BadClaims  map[uint64]claimBad `json:"badClaims,omitempty"`

	// DepositBlock is the next block of the deposits; Deposits are those whose mint was not compared yet, by id the
	// struct hash of the Mint this relayer reads (zero: none takes it).
	DepositBlock uint64              `json:"depositBlock,omitempty"`
	Deposits     map[uint64][32]byte `json:"deposits,omitempty"`
	MintCursor   uint64              `json:"mintCursor,omitempty"`
	// GoodMints are the records from MintCursor on that were judged good at a safe depth: they are not read again.
	// MintUncertain is the newest uncertain block when they were last kept.
	GoodMints     map[uint64]goodMint `json:"goodMints,omitempty"`
	MintUncertain int64               `json:"mintUncertain,omitempty"`
	// MintReads is when each id from MintCursor on that is not in GoodMints was last read, and whether it had no record.
	MintReads  map[uint64]mintRead `json:"mintReads,omitempty"`
	BadMints   map[uint64]badMint  `json:"badMints,omitempty"`
	Unverified []uint64            `json:"unverified,omitempty"` // evicted mints of before this ledger, not compared
	// MintSince is the lowest id Mint had not minted when this ledger first read it: only an evicted mint below it may
	// stay unverified. A ledger made before it was kept has 0. MintNew marks a new ledger that has not read Mint yet.
	MintSince uint64 `json:"mintSince,omitempty"`
	MintNew   bool   `json:"mintNew,omitempty"`

	// SignedSeq and SignedClaim are where the walks of what was signed go on.
	SignedSeq   uint64                `json:"signedSeq,omitempty"`
	SignedClaim uint64                `json:"signedClaim,omitempty"`
	SignedRetry map[string]signedItem `json:"signedRetry,omitempty"` // those that could not be read
	// QueueNext is the first queue entry not yet compared; BadQueue the unpaid ones without their record, by entry.
	QueueNext uint64            `json:"queueNext,omitempty"`
	BadQueue  map[uint64]uint64 `json:"badQueue,omitempty"`
	// VaultNext is the vault's next deposit id at the last reading of I1.
	VaultNext uint64 `json:"vaultNext,omitempty"`
	// SlashFrom is where the matching of slashes goes on.
	SlashFrom uint64 `json:"slashFrom,omitempty"`
	// Beyond are the mints seen at or above the vault's next deposit id.
	Beyond    map[uint64]bool       `json:"beyond,omitempty"`
	BadSigned map[string]signedItem `json:"badSigned,omitempty"`

	NextOrder uint64          `json:"nextOrder,omitempty"`
	BadOrders map[uint64]bool `json:"badOrders,omitempty"`

	// Applied are the channels whose target applied what the source did not issue, by number (watchdog_applied.go);
	// Agreed the target's count when a channel last agreed; PayoutsDue the parts Exchange has not received, by key.
	Applied     map[uint64]appliedBad `json:"applied,omitempty"`
	Agreed      map[string]uint64     `json:"agreed,omitempty"`
	PayoutsDue  map[string]dueTerm    `json:"payoutsDue,omitempty"`
	PayoutsLook payoutsLook           `json:"payoutsLook"`
	// PayoutsGap and PayoutsBase are the parts never seen, and those of them set aside.
	PayoutsGap  payoutsGap `json:"payoutsGap"`
	PayoutsBase payoutsGap `json:"payoutsBase"`
	// Ids is the comparison id by id of each channel (watchdog_applied_ids.go).
	Ids map[string]*idsSeen `json:"ids,omitempty"`
	// AppliedSets is a difference between the copies of the signer set.
	AppliedSets setsBad `json:"appliedSets"`

	NextSlash uint64            `json:"nextSlash,omitempty"`
	Slashes   map[uint64]bool   `json:"slashes,omitempty"` // still to be matched with a record
	BadSlash  map[uint64]string `json:"badSlash,omitempty"`

	// DebitAcc is the fold of Exchange's debits below DebitNext; it is this relayer's own from DebitFrom on, and Token's
	// own end below, taken where the two differed. DebitGood is the counter of the last comparison, whose accumulator
	// was DebitGoodAcc. DebitAim is the end of Token still to be compared, DebitSeen the highest counter read of it, at
	// head DebitSeenHead. BadDebits are the ranges that differed, by their first id.
	DebitNext     uint64     `json:"debitNext,omitempty"`
	DebitAcc      [32]byte   `json:"debitAcc"`
	DebitFrom     uint64     `json:"debitFrom,omitempty"`
	DebitGood     uint64     `json:"debitGood,omitempty"`
	DebitGoodAcc  [32]byte   `json:"debitGoodAcc"`
	DebitAim      *debitMark `json:"debitAim,omitempty"`
	DebitSeen     uint64     `json:"debitSeen,omitempty"`
	DebitSeenHead int64      `json:"debitSeenHead,omitempty"`
	// DebitSince is the first run since the last comparison that had an end to compare. DebitCheck is the last end that
	// agreed at depth, DebitCand one that agreed and is not at depth yet. DebitShort is the head from which ranges have
	// been listed above Token's end.
	DebitSince int64               `json:"debitSince,omitempty"`
	DebitCheck *debitMark          `json:"debitCheck,omitempty"`
	DebitCand  *debitMark          `json:"debitCand,omitempty"`
	DebitShort int64               `json:"debitShort,omitempty"`
	BadDebits  map[uint64]badRange `json:"badDebits,omitempty"`
}

type openRec struct {
	Amount int64    `json:"amount"`
	Hash   [32]byte `json:"hash"`
}

type claimBad struct {
	Hash   [32]byte `json:"hash"` // zero when the claim could not be read
	Amount string   `json:"amount"`
	Queued bool     `json:"queued,omitempty"` // queued and not paid: its record stays in I1
	// Unknown had no open record: already paid, or never made. No later reading clears it.
	Unknown bool `json:"unknown,omitempty"`
}

type badMint struct {
	Minted [32]byte `json:"minted"`
	Own    [32]byte `json:"own"`
	// Why is how the order of an evicted mint differs from the deposit; Minted is then unknown.
	Why string `json:"why,omitempty"`
}

func (l *wdLedger) init() {
	if l.Open == nil {
		l.Open = map[uint64]openRec{}
	}
	if l.Beyond == nil {
		l.Beyond = map[uint64]bool{}
	}
	if l.SignedRetry == nil {
		l.SignedRetry = map[string]signedItem{}
	}
	if l.BadQueue == nil {
		l.BadQueue = map[uint64]uint64{}
	}
	if l.Evicted == nil {
		l.Evicted = map[uint64]int64{}
	}
	if l.BadSigned == nil {
		l.BadSigned = map[string]signedItem{}
	}
	if l.BadRecords == nil {
		l.BadRecords = map[uint64]falseRec{}
	}
	if l.BadBurns == nil {
		l.BadBurns = map[uint64]string{}
	}
	if l.SignAgain == nil {
		l.SignAgain = map[uint64]bool{}
	}
	if l.BadClaims == nil {
		l.BadClaims = map[uint64]claimBad{}
	}
	if l.Deposits == nil {
		l.Deposits = map[uint64][32]byte{}
	}
	if l.BadMints == nil {
		l.BadMints = map[uint64]badMint{}
	}
	if l.BadOrders == nil {
		l.BadOrders = map[uint64]bool{}
	}
	if l.Applied == nil {
		l.Applied = map[uint64]appliedBad{}
	}
	if l.Ids == nil {
		l.Ids = map[string]*idsSeen{}
	}
	if l.Agreed == nil {
		l.Agreed = map[string]uint64{}
	}
	if l.PayoutsDue == nil {
		l.PayoutsDue = map[string]dueTerm{}
	}
	if l.Slashes == nil {
		l.Slashes = map[uint64]bool{}
	}
	if l.BadSlash == nil {
		l.BadSlash = map[uint64]string{}
	}
	if l.BadDebits == nil {
		l.BadDebits = map[uint64]badRange{}
	}
}

func idList[V any](m map[uint64]V) string {
	s := ""
	for i, id := range sortedKeys(m) {
		if i > 0 {
			s += ","
		}
		s += dec(id)
	}
	return s
}

func claimHash(c eip712.Claim) (h [32]byte, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	return eip712.HashStruct(c), true
}

// sourceRecord is a record of a source contract that has left it, from the archive.
func (r *wdRun) sourceRecord(ctx context.Context, src archive.Source, id uint64) (archive.Record, error) {
	if r.e.Records == nil {
		return archive.Record{}, errors.New("loops: watchdog: no archive")
	}
	rec, err := r.e.Records.Get(ctx, src, id)
	if err != nil {
		return archive.Record{}, fmt.Errorf("loops: watchdog: %s %d: %w", src, id, err)
	}
	return rec, nil
}

// burnOf is Token's burn request id, from Token or the archive.
func (r *wdRun) burnOf(ctx context.Context, id uint64) (contracts.BurnRecord, error) {
	b, ok, err := r.e.Ten.Token.Burn(ctx, id)
	if err != nil || ok {
		return b, err
	}
	return r.archivedBurn(ctx, id)
}

// archivedBurn is a burn request that has left Token.
func (r *wdRun) archivedBurn(ctx context.Context, id uint64) (b contracts.BurnRecord, err error) {
	rec, err := r.sourceRecord(ctx, archive.Burns, id)
	if err == nil && rec.Burn == nil {
		err = fmt.Errorf("loops: watchdog: burn %d: empty archive record", id)
	}
	if err != nil {
		return b, err
	}
	return *rec.Burn, nil
}

// burnFrom is burnOf with Token's requests read by pages.
func (r *wdRun) burnFrom(ctx context.Context, requests *paged[contracts.BurnRecord],
	id uint64) (contracts.BurnRecord, error) {
	b, ok, err := r.e.shownBurn(ctx, requests, id, nil)
	if err != nil || ok {
		return b, err
	}
	return r.archivedBurn(ctx, id)
}

// checkCustody takes up Custody's new records and compares each with Token's burn request.
func (r *wdRun) checkCustody(ctx context.Context) ([]Failure, error) {
	e := r.e
	if e.Ten.Custody == nil || e.Ten.Token == nil {
		return nil, nil
	}
	err := r.ingest(ctx)
	r.custody = err == nil
	err = errors.Join(err, r.rereadBurns(ctx))
	var details map[string]string
	if bad := unaccepted(r, "burn-record-differs", r.l.BadBurns); len(bad) > 0 {
		details = summary(bad, func(ids map[uint64]bool) map[string]string {
			out := map[string]string{"ids": idList(ids)}
			for id := range ids {
				out[dec(id)] = r.l.BadBurns[id]
			}
			return out
		})
	}
	out, verr := r.verdictAt("burn-record-differs", true, details)
	return out, errors.Join(err, verr)
}

// ingest takes up Custody's records from NextRecord to its next id.
func (r *wdRun) ingest(ctx context.Context) error {
	e := r.e
	next, err := e.Ten.Custody.NextWithdrawalID(ctx)
	if err != nil {
		return err
	}
	burns, err := e.Ten.Token.NextWithdrawalID(ctx)
	if err != nil {
		return err
	}
	requests := e.burnPages()
	for r.l.NextRecord < next {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		from := r.l.NextRecord
		n := min(next-from, wdPage)
		page, err := e.Ten.Custody.WithdrawalsFrom(ctx, from, int(n))
		if err != nil {
			return err
		}
		byID := map[uint64]contracts.Withdrawal{}
		for _, w := range page {
			byID[w.ID] = w
		}
		for id := from; id < from+n; id++ {
			w, ok := byID[id]
			if id >= burns {
				// a record of a burn Token never had
				if !ok {
					return fmt.Errorf("loops: watchdog: Custody record %d is not shown", id)
				}
				r.bad(id, "no burn request: "+recordText(w), w, 0)
				r.l.NextRecord = id + 1
				continue
			}
			b, err := r.burnFrom(ctx, requests, id)
			if err != nil {
				return err
			}
			if !ok { // compacted: what it holds is what the request said
				w = contracts.Withdrawal{ID: id, Kind: b.Kind, From: b.From, To: b.To, CreditsTo: b.CreditsTo,
					Fallback: b.Fallback, Amount: b.Amount}
				if w.Hash, ok = claimHash(w.Claim()); !ok {
					return fmt.Errorf("loops: watchdog: burn %d: not a claim", id)
				}
			}
			if !asRequested(w, b) {
				r.bad(id, differs(w, b), w, int64(b.Amount))
			} else {
				r.l.Open[id] = openRec{int64(w.Amount), w.Hash}
			}
			r.l.NextRecord = id + 1
		}
	}
	return nil
}

// recordText and requestText are what an operator reads of a false record, and what its acceptance names.
func recordText(w contracts.Withdrawal) string {
	return fmt.Sprintf("record kind %d from %s to %s amount %d creditsTo %s fallback %s hash %s", w.Kind,
		base58.Encode(w.From[:]), w.To.Hex(), int64(w.Amount), base58.Encode(w.CreditsTo[:]), w.Fallback.Hex(),
		hexHash(w.Hash))
}

func differs(w contracts.Withdrawal, b contracts.BurnRecord) string {
	return fmt.Sprintf("differs from the burn request: %s; request kind %d from %s to %s amount %d creditsTo %s "+
		"fallback %s", recordText(w), b.Kind, base58.Encode(b.From[:]), b.To.Hex(), int64(b.Amount),
		base58.Encode(b.CreditsTo[:]), b.Fallback.Hex())
}

// asRequested says whether Custody's record is Token's burn request.
func asRequested(w contracts.Withdrawal, b contracts.BurnRecord) bool {
	h, ok := claimHash(w.Claim())
	return ok && h == w.Hash && w.Kind == b.Kind && w.From == b.From && w.To == b.To && w.Amount == b.Amount &&
		w.CreditsTo == b.CreditsTo && w.Fallback == b.Fallback
}

// rereadBurns reads the bad records again: one whose block was replaced is bad no more. One that cannot be read, or
// is not shown, stays.
func (r *wdRun) rereadBurns(ctx context.Context) error {
	e := r.e
	if len(r.l.BadBurns) == 0 {
		return nil
	}
	next, err := e.Ten.Custody.NextWithdrawalID(ctx)
	if err != nil {
		return err
	}
	for _, id := range inTurn(r.l.BadBurns, &e.burnsReread) {
		e.burnsReread = id + 1 // one that cannot be read holds back none
		if id >= next {        // the record's block was replaced: it is taken up again if it comes back
			r.l.SignAgain[id] = true
			delete(r.l.BadBurns, id)
			delete(r.l.BadRecords, id)
			delete(r.l.Open, id)
			r.l.NextRecord = min(r.l.NextRecord, next)
			continue
		}
		w, ok, err := e.Ten.Custody.Withdrawal(ctx, id)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		burns, err := e.Ten.Token.NextWithdrawalID(ctx)
		if err != nil {
			return err
		}
		if id >= burns {
			r.l.BadBurns[id], r.l.BadRecords[id] = "no burn request: "+recordText(w), falseRec{Leaf: w.Hash}
			continue
		}
		b, err := r.burnOf(ctx, id)
		if err != nil {
			return err
		}
		if asRequested(w, b) {
			r.l.SignAgain[id] = true
			delete(r.l.BadBurns, id)
			delete(r.l.BadRecords, id)
			if _, open := r.l.Open[id]; open {
				r.l.Open[id] = openRec{int64(w.Amount), w.Hash}
			}
		} else {
			r.l.BadBurns[id], r.l.BadRecords[id] = differs(w, b), falseRec{w.Hash, int64(b.Amount)}
		}
	}
	return nil
}

// rereadClaims matches the claims that did not match against the records as they are now.
func (r *wdRun) rereadClaims(ctx context.Context) error {
	for _, id := range inTurn(r.l.BadClaims, &r.e.claimsReread) {
		r.e.claimsReread = id + 1
		c := r.l.BadClaims[id]
		if c.Unknown {
			continue
		}
		w, ok, err := r.e.Ten.Custody.Withdrawal(ctx, id)
		if err != nil {
			return err
		}
		if !ok || c.Hash != w.Hash && (c.Hash != ([32]byte{}) || c.Amount != strconv.FormatInt(int64(w.Amount), 10)) {
			continue
		}
		delete(r.l.BadClaims, id)
		if !c.Queued {
			delete(r.l.Open, id)
		}
	}
	return nil
}

// bad keeps a Custody record that has no matching request; it stays in I1, as the vault would pay it.
func (r *wdRun) bad(id uint64, why string, w contracts.Withdrawal, own int64) {
	r.l.Open[id] = openRec{int64(w.Amount), w.Hash}
	r.l.BadBurns[id], r.l.BadRecords[id] = why, falseRec{w.Hash, own}
}

// claims takes up the vault's claim events up to the finalized block final.
func (r *wdRun) claims(ctx context.Context, final uint64) error {
	e := r.e
	window := max(e.Cfg.Polygon.LogWindow, 1)
	from := max(r.l.ClaimBlock, e.Cfg.Polygon.VaultDeployBlock)
	for n := 0; from <= final; n++ {
		if n == wdWindows || ctx.Err() != nil {
			return fmt.Errorf("%w: claim events at block %d of %d", errNotYet, from, final)
		}
		to := from + min(window-1, final-from)
		events, err := e.Vault.ClaimEvents(ctx, from, to)
		if err != nil {
			return e.evmError(err)
		}
		for _, ev := range events {
			r.claim(ev)
		}
		from = to + 1
		r.l.ClaimBlock = from
	}
	return nil
}

// claim matches one event with the record of its id (Decision 6). A paid record leaves I1.
func (r *wdRun) claim(ev evm.ClaimEvent) {
	rec, known := r.l.Open[ev.ID]
	var h [32]byte
	ok := false
	if ev.Claim != nil {
		h, ok = claimHash(*ev.Claim)
	}
	amount := ""
	if ev.Amount != nil {
		amount = ev.Amount.String()
	}
	match := known && (ok && h == rec.Hash || ev.Claim == nil && amount == strconv.FormatInt(rec.Amount, 10))
	switch {
	case !match:
		r.badClaim(ev.ID, claimBad{h, amount, ev.Queued, !known})
	case !ev.Queued:
		delete(r.l.Open, ev.ID)
	}
}

func (r *wdRun) badClaim(id uint64, c claimBad) {
	r.l.BadClaims[id] = c
}

// checkI1 is I1, and the claims and queued claims of the vault against Custody's records. The readings are taken in
// this order, so that a transfer in flight can only lower the sum: Custody's next id, the requests above it, the
// supply, then a finalized block not older than these, the vault and its claims at it.
func (r *wdRun) checkI1(ctx context.Context) ([]Failure, error) {
	e := r.e
	r.invariant = InvariantUnknown
	if e.Ten.Custody == nil || e.Ten.Token == nil {
		return nil, nil
	}
	if e.Vault == nil {
		return nil, errors.New("loops: watchdog: no vault")
	}
	if !r.custody {
		return nil, fmt.Errorf("%w: Custody's records are not taken up", errNotYet)
	}
	if !r.h.Synced {
		return nil, errors.New("loops: watchdog: the node is not in sync")
	}
	recorded, err := e.Ten.Custody.NextWithdrawalID(ctx)
	if err != nil {
		return nil, err
	}
	burns, err := e.Ten.Token.NextWithdrawalID(ctx)
	if err != nil {
		return nil, err
	}
	requests := map[uint64]int64{}
	for from := recorded; from < burns; from += wdPage {
		n := min(burns-from, wdPage)
		page, err := e.Ten.Token.BurnsFrom(ctx, from, int(n))
		if err != nil {
			return nil, err
		}
		for _, b := range page {
			requests[b.ID] = int64(b.Amount)
		}
		for id := from; id < from+n; id++ {
			if _, ok := requests[id]; ok {
				continue
			}
			// one that has left Token is read once: it is old, its block no longer changes
			amount, ok := r.l.Evicted[id]
			if !ok {
				// a usable page does not show it: the archive's first, which costs no read
				rec, held, err := e.kept(archive.Burns, id)
				if err != nil {
					return nil, err
				}
				var b contracts.BurnRecord
				if held && rec.Burn != nil {
					b = *rec.Burn
				} else if b, err = r.burnOf(ctx, id); err != nil {
					return nil, err
				}
				amount = int64(b.Amount)
				r.l.Evicted[id] = amount
			}
			requests[id] = amount
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	for id := range r.l.Evicted {
		if id < recorded {
			delete(r.l.Evicted, id)
		}
	}
	// read before the supply: what Token has applied of them is in it
	applied, err := r.appliedMints(ctx)
	if err != nil {
		return nil, err
	}
	supply, err := e.Ten.Token.TotalSupply(ctx)
	if err != nil {
		return nil, err
	}
	final, err := r.polygon(ctx)
	if err != nil {
		return nil, err
	}
	values, err := e.Vault.Values(ctx, final)
	if err != nil {
		return nil, e.evmError(err)
	}
	// every record a claim up to final may name was made before it: taken up first, so that its payment removes it
	if err := r.ingest(ctx); err != nil {
		return nil, err
	}
	if err := r.claims(ctx, final); err != nil {
		return nil, err
	}
	if err := r.rereadClaims(ctx); err != nil {
		return nil, err
	}

	lhs := int64(supply)
	// an accepted false record is owed as Token's request says, whatever its record is or was paid
	accepted := r.accepted(checkBurnRecord)
	for id := range accepted {
		lhs += r.l.BadRecords[id].Own
	}
	for id, rec := range r.l.Open {
		if id < recorded && !accepted[id] {
			lhs += rec.Amount
		}
	}
	for _, amount := range requests {
		lhs += amount
	}
	young, unjudged, err := r.youngMints(ctx, applied, values.NextDepositID)
	if err != nil {
		return nil, err
	}
	lhs -= young
	var out []Failure
	var errs []error
	var i1 map[string]string
	if lhs > int64(values.UserUsdc) || lhs < 0 {
		i1 = map[string]string{"sum": strconv.FormatInt(lhs, 10), "userUsdc": strconv.FormatInt(int64(values.UserUsdc), 10),
			"totalSupply": strconv.FormatInt(int64(supply), 10), "polygonBlock": dec(final)}
	}
	var f []Failure
	if unjudged {
		// neither a failure nor holding: a source that lags explains it, and ids of no deposit fail by
		// mint-beyond-deposits
		errs = append(errs, fmt.Errorf("%w: i1: more mints of unseen deposits than can be taken off", errNotYet))
	} else {
		f, err = r.verdictPolygon("i1", true, i1)
		out, errs = append(out, f...), append(errs, err)
	}
	switch {
	case unjudged:
	case i1 == nil:
		r.invariant = InvariantHolds
	case len(out) > 0:
		r.invariant = InvariantViolated
	}
	claims := unaccepted(r, "unknown-claim", r.l.BadClaims)
	if r.invariant != InvariantHolds { // an accepted loss holds only while it is covered
		for id := range r.l.BadClaims {
			claims[id] = true
		}
	}
	f, err = r.verdictIDs("unknown-claim", claims, 0, func(ids map[uint64]bool) map[string]string {
		return summary(ids, idDetails("ids"))
	})
	out, errs = append(out, f...), append(errs, err)
	// the queue is read last: it is one call an entry, and I1 does not wait for it
	behind, err := r.queue(ctx, final)
	queued := map[uint64]bool{}
	for _, id := range r.l.BadQueue {
		queued[id] = true
	}
	f, verr := r.verdictIDs("queue", queued, 0, idDetails("ids"))
	out, errs = append(out, f...), append(errs, verr)
	errs = append(errs, err)
	if behind {
		errs = append(errs, fmt.Errorf("%w: the queue at entry %d", errNotYet, r.l.QueueNext))
	}
	return out, errors.Join(errs...)
}

// idDetails are a failure's details of ids under key.
func idDetails(key string) func(map[uint64]bool) map[string]string {
	return func(ids map[uint64]bool) map[string]string { return map[string]string{key: idList(ids)} }
}

// appliedMints are the mint ids Token has applied from the vault's next deposit id of the last reading on, with room
// for a source that is now further behind.
func (r *wdRun) appliedMints(ctx context.Context) (a appliedIDs, err error) {
	e := r.e
	if e.Ten.Mint == nil {
		return a, nil
	}
	w, err := e.Ten.Token.OrdersApplied(ctx)
	if err != nil {
		return a, err
	}
	from := r.l.VaultNext - min(r.l.VaultNext, mintIds)
	from = max(from, w.MintedAbove-min(w.MintedAbove, wdAged))
	var out []uint64
	done := donePagesOf(e.Ten.Token, cert.MintOrder)
	for id := from; id < w.MintedAbove; id++ {
		if id >= w.MintedBelow {
			cd, err := done.done(ctx, id)
			if err != nil {
				return a, err
			}
			if cd.State != "applied" {
				continue
			}
		}
		out = append(out, id)
	}
	return appliedIDs{out, from, w.MintedBelow, w.MintedAbove}, nil
}

// appliedIDs are the applied mint ids read, from from on, and Token's window of them.
type appliedIDs struct {
	ids                []uint64
	from, below, above uint64
}

// cut says that applied ids at or above next are below what was read.
func (a appliedIDs) cut(next uint64) bool {
	return a.from > next && a.above > next && (a.below > next || a.from > a.below)
}

// youngMints is what Token added for the applied mints of deposits that the finalized block, whose next deposit id is
// next, does not have, those overdue (as in mint-beyond-deposits) left out: a source that lags explains them.
// more says that there are such mints the lists cannot take off.
func (r *wdRun) youngMints(ctx context.Context, applied appliedIDs, next uint64) (sum int64, more bool, err error) {
	r.l.VaultNext = next
	more = applied.cut(next)
	records := r.e.mintPages()
	for _, id := range applied.ids {
		if id < next {
			continue
		}
		a, ok := r.sight(checkBeyond, id)
		if ok && r.overdue(a) {
			continue
		}
		if !ok || !r.l.Beyond[id] && len(r.l.Beyond) >= wdAged {
			more = true
			continue
		}
		// only a mint Mint shows: an absent record would leave the watch
		rec, err := records.record(ctx, id)
		if err != nil {
			return 0, false, err
		}
		if rec.Status == 0 {
			continue
		}
		o, ok, err := r.e.Ten.Mint.Order(ctx, id)
		if err != nil {
			return 0, false, err
		}
		if ok {
			r.l.Beyond[id] = true // so that what is taken off is overdue at some point
			sum += int64(o.Net) + int64(o.Fee) + int64(o.Conversion)
		} else {
			more = true
		}
	}
	return sum, more, nil
}

// queue compares the queued claims with their records: each entry once, when it appears, and then only the bad ones
// again while they are unpaid. behind says that new entries are left for the next run.
func (r *wdRun) queue(ctx context.Context, final uint64) (behind bool, err error) {
	e := r.e
	bad := func(q evm.QueuedClaim) bool {
		h, ok := claimHash(q.Claim())
		rec, known := r.l.Open[q.ID]
		return !q.Paid && (!known || !ok || rec.Hash != h)
	}
	for _, index := range sortedKeys(r.l.BadQueue) {
		entries, _, err := e.Vault.QueueRange(ctx, index, 1, final)
		if err != nil {
			continue // it stays bad
		}
		if len(entries) == 0 || entries[0].Index != index || !bad(entries[0]) {
			delete(r.l.BadQueue, index)
		}
	}
	// read in parts, so that what was compared is kept if a later part cannot be read
	for read := 0; read < queuePerRun; {
		entries, tail, err := e.Vault.QueueRange(ctx, r.l.QueueNext, queueChunk, final)
		if err != nil {
			return false, e.evmError(err)
		}
		for _, q := range entries {
			if bad(q) {
				if len(r.l.BadQueue) >= wdBad {
					return false, nil // the position stays on it; the check fails as it is
				}
				r.l.BadQueue[q.Index] = q.ID
			}
			r.l.QueueNext = q.Index + 1
		}
		if len(entries) == 0 || r.l.QueueNext >= tail {
			return false, nil
		}
		read += len(entries)
	}
	return true, nil
}

// deposits takes up the deposits up to the finalized block final, with the Mint this relayer would sign of each.
func (r *wdRun) deposits(ctx context.Context, final uint64) error {
	e := r.e
	window := max(e.Cfg.Polygon.LogWindow, 1)
	from := max(r.l.DepositBlock, e.Cfg.Polygon.VaultDeployBlock)
	for n := 0; from <= final; n++ {
		if n == wdWindows || ctx.Err() != nil {
			return fmt.Errorf("%w: deposits at block %d of %d", errNotYet, from, final)
		}
		to := from + min(window-1, final-from)
		found, err := e.Polygon.Deposits(ctx, vaultAddress(e), from, to, window)
		if err != nil {
			return e.evmError(err)
		}
		for _, d := range found {
			f, err := mintFact(d, e.Faults.Has(faults.WrongMint))
			var h [32]byte
			if err == nil {
				h = f.StructHash(e.bridge())
			}
			r.l.Deposits[d.ID] = h
		}
		from = to + 1
		r.l.DepositBlock = from
	}
	return nil
}

// goodMint is a mint record judged good: its hash, and the node's head at the reading.
type goodMint struct {
	Hash [32]byte `json:"hash"`
	Head int64    `json:"head"`
}

// mintRead is one reading of a mint id: the node's time of it, and whether there was no record.
type mintRead struct {
	Ms     int64 `json:"ms"`
	Absent bool  `json:"absent,omitempty"`
}

const (
	// absenceHolds is for how long an id read without a record counts as covered, when a run's budget does not reach it.
	// The cost: on a slow node, a forged record in such a gap is seen up to these 2 minutes later.
	absenceHolds = 2 * time.Minute
	// mintSpan bounds the ids from the cursor on that one run orders.
	mintSpan = 1 << 16
)

// covers says whether the reading stands for one made now: an absence read before now, less than absenceHolds ago.
func (m mintRead) covers(now int64) bool {
	age := now - m.Ms
	return m.Absent && 0 <= age && age < absenceHolds.Milliseconds()
}

// checkMints compares Mint's records with the finalized deposits: no mint without one (mint-beyond-deposits) and none
// with other data (mint-hash), the open differing mints and the evicted records included. No mask is compared.
func (r *wdRun) checkMints(ctx context.Context) ([]Failure, error) {
	e := r.e
	if e.Ten.Mint == nil || e.Vault == nil {
		return nil, nil
	}
	var errs []error
	open, err := e.OpenMints()
	if err != nil {
		errs = append(errs, err)
	}
	for _, m := range open {
		if m.Minted != m.Own {
			r.l.BadMints[m.DepositID] = badMint{Minted: m.Minted, Own: m.Own}
		}
	}
	window, err := e.Ten.Mint.Window(ctx)
	if err != nil {
		return nil, err
	}
	if r.l.MintNew {
		r.l.MintSince, r.l.MintNew = window.MintedBelow, false
	}
	// no id from above on has a record: Mint raises it at every mint
	below, above := window.MintedBelow, window.MintedAbove
	cursor := r.l.MintCursor
	// a replaced block may have held another record: what was read from there on is read again
	if u := r.h.LastUncertain; u != r.l.MintUncertain {
		r.l.GoodMints, r.l.MintReads, r.l.MintUncertain = nil, nil, u
	}
	// an accepted one is passed by the cursor and still read, so that a change of it is seen
	accepted := r.accepted("mint-hash")
	// the ids that may have been minted, read before the deposits they are compared with
	records := map[uint64]contracts.MintRecord{}
	fresh := map[uint64]bool{} // read now, not remembered
	pages := e.mintPages()
	read := func(id uint64) error {
		rec, err := pages.record(ctx, id)
		if err == nil {
			records[id], fresh[id] = rec, true
			if r.l.MintReads == nil {
				r.l.MintReads = map[uint64]mintRead{}
			}
			r.l.MintReads[id] = mintRead{r.seenMs(), rec.Status == 0}
		}
		return err
	}
	// the highest first: a mint beyond the deposits shows there, however slow the node is
	if _, good := r.l.GoodMints[above-1]; above > cursor && !good {
		if err := read(above - 1); err != nil {
			errs = append(errs, err)
		}
	}
	// what is read is judged, so that a read that fails later, or the budget, does not lose it
	deadline, bounded := ctx.Deadline()
	half := time.Until(deadline) / 2
	end := above
	if end > cursor && end-cursor > mintSpan {
		end = cursor + mintSpan
		errs = append(errs, fmt.Errorf("%w: mint records from %d of %d", errNotYet, end, above))
	}
	var due []uint64
	for id := cursor; id < end; id++ {
		if g, good := r.l.GoodMints[id]; good {
			records[id] = contracts.MintRecord{ID: id, Status: 1, Hash: g.Hash}
		} else if !fresh[id] {
			due = append(due, id)
		}
	}
	for _, id := range sortedKeys(r.l.BadMints) {
		if id < cursor {
			due = append(due, id)
		}
	}
	// those never read first, then those read longest ago: a run that the budget stops leaves the latest read
	slices.SortStableFunc(due, func(a, b uint64) int { return cmp.Compare(r.l.MintReads[a].Ms, r.l.MintReads[b].Ms) })
	start, stopped := time.Now(), false
	for i, id := range due {
		if len(records) >= wdPerRun && i > 0 || bounded && time.Since(start) > half {
			stopped = true
		}
		if stopped {
			m := r.l.MintReads[id]
			// one already listed below the cursor stays listed until its turn comes
			if _, bad := r.l.BadMints[id]; bad && id < cursor {
				continue
			}
			if !m.covers(r.seenMs()) {
				errs = append(errs, fmt.Errorf("%w: mint records at %d of %d", errNotYet, id, above))
				break
			}
			continue
		}
		if err := read(id); err != nil {
			errs = append(errs, err)
			break
		}
	}
	final, err := r.polygon(ctx)
	if err != nil {
		return nil, err
	}
	values, err := e.Vault.Values(ctx, final)
	if err != nil {
		return nil, e.evmError(err)
	}
	if err := r.deposits(ctx, final); err != nil {
		return nil, errors.Join(append(errs, err)...)
	}
	deep, haveDeep, err := e.deepTimeMs(ctx)
	if err != nil {
		errs = append(errs, err)
	}
	next := cursor
	unseen := false
	var uncompared []uint64 // evicted mints that could not be compared, and why the first
	var cannot error
	for _, id := range sortedKeys(records) {
		rec := records[id]
		own, known := r.l.Deposits[id]
		judged := rec.Status != 0
		switch {
		case rec.Status == 0:
			delete(r.l.Beyond, id)
		case id >= values.NextDepositID:
			judged = false // compared once the vault has the deposit
			if len(r.l.Beyond) < wdAged {
				r.l.Beyond[id] = true
			}
		case !known:
			// the vault has the deposit and no log of it was taken up: the logs were incomplete
			judged, unseen = false, true
			errs = append(errs, fmt.Errorf("%w: no deposit event of mint %d", errNotYet, id))
		case rec.Status == 1:
			if rec.Hash != own {
				delete(r.l.GoodMints, id)
				r.l.BadMints[id] = badMint{Minted: rec.Hash, Own: own}
			} else {
				delete(r.l.BadMints, id)
				if judged && fresh[id] && haveDeep && rec.TimeMs <= deep {
					if r.l.GoodMints == nil {
						r.l.GoodMints = map[uint64]goodMint{}
					}
					r.l.GoodMints[id] = goodMint{rec.Hash, r.h.Head}
				}
			}
		default: // evicted: the archived record holds what was minted, else the order does
			h, ok, err := r.archivedMint(id)
			switch {
			case err != nil:
				judged = false
				errs = append(errs, fmt.Errorf("%w: mint %d: %w", errNotYet, id, err))
			case !ok:
				why, err := r.compareEvicted(ctx, id)
				listed := r.l.BadMints[id]
				switch {
				case err == nil && why != "":
					if listed == (badMint{}) || listed.Why != "" {
						r.l.BadMints[id] = badMint{Own: own, Why: why}
					}
				case err == nil:
					if listed.Why != "" {
						delete(r.l.BadMints, id)
					}
				case errors.Is(err, errNoOrder):
					if !slices.Contains(r.l.Unverified, id) {
						r.l.Unverified = append(r.l.Unverified, id)
						r.l.Unverified = r.l.Unverified[max(0, len(r.l.Unverified)-wdBad):]
					}
				case listed != (badMint{}): // it fails as it is
				default:
					judged = false
					if uncompared = append(uncompared, id); cannot == nil {
						cannot = err
					}
				}
			case h != own:
				r.l.BadMints[id] = badMint{Minted: h, Own: own}
			}
		}
		// a record that is not yet deep stays in the walk: a replaced block can still change it
		if _, kept := r.l.GoodMints[id]; id == next && id < below && judged && (rec.Status != 1 || kept || accepted[id]) {
			next = id + 1
		}
	}
	r.l.MintCursor = next
	for id := range r.l.MintReads {
		// a listed one keeps when it was read, so that the longest unread goes first
		_, bad := r.l.BadMints[id]
		if _, good := r.l.GoodMints[id]; good || id < next && !bad {
			delete(r.l.MintReads, id)
		}
	}
	for id := range r.l.GoodMints {
		if id < next {
			delete(r.l.GoodMints, id)
		}
	}
	// one suspected leaves when its record is read again and is absent, or the vault has passed it
	// read again, after the vault's reading: not from the pages above
	later := e.mintPages()
	for _, id := range sortedKeys(r.l.Beyond) {
		if id < values.NextDepositID {
			delete(r.l.Beyond, id)
		} else if _, ok := records[id]; !ok {
			if rec, err := later.record(ctx, id); err != nil {
				errs = append(errs, err)
			} else if rec.Status == 0 {
				delete(r.l.Beyond, id)
			}
		}
	}
	for id := range r.l.Deposits {
		if _, bad := r.l.BadMints[id]; id < next && !bad {
			delete(r.l.Deposits, id)
		}
	}
	if unseen {
		r.l.DepositBlock = 0 // read the logs again
	}
	if cannot != nil {
		errs = append(errs, fmt.Errorf("%w: %d evicted mints not compared, mint %d: %w", errNotYet, len(uncompared),
			uncompared[0], cannot))
	}
	if shown := append(slices.Clone(r.l.Unverified), uncompared[:min(len(uncompared), wdBad)]...); len(shown) > 0 {
		e.alarm(AlarmMintUnverified, "depositIds", shown)
	}
	for id, m := range r.l.BadMints {
		if rec, ok := records[id]; ok && rec.Status == 1 && rec.Hash == m.Own {
			delete(r.l.BadMints, id) // the block that held the other data was replaced
		}
	}
	bad := unaccepted(r, "mint-hash", r.l.BadMints)
	a, err1 := r.verdictIDs(checkBeyond, r.l.Beyond, polygonWait, func(ids map[uint64]bool) map[string]string {
		return map[string]string{"depositIds": idList(ids), "nextDepositId": dec(values.NextDepositID)}
	})
	b, err2 := r.verdictIDs("mint-hash", bad, 0, func(failed map[uint64]bool) map[string]string {
		return summary(failed, func(ids map[uint64]bool) map[string]string {
			out := map[string]string{"depositIds": idList(ids)}
			for id := range ids {
				m := r.l.BadMints[id]
				minted := hexHash(m.Minted)
				if m.Why != "" {
					minted = "order: " + m.Why
				}
				out[dec(id)] = minted + " own " + hexHash(m.Own)
			}
			return out
		})
	})
	return append(a, b...), errors.Join(append(errs, err1, err2)...)
}

// errNoOrder is Mint answering that it holds no order of an id from before this ledger: it cannot be compared.
var errNoOrder = errors.New("loops: watchdog: Mint holds no order")

// compareEvicted compares a mint whose record has left Mint, and that no archived record shows, with this relayer's
// own deposit: by the order Mint holds, else by the one its history gives (not sought for a mint of before this
// ledger). why is how they differ, "" if they do not.
func (r *wdRun) compareEvicted(ctx context.Context, id uint64) (why string, err error) {
	e := r.e
	o, ok, err := e.Ten.Mint.Order(ctx, id)
	if err != nil {
		return "", err
	}
	if !ok {
		if id < r.l.MintSince {
			return "", errNoOrder
		}
		if e.Records == nil {
			return "", errors.New("loops: watchdog: Mint holds no order, and there is no archive")
		}
		rec, err := e.Records.Get(ctx, archive.Orders, id)
		if err != nil {
			return "", err
		}
		if rec.Order == nil || rec.Order.DepositID != id || !rec.Final {
			return "", errors.New("loops: watchdog: no final order in the history of Mint")
		}
		o = *rec.Order
	}
	raw, ok, err := e.Store.Report(depositReport(id))
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("loops: watchdog: the deposit is not kept yet")
	}
	var d deposit
	if err := json.Unmarshal(raw, &d); err != nil {
		return "", fmt.Errorf("loops: watchdog: deposit %d: %w", id, errors.Join(store.ErrCorrupt, err))
	}
	return orderDiffers(o, d), nil
}

// archivedMint is the hash of the archived record of a mint.
func (r *wdRun) archivedMint(id uint64) (h [32]byte, ok bool, err error) {
	raw, _, final, ok, err := r.e.Store.Record("mints", id)
	switch {
	case err != nil:
		return h, false, err
	case ok && !final:
		return h, false, errors.New("loops: watchdog: the archived record is not final")
	case !ok:
		// missing only from an archive that is complete up to it
		next, err := r.e.Store.Cursor(curNextMintToReport)
		if err == nil && next <= id {
			err = fmt.Errorf("loops: watchdog: the mints are archived up to %d", next)
		}
		return h, false, err
	}
	var rec contracts.MintRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return h, false, fmt.Errorf("loops: watchdog: mint %d: %w", id, err)
	}
	if rec.Status != 1 {
		return h, false, fmt.Errorf("loops: watchdog: mint %d: the archived record is not of a mint", id)
	}
	return rec.Hash, true, nil
}

// checkOrders: every order Token applied is one Mint holds, or held of a mint.
func (r *wdRun) checkOrders(ctx context.Context) ([]Failure, error) {
	e := r.e
	if e.Ten.Token == nil || e.Ten.Mint == nil {
		return nil, nil
	}
	done, err := e.Ten.Token.OrdersApplied(ctx)
	if err != nil {
		return nil, err
	}
	// held says whether Mint has the order of id or a mint record of it
	records := e.mintPages()
	// the record first: it is read by pages, and only an id with none needs its order read
	held := func(id uint64) (bool, error) {
		rec, err := records.record(ctx, id)
		if err != nil || rec.Status != 0 {
			return err == nil, err
		}
		_, ok, err := e.Ten.Mint.Order(ctx, id)
		return ok, err
	}
	for id, n := r.l.NextOrder, 0; id < done.MintedBelow; id, n = id+1, n+1 {
		if n == wdPerRun {
			err = fmt.Errorf("%w: orders at %d of %d", errNotYet, id, done.MintedBelow)
			break
		}
		ok, herr := held(id)
		if herr != nil {
			err = herr
			break
		}
		if !ok && len(r.l.BadOrders) < wdBad {
			r.l.BadOrders[id] = true
		}
		r.l.NextOrder = id + 1
	}
	// above the watermark only some are applied: getCertDone says which
	applied := donePagesOf(e.Ten.Token, cert.MintOrder)
	for id := done.MintedBelow; id < min(done.MintedAbove, done.MintedBelow+mintIds); id++ {
		cd, cerr := applied.done(ctx, id)
		if cerr != nil {
			err = errors.Join(err, cerr)
			continue
		}
		if cd.State == "none" || cd.State == "late" || cd.State == "stale" {
			continue
		}
		ok, herr := held(id)
		if herr != nil {
			err = errors.Join(err, herr)
			continue
		}
		if !ok && len(r.l.BadOrders) < wdBad {
			r.l.BadOrders[id] = true
		}
	}
	for id := range r.l.BadOrders {
		ok, herr := held(id)
		if herr != nil {
			err = errors.Join(err, herr)
			continue
		}
		if ok {
			delete(r.l.BadOrders, id)
		}
	}
	var details map[string]string
	if len(r.l.BadOrders) > 0 {
		details = map[string]string{"ids": idList(r.l.BadOrders)}
	}
	out, verr := r.verdictAt("order-differs", true, details)
	return out, errors.Join(err, verr)
}

// counterOf is the counter of the source end of channel of c.
func counterOf(ctx context.Context, c contracts.Common, channel string) (uint64, error) {
	ends, err := c.Channels(ctx)
	if err != nil {
		return 0, err
	}
	for _, end := range ends {
		if end.Channel == channel && end.Role == "source" {
			return end.Counter, nil
		}
	}
	return 0, fmt.Errorf("loops: watchdog: no channel %s", channel)
}

// checkSlashes is the reverse check of spec 7.5 (fabricated-slash): a slash made from a FalseClaim has that record in
// Custody or, once evicted there, in the archive. An eviction is never a failure; a replay in progress waits.
func (r *wdRun) checkSlashes(ctx context.Context) ([]Failure, error) {
	e := r.e
	if e.Ten.Bonds == nil || e.Ten.Custody == nil {
		return nil, nil
	}
	next, err := counterOf(ctx, e.Ten.Bonds, "slashes")
	if err != nil {
		return nil, err
	}
	var errs []error
	for n := 0; r.l.NextSlash < next && n < wdPerRun; n++ {
		r.l.Slashes[r.l.NextSlash] = true
		r.l.NextSlash++
	}
	if r.l.NextSlash < next {
		errs = append(errs, fmt.Errorf("%w: slashes at %d of %d", errNotYet, r.l.NextSlash, next))
	}
	// Custody's next false id is read after Bonds, so that a record of a slash seen is below it
	recorded, err := counterOf(ctx, e.Ten.Custody, "falseClaims")
	if err != nil {
		return nil, err
	}
	// from where the last run's budget ended, so that slow ones hold back none
	ids := sortedKeys(r.l.Slashes)
	first, _ := slices.BinarySearch(ids, r.l.SlashFrom)
	r.l.SlashFrom = 0
	for _, id := range slices.Concat(ids[first:], ids[:first]) {
		if ctx.Err() != nil {
			r.l.SlashFrom, errs = id, append(errs, ctx.Err())
			break
		}
		why, matched, err := r.matchSlash(ctx, id, recorded)
		switch {
		case err != nil:
			errs = append(errs, err)
			continue
		case why != "":
			r.l.BadSlash[id] = why
		case matched: // only a record read that matches clears it: one not shown stays bad
			delete(r.l.BadSlash, id)
		}
		// one without a record stays under watch
		if _, bad := r.l.BadSlash[id]; !bad && why == "" {
			delete(r.l.Slashes, id)
		}
	}
	var details map[string]string
	if bad := unaccepted(r, "fabricated-slash", r.l.BadSlash); len(bad) > 0 {
		details = summary(bad, func(ids map[uint64]bool) map[string]string {
			out := map[string]string{"slashIds": idList(ids)}
			for id := range ids {
				out[dec(id)] = r.l.BadSlash[id]
			}
			return out
		})
	}
	out, verr := r.verdictAt("fabricated-slash", true, details)
	return out, errors.Join(append(errs, verr)...)
}

// matchSlash is why slash id has no record, "" when it has one or needs none; matched when a record was read and is
// the slash's. getSlash shows the signer, the prover
// and the time of the slash: the record's withdrawal id and claim hash are nowhere in Bonds.
func (r *wdRun) matchSlash(ctx context.Context, id, recorded uint64) (why string, matched bool, err error) {
	e := r.e
	s, ok, err := e.Ten.Bonds.Slash(ctx, id)
	if err != nil || !ok || s.FalseID < 0 {
		return "", false, err // gone, or made without a FalseClaim
	}
	falseID := uint64(s.FalseID)
	about := func(what string) string {
		return fmt.Sprintf("falseId %d, signer %s, prover %x, slashed at %d: %s", falseID, s.Signer.Hex(), s.Prover,
			s.SlashedAt, what)
	}
	if falseID >= recorded {
		return about("Custody never recorded it"), false, nil
	}
	rec, ok, err := e.Ten.Custody.FalseClaim(ctx, falseID)
	if err != nil {
		return "", false, err
	}
	if !ok {
		a, err := r.sourceRecord(ctx, archive.FalseClaims, falseID)
		if errors.Is(err, archive.ErrReplaying) || errors.Is(err, archive.ErrUnverified) ||
			errors.Is(err, archive.ErrNotFinal) {
			return "", false, fmt.Errorf("%w: %w", errNotYet, err)
		}
		if err != nil {
			return "", false, err
		}
		if a.FalseClaim == nil {
			return "", false, fmt.Errorf("loops: watchdog: false claim %d: empty archive record", falseID)
		}
		rec = *a.FalseClaim
	}
	if rec.Signer != s.Signer || rec.Prover != s.Prover || rec.ProvedAt > s.SlashedAt {
		return about(fmt.Sprintf("another record: signer %s, prover %x, proved at %d", rec.Signer.Hex(), rec.Prover,
			rec.ProvedAt)), false, nil
	}
	return "", true, nil
}

// signedItem is a burn certificate or a claim this relayer signed.
type signedItem struct {
	Name  string   `json:"name"` // "b" or "w" and the id
	ID    uint64   `json:"id"`
	Claim bool     `json:"claim,omitempty"`
	Hash  [32]byte `json:"hash"`
	Since int64    `json:"since,omitempty"` // when it was first kept unread
	pos   uint64   // its place in the walk
}

// signedPage is a part of one walk of what was signed, the newest first. next is where the walk goes on once the whole
// part is compared, 0 at its end.
type signedPage struct {
	items []signedItem
	next  uint64
}

// signedBurns are the burns among the n certificates recorded before seq (0: the newest), signed since.
func (r *wdRun) signedBurns(seq uint64, n int, since int64) (p signedPage, err error) {
	certs, err := r.e.Store.CertsBefore(seq, n)
	if err != nil {
		return p, err
	}
	recent := false
	for _, c := range certs {
		recent = recent || c.AtMs >= since
		if c.Type != cert.Burn || c.Sig == ([65]byte{}) || c.AtMs < since || r.e.Ten.Token == nil {
			continue
		}
		if id, err := strconv.ParseUint(c.Key, 10, 64); err == nil {
			p.items = append(p.items, signedItem{Name: "b" + c.Key, ID: id, Hash: c.Hash, pos: c.Seq})
		}
	}
	if len(certs) == n && recent {
		p.next = certs[n-1].Seq
	}
	return p, nil
}

// signedClaims is signedBurns for the claims, whose ids are the order.
func (r *wdRun) signedClaims(below uint64, n int, since int64) (p signedPage, err error) {
	if below == 0 {
		below = math.MaxUint64
	}
	claims, err := r.e.Store.SignedBefore(below, n)
	if err != nil {
		return p, err
	}
	for _, s := range claims {
		if s.AtMs >= since && r.e.Ten.Custody != nil {
			p.items = append(p.items, signedItem{Name: "w" + dec(s.ID), ID: s.ID, Claim: true, Hash: s.ClaimHash, pos: s.ID})
		}
	}
	if len(claims) == n && len(p.items) > 0 {
		p.next = claims[n-1].ID
	}
	return p, nil
}

// signedSource reads the sources of what was signed, in parts of the records around the ids asked for.
type signedSource struct {
	r             *wdRun
	burns, claims uint64 // the sources' next ids
	seen          map[string]bool
}

// compare notes whether the source still holds x as signed: h is the hash of its record, kept false when it has none
// to show, which is no difference.
func (s *signedSource) compare(x signedItem, h [32]byte, kept bool) {
	l := &s.r.l
	s.seen[x.Name] = true
	delete(l.SignedRetry, x.Name)
	next := s.burns
	if x.Claim {
		next = s.claims
	}
	switch bad := x.ID >= next || kept && h != x.Hash; {
	case !bad:
		delete(l.BadSigned, x.Name)
	case len(l.BadSigned) < wdBad:
		l.BadSigned[x.Name] = x
	}
}

// read compares the items, a part of the source at a time, and alone the item whose part cannot be read. One that
// cannot be read alone is kept for later, so that it holds back none after it; stopAfter of them in a row (0: never), a
// full list or the end of the budget stop. done is how many of items, from the first, were compared or kept.
func (s *signedSource) read(ctx context.Context, items []signedItem, stopAfter int) (done int, err error) {
	e := s.r.e
	var errs []error
	failed := 0
	for ; done < len(items); done++ {
		x := items[done]
		next := s.burns
		if x.Claim {
			next = s.claims
		}
		switch {
		case s.seen[x.Name]:
			continue
		case x.ID >= next: // it left the source without a read
			s.compare(x, [32]byte{}, false)
			continue
		case ctx.Err() != nil:
			return done, errors.Join(append(errs, ctx.Err())...)
		}
		// the part starts at the lowest id asked for that it can hold with x
		low := x.ID
		for _, y := range items[done:] {
			if y.Claim == x.Claim && y.ID < low && x.ID-y.ID < wdPage {
				low = y.ID
			}
		}
		hashes, err := s.page(ctx, x.Claim, low)
		if err == nil {
			for _, y := range items[done:] {
				h, kept := hashes[y.ID]
				if y.Claim == x.Claim && !s.seen[y.Name] && (kept || y.ID >= low && y.ID-low < wdPage) {
					s.compare(y, h, kept)
				}
			}
			failed = 0
			continue
		}
		var h [32]byte
		var kept bool
		if x.Claim {
			var w contracts.Withdrawal
			w, kept, err = e.Ten.Custody.Withdrawal(ctx, x.ID)
			h = w.Hash
		} else {
			var b contracts.BurnRecord
			if b, kept, err = e.Ten.Token.Burn(ctx, x.ID); err == nil && kept {
				h = b.Fact().StructHash(e.bridge())
			}
		}
		if err == nil {
			s.compare(x, h, kept)
			failed = 0
			continue
		}
		errs = append(errs, err)
		kept0, known := s.r.l.SignedRetry[x.Name]
		if !known && len(s.r.l.SignedRetry) >= wdPage || ctx.Err() != nil {
			return done, errors.Join(errs...)
		}
		if x.Since = kept0.Since; !known {
			x.Since = e.Clock.Now().UnixMilli()
		}
		s.r.l.SignedRetry[x.Name] = x
		if failed++; failed == stopAfter {
			return done + 1, errors.Join(errs...)
		}
	}
	return done, errors.Join(errs...)
}

// page is the hashes of the source's records from id low on.
func (s *signedSource) page(ctx context.Context, claims bool, low uint64) (map[uint64][32]byte, error) {
	e := s.r.e
	out := map[uint64][32]byte{}
	if claims {
		page, err := e.Ten.Custody.WithdrawalsFrom(ctx, low, wdPage)
		for _, w := range page {
			out[w.ID] = w.Hash
		}
		return out, err
	}
	page, err := e.Ten.Token.BurnsFrom(ctx, low, wdPage)
	for _, b := range page {
		out[b.ID] = b.Fact().StructHash(e.bridge())
	}
	return out, err
}

// kept is where a walk goes on after done items of the part at are compared or kept.
func (p signedPage) kept(at uint64, done int) uint64 {
	switch {
	case done == len(p.items):
		return p.next
	case done > 0:
		return p.items[done-1].pos
	}
	return at
}

// checkSigned: a burn or a withdrawal this relayer signed is still in its source, as signed. One that is not was
// removed by a reorganisation. Each run compares the newest, which is what the run must complete, then those found
// bad, those that could not be read, and a further part of the older ones; what it does not look at keeps what was
// found of it.
func (r *wdRun) checkSigned(ctx context.Context) ([]Failure, error) {
	e := r.e
	s := &signedSource{r: r, seen: map[string]bool{}}
	var err error
	if e.Ten.Token != nil {
		if s.burns, err = e.Ten.Token.NextWithdrawalID(ctx); err != nil {
			return nil, err
		}
	}
	if e.Ten.Custody != nil {
		if s.claims, err = e.Ten.Custody.NextWithdrawalID(ctx); err != nil {
			return nil, err
		}
	}
	per := signedPerRun
	if e.signedPerRun > 0 {
		per = e.signedPerRun
	}
	since := e.Clock.Now().UnixMilli() - signedKeptMs
	burns, err := r.signedBurns(0, per, since)
	if err != nil {
		return nil, err
	}
	claims, err := r.signedClaims(0, per, since)
	if err != nil {
		return nil, err
	}
	var errs []error
	newest := slices.Concat(burns.items, claims.items)
	done, err := s.read(ctx, newest, signedStop)
	complete := done == len(newest) && !slices.ContainsFunc(newest, func(x signedItem) bool { return !s.seen[x.Name] })
	if !complete {
		errs = append(errs, err)
	}
	var again []signedItem
	for _, name := range sortedKeys(r.l.BadSigned) {
		again = append(again, r.l.BadSigned[name])
	}
	_, _ = s.read(ctx, again, 0) // one not read stays bad
	var retry []signedItem
	for _, name := range sortedKeys(r.l.SignedRetry) {
		retry = append(retry, r.l.SignedRetry[name])
	}
	if _, err := s.read(ctx, retry, 0); err != nil {
		e.alarm(AlarmWatchdogUnreadable, "check", "signed-burn-removed", "kept", len(r.l.SignedRetry), "error", err)
	}
	// at the start of a walk the newest are its first part
	if r.l.SignedSeq == 0 {
		if done >= len(burns.items) {
			r.l.SignedSeq = burns.next
		}
	} else {
		older, err := r.signedBurns(r.l.SignedSeq, per, since)
		if err != nil {
			return nil, err
		}
		n, _ := s.read(ctx, older.items, signedStop) // what is left is read by a later run
		r.l.SignedSeq = older.kept(r.l.SignedSeq, n)
	}
	if r.l.SignedClaim == 0 {
		if done == len(newest) {
			r.l.SignedClaim = claims.next
		}
	} else {
		older, err := r.signedClaims(r.l.SignedClaim, per, since)
		if err != nil {
			return nil, err
		}
		n, _ := s.read(ctx, older.items, signedStop)
		r.l.SignedClaim = older.kept(r.l.SignedClaim, n)
	}
	// one failed read is no more than that; an item unread for long, or no room for another, is not compared
	if len(r.l.SignedRetry) >= wdPage {
		errs = append(errs, fmt.Errorf("%w: %d signed items are not read", errNotYet, len(r.l.SignedRetry)))
	}
	for _, name := range sortedKeys(r.l.SignedRetry) {
		if e.Clock.Now().UnixMilli()-r.l.SignedRetry[name].Since > signedUnreadFor.Milliseconds() {
			errs = append(errs, fmt.Errorf("%w: signed %s is not read", errNotYet, name))
			break
		}
	}
	var details map[string]string
	if len(r.l.BadSigned) > 0 {
		details = map[string]string{"signed": strings.Join(sortedKeys(r.l.BadSigned), ",")}
	}
	out, verr := r.verdictAt("signed-burn-removed", true, details)
	return out, errors.Join(append(errs, verr)...)
}
