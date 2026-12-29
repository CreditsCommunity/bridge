// Package archive keeps the records of the source contracts and gives back those the contracts dropped (plan
// Task 20, Decisions 14 and 30; spec 7.10 "Archive"). Token and Exchange keep their last 512 records and no
// roots, so a record that left a contract is accepted only when re-executing the contract's own history gives
// the same record.
package archive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// Source is a kind of record, as in the published archive/ tree.
type Source string

// The sources. Digests and signer sets are read for the re-derivations of Decision 14 and have no replay.
const (
	Burns       Source = publish.SourceBurns
	Credits     Source = publish.SourceCredits
	Debits      Source = publish.SourceDebits
	Orders      Source = publish.SourceOrders
	FalseClaims Source = publish.SourceFalseClaims
	Digests     Source = publish.SourceDigests
	SignerSets  Source = publish.SourceSignerSets
	// Parked names the replays for the leaves of Token's parked buckets (ParkedRows): no record and nothing of
	// archive/.
	Parked Source = "parked"
)

var (
	ErrNotFound = errors.New("archive: no such record")
	// ErrNotFinal is a record whose block is not deep enough: nothing is signed or served from it.
	ErrNotFinal = errors.New("archive: the record is not final")
)

// targets is the contract each source is read from.
var targets = map[Source]cert.Target{Burns: cert.TargetToken, Credits: cert.TargetToken, Debits: cert.TargetExchange,
	Orders: cert.TargetMint, FalseClaims: cert.TargetCustody, Digests: cert.TargetTally, SignerSets: cert.TargetRegistry,
	Parked: cert.TargetToken}

func replayed(src Source) bool {
	switch src {
	case Burns, Credits, Debits, Orders, FalseClaims:
		return true
	}
	return false
}

func storeName(src Source) string {
	if src == SignerSets {
		return "sets"
	}
	return string(src)
}

// Record is one archived record; the field of its source is set.
type Record struct {
	Source Source
	ID     uint64
	// Seq is a block at which the contract already held the record: the depth is counted from it. From a
	// replay it is the block of the state the creating call wrote; from a getter, the node's head at first
	// sight, which is not below that.
	Seq   int64
	Final bool

	Burn       *contracts.BurnRecord
	Credit     *contracts.CreditRecord
	Debit      *contracts.DebitRecord
	Order      *contracts.OrderRecord
	FalseClaim *contracts.FalseClaimRec
	Digest     *contracts.DigestPeriod
	Set        *contracts.SetRecord
}

func (r *Record) value() any {
	switch {
	case r.Burn != nil:
		return r.Burn
	case r.Credit != nil:
		return r.Credit
	case r.Debit != nil:
		return r.Debit
	case r.Order != nil:
		return r.Order
	case r.FalseClaim != nil:
		return r.FalseClaim
	case r.Digest != nil:
		return r.Digest
	}
	return r.Set
}

// data is the record as stored and published.
func (r Record) data() ([]byte, error) { return json.Marshal(r.value()) }

func decodeAs[T any](data []byte) (*T, error) {
	v := new(T)
	if err := json.Unmarshal(data, v); err != nil {
		return nil, fmt.Errorf("archive: record: %w", err)
	}
	return v, nil
}

// decode reads a record of src and id; a record of another id is an error.
func decode(src Source, id uint64, data []byte) (r Record, err error) {
	r = Record{Source: src, ID: id}
	own := id
	switch src {
	case Burns:
		if r.Burn, err = decodeAs[contracts.BurnRecord](data); err == nil {
			own = r.Burn.ID
		}
	case Credits:
		if r.Credit, err = decodeAs[contracts.CreditRecord](data); err == nil {
			own = r.Credit.ID
		}
	case Debits:
		if r.Debit, err = decodeAs[contracts.DebitRecord](data); err == nil {
			own = r.Debit.ID
		}
	case Orders:
		if r.Order, err = decodeAs[contracts.OrderRecord](data); err == nil {
			own = r.Order.DepositID
		}
	case FalseClaims:
		if r.FalseClaim, err = decodeAs[contracts.FalseClaimRec](data); err == nil {
			own = r.FalseClaim.FalseID
		}
	case Digests:
		if r.Digest, err = decodeAs[contracts.DigestPeriod](data); err == nil {
			own = r.Digest.Period
		}
	case SignerSets:
		if r.Set, err = decodeAs[contracts.SetRecord](data); err == nil {
			own = r.Set.Nonce
		}
	default:
		err = fmt.Errorf("archive: unknown source %q", src)
	}
	if err == nil && own != id {
		err = fmt.Errorf("archive: record %d of %s under %d", own, src, id)
	}
	return r, err
}

