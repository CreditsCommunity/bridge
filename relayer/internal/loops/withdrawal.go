package loops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/merkle"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	// AlarmStoredHash is a Custody record whose hash is not that of its claim.
	AlarmStoredHash = "stored-hash"
	// AlarmWithdrawalGone is an unclaimed withdrawal Custody keeps neither the record nor a bucket root of, when it is
	// put aside to be verified against the fold root.
	AlarmWithdrawalGone = "withdrawal-gone"

	// delayThreshold is the net amount from which a single pause holds a withdrawal back (Token and the vault).
	delayThreshold = 1_000_000_000 // 1,000 USDC
	withdrawPage   = 64
	// withdrawScan bounds the ids one WithdrawalStep looks at.
	withdrawScan = 4096
	// bucketSize is the records of one of Custody's bucket roots.
	bucketSize = 256
	// falseClaimAhead is how far above Custody's next id a claim is false by its id alone.
	falseClaimAhead = 64

	tokenPauseSingle, tokenPauseFull = 1, 2
)

// falseClaimTo is the recipient of the false claim the colluders share.
var falseClaimTo = common.Address{19: 0xfc}

// errWait ends a step without an error: this id and the later ones wait.
var errWait = errors.New("loops: wait")

// mayRelease is what every step that lets USDC leave the vault requires: the node in sync with no uncertain block, and
// what ReleaseAllowed says.
func (e *Env) mayRelease() bool {
	_, deep := e.deepSeq()
	return deep && e.ReleaseAllowed()
}

// SuspicionOpen says that a comparison with Polygon is open: what lets USDC leave the vault waits (spec 7.5).
func (e *Env) SuspicionOpen() bool { return e.openSuspicion }

// SinglePause says that Token is paused once: what the vault would delay waits.
func (e *Env) SinglePause() bool { return e.View.TokenPause.Kind == tokenPauseSingle }

// delayedInAPause says that a withdrawal of kind and amount is one a single pause holds back.
func delayedInAPause(kind uint8, amount *big.Int) bool {
	return kind != 0 || amount.Cmp(big.NewInt(delayThreshold)) >= 0
}

// ReleaseAllowed is the part of it the verdict says: the watchdog passed, no suspicion is open, Token is not fully
// paused and Mint is not in mismatch.
func (e *Env) ReleaseAllowed() bool {
	return e.WatchdogOK && !e.openSuspicion && e.View.TokenPause.Kind != tokenPauseFull &&
		e.View.MintMismatch == nil && !e.withheldAll()
}

// releaseNow is asked right before USDC is sent: mayRelease of the step's own values, and again ReleaseAllowed of the
// verdict in force at this moment, which may be a newer one than the step began with. With none in force, nothing is
// sent. Depth and the node's health are the step's own reading: the verdict's belongs to the guard's watch, which
// its next run moves on.
func (e *Env) releaseNow() bool {
	if !e.verdictOK() || !e.mayRelease() {
		return false
	}
	if e.Current == nil {
		return true
	}
	current, ok := e.Current()
	if !ok {
		return false
	}
	x := *e
	x.lines = nil // no cycle of the log's ends here
	x.Adopt(current)
	return x.ReleaseAllowed()
}

