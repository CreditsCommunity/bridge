package loops

// The lists of Token's parked balances (spec 5.5.2 "Parking", 7.10 "Parked lists"). Each bucket's 256 leaves are stored
// for good and published as parked/<bucket>.json, with the indices taken back, and the index says of each wallet where
// it has something parked (parked_index.go). A list is published only while it gives the root Token holds: that root is the
// whole proof, so the leaves may come from Token (the last 4 buckets), another relayer or a replay. The step signs
// nothing and sends nothing.

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/merkle"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	// AlarmParkedListDiffers: a stored list does not give the root Token holds, past the time in which the history
	// shows what changed it. It is not served until it does.
	AlarmParkedListDiffers = "parked-list-differs"
	// AlarmParkedTable: Token's table of 8,192 roots is three quarters full.
	AlarmParkedTable = "parked-table"

	parkedTableAlarm = 6144
	parkedState      = "parked/state"
	// the buckets looked at in a step: the newest open ones (only they are shown by Token), others that are open and
	// those the history changed, and some settled ones in turn
	parkedNewest = 4
	parkedOthers = 16
	parkedChecks = 4
	// pages of Token's history read in a step
	parkedPages    = 20
	parkedPeerWait = 5 * time.Second
	// how long after a replay's leaves did not give the root the next one is asked for
	parkedReplayAgain = time.Hour
)

// ParkedPeers is a PeerFetcher that also reads the lists of the others; publish.Peers is one.
type ParkedPeers interface {
	Parked(ctx context.Context, base string, bucket uint64) (publish.ParkedFile, error)
}

// ParkedReplay is a Records that reads the leaves of buckets from a replay of Token; *archive.Archive is one. It is
// asked for all that are missing and gives those it has.
type ParkedReplay interface {
	ParkedRows(ctx context.Context, buckets []uint64) (map[uint64][]contracts.ParkedRow, error)
}

// parkedProgress is what a step goes on from.
type parkedProgress struct {
	// Seen is how many buckets Token had at the last step that knew what is deep, Most the most it ever had; Open are
	// those not stored, not yet deep or not agreeing.
	Seen uint64   `json:"seen"`
	Most uint64   `json:"most,omitempty"`
	Open []uint64 `json:"open,omitempty"`
	// Turn and Check are where the rotations of Open and of the others go on.
	Turn  uint64 `json:"turn"`
	Check uint64 `json:"check"`
	// Pos is how far Token's history is read for unpark calls. Unread: one of them succeeded and its leaf could not
	// be read, so that a list that differs asks the others at once.
	Pos    credits.Position `json:"pos"`
	Unread bool             `json:"unread,omitempty"`
}

// parkedList is a stored list. Since is the head at which it was stored, 0 once that is deep; BadSince the head at which
// it was first found not to give Token's root.
type parkedList struct {
	File     publish.ParkedFile `json:"file"`
	Served   bool               `json:"served"`
	Since    int64              `json:"since,omitempty"`
	BadSince int64              `json:"badSince,omitempty"`
}

// takenRows are the leaves of a bucket that unpark calls name, by index; a row is blank when the call's owner or
// amount could not be read.
type takenRows map[int]publish.ParkedRow

func parkedListKey(b uint64) string  { return "parked/list/" + strconv.FormatUint(b, 10) }
func parkedTakenKey(b uint64) string { return "parked/taken/" + strconv.FormatUint(b, 10) }