// Leaf is what makes two records the same one: the hash a certificate of it signs (of a debit, its channel
// leaf). The times and a credit's residual are not in it. Digests and sets hash as stored.
func (r Record) Leaf(bridge [32]byte) ([32]byte, error) {
	var f cert.Fact
	var err error
	switch {
	case r.Burn != nil:
		b := r.Burn
		f, err = cert.NewBurn(b.ID, b.Kind, b.From, b.To, b.Amount, b.CreditsTo, b.Fallback)
	case r.Credit != nil:
		c := r.Credit
		f, err = cert.NewExchangeCredit(c.ID, c.Kind, c.Wallet, c.Amount, c.Price)
	case r.Debit != nil:
		return r.Debit.Leaf(), nil
	case r.Order != nil:
		o := r.Order
		f, err = cert.NewMintOrder(o.DepositID, o.To, o.Net, o.Fee, o.Conversion, o.MaxCsPrice)
	case r.FalseClaim != nil:
		c := r.FalseClaim
		f, err = cert.NewFalseClaim(c.FalseID, c.Signer, c.WithdrawalID, c.ClaimHash, c.Prover, c.ProvedAt)
	default:
		data, err := r.data()
		return sha256.Sum256(data), err
	}
	if err != nil {
		return [32]byte{}, fmt.Errorf("archive: record %d of %s: %w", r.ID, r.Source, err)
	}
	return f.StructHash(bridge), nil
}

// StoreAPI is what the archive keeps in the store; store.Store implements it.
type StoreAPI interface {
	CheckpointStore
	PutRecord(src string, id uint64, rec []byte, seq int64, final bool) error
	Record(src string, id uint64) (rec []byte, seq int64, final, ok bool, err error)
	Cursor(name string) (uint64, error)
	SetCursor(name string, v uint64) error
	PutReport(key string, data []byte) error
	Report(key string) ([]byte, bool, error)
}

// Depth says whether a block is deep enough to sign from, and which block was last uncertain; credits.Health
// is one.
type Depth interface {
	SafeToSign(seq int64) bool
	Uncertain() int64
}

// Options is what an Archive needs besides its store, its publisher, its peers and the contracts.
type Options struct {
	Chain     credits.Chain
	Replayer  *Replayer // nil: no record is taken from the history
	Bridge    [32]byte  // Registry's key
	Contracts map[cert.Target][32]byte
	PeerURLs  func() []string
	Alarm     func(name string, critical bool, details string)
	SLA       time.Duration    // the relay SLA, after which a replay that is still wanted raises an alarm; 1 h if zero
	Now       func() time.Time // time.Now if nil
}

// Archive is the relayer's archive. It is safe for concurrent use; one operation runs at a time, and the
// replays run beside them. Close it to stop them.
type Archive struct {
	st       StoreAPI
	pub      *publish.Publisher
	peers    publish.PeerFetcher
	ten      func() contracts.Ten
	o        Options
	replayer *Replayer
	mu       sync.Mutex
	depth    Depth // of the last Step; nil makes nothing final

	ctx     context.Context // of the replays
	stop    context.CancelFunc
	wg      sync.WaitGroup
	closed  bool
	jobs    map[cert.Target]*job
	pending map[recordKey]replayedRecord
	wanted  map[Source]time.Time // since when a source waits for a replay that has not given its records
	parked  parkedRead           // ParkedRows

	alarmMu sync.Mutex
	alarms  []alarm
}