// WithdrawalStep signs the vault Claim of each of Custody's withdrawal records (spec 7.4): only of a record that is
// Token's own burn request and whose hash is that of the claim, once it is deep, and written to the store first. One
// the vault shows claimed at the finalized block is skipped. A mismatch stops at its id. During a pause by one relayer
// only withdrawals below delayThreshold are signed; the others are left for after it.
//
// The cursor is the lowest id not done with. What Custody has compacted above it never holds back the records Custody
// keeps in full: those are signed from the first kept id on, and the compacted ones after them. A compacted id is
// verified against its bucket's root; once the bucket is folded, against the fold root, and until that can be done it
// is kept in a bounded list, which is retried, and the cursor goes past it.
//
// A claim signed with a former key of this relayer is signed again, the same one (resignClaims).
//
// The depth of a record counts from the head at which this relayer first saw it, kept in the store. That is not below
// the block of the relay that made it, so nothing is signed earlier than allowed; unlike a search of Custody's
// history it also holds for a relay made through another contract, which Custody's history does not show.
func WithdrawalStep(ctx context.Context, e *Env) error {
	if !e.mayRelease() || e.Ten.Custody == nil || e.Ten.Token == nil {
		return nil
	}
	if e.Cfg.Polygon.ChainID == 0 || vaultAddress(e) == (common.Address{}) {
		return nil
	}
	next, err := e.Ten.Custody.NextWithdrawalID(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if e.Faults.Has(faults.FalseClaim) {
		if err := e.signFalseClaim(ctx, next); err != nil {
			return err
		}
	}
	e.noteRewinds()
	cursor, err := e.Store.Cursor(store.CurNextWithdrawalToSign)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	start := e.Clock.Now()
	over := func() bool { return e.Clock.Now().Sub(start) > stepBudget }
	kept := cursor
	page, err := e.Ten.Custody.WithdrawalsFrom(ctx, cursor, 1)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if len(page) > 0 && page[0].ID > cursor {
		kept = page[0].ID
	}
	// the kept ones are read and dated first, as early as before; the compacted ones, the oldest, are then signed
	// first, with at most half of the budget, and the kept ones with the rest
	keptItems, seqs, keptErr := e.readKept(ctx, kept, next, over)
	var errs []error
	if kept > cursor {
		half := over
		if len(keptItems) > 0 {
			from := e.Clock.Now()
			half = func() bool { return over() || e.Clock.Now().Sub(from) > stepBudget/2 }
		}
		errs = append(errs, e.compactedWithdrawals(ctx, cursor, kept, half))
	}
	// those read and dated are signed, whatever stopped the reading after them
	if len(keptItems) > 0 {
		errs = append(errs, e.signDated(ctx, keptItems, seqs, kept == cursor, over))
	}
	errs = append(errs, ignoreWait(keptErr))
	errs = append(errs, e.oldWithdrawals(ctx, over), e.resignClaims(ctx, next, over))
	return errors.Join(errs...)
}

// readKept reads and dates the records Custody keeps, from id from on: everything is read and dated before anything
// is signed, so that records do not wait for depth one page after another. A record that cannot be read stops at its
// id: those before it are returned all the same, with the error.
func (e *Env) readKept(ctx context.Context, from, next uint64, over func() bool) ([]item, []int64, error) {
	var items []item
	var readErr error
	// the first page however long the reads before it took
	for id := from; id < next && id-from < withdrawScan && readErr == nil && (len(items) == 0 || !over()); {
		page, err := e.withdrawals(ctx, id)
		if readErr = err; err != nil || len(page) == 0 {
			break
		}
		for _, w := range page {
			items = append(items, item{w.ID, &w})
		}
		id = page[len(page)-1].ID + 1
	}
	seqs, err := e.date(ctx, items)
	if err != nil {
		return nil, nil, err
	}
	return items, seqs, readErr
}

// item is one id of a step's work: its verified record, or nil when nothing is to be signed for it now.
type item struct {
	id uint64
	w  *contracts.Withdrawal
}

// date is firstSeen of the records of items.
func (e *Env) date(ctx context.Context, items []item) ([]int64, error) {
	var records []contracts.Withdrawal
	for _, it := range items {
		if it.w != nil {
			records = append(records, *it.w)
		}
	}
	return e.firstSeen(ctx, records)
}

// signWithdrawals dates the records and signs them in id order; advance moves the cursor past the ids done with.
func (e *Env) signWithdrawals(ctx context.Context, items []item, advance bool, over func() bool) error {
	seqs, err := e.date(ctx, items)
	if err != nil {
		return err
	}
	return e.signDated(ctx, items, seqs, advance, over)
}

// signDated is signWithdrawals of records already dated: seqs are theirs, in their order.
func (e *Env) signDated(ctx context.Context, items []item, seqs []int64, advance bool, over func() bool) error {
	n, tried, requests := 0, 0, e.burnPages()
	var err error
	for _, it := range items {
		done := true
		if it.w != nil {
			// at least one that is neither signed already nor held by a pause is taken a step, however long the reading
			// took
			if tried > 0 && over() {
				break
			}
			had := false
			if had, err = e.published(it.w.ID); err != nil {
				return err
			}
			if done, err = e.withdrawal(ctx, requests, *it.w, seqs[n]); err != nil {
				return ignoreWait(err)
			}
			n++
			if !had && !(e.SinglePause() && (it.w.Kind != 0 || it.w.Amount >= delayThreshold)) {
				tried++
			}
		}
		if advance = advance && done; advance {
			// not over a move back of the watchdog: then this step moves it no further
			if advance, err = e.advanceWithdrawals(it.id); err != nil {
				return err
			}
		}
		if advance {
			// it is not read again
			if err := e.Store.DeleteReport(seenWithdrawal(it.id)); err != nil {
				return fmt.Errorf("loops: %w", err)
			}
		}
	}
	return nil
}

// claimed reports that the vault shows id claimed at the finalized block: it stays so, and nothing is left to sign.
func (e *Env) claimed(ctx context.Context, id uint64) (bool, error) {
	if e.Vault == nil || e.Finalized == nil {
		return false, nil
	}
	ok, err := e.Vault.Claimed(ctx, id, e.Finalized.Number.Uint64())
	if err != nil {
		return false, e.evmError(err)
	}
	return ok, nil
}

func ignoreWait(err error) error {
	if errors.Is(err, errWait) {
		return nil
	}
	return err
}

func (e *Env) withheldAll() bool { return e.Faults.Arg(faults.Withhold) == "all" }

// published reports that the claim of id is signed and served.
func (e *Env) published(id uint64) (bool, error) {
	_, ok, err := e.Store.SignedWithdrawal(id)
	if err != nil || !ok {
		return false, err
	}
	_, ok, err = e.Pub.GetClaim(id)
	return ok, err
}

// withdrawals is a page of the records Custody keeps from id on, without a gap.
func (e *Env) withdrawals(ctx context.Context, id uint64) ([]contracts.Withdrawal, error) {
	page, err := e.Ten.Custody.WithdrawalsFrom(ctx, id, withdrawPage)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	// compacted while this step read them: the next step takes them up
	if len(page) > 0 && page[0].ID > id {
		return nil, errWait
	}
	for i, w := range page {
		if w.ID != id+uint64(i) {
			return nil, fmt.Errorf("loops: Custody gave withdrawal %d where %d belongs", w.ID, id+uint64(i))
		}
	}
	return page, nil
}

// compactedWithdrawals signs the ids from cursor to kept (the first id Custody still keeps): each rebuilt from Token's
// requests and proven by its bucket's root. Those of a folded bucket go to the list of old ones.
func (e *Env) compactedWithdrawals(ctx context.Context, cursor, kept uint64, over func() bool) error {
	list, err := e.oldList()
	if err != nil {
		return err
	}
	var items []item
	var readErr error
	listed := false
	for id := cursor; id < kept && id-cursor < withdrawScan && (id == cursor || !over()); {
		done, err := e.claimed(ctx, id)
		if readErr = err; err != nil {
			break
		}
		if done {
			items = append(items, item{id: id})
			id++
			continue
		}
		bucket := id / bucketSize
		root, ok, err := e.Ten.Custody.WithdrawalRoot(ctx, bucket)
		if err != nil {
			readErr = fmt.Errorf("loops: %w", err)
			break
		}
		if !ok {
			published, err := e.published(id)
			if readErr = err; err != nil {
				break
			}
			if !published && !slices.Contains(list, id) {
				if len(list) >= maxOldWithdrawals {
					// the cursor stays on it: nothing is dropped
					e.alarm(AlarmWithdrawalGone, "critical", true, "withdrawalId", id, "error", "no room in the list")
					break
				}
				e.alarm(AlarmWithdrawalGone, "critical", true, "withdrawalId", id)
				list, listed = append(list, id), true
			}
			items = append(items, item{id: id})
			id++
			continue
		}
		records, err := e.bucketRecords(ctx, bucket, root, over)
		if readErr = err; err != nil {
			break
		}
		for end := min((bucket+1)*bucketSize, kept); id < end; id++ {
			done, err := e.claimed(ctx, id)
			if readErr = err; err != nil {
				break
			}
			it := item{id: id}
			if !done {
				it.w = &records[id%bucketSize]
			}
			items = append(items, it)
		}
		if readErr != nil {
			break
		}
	}
	// the list before the cursor passes what is on it
	if listed {
		if err := e.saveOldList(list); err != nil {
			return err
		}
	}
	if err := e.signWithdrawals(ctx, items, true, over); err != nil {
		return err
	}
	return ignoreWait(readErr)
}

// rebuildBucket is the withdrawals of a complete bucket as Token's requests give them, and their root.
func (e *Env) rebuildBucket(ctx context.Context, bucket uint64,
	over func() bool) ([]contracts.Withdrawal, [32]byte, error) {
	out := make([]contracts.Withdrawal, bucketSize)
	leaves := make([][32]byte, bucketSize)
	accepted, err := e.acceptedFalse()
	if err != nil {
		return nil, [32]byte{}, err
	}
	requests := e.burnPages()
	// what the pages and the archive hold costs next to nothing: the time is asked about only before a single read,
	// so that a bucket held by them is rebuilt however slow the reads before it were
	get := func(ctx context.Context, id uint64) (contracts.BurnRecord, bool, error) {
		return e.shownBurn(ctx, requests, id, func() error {
			if over() {
				return errWait
			}
			return nil
		})
	}
	for i := range leaves {
		n := bucket*bucketSize + uint64(i)
		if leaf, isFalse := accepted[n]; isFalse {
			out[i], leaves[i] = contracts.Withdrawal{ID: n}, leaf
			continue
		}
		b, err := e.burnRequestFrom(ctx, get, n)
		if err != nil {
			return nil, [32]byte{}, err
		}
		w := contracts.Withdrawal{ID: n, Kind: b.Kind, From: b.From, To: b.To, CreditsTo: b.CreditsTo,
			Fallback: b.Fallback, Amount: b.Amount}
		if w.Amount <= 0 {
			e.alarm(AlarmBurnDiffers, "critical", true, "withdrawalId", n, "error", "no amount")
			return nil, [32]byte{}, errWait
		}
		w.Hash = eip712.HashStruct(w.Claim())
		out[i], leaves[i] = w, w.Hash
	}
	return out, merkle.Root(leaves), nil
}

// bucketRecords is rebuildBucket, proven by the bucket's root.
func (e *Env) bucketRecords(ctx context.Context, bucket uint64, root [32]byte,
	over func() bool) ([]contracts.Withdrawal, error) {
	records, got, err := e.rebuildBucket(ctx, bucket, over)
	if err != nil {
		return nil, err
	}
	if got != root {
		e.alarm(AlarmBurnDiffers, "critical", true, "bucket", bucket, "error",
			"Token's requests do not give Custody's bucket root")
		return nil, errWait
	}
	return records, nil
}

// The old withdrawals: unclaimed ids of folded buckets that are not verified or not signed yet.
const (
	oldWithdrawalsReport = "oldWithdrawals"
	maxOldWithdrawals    = 256
	// oldRetries bounds the ids of the list one step tries, in turn.
	oldRetries = 16
	// foldBuckets is the bucket roots of one of Custody's fold roots.
	foldBuckets = 1024
)

func (e *Env) oldList() ([]uint64, error) {
	raw, ok, err := e.Store.Report(oldWithdrawalsReport)
	if err != nil || !ok {
		return nil, err
	}
	var list []uint64
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("loops: old withdrawals: %w", errors.Join(store.ErrCorrupt, err))
	}
	return list, nil
}