// ParkedStep stores and serves the lists of the buckets Token has made, and follows the take-backs.
func ParkedStep(ctx context.Context, e *Env) error {
	if e.Ten.Token == nil || e.Pub == nil {
		return nil
	}
	info, err := e.Ten.Token.ParkedInfo(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if info.Buckets >= parkedTableAlarm {
		e.alarm(AlarmParkedTable, "buckets", info.Buckets, "max", info.Max)
	}
	var st parkedProgress
	if err := e.load(parkedState, &st); err != nil {
		return err
	}
	deep, deepKnown := e.deepSeq()
	st.Most = max(st.Most, st.Seen, info.Buckets)
	if st.Most == 0 {
		// nothing was ever parked: there is no unpark to read up to here
		if !deepKnown {
			return nil
		}
		st.Pos = credits.Position{Last: credits.TxID{Seq: deep, Index: math.MaxInt32}, Approximate: true}
		return e.save(parkedState, st)
	}
	if err := e.startParkedIndex(st.Most); err != nil {
		return err
	}
	recent, changed, readTo, complete, err := e.parkedTakeBacks(ctx, &st)
	if err != nil {
		return err
	}
	open := map[uint64]bool{}
	for _, b := range st.Open {
		open[b] = true
	}
	for b := st.Seen; b < info.Buckets; b++ {
		open[b] = true
	}
	// Token shows fewer buckets: a replaced block, or a node that is behind. Those above are not served once that is
	// deep; what is stored of them stays, for when they are back
	if deepKnown {
		for b := info.Buckets; b < st.Seen; b++ {
			if err := e.unserveParked(b); err != nil {
				return err
			}
		}
		for b := range open {
			if b >= info.Buckets {
				delete(open, b)
			}
		}
		st.Seen = info.Buckets
	} else {
		st.Seen = max(st.Seen, info.Buckets)
	}

	var errs []error
	// missed is set by a bucket whose leaves neither Token nor another relayer gives
	missed := false
	// a member that does not answer is waited for once a step
	down := map[string]bool{}
	look := func(b uint64, replayed []contracts.ParkedRow) {
		done, lacks, err := e.parkedBucket(ctx, b, parkedLook{pending: recent[b], replayed: replayed, down: down,
			readTo: readTo, complete: complete, unread: st.Unread})
		missed = missed || lacks
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: parked bucket %d: %w", b, err))
		}
		if done && err == nil {
			delete(open, b)
		} else {
			open[b] = true
		}
	}
	for _, b := range parkedWork(&st, open, changed, parkedKeys(recent), info.Buckets) {
		if ctx.Err() != nil {
			break
		}
		look(b, nil)
	}
	// before the history is read whole, what a replay gives may not be provable yet
	if missed && complete && ctx.Err() == nil {
		got, err := e.replayedParked(ctx, open, info.FirstKept)
		if err != nil {
			errs = append(errs, err)
		}
		for _, b := range parkedKeys(got) {
			look(b, got[b])
		}
	}
	st.Open = parkedKeys(open)
	if err := e.publishParkedIndex(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(append(errs, e.save(parkedState, st))...)
}

// parkedKeys are the keys of m, lowest first.
func parkedKeys[K cmp.Ordered, V any](m map[K]V) []K {
	out := make([]K, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// parkedWork are the buckets a step looks at, newest first. changed are those deep calls name; pending those of calls
// not deep yet, of which only so many are taken: their senders may name any.
func parkedWork(st *parkedProgress, open, changed map[uint64]bool, pending []uint64, buckets uint64) []uint64 {
	work := map[uint64]bool{}
	for b := range changed {
		if b < buckets {
			work[b] = true
		}
	}
	pending = slices.DeleteFunc(pending, func(b uint64) bool { return b >= buckets })
	for i := range min(parkedOthers, len(pending)) {
		work[pending[(st.Turn+uint64(i))%uint64(len(pending))]] = true
	}
	list := slices.DeleteFunc(parkedKeys(open), func(b uint64) bool { return b >= buckets })
	n := len(list)
	for _, b := range list[max(n-parkedNewest, 0):] {
		work[b] = true
	}
	if older := list[:max(n-parkedNewest, 0)]; len(older) > 0 {
		for i := range min(parkedOthers, len(older)) {
			work[older[(st.Turn+uint64(i))%uint64(len(older))]] = true
		}
	}
	st.Turn += parkedOthers
	for i := range min(uint64(parkedChecks), buckets) {
		work[(st.Check+i)%buckets] = true
	}
	if buckets > 0 {
		st.Check = (st.Check + parkedChecks) % buckets
	}
	out := parkedKeys(work)
	slices.Reverse(out)
	return out
}

// parkedTakeBacks reads on in Token's history. The leaves named by deep unpark calls are stored; recent are those of
// calls not deep yet, a hint for the root Token shows now; changed the buckets the deep ones name. complete: the
// history is read down to its newest row, the calls up to the block readTo taken as settled.
func (e *Env) parkedTakeBacks(ctx context.Context, st *parkedProgress) (recent map[uint64]takenRows,
	changed map[uint64]bool, readTo int64, complete bool, err error) {
	recent, changed = map[uint64]takenRows{}, map[uint64]bool{}
	deep, ok := e.deepSeq()
	if !ok {
		return recent, changed, 0, false, nil
	}
	s := &e.parked
	s.History, s.Contract, s.MaxPages = e.Chain, key32(e.Cfg.Contracts.Token), parkedPages
	s.Want = func(r credits.ContractTx) bool { return r.Kind == credits.KindCall && r.Method == "unpark" }
	got, err := s.Scan(ctx, st.Pos, deep)
	if err != nil {
		return nil, nil, 0, false, fmt.Errorf("loops: Token's history: %w", err)
	}
	add := func(m map[uint64]takenRows, r credits.ContractTx) {
		bucket, index, row, ok := unparkOf(r)
		if !ok {
			// it proved a leaf all the same: whichever it was, another relayer's list says
			e.log().Warn("parked: an unpark whose leaf cannot be read", "tx", r.ID)
			st.Unread = true
			return
		}
		if m[bucket] == nil {
			m[bucket] = takenRows{}
		}
		if _, known := m[bucket][index]; !known || row != (publish.ParkedRow{}) {
			m[bucket][index] = row
		}
	}
	for _, p := range got.Pending {
		if p.State != credits.StateFailed {
			add(recent, p)
		}
	}
	if !got.Complete {
		return recent, changed, 0, false, nil
	}
	taken := map[uint64]takenRows{}
	for _, c := range got.Calls {
		if c.Known {
			add(taken, c.ContractTx)
		}
	}
	for b, rows := range taken {
		changed[b] = true
		var all takenRows
		if err := e.load(parkedTakenKey(b), &all); err != nil {
			return nil, nil, 0, false, err
		}
		if all == nil {
			all = takenRows{}
		}
		for i, row := range rows {
			if _, known := all[i]; !known || row != (publish.ParkedRow{}) {
				all[i] = row
			}
		}
		// stored before the position passes the calls
		if err := e.save(parkedTakenKey(b), all); err != nil {
			return nil, nil, 0, false, err
		}
	}
	st.Pos = got.Position
	return recent, changed, got.Deep, true, nil
}

// unparkOf reads unpark(owner, bucket, index, amount, path, to): the leaf it takes. A call that succeeded has proved
// its leaf, so bucket and index alone name it, however the rest was written; the row is blank when the owner or the
// amount cannot be read. ok: bucket and index were read.
func unparkOf(r credits.ContractTx) (bucket uint64, index int, row publish.ParkedRow, ok bool) {
	p := r.Params
	if len(p) < 3 {
		return 0, 0, row, false
	}
	b, ok1 := integer(p[1])
	i, ok2 := integer(p[2])
	if !ok1 || !ok2 || b < 0 || i < 0 || i >= publish.ParkedRows {
		return 0, 0, row, false
	}
	if len(p) > 3 && p[0] != nil && p[0].VString != nil && p[3] != nil && p[3].VBigDecimal != nil {
		amount, ok3 := decimalUnits(*p[3].VBigDecimal, 999_999, true)
		if owner := key32(*p[0].VString); ok3 && owner != ([32]byte{}) {
			row = parkedRow(owner, units.CsUSDC(amount))
		}
	}
	return uint64(b), int(i), row, true
}

func parkedRow(wallet [32]byte, amount units.CsUSDC) publish.ParkedRow {
	return publish.ParkedRow{Wallet: base58.Encode(wallet[:]), Amount: amount.String()}
}

// parkedRoot is the root of the leaves of rows, those of taken being 32 zero bytes; false for a row that is not one.
func parkedRoot(rows []publish.ParkedRow, taken []int) ([32]byte, bool) {
	if len(rows) != publish.ParkedRows {
		return [32]byte{}, false
	}
	leaves := make([][32]byte, len(rows))
	for i, r := range rows {
		if _, gone := slices.BinarySearch(taken, i); gone {
			continue
		}
		key := key32(r.Wallet)
		u, ok := publish.ParkedUnits(r.Amount)
		if key == ([32]byte{}) && r.Wallet != base58.Encode(key[:]) || !ok {
			return [32]byte{}, false
		}
		var a [8]byte
		binary.BigEndian.PutUint64(a[:], u)
		leaves[i] = crypto.Keccak256Hash(key[:], a[:])
	}
	return merkle.Root(leaves), true
}

// parkedSource is where the leaves of a candidate list come from.
type parkedSource struct {
	rows  []publish.ParkedRow
	taken []int
	// held are the rows of the list already stored, which gave a root: they stay.
	held []publish.ParkedRow
	// untrusted rows are another's: of a taken leaf, which no root covers, only what we know is kept.
	untrusted bool
}

// parkedProof is the list that src gives of bucket if it has the form of one and gives root with one of these leaves
// taken: src's own and the settled ones; those and the pending ones that name a leaf as src has it; and, of rows of
// ours, the settled alone, should a block have been replaced, and those with the pending. A pending call never gives a
// row.
func parkedProof(bucket uint64, src parkedSource, confirmed, pending takenRows,
	root [32]byte) (publish.ParkedFile, bool) {
	if len(src.rows) != publish.ParkedRows {
		return publish.ParkedFile{}, false
	}
	blank := publish.ParkedRow{}
	var named []int
	for i, row := range pending {
		if row != blank && row == src.rows[i] {
			named = append(named, i)
		}
	}
	settled := parkedKeys(confirmed)
	own := slices.Concat(src.taken, settled)
	sets := [][]int{own, slices.Concat(own, named)}
	if !src.untrusted {
		// ours may say of a leaf what a replaced block undid
		sets = append(sets, settled, slices.Concat(settled, named))
	}
	for _, set := range sets {
		set = append([]int{}, set...)
		slices.Sort(set)
		set = slices.Compact(set)
		got, ok := parkedRoot(src.rows, set)
		if !ok || got != root {
			continue
		}
		f := publish.ParkedFile{Bucket: bucket, Rows: slices.Clone(src.rows), Taken: set, Root: hexutil.Encode(root[:])}
		keep := sameRows(src.held, f.Rows, set)
		for _, i := range set {
			if i < 0 || i >= len(f.Rows) {
				continue // Check refuses it
			}
			if src.untrusted {
				f.Rows[i] = blank
				if keep {
					f.Rows[i] = src.held[i]
				}
			}
			if f.Rows[i] == blank {
				f.Rows[i] = confirmed[i]
			}
		}
		if f.Check() == nil {
			return f, true
		}
	}
	return publish.ParkedFile{}, false
}

// sameRows reports that the rows held of a bucket are of the rows given: they differ in no leaf that neither has taken.
// The rows held of a bucket that was made again with others say nothing of its taken leaves.
func sameRows(held, rows []publish.ParkedRow, taken []int) bool {
	if len(held) != len(rows) {
		return false
	}
	for i, h := range held {
		if _, gone := slices.BinarySearch(taken, i); !gone && h != (publish.ParkedRow{}) && h != rows[i] {
			return false
		}
	}
	return true
}

// parkedLook is what a step knows when it looks at a bucket: what pending calls name of it, the rows a replay read,
// the members that did not answer, and how far the history is read.
type parkedLook struct {
	pending          takenRows
	replayed         []contracts.ParkedRow
	down             map[string]bool
	readTo           int64
	complete, unread bool
}

// parkedBucket brings the list of bucket b up to what Token holds. done: it is stored, served and deep.
func (e *Env) parkedBucket(ctx context.Context, b uint64, k parkedLook) (done, lacks bool, err error) {
	pending := k.pending
	list, found, err := e.Ten.Token.Parked(ctx, b)
	if err != nil || !found {
		return false, false, err
	}
	var stored parkedList
	if err := e.load(parkedListKey(b), &stored); err != nil {
		return false, false, err
	}
	has := len(stored.File.Rows) == publish.ParkedRows
	var confirmed takenRows
	if err := e.load(parkedTakenKey(b), &confirmed); err != nil {
		return false, false, err
	}
	var held []publish.ParkedRow
	if has {
		held = stored.File.Rows
	}

	var file publish.ParkedFile
	ok := false
	if has {
		file, ok = parkedProof(b, parkedSource{rows: held, taken: stored.File.Taken}, confirmed, pending, list.Root)
	}
	if !ok && list.Rows != nil {
		src := parkedSource{rows: make([]publish.ParkedRow, len(list.Rows))}
		for i, r := range list.Rows {
			switch {
			case !r.Taken:
				src.rows[i] = parkedRow(r.Wallet, r.Amount)
			default:
				src.taken = append(src.taken, i)
			}
		}
		if has && sameRows(held, src.rows, src.taken) {
			for _, i := range src.taken {
				src.rows[i] = held[i]
			}
		}
		file, ok = parkedProof(b, src, confirmed, pending, list.Root)
	}
	// Token shows the rows no more: the replay's, or another relayer's list. A list that differs asks them only once
	// that is more than the history being behind: past the block the history was read to when it was found
	deep, deepKnown := e.deepSeq()
	overdue := has && stored.BadSince != 0 && k.complete && k.readTo >= stored.BadSince
	if !ok && list.Rows == nil && (!has || overdue || k.unread) {
		// the replay gives the leaves as they were made: of no use to a list we hold
		if !has && k.replayed != nil {
			file, ok = e.replayedProof(b, k.replayed, confirmed, pending, list.Root)
		}
		if !ok {
			file, ok = e.peerParked(ctx, b, held, confirmed, pending, list.Root, k.down)
		}
	}

	if !ok {
		if !has {
			e.log().Warn("parked list not at hand yet", "bucket", b)
			return false, true, nil
		}
		if stored.BadSince == 0 {
			stored.BadSince = e.Health.Head
		} else if overdue {
			e.alarm(AlarmParkedListDiffers, "bucket", b, "root", hexutil.Encode(list.Root[:]))
			if err := e.unserve(b, &stored); err != nil {
				return false, false, err
			}
			return false, false, nil
		}
		return false, false, e.save(parkedListKey(b), stored)
	}
	// a list of other rows than ours is as new as a first one
	if !has || !sameRows(held, file.Rows, file.Taken) {
		stored.Since = e.Health.Head
	}
	stored.BadSince = 0
	before := stillParked(stored)
	if !stored.Served || !slices.Equal(stored.File.Taken, file.Taken) || stored.File.Root != file.Root ||
		!slices.Equal(stored.File.Rows, file.Rows) {
		if err := e.Pub.PutParked(file); err != nil {
			return false, false, err
		}
		stored.File, stored.Served = file, true
	}
	if deepKnown && deep >= stored.Since {
		stored.Since = 0
	}
	return stored.Since == 0, false, e.keepParked(b, before, stored)
}

// unserve stops serving the stored list of bucket b, and stores it.
func (e *Env) unserve(b uint64, stored *parkedList) error {
	before := stillParked(*stored)
	if stored.Served {
		if err := e.Pub.RemoveParked(b); err != nil {
			return err
		}
		stored.Served = false
	}
	return e.keepParked(b, before, *stored)
}

// unserveParked stops serving the list of bucket b, if it is served.
func (e *Env) unserveParked(b uint64) error {
	var stored parkedList
	if err := e.load(parkedListKey(b), &stored); err != nil || !stored.Served {
		return err
	}
	return e.unserve(b, &stored)
}

// peerParked asks the other members for their list of bucket b.
func (e *Env) peerParked(ctx context.Context, b uint64, held []publish.ParkedRow, confirmed, pending takenRows,
	root [32]byte, down map[string]bool) (out publish.ParkedFile, ok bool) {
	peers, can := e.Peers.(ParkedPeers)
	if !can || e.MemberURLs == nil {
		return out, false
	}
	members := e.MemberURLs()
	var urls []string
	signers := make([]common.Address, 0, len(members))
	for signer := range members {
		signers = append(signers, signer)
	}
	slices.SortFunc(signers, common.Address.Cmp)
	for _, signer := range signers {
		if signer != e.Self.Signer {
			urls = append(urls, members[signer])
		}
	}
	publish.Ask(ctx, urls, down, parkedPeerWait, func(ctx context.Context, url string) (publish.ParkedFile,
		error) {
		return peers.Parked(ctx, url, b)
	}, func(url string, f publish.ParkedFile) bool {
		out, ok = parkedProof(b, parkedSource{rows: f.Rows, taken: f.Taken, held: held, untrusted: true}, confirmed,
			pending, root)
		if !ok {
			e.log().Warn("a peer's parked list does not give Token's root", "bucket", b, "peer", url)
		}
		return ok
	})
	return out, ok
}

// replayedParked asks the replay for every open bucket that Token shows no more and no list is stored of, and gives
// those it has read.
func (e *Env) replayedParked(ctx context.Context, open map[uint64]bool,
	firstKept uint64) (map[uint64][]contracts.ParkedRow, error) {
	replay, can := e.Records.(ParkedReplay)
	if !can {
		return nil, nil
	}
	var missing []uint64
	for _, b := range parkedKeys(open) {
		if b >= firstKept {
			continue
		}
		// a replay is long: leaves of it that did not give the root are not asked for again at once
		if at, tried := e.parkedUnproven[b]; tried && e.Clock.Now().Sub(at) < parkedReplayAgain {
			continue
		}
		var stored parkedList
		if err := e.load(parkedListKey(b), &stored); err != nil {
			return nil, err
		}
		if len(stored.File.Rows) == 0 {
			missing = append(missing, b)
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	got, err := replay.ParkedRows(ctx, missing)
	if err != nil && !errors.Is(err, archive.ErrReplaying) {
		e.log().Warn("parked lists not read from the replay", "buckets", len(missing), "error", err)
	}
	return got, nil
}

// replayedProof is the list the replay's leaves give of bucket b, if they give root.
func (e *Env) replayedProof(b uint64, got []contracts.ParkedRow, confirmed, pending takenRows,
	root [32]byte) (publish.ParkedFile, bool) {
	src := parkedSource{rows: make([]publish.ParkedRow, len(got)), untrusted: true}
	for i, r := range got {
		if r.Taken {
			src.taken = append(src.taken, i)
		} else {
			src.rows[i] = parkedRow(r.Wallet, r.Amount)
		}
	}
	file, ok := parkedProof(b, src, confirmed, pending, root)
	if !ok {
		e.log().Warn("the replay's parked list does not give Token's root", "bucket", b)
		if e.parkedUnproven == nil {
			e.parkedUnproven = map[uint64]time.Time{}
		}
		e.parkedUnproven[b] = e.Clock.Now()
	}
	return file, ok
}