// New is the archive on st. It gives the replayer its checkpoints, its snapshots and the contracts.
func New(st StoreAPI, pub *publish.Publisher, peers publish.PeerFetcher, ten func() contracts.Ten, o Options) *Archive {
	if o.Alarm == nil {
		o.Alarm = func(string, bool, string) {}
	}
	if o.PeerURLs == nil {
		o.PeerURLs = func() []string { return nil }
	}
	if o.SLA <= 0 {
		o.SLA = relaySLA
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	a := &Archive{st: st, pub: pub, peers: peers, ten: ten, o: o, replayer: o.Replayer, jobs: map[cert.Target]*job{},
		pending: map[recordKey]replayedRecord{}, wanted: map[Source]time.Time{}}
	a.ctx, a.stop = context.WithCancel(context.Background())
	if r := o.Replayer; r != nil {
		r.store, r.snapshots, r.targets, r.alarm = st, a.snapshot, o.Contracts, a.raise
	}
	return a
}

func (a *Archive) mismatch(details string) error {
	a.raise(AlarmRebuildMismatch, true, details)
	return fmt.Errorf("%w: %s", ErrRebuildMismatch, details)
}

// ---- snapshots ----------------------------------------------------------------------------------------------

func (a *Archive) common(t cert.Target) contracts.Common {
	c := a.ten().Target(t)
	return c
}

func snapshotKey(t cert.Target, period uint64) string {
	return "snapshot/" + strconv.Itoa(int(t)) + "/" + strconv.FormatUint(period, 10)
}

// snapshotRead is how a stored snapshot was read: the node's head after the first reading of its words, and Deep
// once they were read again with that head deep. Only a Deep one is used.
type snapshotRead struct {
	Head int64
	Deep bool
}

func (a *Archive) snapshotRead(key string) (r snapshotRead, ok bool, err error) {
	data, ok, err := a.st.Report(key + "/read")
	if err != nil || !ok {
		return r, false, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, false, fmt.Errorf("archive: %s: %w", key, err)
	}
	return r, true, nil
}

// snapshot is the replayer's SnapshotSource: the archived one of that hour read at depth, else the contract's own.
func (a *Archive) snapshot(ctx context.Context, t cert.Target, period uint64) ([][32]byte, bool, error) {
	key := snapshotKey(t, period)
	read, _, err := a.snapshotRead(key)
	if err != nil {
		return nil, false, err
	}
	data, ok, err := a.st.Report(key)
	if err != nil {
		return nil, false, err
	}
	if ok && read.Deep {
		if len(data) == 0 || len(data)%32 != 0 {
			return nil, false, fmt.Errorf("archive: snapshot of hour %d: %d bytes", period, len(data))
		}
		words := make([][32]byte, len(data)/32)
		for i := range words {
			copy(words[i][:], data[32*i:])
		}
		return words, true, nil
	}
	c := a.common(t)
	if c == nil {
		return nil, false, nil
	}
	snaps, err := c.Snapshot(ctx)
	if err != nil {
		return nil, false, err
	}
	for _, s := range snaps {
		if s.Period == period {
			return s.Words, true, nil
		}
	}
	return nil, false, nil
}

// keepSnapshots archives the hourly snapshots of the replayed contracts: a replay's records and checkpoints
// are accepted only against one, and a contract keeps two hours. A year of them is about 25 MB of values (64
// words of 32 bytes an hour over the four contracts), some 40 MB in the store.
func (a *Archive) keepSnapshots(ctx context.Context) error {
	var errs []error
	for t := range a.o.Contracts {
		c := a.common(t)
		if contractNames[t] == "" || c == nil {
			continue
		}
		snaps, err := c.Snapshot(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("archive: snapshot of %s: %w", contractNames[t], err))
			continue
		}
		for _, s := range snaps {
			var data []byte
			for _, w := range s.Words {
				data = append(data, w[:]...)
			}
			if err := a.keepSnapshot(ctx, snapshotKey(t, s.Period), data); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// keepSnapshot stores the words the contract serves for a period: the block of a reading may be replaced, so they
// overwrite other words, and are trusted once the same are read again with the head of the first reading deep.
func (a *Archive) keepSnapshot(ctx context.Context, key string, data []byte) error {
	old, ok, err := a.st.Report(key)
	if err != nil {
		return err
	}
	read, dated, err := a.snapshotRead(key)
	if err != nil {
		return err
	}
	same := ok && bytes.Equal(old, data)
	switch {
	case same && dated && read.Deep:
		return nil
	case same && dated && a.depth != nil && read.Head > a.depth.Uncertain():
		if !a.depth.SafeToSign(read.Head) {
			return nil
		}
		read.Deep = true
	default:
		head, err := a.head(ctx)
		if err != nil {
			return err
		}
		read = snapshotRead{Head: head}
	}
	meta, err := json.Marshal(read)
	if err != nil {
		return err
	}
	// untrusted before the words change, trusted only after they are there
	if !same {
		if err := a.st.PutReport(key+"/read", meta); err != nil {
			return err
		}
		return a.st.PutReport(key, data)
	}
	return a.st.PutReport(key+"/read", meta)
}

// ---- storing ------------------------------------------------------------------------------------------------

// publish puts a final record in the published tree, if it is not there.
func (a *Archive) publish(r Record, data []byte) error {
	if _, ok, err := a.pub.GetArchive(string(r.Source), r.ID); err == nil && ok {
		return nil
	}
	return a.pub.PutArchive(publish.ArchiveFile{Source: string(r.Source), ID: r.ID, Record: data, Seq: r.Seq}, true)
}

// keep stores r, final or not, and publishes a final one. A final record never changes.
func (a *Archive) keep(r Record, final bool) error {
	data, err := r.data()
	if err != nil {
		return err
	}
	if err := a.st.PutRecord(storeName(r.Source), r.ID, data, r.Seq, final); err != nil {
		return err
	}
	if final {
		return a.publish(r, data)
	}
	return nil
}

// stored is the record of the store.
func (a *Archive) stored(src Source, id uint64) (r Record, ok bool, err error) {
	data, seq, final, ok, err := a.st.Record(storeName(src), id)
	if err != nil || !ok {
		return r, false, err
	}
	r, err = decode(src, id, data)
	r.Seq, r.Final = seq, final
	return r, err == nil, err
}

// see takes a record read from its contract, with the node's head after the reading. At first sight it is
// kept as not final; it becomes final when the block of first sight is deep and it is still the same.
func (a *Archive) see(r Record) error {
	old, ok, err := a.stored(r.Source, r.ID)
	if err != nil {
		return err
	}
	if !ok {
		return a.keep(r, false)
	}
	was, err := old.Leaf(a.o.Bridge)
	if err != nil {
		return err
	}
	now, err := r.Leaf(a.o.Bridge)
	if err != nil {
		return err
	}
	switch {
	case old.Final && was != now:
		return a.mismatch(fmt.Sprintf("%s %d changed after it was final", r.Source, r.ID))
	case old.Final:
		data, err := old.data()
		if err != nil {
			return err
		}
		return a.publish(old, data)
	case was != now || old.Seq <= a.depth.Uncertain():
		// another record took its place, or the block of first sight may have been replaced: the depth starts again
		return a.keep(r, false)
	case a.depth.SafeToSign(old.Seq):
		r.Seq = old.Seq
		return a.keep(r, true)
	}
	return nil
}

func (a *Archive) head(ctx context.Context) (int64, error) {
	info, err := a.o.Chain.Sync(ctx)
	if err != nil {
		return 0, fmt.Errorf("archive: %w", err)
	}
	return info.LastBlock, nil
}

// ---- Step ---------------------------------------------------------------------------------------------------

// live reads at most 100 records of a source with sequential ids from id, as the contract keeps them now.
func (a *Archive) live(ctx context.Context, src Source, id uint64) ([]Record, error) {
	t := a.ten()
	var out []Record
	switch src {
	case Burns:
		l, err := t.Token.BurnsFrom(ctx, id, txPage)
		if err != nil {
			return nil, err
		}
		for _, v := range l {
			out = append(out, Record{Source: src, ID: v.ID, Burn: &v})
		}
	case Credits:
		l, err := t.Token.CreditsFrom(ctx, id, txPage)
		if err != nil {
			return nil, err
		}
		for _, v := range l {
			v.Residual = 0 // it changes while the credit is used, and is no part of the record
			out = append(out, Record{Source: src, ID: v.ID, Credit: &v})
		}
	case Debits:
		l, err := t.Exchange.DebitsFrom(ctx, id, txPage)
		if err != nil {
			return nil, err
		}
		for _, v := range l {
			out = append(out, Record{Source: src, ID: v.ID, Debit: &v})
		}
	default:
		return nil, fmt.Errorf("archive: %s has no list", src)
	}
	return out, nil
}

// next is the id the next record of src takes in the contract: every id below it was made.
func (a *Archive) next(ctx context.Context, src Source) (uint64, error) {
	t := a.ten()
	switch src {
	case Burns:
		return t.Token.NextWithdrawalID(ctx)
	case Credits:
		return t.Token.NextCreditID(ctx)
	case Debits:
		return t.Exchange.NextDebitID(ctx)
	}
	return 0, fmt.Errorf("archive: %s has no list", src)
}

// one reads the record of id as the contract keeps it now.
func (a *Archive) one(ctx context.Context, src Source, id uint64) (r Record, ok bool, err error) {
	t := a.ten()
	r = Record{Source: src, ID: id}
	switch src {
	case Burns:
		v, found, err := t.Token.Burn(ctx, id)
		r.Burn = &v
		return r, found, err
	case Credits:
		v, found, err := t.Token.Credit(ctx, id)
		v.Residual = 0
		r.Credit = &v
		return r, found, err
	case Debits:
		v, found, err := t.Exchange.Debit(ctx, id)
		r.Debit = &v
		return r, found, err
	case Orders:
		v, found, err := t.Mint.Order(ctx, id)
		r.Order = &v
		return r, found, err
	case FalseClaims:
		v, found, err := t.Custody.FalseClaim(ctx, id)
		r.FalseClaim = &v
		return r, found, err
	}
	return r, false, fmt.Errorf("archive: %s is not read one by one", src)
}

func (a *Archive) has(src Source) bool {
	t := a.ten()
	switch targets[src] {
	case cert.TargetToken:
		return t.Token != nil
	case cert.TargetExchange:
		return t.Exchange != nil
	case cert.TargetMint:
		return t.Mint != nil
	case cert.TargetCustody:
		return t.Custody != nil
	case cert.TargetTally:
		return t.Tally != nil
	case cert.TargetRegistry:
		return t.Registry != nil
	}
	return false
}

// Step reads the new records of every source: each is kept at first sight as not final, and again as final,
// and published, once it is deep. It goes on with the other sources when one fails. It never waits for a replay.
func (a *Archive) Step(ctx context.Context, e Depth) error {
	defer a.flush()
	hashes, herr := a.hashes(ctx, a.due(e))
	a.mu.Lock()
	defer a.mu.Unlock()
	a.depth = e
	a.late()
	errs := []error{herr, a.keepSnapshots(ctx), a.finalize(hashes)}
	for _, src := range []Source{Burns, Credits, Debits, Orders, FalseClaims, Digests, SignerSets} {
		if !a.has(src) {
			continue
		}
		var err error
		switch src {
		case Burns, Credits, Debits:
			err = a.stepList(ctx, src)
		case Orders:
			err = a.stepOrders(ctx)
		case FalseClaims:
			err = a.stepClaims(ctx)
		case Digests:
			err = a.stepDigests(ctx)
		case SignerSets:
			err = a.stepSets(ctx)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("archive: %s: %w", src, err))
		}
		if ctx.Err() != nil {
			break
		}
	}
	return errors.Join(errs...)
}

const (
	// keptLists is how many of their newest burns, credits and debits Token and Exchange keep (Ledger.KEPT, Exchange's
	// debits). It only says where to look first: a contract that keeps more or fewer is read rightly, by more
	// replays.
	keptLists = 512
	// keptSets is how many of its newest signer sets Registry keeps in full (Sets.KEEP); a hint, as keptLists is.
	keptSets = 64
	// scanPages bounds the pages of 100 ids one Step reads from the cursor before it goes to the newest keptLists.
	scanPages = 16
)

func cursorName(src Source) string { return "archive." + string(src) }

// advance moves the cursor of src over the records that are final.
func (a *Archive) advance(src Source, cursor uint64) error {
	next := cursor
	for {
		_, _, final, ok, err := a.st.Record(storeName(src), next)
		if err != nil {
			return err
		}
		if !ok || !final {
			break
		}
		next++
	}
	if next == cursor {
		return nil
	}
	return a.st.SetCursor(cursorName(src), next)
}

// stepList follows a source with sequential ids. Records that left the contract unseen (more than it keeps
// between two readings) are taken from the history.
func (a *Archive) stepList(ctx context.Context, src Source) error {
	cursor, err := a.st.Cursor(cursorName(src))
	if err != nil {
		return err
	}
	end, err := a.next(ctx, src)
	if err != nil {
		return err
	}
	// The contract's list shows the kept records among 100 ids, so an id it made and no longer shows is known only
	// by the next id. Such ids, as far as they follow each other, are one gap; the first gap the store lacks is
	// replayed, the later ones by the Steps after it.
	var gapErr error
	asked, open, gapFrom := false, false, uint64(0)
	closeGap := func(to uint64) {
		if open && !asked && gapErr == nil {
			asked, gapErr = a.fill(src, gapFrom, to)
		}
		open = false
	}
	pages := 0
	for next := cursor; next < end; pages++ {
		if pages == scanPages && end-next > keptLists {
			// far behind: the newest records are kept before they leave the contract too, and what lies between is
			// read as the cursor comes to it
			closeGap(end - keptLists - 1)
			next = end - keptLists
		}
		l, err := a.live(ctx, src, next)
		if err != nil {
			return err
		}
		head, err := a.head(ctx)
		if err != nil {
			return err
		}
		at := next
		for _, r := range l {
			if r.ID < at || r.ID-next >= txPage {
				return fmt.Errorf("the contract gave record %d out of order", r.ID)
			}
			if r.ID > at && !open {
				open, gapFrom = true, at
			}
			if open {
				closeGap(r.ID - 1)
			}
			r.Seq = head
			if err := a.see(r); err != nil {
				return err
			}
			at = r.ID + 1
		}
		// a record made since the next id was read is no gap before it: the next Step reads it
		if pageEnd := min(next+txPage, end); at < pageEnd {
			if !open {
				open, gapFrom = true, at
			}
			at = pageEnd
		}
		next = at
	}
	closeGap(end - 1)
	return errors.Join(gapErr, a.advance(src, cursor))
}

// held reports that the store has id as final, or that a replay has given it and it waits for its depth.
func (a *Archive) held(src Source, id uint64) (bool, error) {
	if _, ok := a.pending[recordKey{src, id}]; ok {
		return true, nil
	}
	_, _, final, _, err := a.st.Record(storeName(src), id)
	return final, err
}

// fill has the records from..to replayed, those the store does not have yet; asked is false when it has them all.
func (a *Archive) fill(src Source, from, to uint64) (asked bool, err error) {
	for ; from <= to; from++ {
		ok, err := a.held(src, from)
		if err != nil {
			return false, err
		}
		if !ok {
			break
		}
	}
	if from > to {
		return false, nil
	}
	// a longer gap is filled by the replays after this one
	err = a.request(src, from, from, min(to, from+maxRebuild-1))
	if err != nil && !errors.Is(err, ErrReplaying) && !errors.Is(err, ErrUnverified) { // those are waits
		return true, err
	}
	return true, nil
}

// stepOrders follows Mint's orders, whose ids are deposit ids: sparse, and not created in order. The cursor
// stays at the lowest id that may still get one; an order missed here is replayed when Get asks for it.
func (a *Archive) stepOrders(ctx context.Context) error {
	cursor, err := a.st.Cursor(cursorName(Orders))
	if err != nil {
		return err
	}
	m := a.ten().Mint
	below, err := m.MintedBelow(ctx)
	if err != nil {
		return err
	}
	pending := uint64(math.MaxUint64)
	// Mint keeps 1,024 orders; ids above mintedBelow are minted out of order
	for from := cursor; from < below+1024; from += txPage {
		l, err := m.OrdersFrom(ctx, from, txPage)
		if err != nil {
			return err
		}
		head, err := a.head(ctx)
		if err != nil {
			return err
		}
		for _, v := range l {
			if err := a.see(Record{Source: Orders, ID: v.DepositID, Seq: head, Order: &v}); err != nil {
				return err
			}
			if _, _, final, ok, err := a.st.Record(storeName(Orders), v.DepositID); err != nil {
				return err
			} else if ok && !final {
				pending = min(pending, v.DepositID)
			}
		}
	}
	// what Mint shows as minted is passed once that reading is deep
	deep, err := a.deepMark(ctx, cursorName(Orders), cursor, below)
	if err != nil {
		return err
	}
	if next := min(deep, pending); next > cursor {
		return a.st.SetCursor(cursorName(Orders), next)
	}
	return nil
}

// watermark is a value a contract showed at the head, with the node's head after that reading.
type watermark struct {
	Value uint64
	Head  int64
}

// deepMark takes now, a mark just read at the head, and returns the highest mark known deep, 0 when none is: the
// cursor name, now at reached, moves no further.
func (a *Archive) deepMark(ctx context.Context, name string, reached, now uint64) (uint64, error) {
	key := "watermark/" + name
	data, held, err := a.st.Report(key)
	if err != nil {
		return 0, err
	}
	var w watermark
	if held {
		if err := json.Unmarshal(data, &w); err != nil {
			return 0, fmt.Errorf("archive: watermark of %s: %w", name, err)
		}
	}
	var deep uint64
	switch {
	case held && w.Head <= a.depth.Uncertain(): // a block of the reading may be gone
	case held && !a.depth.SafeToSign(w.Head):
		return 0, nil // it waits
	case held:
		deep = min(w.Value, now)
	}
	// with nothing more to wait for, a mark of 0 takes the place of the old one
	next := watermark{}
	if now > max(reached, deep) {
		head, err := a.head(ctx)
		if err != nil {
			return 0, err
		}
		next = watermark{now, head}
	}
	if !held && next == (watermark{}) {
		return deep, nil
	}
	if data, err = json.Marshal(next); err != nil {
		return 0, err
	}
	return deep, a.st.PutReport(key, data)
}

// stepClaims follows Custody's false claims, of which the last 256 are kept.
func (a *Archive) stepClaims(ctx context.Context) error {
	cursor, err := a.st.Cursor(cursorName(FalseClaims))
	if err != nil {
		return err
	}
	for next := cursor; ; next++ {
		r, ok, err := a.one(ctx, FalseClaims, next)
		if err != nil {
			return err
		}
		if !ok {
			// gone, or not made yet: a later one that is kept means gone
			if _, later, err := a.one(ctx, FalseClaims, next+256); err != nil {
				return err
			} else if !later {
				break
			}
			first := next + 1
			for ; first < next+256; first++ {
				if _, kept, err := a.one(ctx, FalseClaims, first); err != nil {
					return err
				} else if kept {
					break
				}
			}
			if _, err := a.fill(FalseClaims, next, first-1); err != nil {
				return err
			}
			next = first - 1
			continue
		}
		if r.Seq, err = a.head(ctx); err != nil {
			return err
		}
		if err := a.see(r); err != nil {
			return err
		}
	}
	return a.advance(FalseClaims, cursor)
}

// stepDigests keeps the digest periods of Tally. The newest one still takes submissions and stays not final.
func (a *Archive) stepDigests(ctx context.Context) error {
	d, err := a.ten().Tally.Digests(ctx)
	if err != nil {
		return err
	}
	head, err := a.head(ctx)
	if err != nil {
		return err
	}
	for i, p := range d.Periods {
		r := Record{Source: Digests, ID: p.Period, Seq: head, Digest: &p}
		old, ok, err := a.stored(Digests, p.Period)
		if err != nil {
			return err
		}
		if ok && old.Final {
			continue
		}
		if i == len(d.Periods)-1 {
			err = a.keep(r, false)
		} else {
			err = a.see(r)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// stepSets keeps Registry's signer sets.
func (a *Archive) stepSets(ctx context.Context) error {
	cursor, err := a.st.Cursor(cursorName(SignerSets))
	if err != nil {
		return err
	}
	reg := a.ten().Registry
	current, err := reg.CopySet(ctx, -1)
	if err != nil || len(current.Members) == 0 { // none before the genesis
		return err
	}
	// Registry keeps its newest sets in full and of older ones the hash or nothing: such a set is never to be had
	// again, so the cursor passes it. A store far behind starts at the oldest set Registry may still keep.
	from, gone := cursor, map[uint64]bool{}
	if current.Nonce >= keptSets && current.Nonce-keptSets+1 > from && current.Nonce <= math.MaxInt64 {
		oldest := current.Nonce - keptSets + 1
		v, ok, err := reg.SignerSetRecord(ctx, int64(oldest-1))
		if err != nil {
			return err
		}
		if !ok || !v.Kept { // sets leave by age: none before it is kept either
			from = oldest
		}
	}
	for nonce := from; nonce <= current.Nonce && nonce <= math.MaxInt64; nonce++ {
		v, ok, err := reg.SignerSetRecord(ctx, int64(nonce))
		if err != nil {
			return err
		}
		if !ok || !v.Kept {
			// the newest keptSets Registry always keeps: one of them not shown is an odd answer, and read again
			if nonce+keptSets > current.Nonce {
				break
			}
			gone[nonce] = true
			continue
		}
		head, err := a.head(ctx)
		if err != nil {
			return err
		}
		if err := a.see(Record{Source: SignerSets, ID: nonce, Seq: head, Set: &v}); err != nil {
			return err
		}
	}
	next := max(cursor, from)
	for {
		_, _, final, ok, err := a.st.Record(storeName(SignerSets), next)
		if err != nil {
			return err
		}
		if !gone[next] && (!ok || !final) {
			break
		}
		next++
	}
	if next == cursor {
		return nil
	}
	return a.st.SetCursor(cursorName(SignerSets), next)
}

// ---- Get ----------------------------------------------------------------------------------------------------

// listed says that src is a list of its contract, with a next id.
func listed(src Source) bool { return src == Burns || src == Credits || src == Debits }

// ordersGone is the last id before the first order Mint still holds above id, within one replay's bound. Mint keeps
// its 1,024 orders of the highest ids, none of them above mintedBelow + 1,024.
func (a *Archive) ordersGone(ctx context.Context, id uint64) (uint64, error) {
	m := a.ten().Mint
	below, err := m.MintedBelow(ctx)
	if err != nil {
		return 0, err
	}
	end := min(below+1024, id+maxRebuild)
	for from := id + 1; from < end; from += txPage {
		l, err := m.OrdersFrom(ctx, from, txPage)
		if err != nil {
			return 0, err
		}
		if len(l) > 0 {
			return min(l[0].DepositID, end) - 1, nil
		}
	}
	return max(end, id+1) - 1, nil
}

// Get is a final record: from the store, else, once it left its contract, from a replay of the contract's
// history, which a peer's copy never replaces (a copy that differs is refused). The replay runs on its own:
// ErrReplaying is a record it is reading, ErrUnverified one that nothing confirms yet. ErrNotFinal is a record that exists and may not be used yet;
// ErrArchiveGap one that only a history the node does not give could show.
func (a *Archive) Get(ctx context.Context, src Source, id uint64) (Record, error) {
	defer a.flush()
	a.mu.Lock()
	defer a.mu.Unlock()
	var none Record
	if _, ok := targets[src]; !ok {
		return none, fmt.Errorf("archive: unknown source %q", src)
	}
	r, ok, err := a.stored(src, id)
	if err != nil {
		return none, err
	}
	if (!ok || !r.Final) && !a.has(src) {
		return none, fmt.Errorf("archive: no contract for %s", src)
	}
	if ok && r.Final {
		return r, nil
	}
	if !replayed(src) {
		if ok {
			return none, ErrNotFinal
		}
		return none, ErrNotFound
	}
	// the next id first: a record made between the two reads is then found, or not yet counted
	var end uint64
	if listed(src) {
		if end, err = a.next(ctx, src); err != nil {
			return none, err
		}
	}
	_, live, err := a.one(ctx, src, id)
	if err != nil {
		return none, err
	}
	if _, waiting := a.pending[recordKey{src, id}]; live || waiting {
		return none, ErrNotFinal // Step keeps it, and makes it final once it is deep
	}
	// one replay reads all the records that left the contract: from the first the archive still lacks
	from, to := id, id
	switch src {
	case Burns, Credits, Debits:
		// the contract shows no record it no longer keeps: only its next id says whether it made this one
		if id >= end {
			return none, ErrNotFound
		}
		cursor, err := a.st.Cursor(cursorName(src))
		if err != nil {
			return none, err
		}
		for from = max(min(cursor, id), id-min(id, maxRebuild-1)); from < id; from++ {
			if held, err := a.held(src, from); err != nil {
				return none, err
			} else if !held {
				break
			}
		}
		// with it, the later ids that are too old for the contract to keep
		if end > keptLists && id < end-keptLists {
			to = min(end-keptLists-1, from+maxRebuild-1)
		}
	case Orders:
		// with it, the later ones that left Mint; nothing is read when request refuses anyway: while a replay of
		// Mint runs, or while what one said of id stands
		if j := a.jobs[targets[src]]; j == nil || j.over && a.answered(j, src, id) == nil {
			if to, err = a.ordersGone(ctx, id); err != nil {
				return none, err
			}
		}
	}
	return none, a.request(src, id, from, to)
}

// Final is the record of src and id that the store holds as final, the one Get would give, without reading any chain
// or waiting for one; ok is false for every other.
func (a *Archive) Final(src Source, id uint64) (Record, bool, error) {
	r, ok, err := a.stored(src, id)
	if err != nil || !ok || !r.Final {
		return Record{}, false, err
	}
	return r, true, nil
}