func (e *Env) saveOldList(list []uint64) error {
	data, err := json.Marshal(list)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return e.Store.PutReport(oldWithdrawalsReport, data)
}

// oldWithdrawals tries some ids of the list: one claimed or signed leaves it, the others go to its end.
func (e *Env) oldWithdrawals(ctx context.Context, over func() bool) error {
	list, err := e.oldList()
	if err != nil || len(list) == 0 {
		return err
	}
	var errs []error
	var again []uint64
	buckets := map[uint64][]contracts.Withdrawal{}
	n, requests := 0, e.burnPages()
	for ; n < min(oldRetries, len(list)) && (n == 0 || !over()); n++ {
		id := list[n]
		done, err := e.oldWithdrawal(ctx, requests, id, buckets, over)
		if err = ignoreWait(err); err != nil {
			errs = append(errs, err)
		}
		if !done || err != nil {
			again = append(again, id)
		} else if err := e.Store.DeleteReport(seenWithdrawal(id)); err != nil {
			errs = append(errs, fmt.Errorf("loops: %w", err))
		}
	}
	if err := e.saveOldList(append(slices.Clone(list[n:]), again...)); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// oldWithdrawal signs id if the vault has not paid it and it can be verified against its fold's root; buckets are
// those already verified in this step.
func (e *Env) oldWithdrawal(ctx context.Context, requests *paged[contracts.BurnRecord], id uint64,
	buckets map[uint64][]contracts.Withdrawal, over func() bool) (done bool, err error) {
	if done, err = e.claimed(ctx, id); done || err != nil {
		return done, err
	}
	bucket := id / bucketSize
	records, ok := buckets[bucket]
	if !ok {
		root, found, err := e.provenRoot(ctx, bucket, over)
		if err != nil || !found {
			return false, err
		}
		if records, err = e.bucketRecords(ctx, bucket, root, over); err != nil {
			return false, err
		}
		buckets[bucket] = records
	}
	w := records[id%bucketSize]
	seqs, err := e.firstSeen(ctx, []contracts.Withdrawal{w})
	if err != nil {
		return false, err
	}
	return e.withdrawal(ctx, requests, w, seqs[0])
}

// provenRoot is a bucket's root: Custody's own, should the fold have been undone with its block, else the one under
// the fold root; not found while that cannot be verified.
func (e *Env) provenRoot(ctx context.Context, bucket uint64, over func() bool) ([32]byte, bool, error) {
	root, ok, err := e.Ten.Custody.WithdrawalRoot(ctx, bucket)
	if err != nil || ok {
		return root, ok, err
	}
	size := uint64(foldBuckets)
	if e.foldBuckets > 0 {
		size = e.foldBuckets
	}
	roots, err := e.foldRoots(ctx, bucket/size, size, over)
	if err != nil || roots == nil {
		return root, false, err
	}
	return roots[bucket%size], true, nil
}

// foldRoots are the bucket roots of a fold, once all of them, rebuilt from Token's requests, give Custody's fold
// root; nil until then. Those rebuilt are kept, so that each step goes on where the last one stopped.
func (e *Env) foldRoots(ctx context.Context, fold, size uint64, over func() bool) ([][32]byte, error) {
	want, ok, err := e.Ten.Custody.WithdrawalFoldRoot(ctx, fold)
	if err != nil || !ok {
		return nil, err
	}
	name := "custody-fold/" + strconv.FormatUint(fold, 10)
	raw, ok, err := e.Store.Report(name)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	var roots [][32]byte
	if ok {
		if err := json.Unmarshal(raw, &roots); err != nil {
			return nil, fmt.Errorf("loops: %s: %w", name, errors.Join(store.ErrCorrupt, err))
		}
	}
	had := len(roots)
	var stop error
	for uint64(len(roots)) < size && stop == nil {
		if len(roots) > had && over() {
			stop = errWait
			break
		}
		var root [32]byte
		if _, root, stop = e.rebuildBucket(ctx, fold*size+uint64(len(roots)), over); stop == nil {
			roots = append(roots, root)
		}
	}
	complete := uint64(len(roots)) == size
	if complete && merkle.Fold(roots) != want {
		e.alarm(AlarmBurnDiffers, "critical", true, "fold", fold, "error",
			"Token's requests do not give Custody's fold root")
		return nil, e.Store.DeleteReport(name)
	}
	if len(roots) > had {
		data, err := json.Marshal(roots)
		if err != nil {
			return nil, fmt.Errorf("loops: %w", err)
		}
		if err := e.Store.PutReport(name, data); err != nil {
			return nil, fmt.Errorf("loops: %w", err)
		}
	}
	if !complete {
		return nil, stop
	}
	return roots, nil
}

// seen is when a record was first read: the node's head then, and the claim it was.
type seen struct {
	Seq  int64    `json:"seq"`
	Hash [32]byte `json:"hash"`
}

func seenWithdrawal(id uint64) string { return "custody-seen/" + strconv.FormatUint(id, 10) }

// firstSeen is, for each record, a block at which Custody already held it: the node's head at the first reading,
// read after the record. A record that changed, or one dated at or before the last uncertain block, is dated again.
func (e *Env) firstSeen(ctx context.Context, records []contracts.Withdrawal) ([]int64, error) {
	info, err := e.Chain.Sync(ctx)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	out := make([]int64, len(records))
	for i, w := range records {
		key := seenWithdrawal(w.ID)
		data, ok, err := e.Store.Report(key)
		if err != nil {
			return nil, fmt.Errorf("loops: %w", err)
		}
		var s seen
		if ok {
			if err := json.Unmarshal(data, &s); err != nil {
				return nil, fmt.Errorf("loops: %s: %w", key, errors.Join(store.ErrCorrupt, err))
			}
		}
		if !ok || s.Hash != w.Hash || s.Seq <= e.Health.LastUncertain {
			s = seen{info.LastBlock, w.Hash}
			if data, err = json.Marshal(s); err != nil {
				return nil, fmt.Errorf("loops: %w", err)
			}
			if err := e.Store.PutReport(key, data); err != nil {
				return nil, fmt.Errorf("loops: %w", err)
			}
		}
		out[i] = s.Seq
	}
	return out, nil
}

// burnRequest is Token's burn request id: Token's own, else the final archived one.
func (e *Env) burnRequest(ctx context.Context, id uint64) (contracts.BurnRecord, error) {
	return e.burnRequestFrom(ctx, e.Ten.Token.Burn, id)
}

// burnRequestFrom is burnRequest with Token's own read by get: getBurn, or the pages of a step.
func (e *Env) burnRequestFrom(ctx context.Context,
	get func(context.Context, uint64) (contracts.BurnRecord, bool, error), id uint64) (contracts.BurnRecord, error) {
	b, found, err := get(ctx, id)
	if err != nil {
		return b, fmt.Errorf("loops: %w", err)
	}
	if found {
		return b, nil
	}
	if e.Records == nil {
		return b, errWait
	}
	rec, err := e.Records.Get(ctx, archive.Burns, id)
	switch {
	case errors.Is(err, archive.ErrNotFound):
		e.alarm(AlarmBurnDiffers, "critical", true, "withdrawalId", id, "error", "Token has no such request")
		return b, errWait
	case errors.Is(err, archive.ErrNotFinal), errors.Is(err, archive.ErrReplaying),
		errors.Is(err, archive.ErrUnverified):
		return b, errWait
	case err != nil:
		return b, e.archiveError(err, id)
	case rec.Burn == nil:
		return b, fmt.Errorf("loops: archived burn %d is empty", id)
	}
	return *rec.Burn, nil
}

// withdrawal checks and signs one record, read at seq. done means nothing is left to sign for its id; errWait that
// this one and the later ones wait.
func (e *Env) withdrawal(ctx context.Context, requests *paged[contracts.BurnRecord], w contracts.Withdrawal,
	seq int64) (done bool, err error) {
	if accepted, err := e.acceptedFalse(); err != nil {
		return false, err
	} else if _, isFalse := accepted[w.ID]; isFalse {
		return true, nil // passed, never signed
	}
	signed, ok, err := e.Store.SignedWithdrawal(w.ID)
	if err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	if ok {
		if signed.ClaimHash != w.Hash {
			e.alarm(AlarmCertConflict, "critical", true, "withdrawalId", w.ID, "error", "another claim was signed")
			return false, errWait
		}
		// one taken back from a file has no block yet: it is found here, on this node, and written again; so is one
		// that a former key signed
		if mine, err := e.myClaimFile(w.ID); err != nil || mine && len(signed.BlockHash) != 0 {
			return mine, err
		}
	}
	if !ok {
		if done, err := e.claimed(ctx, w.ID); done || err != nil {
			return done, err
		}
	}
	if e.View.TokenPause.Kind == tokenPauseSingle && (w.Kind != 0 || w.Amount >= delayThreshold) {
		return false, nil
	}
	if !e.Health.SafeToSign(seq) {
		return false, errWait
	}
	b, err := e.burnRequestFrom(ctx, e.burnsOf(requests), w.ID)
	if err != nil {
		return false, err
	}
	record := contracts.BurnRecord{ID: w.ID, Kind: w.Kind, From: w.From, To: w.To, Amount: w.Amount,
		CreditsTo: w.CreditsTo, Fallback: w.Fallback}
	if !sameBurn(record, b) || w.Amount <= 0 {
		e.alarm(AlarmBurnDiffers, "critical", true, "withdrawalId", w.ID, "error", "not Token's request")
		return false, errWait
	}
	claim := w.Claim()
	hash := eip712.HashStruct(claim)
	if hash != w.Hash {
		e.alarm(AlarmStoredHash, "critical", true, "withdrawalId", w.ID)
		return false, errWait
	}
	if !ok && e.Prior != nil {
		// this id waits; the others go on
		if err := e.Prior(ctx, claim); errors.Is(err, store.ErrConflict) {
			e.alarm(AlarmCertConflict, "critical", true, "withdrawalId", w.ID, "error", err)
			return false, nil
		} else if err != nil {
			e.log().Info("withdrawal waits", "withdrawalId", w.ID, "why", err)
			return false, nil
		}
		// Prior may have taken the claim back from a file: it is then stored, without its block
		if signed, ok, err = e.Store.SignedWithdrawal(w.ID); err != nil {
			return false, fmt.Errorf("loops: withdrawal %d: %w", w.ID, err)
		}
	}
	if !ok {
		block, err := e.Chain.Block(ctx, seq)
		if err != nil {
			return false, fmt.Errorf("loops: block %d: %w", seq, err)
		}
		signed = store.Signed{ID: w.ID, ClaimHash: hash, Seq: seq, BlockHash: block.Hash, AtMs: e.View.NowMs}
		err = e.Store.RecordWithdrawal(signed)
		if errors.Is(err, store.ErrConflict) {
			e.alarm(AlarmCertConflict, "critical", true, "withdrawalId", w.ID, "error", err)
			return false, errWait
		}
		if err != nil {
			return false, fmt.Errorf("loops: withdrawal %d: %w", w.ID, err)
		}
	}
	if len(signed.BlockHash) == 0 {
		block, err := e.Chain.Block(ctx, seq)
		if err != nil {
			return false, fmt.Errorf("loops: block %d: %w", seq, err)
		}
		if err := e.Store.SetWithdrawalBlock(w.ID, hash, seq, block.Hash); err != nil {
			return false, fmt.Errorf("loops: withdrawal %d: %w", w.ID, err)
		}
		signed.Seq, signed.BlockHash = seq, block.Hash
		// a file of the present key stays as it is
		if mine, err := e.myClaimFile(w.ID); err != nil || mine {
			return mine, err
		}
	}
	// signed and not published is not done with
	err = e.publishClaim(claim, signed.Seq, signed.BlockHash, true)
	return err == nil, err
}

func (e *Env) claimDigest(c eip712.Claim) [32]byte {
	chain := new(big.Int).SetUint64(e.Cfg.Polygon.ChainID)
	return eip712.Digest(eip712.VaultDomain(chain, vaultAddress(e)), c)
}

// publishClaim signs c and publishes the claim file, and with record the withdrawal file beside it. The signature is
// deterministic: signing again after a crash gives the same one.
func (e *Env) publishClaim(c eip712.Claim, seq int64, blockHash []byte, record bool) error {
	if accepted, err := e.acceptedFalse(); err != nil {
		return err
	} else if _, isFalse := accepted[c.WithdrawalID]; isFalse {
		return nil
	}
	// every writing of a claim comes here: the step, its signing again after a key change, and Republish
	p := ForClaim
	if delayedInAPause(c.Kind, c.Amount) {
		if e.SinglePause() {
			return fmt.Errorf("loops: claim %d: a single pause of Token holds it back: %w", c.WithdrawalID, ErrRefused)
		}
		p = ForDelayedClaim
	}
	sig, err := e.SignerFor(p).SignDigest(e.claimDigest(c))
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if e.Faults.Has(faults.NoHTTPS) {
		return nil
	}
	hash := eip712.HashStruct(c)
	f := publish.ClaimFile{
		ChainID: strconv.FormatUint(e.Cfg.Polygon.ChainID, 10), Vault: vaultAddress(e).Hex(),
		WithdrawalID: strconv.FormatUint(c.WithdrawalID, 10), Kind: c.Kind, To: c.To.Hex(), Amount: c.Amount.String(),
		CreditsTo: hexutil.Encode(c.CreditsTo[:]), Fallback: c.Fallback.Hex(), Signer: e.Signer.Address().Hex(),
		Signature: hexutil.Encode(sig[:]), ClaimHash: hexutil.Encode(hash[:]), CreditsBlock: seq,
		CreditsBlockHash: hexutil.Encode(blockHash), Version: e.Version,
	}
	if record {
		// before the claim: the claim file is what marks the id as done
		err := e.Pub.PutWithdrawal(publish.WithdrawalFile{ChainID: f.ChainID, WithdrawalID: f.WithdrawalID,
			Kind: f.Kind, To: f.To, Amount: f.Amount, CreditsTo: f.CreditsTo, Fallback: f.Fallback,
			ClaimHash: f.ClaimHash, CreditsBlock: seq, CreditsBlockHash: f.CreditsBlockHash, Version: e.Version})
		if err != nil {
			return fmt.Errorf("loops: withdrawal %d: %w", c.WithdrawalID, err)
		}
	}
	if err := e.Pub.PutClaim(f); err != nil {
		return fmt.Errorf("loops: claim %d: %w", c.WithdrawalID, err)
	}
	return nil
}

// signFalseClaim is the fault false-claim: a claim of an id Custody does not have, which costs the bond once proven.
// With "collude" every relayer that has the fault signs the same one.
func (e *Env) signFalseClaim(ctx context.Context, next uint64) error {
	to, ahead := e.Signer.Address(), uint64(0)
	if e.Faults.Arg(faults.FalseClaim) == "collude" {
		to = falseClaimTo
	} else {
		ahead = uint64(e.Rand.Intn(falseClaimAhead))
	}
	seq := e.Health.Head
	block, err := e.Chain.Block(ctx, seq)
	if err != nil {
		return fmt.Errorf("loops: block %d: %w", seq, err)
	}
	claim := eip712.Claim{WithdrawalID: next + falseClaimAhead + ahead, To: to,
		Amount: big.NewInt(1_000_000)}
	return e.publishClaim(claim, seq, block.Hash, false)
}
