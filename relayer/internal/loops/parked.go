package loops

// The lists of Token's parked balances (spec 5.5.2 "Parking", 7.10 "Parked lists"). Each bucket's 256 leaves are stored
// for good and published as parked/<bucket>.json, with the indices taken back, and parked/index.json says of each
// wallet where it has something parked. A list is published only while it gives the root Token holds: that root is the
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
	// Seen is how many buckets Token had at the last step; Open are those not stored, not yet deep or not agreeing.
	Seen uint64   `json:"seen"`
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
	if info.Buckets == 0 && st.Seen == 0 {
		// nothing was ever parked: there is no unpark to read up to here
		if !deepKnown {
			return nil
		}
		st.Pos = credits.Position{Last: credits.TxID{Seq: deep, Index: math.MaxInt32}, Approximate: true}
		return e.save(parkedState, st)
	}
	recent, changed, complete, err := e.parkedTakeBacks(ctx, &st)
	if err != nil {
		return err
	}
	// a replaced block: the buckets above are gone
	for b := info.Buckets; b < st.Seen; b++ {
		if err := e.dropParked(b); err != nil {
			return err
		}
	}
	open := map[uint64]bool{}
	for _, b := range st.Open {
		if b < info.Buckets {
			open[b] = true
		}
	}
	for b := st.Seen; b < info.Buckets; b++ {
		open[b] = true
	}
	st.Seen = info.Buckets

	var errs []error
	// missed is set by a bucket whose leaves neither Token nor another relayer gives
	missed := false
	look := func(b uint64, replayed []contracts.ParkedRow) {
		done, lacks, err := e.parkedBucket(ctx, b, recent[b], replayed, complete, st.Unread)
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
	for _, b := range parkedWork(&st, open, changed, info.Buckets) {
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
	if err := e.publishParkedIndex(info.Buckets); err != nil {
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

// parkedWork are the buckets a step looks at, newest first.
func parkedWork(st *parkedProgress, open, changed map[uint64]bool, buckets uint64) []uint64 {
	work := map[uint64]bool{}
	for b := range changed {
		if b < buckets {
			work[b] = true
		}
	}
	list := parkedKeys(open)
	n := len(list)
	for _, b := range list[max(n-parkedNewest, 0):] {
		work[b] = true
	}
	if older := list[:max(n-parkedNewest, 0)]; len(older) > 0 {
		for i := range min(parkedOthers, len(older)) {
			work[older[(st.Turn+uint64(i))%uint64(len(older))]] = true
		}
		st.Turn = (st.Turn + parkedOthers) % uint64(len(older))
	}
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
// calls not deep yet, a hint for the root Token shows now; changed the buckets either names. complete: the history is
// read down to its newest row.
func (e *Env) parkedTakeBacks(ctx context.Context, st *parkedProgress) (recent map[uint64]takenRows,
	changed map[uint64]bool, complete bool, err error) {
	recent, changed = map[uint64]takenRows{}, map[uint64]bool{}
	deep, ok := e.deepSeq()
	if !ok {
		return recent, changed, false, nil
	}
	s := &e.parked
	s.History, s.Contract, s.MaxPages = e.Chain, key32(e.Cfg.Contracts.Token), parkedPages
	s.Want = func(r credits.ContractTx) bool { return r.Kind == credits.KindCall && r.Method == "unpark" }
	got, err := s.Scan(ctx, st.Pos, deep)
	if err != nil {
		return nil, nil, false, fmt.Errorf("loops: Token's history: %w", err)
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
		changed[bucket] = true
	}
	for _, p := range got.Pending {
		if p.State != credits.StateFailed {
			add(recent, p)
		}
	}
	if !got.Complete {
		return recent, changed, false, nil
	}
	taken := map[uint64]takenRows{}
	for _, c := range got.Calls {
		if c.Known {
			add(taken, c.ContractTx)
		}
	}
	for b, rows := range taken {
		var all takenRows
		if err := e.load(parkedTakenKey(b), &all); err != nil {
			return nil, nil, false, err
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
			return nil, nil, false, err
		}
	}
	st.Pos = got.Position
	return recent, changed, true, nil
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
		for _, i := range set {
			if i < 0 || i >= len(f.Rows) {
				continue // Check refuses it
			}
			if src.untrusted {
				f.Rows[i] = blank
				if src.held != nil {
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

// parkedBucket brings the list of bucket b up to what Token holds. done: it is stored, served and deep.
func (e *Env) parkedBucket(ctx context.Context, b uint64, pending takenRows, replayed []contracts.ParkedRow, complete,
	unread bool) (done, lacks bool, err error) {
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
				if has {
					src.rows[i] = held[i]
				}
			}
		}
		file, ok = parkedProof(b, src, confirmed, pending, list.Root)
	}
	// Token shows the rows no more: another relayer's list, or the replay's. A list that differs asks them only once
	// that is more than the history being behind
	deep, deepKnown := e.deepSeq()
	overdue := has && stored.BadSince != 0 && deepKnown && deep >= stored.BadSince
	if !ok && list.Rows == nil && (!has || overdue || unread) {
		// the replay gives the leaves as they were made: of no use to a list we hold
		if file, ok = e.peerParked(ctx, b, held, confirmed, pending, list.Root); !ok && !has && replayed != nil {
			file, ok = e.replayedProof(b, replayed, confirmed, pending, list.Root)
		}
	}

	if !ok {
		if !has {
			e.log().Warn("parked list not at hand yet", "bucket", b)
			return false, true, nil
		}
		if stored.BadSince == 0 {
			stored.BadSince = e.Health.Head
		} else if overdue && complete {
			e.alarm(AlarmParkedListDiffers, "bucket", b, "root", hexutil.Encode(list.Root[:]))
			if stored.Served {
				if err := e.Pub.RemoveParked(b); err != nil {
					return false, false, err
				}
				stored.Served = false
				e.indexParked(b, nil)
			}
		}
		return false, false, e.save(parkedListKey(b), stored)
	}
	if !has {
		stored.Since = e.Health.Head
	}
	stored.BadSince = 0
	if !stored.Served || !slices.Equal(stored.File.Taken, file.Taken) || stored.File.Root != file.Root ||
		!slices.Equal(stored.File.Rows, file.Rows) {
		if err := e.Pub.PutParked(file); err != nil {
			return false, false, err
		}
		stored.File, stored.Served = file, true
		e.indexParked(b, &stored.File)
	}
	if deepKnown && deep >= stored.Since {
		stored.Since = 0
	}
	return stored.Since == 0, false, e.save(parkedListKey(b), stored)
}

// peerParked asks the other members for their list of bucket b.
func (e *Env) peerParked(ctx context.Context, b uint64, held []publish.ParkedRow, confirmed, pending takenRows,
	root [32]byte) (out publish.ParkedFile, ok bool) {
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
	publish.Ask(ctx, urls, map[string]bool{}, parkedPeerWait, func(ctx context.Context, url string) (publish.ParkedFile,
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
		if at, tried := e.index.unproven[b]; tried && e.Clock.Now().Sub(at) < parkedReplayAgain {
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
		if e.index.unproven == nil {
			e.index.unproven = map[uint64]time.Time{}
		}
		e.index.unproven[b] = e.Clock.Now()
	}
	return file, ok
}

func (e *Env) dropParked(b uint64) error {
	if err := e.Pub.RemoveParked(b); err != nil {
		return err
	}
	e.indexParked(b, nil)
	return errors.Join(e.Store.DeleteReport(parkedListKey(b)), e.Store.DeleteReport(parkedTakenKey(b)))
}

// parkedIndexed is the served lists as the index shows them: of each bucket the wallet of every index still parked.
type parkedIndexed struct {
	wallets map[uint64][]string
	stale   bool
	// unproven are the buckets whose replayed leaves did not give the root, and when
	unproven map[uint64]time.Time
}

// indexParked takes the list of bucket b, nil when it is not served, into the index.
func (e *Env) indexParked(b uint64, f *publish.ParkedFile) {
	if e.index.wallets == nil {
		return // it is read from the store when first published
	}
	e.index.stale = true
	if f == nil {
		delete(e.index.wallets, b)
		return
	}
	e.index.wallets[b] = stillParked(*f)
}

func stillParked(f publish.ParkedFile) []string {
	out := make([]string, len(f.Rows))
	for i, r := range f.Rows {
		if _, gone := slices.BinarySearch(f.Taken, i); !gone {
			out[i] = r.Wallet
		}
	}
	return out
}

// publishParkedIndex publishes parked/index.json when a list changed, and once after a start.
func (e *Env) publishParkedIndex(buckets uint64) error {
	if e.index.wallets == nil {
		all := map[uint64][]string{}
		for b := range buckets {
			var stored parkedList
			if err := e.load(parkedListKey(b), &stored); err != nil {
				return err
			}
			if stored.Served {
				all[b] = stillParked(stored.File)
			}
		}
		e.index.wallets, e.index.stale = all, true
	}
	if !e.index.stale {
		return nil
	}
	wallets := map[string][][2]uint64{}
	for _, b := range parkedKeys(e.index.wallets) {
		for i, w := range e.index.wallets[b] {
			if w != "" {
				wallets[w] = append(wallets[w], [2]uint64{b, uint64(i)})
			}
		}
	}
	if err := e.Pub.PutParkedIndex(wallets); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	e.index.stale = false
	return nil
}
