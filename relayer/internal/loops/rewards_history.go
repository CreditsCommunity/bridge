package loops

// What Rewards and Mint were given, read from their own call histories on the relayer's node: the archive of the
// re-derivations of Decision 14 for the participation of Mint (source 9) and for the Payout parts. A contract keeps
// none of these inputs once it has used them.
//
// A history is read from its first call on, oldest first, a bounded number of pages a step. What is stored is only what
// an open epoch still needs, with the place reached, so that a restart goes on from there.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/period"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	rwInputsMint    = "rewards-inputs/mint"
	rwInputsRewards = "rewards-inputs/rewards"
	// rwScanPages bounds the reads of one step, of rwScanRows rows each.
	rwScanPages = 20
	rwScanRows  = 100
	// rwCheckpointBlocks is how far the place reached moves before the kept state to go back to is renewed.
	rwCheckpointBlocks = 1000
	// rwWitnessMs is how long after a mint a signature still counts for participation (Witness.PART_MS), and how long
	// after its end an epoch closes.
	rwWitnessMs = 600_000
	// rwKeptEpochs is how far back the inputs of an epoch are kept.
	rwKeptEpochs = 3
	rwMaxWallets = 64
	// rwSeqWindow bounds the status seqs remembered.
	rwSeqWindow     = 4096
	rwOwnerDefault  = 200_000
	rwOwnerMax      = 500_000
	rwRaiseDelayMs  = 7 * 86_400_000
	rwKindParam     = "1"
	rwCountParts    = "participation."
	rwCountStatuses = "statuses"
	rwCountMints    = "mints"
)

// rwSignerSet is the copy's current set.
type rwSignerSet struct {
	Nonce   uint64
	Members []cert.Member
}

// rwStatusRec is Rewards' mirror record of a wallet.
type rwStatusRec struct {
	Seq    uint64
	Status uint8
	Cs     [32]byte
}

type rwRaise struct {
	DueMs int64
	Value uint64
}

// rwEpoch is what Rewards holds for an epoch, and the inputs of its close as of the first call that closed it.
type rwEpoch struct {
	Parts  map[uint8]string  `json:",omitempty"` // participation payload by source
	Payees map[string]string `json:",omitempty"` // payload by member (base58)
	Inputs *RewardInputs     `json:",omitempty"`
	// Changed: a set or a status changed after Inputs were taken; Unsure: and a call of the close came after that.
	Changed, Unsure bool `json:",omitempty"`
	// Unreadable: a successful relay in the epoch after it cannot be read.
	Unreadable bool `json:",omitempty"`
}

// rwMintEpoch are the counts of an open Mint epoch.
type rwMintEpoch struct {
	Expected uint64
	Done     map[string]uint64 // by node wallet (base58)
	// Last are its newest mints, for the call that wakes a quiet Mint.
	Last []rwMintID
}

type rwMintID struct {
	ID   uint64
	Hash [32]byte
}

// rwLastMints bounds rwMintEpoch.Last.
const rwLastMints = 8

// rwRecord is a mint whose signatures still count.
type rwRecord struct {
	Epoch  uint64
	TimeMs int64
	Hash   [32]byte
	Nonce  uint64
	Frozen bool
	Mask   map[string]bool
}

// rwState is one contract's inputs, up to the row Last.
type rwState struct {
	Last rwAnchor
	// Offset is where Last was last seen, from the newest row; Low and High bound the search of the number of rows
	// while nothing is read.
	Offset    int64
	Low, High int64
	Searching bool
	Missed    int // reads in a row that did not show Last where the history should
	// Open are the calls not applied yet, in history order, at most rwMaxOpen.
	Open []rwCall `json:",omitempty"`
	// While Open is full, the state rows of its calls are searched above Last: Ahead is how far, and it only moves on.
	// Cached are the state rows seen there of calls not read yet; Dropped is the first call whose row found no room.
	Ahead   rwPlace
	Cached  rwOutcomes
	Dropped credits.TxID
	// Marks are successful state rows that wait for the calls before them: by the epoch a call then would close.
	Marks map[uint64]rwMark `json:",omitempty"`
	// Unreadable are the Mint epochs with a successful call that cannot be read.
	Unreadable map[uint64]bool `json:",omitempty"`

	Set    *rwSignerSet `json:",omitempty"`
	Joined map[string]int64
	Status map[string]rwStatusRec
	Seen   map[uint64]bool // status seqs counted
	MaxSeq uint64
	Owner  uint64
	Raise  *rwRaise `json:",omitempty"`
	Epochs map[uint64]*rwEpoch
	Mint   map[uint64]*rwMintEpoch
	Mints  map[uint64]*rwRecord
	// Built is the rebuilt Participation payload of a closed mint epoch.
	Built map[uint64]string
	// Counts are the calls read per channel, all of them, to be compared with the contract's own counters.
	Counts map[string]uint64
	LastMs int64 // of the newest call applied
	// Uncertain is the newest replaced block seen at the last read.
	Uncertain int64
	// Complete: the last step reached the end of the deep rows; Waiting are the successful calls above them or still
	// open, per channel.
	Complete bool
	Waiting  map[string]uint64 `json:"-"`
}

// rwMark is a successful call at TimeMs, by its state row at Pos.
type rwMark struct {
	Pos    credits.TxID
	TimeMs int64
}

// rwStored is the state and, to go back to after a replaced block, an older one.
type rwStored struct {
	Now   rwState
	Check *rwState `json:",omitempty"`
}

func (s *rwState) init() {
	if s.Owner == 0 && s.Last == (rwAnchor{}) {
		s.Owner = rwOwnerDefault
	}
	if s.Joined == nil {
		s.Joined = map[string]int64{}
	}
	if s.Status == nil {
		s.Status = map[string]rwStatusRec{}
	}
	if s.Seen == nil {
		s.Seen = map[uint64]bool{}
	}
	if s.Epochs == nil {
		s.Epochs = map[uint64]*rwEpoch{}
	}
	if s.Mint == nil {
		s.Mint = map[uint64]*rwMintEpoch{}
	}
	if s.Mints == nil {
		s.Mints = map[uint64]*rwRecord{}
	}
	if s.Built == nil {
		s.Built = map[uint64]string{}
	}
	if s.Counts == nil {
		s.Counts = map[string]uint64{}
	}
	if s.Cached == nil {
		s.Cached = rwOutcomes{}
	}
	if s.Marks == nil {
		s.Marks = map[uint64]rwMark{}
	}
	if s.Unreadable == nil {
		s.Unreadable = map[uint64]bool{}
	}
	s.Waiting = map[string]uint64{}
}

func loadStored(report func(string) ([]byte, bool, error), key string) (rwStored, error) {
	var st rwStored
	raw, ok, err := report(key)
	if err != nil {
		return st, fmt.Errorf("loops: %w", err)
	}
	if ok {
		if err := json.Unmarshal(raw, &st); err != nil {
			return rwStored{}, fmt.Errorf("loops: %s: %w", key, errors.Join(store.ErrCorrupt, err))
		}
	}
	st.Now.init()
	return st, nil
}

// t0 is the genesis time; ok is false while it is not known.
func (e *Env) t0() (int64, bool) {
	g := e.View.Genesis
	if g == nil || g.T0 > math.MaxInt64 {
		return 0, false
	}
	return int64(g.T0), true
}

// rwEpochStart is the first millisecond of epoch ep.
func rwEpochStart(ep uint64, t0 int64) int64 {
	if ep == 0 {
		return t0
	}
	return period.EpochEndMs(ep-1, t0)
}

// rwReader is one step's reading of a history.
type rwReader struct {
	e        *Env
	ctx      context.Context
	contract [32]byte
	target   cert.Target
	t0, deep int64
	reads    int
	rows     int64
	kept     int   // state rows read ahead that are kept
	err      error // of a read a call needed while it was applied: the pass stops
}

// rewind goes back to the older state, or to the start.
func rewind(st *rwStored) {
	uncertain := st.Now.Uncertain
	if st.Check != nil {
		st.Now, st.Check = *st.Check, nil
	} else {
		st.Now = rwState{}
	}
	st.Now.Uncertain = uncertain
	st.Now.init()
}

// depends is the newest block anything in the state was learnt from: rows read, and state rows ahead of them.
func (s *rwState) depends() int64 {
	out := max(s.Last.ID.Seq, s.Ahead.Row.ID.Seq)
	for _, c := range s.Open {
		out = max(out, c.StateTx.Seq)
	}
	for _, x := range s.Cached {
		out = max(out, x.StateTx.Seq)
	}
	return out
}

// replaced takes the newest replaced block u: the states that depend on it or on a later one are dropped.
func (st *rwStored) replaced(u int64) {
	if st.Now.Last != (rwAnchor{}) && u <= st.Now.depends() {
		if st.Check != nil && u <= st.Check.depends() {
			st.Check = nil
		}
		rewind(st)
	}
	st.Now.Uncertain = u
}

// readInputs goes on with the history of contract t for one step and stores what it learnt with its place.
func (e *Env) readInputs(ctx context.Context, key string, t cert.Target, t0 int64) (rwState, error) {
	st, err := loadStored(e.Store.Report, key)
	if err != nil {
		return rwState{}, err
	}
	deep, ok := e.deepSeq()
	if !ok {
		st.Now.Complete = false
		return st.Now, nil
	}
	// a block replaced at or below anything learnt: what was read from there on is in doubt
	if u := e.Health.Uncertain(); u != st.Now.Uncertain {
		st.replaced(u)
	}
	before, err := json.Marshal(st.Now)
	if err != nil {
		return rwState{}, fmt.Errorf("loops: %w", err)
	}
	r := &rwReader{e: e, ctx: ctx, target: t, t0: t0, deep: deep, reads: rwScanPages, rows: rwScanRows,
		kept: rwMaxOutcomes, contract: key32(e.Cfg.Contracts.Rewards)}
	if e.HistoryOutcomes > 0 {
		r.kept = min(e.HistoryOutcomes, rwMaxOutcomes)
	}
	if t == cert.TargetMint {
		r.contract = e.mintAddress()
	}
	if e.HistoryPages > 0 {
		r.reads = e.HistoryPages
	}
	if e.HistoryRows > 1 {
		r.rows = int64(min(e.HistoryRows, rwScanRows))
	}
	lost, err := r.run(&st.Now)
	if err != nil {
		st.Now.Complete = false
		return st.Now, fmt.Errorf("loops: history of %s: %w", t, err)
	}
	if lost {
		rewind(&st)
	} else {
		var old rwState
		from := int64(0)
		if st.Check != nil {
			from = st.Check.Last.ID.Seq
		}
		if err := json.Unmarshal(before, &old); err != nil {
			return rwState{}, fmt.Errorf("loops: %w", err)
		}
		if old.Last != (rwAnchor{}) && old.Last.ID.Seq >= from+rwCheckpointBlocks {
			st.Check = &old
		}
	}
	// what was read holds for this step even if it cannot be kept
	if err := e.saveState(key, st); err != nil {
		e.log().Error("history not stored: read again next step", "contract", t.String(), "error", err)
	}
	return st.Now, nil
}

func (r *rwReader) page(offset, limit int64) ([]credits.ContractTx, error) {
	r.reads--
	rows, err := r.e.Chain.ContractTxs(r.ctx, r.contract, offset, limit)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	return rows, nil
}

// newer reads one page on from the row at p: fresh are the rows after it, oldest first, and top the offset of the
// newest of them. Without fresh rows, end reports that the history ends at that row, lost that it no longer holds it,
// and neither that the row was looked for elsewhere: read again.
func (r *rwReader) newer(p *rwPlace) (fresh []credits.ContractTx, top int64, end, lost bool, err error) {
	from := max(p.Offset-r.rows+1, 0)
	rows, err := r.page(from, r.rows)
	if err != nil {
		return nil, 0, false, false, err
	}
	i := slices.IndexFunc(rows, func(x credits.ContractTx) bool { return anchorOf(x) == p.Row })
	switch {
	case i == 0:
		p.Offset, p.Missed = from, 0
		return nil, 0, from == 0, false, nil
	case i > 0:
		p.Missed = 0
		fresh, top = rows[:i], from
		slices.Reverse(fresh)
	case len(rows) > 0 && oldestSeq(rows) > p.Row.ID.Seq:
		p.Offset += r.rows - 1 // further down, page by page
	case p.Offset == 0:
		lost = true // the history ends below the place reached
	default:
		if p.Missed++; p.Missed > 3 {
			lost = true
		} else if len(rows) == 0 || newestSeq(rows) < p.Row.ID.Seq {
			p.Offset = max(from-1, 0)
		} else {
			p.Offset += r.rows / 2 // rows of the same blocks across two pages
		}
	}
	return fresh, top, false, lost, nil
}

// run reads while the step's budget lasts; lost reports that the history no longer holds the row Last.
func (r *rwReader) run(s *rwState) (lost bool, err error) {
	s.Complete = false
	for r.reads > 0 {
		var fresh []credits.ContractTx // newer than Last, oldest first
		var top int64                  // the offset of the newest of them
		if s.Last == (rwPlace{}).Row {
			rows, from, err := r.oldest(s)
			if err != nil || rows == nil {
				return false, err
			}
			slices.Reverse(rows)
			fresh, top = rows, from
		} else {
			p := rwPlace{s.Last, s.Offset, s.Missed}
			rows, from, end, lost, err := r.newer(&p)
			s.Offset, s.Missed = p.Offset, p.Missed
			switch {
			case err != nil || lost:
				return lost, err
			case end:
				return false, r.finish(s)
			case rows == nil:
				continue
			}
			fresh, top = rows, from
		}
		for k, row := range fresh {
			if row.ID.Seq > r.deep {
				return false, r.finish(s)
			}
			if len(s.Open) >= rwMaxOpen && row.Kind == credits.KindCall && !row.Malformed {
				// no call is dropped: the pass stops here until the open ones settle
				if err := r.lookAhead(s); err != nil || len(s.Open) >= rwMaxOpen {
					return false, err
				}
			}
			if r.apply(s, row); r.err != nil {
				return false, r.err
			}
			s.Last, s.Offset = anchorOf(row), top+int64(len(fresh)-1-k)
		}
		if top == 0 {
			return false, r.finish(s)
		}
	}
	return false, nil
}

func oldestSeq(rows []credits.ContractTx) int64 {
	out := rows[0].ID.Seq
	for _, x := range rows {
		out = min(out, x.ID.Seq)
	}
	return out
}

func newestSeq(rows []credits.ContractTx) int64 {
	out := rows[0].ID.Seq
	for _, x := range rows {
		out = max(out, x.ID.Seq)
	}
	return out
}

// oldest is the page that ends the history, newest first, with its offset: the number of rows is found by probes of one
// row. rows is nil while the search goes on, and empty for an empty history.
func (r *rwReader) oldest(s *rwState) (rows []credits.ContractTx, from int64, err error) {
	if !s.Searching {
		s.Searching, s.Low, s.High = true, 0, -1
	}
	// Low rows are known to be there; High is an offset without one, -1 unknown
	for s.High < 0 || s.Low < s.High {
		if r.reads <= 0 {
			return nil, 0, nil
		}
		probe := max(2*s.Low, r.rows)
		if s.High >= 0 {
			probe = s.Low + (s.High-s.Low)/2
		}
		got, err := r.page(probe, 1)
		if err != nil {
			return nil, 0, err
		}
		if len(got) > 0 {
			s.Low = probe + 1
		} else {
			s.High = probe
		}
	}
	from = max(s.Low-r.rows, 0)
	rows, err = r.page(from, r.rows)
	if err != nil {
		return nil, 0, err
	}
	below, err := r.page(from+int64(len(rows)), 1)
	if err != nil {
		return nil, 0, err
	}
	if len(below) > 0 {
		// rows were added meanwhile: the end is further down
		s.Low, s.High = from+int64(len(rows))+1, -1
		return nil, 0, nil
	}
	s.Searching = false
	if len(rows) == 0 {
		s.Complete = true
		return nil, 0, nil
	}
	return rows, from, nil
}

// finish notes the successful calls that are not applied yet: the open ones and those above the deep rows.
func (r *rwReader) finish(s *rwState) error {
	rows, err := r.page(0, r.rows)
	if err != nil {
		return err
	}
	calls := slices.Clone(s.Open)
	for _, x := range rows {
		if x.ID.Seq > r.deep && x.Succeeded() {
			if c, ok := parseCall(x, r.target); ok {
				c.State = credits.StateSuccess
				calls = append(calls, c)
			}
		}
	}
	for _, c := range calls {
		if c.State != credits.StateSuccess {
			continue
		}
		if r.target == cert.TargetMint {
			if c.Method == rwMintMethod {
				s.Waiting[rwCountMints]++
			}
			continue
		}
		f, ok := relayedFact(c)
		switch {
		case ok && f.Type == cert.Participation:
			s.Waiting[rwCountParts+strings.ToLower(cert.Target(fieldU64(f, 1)).String())]++
		case ok && f.Type == cert.RelayerStatus && !s.Seen[fieldU64(f, 0)]:
			s.Waiting[rwCountStatuses]++
		}
	}
	s.Complete = true
	return nil
}

// lookAhead reads the rows above Last for the state rows of the open calls, without reading further, until the first
// of them can be applied. Its place is kept and only moves on, so that the history is searched once, whatever the order
// of the outcomes; only when more are read ahead than are kept is a part of it read again.
func (r *rwReader) lookAhead(s *rwState) error {
	// from Last when nothing was searched beyond it, or when the outcome of the first open call may not have been kept
	again := func() {
		if lost := s.Dropped != (credits.TxID{}) && !laterTx(s.Dropped, s.Open[0].ID); lost || !laterTx(s.Ahead.Row.ID, s.Last.ID) {
			s.Ahead, s.Dropped = rwPlace{Row: s.Last, Offset: s.Offset}, credits.TxID{}
		}
	}
	again()
	for call := range s.Cached {
		if !laterTx(call, s.Last.ID) {
			delete(s.Cached, call)
		}
	}
	// what the search has passed already may be given up
	r.drain(s, s.Last.ID.Seq)
	for r.reads > 0 && len(s.Open) >= rwMaxOpen && r.err == nil {
		again()
		rows, top, end, gone, err := r.newer(&s.Ahead)
		if gone {
			s.Ahead = rwPlace{} // from Last again
		}
		if err != nil || end || gone {
			return err
		}
		for k, row := range rows {
			if row.ID.Seq > r.deep {
				return nil
			}
			if row.Kind == credits.KindState && !s.settle(row) && laterTx(row.StartTx, s.Last.ID) {
				switch {
				case len(s.Cached) < r.kept:
					s.Cached[row.StartTx] = rwOutcome{row.ID, row.Success, answerOf(row.Return)}
				case s.Dropped == (credits.TxID{}) || laterTx(s.Dropped, row.StartTx):
					s.Dropped = row.StartTx
				}
			}
			s.Ahead = rwPlace{Row: anchorOf(row), Offset: top + int64(len(rows)-1-k)}
			// the whole page is taken before going on: reading it again for each row settled would cost a page a call
			// the applied position: drain adds how far the search went for the calls whose rows it could not have missed
			r.drain(s, s.Last.ID.Seq)
		}
	}
	return r.err
}

func laterTx(a, b credits.TxID) bool { return a.Seq > b.Seq || a.Seq == b.Seq && a.Index > b.Index }

func (c *rwCall) settle(o rwOutcome) {
	c.State, c.StateTx, c.Answer = credits.StateFailed, o.StateTx, o.Answer
	if o.Success {
		c.State = credits.StateSuccess
	}
}

// settle gives an open call the outcome of its state row; false if it is of none of them.
func (s *rwState) settle(row credits.ContractTx) bool {
	i := slices.IndexFunc(s.Open, func(c rwCall) bool { return c.ID == row.StartTx })
	if i < 0 {
		return false
	}
	s.Open[i].settle(rwOutcome{row.ID, row.Success, answerOf(row.Return)})
	return true
}

// apply takes the next row, oldest first: a call waits for its state row, and the calls are applied in order.
func (r *rwReader) apply(s *rwState, row credits.ContractTx) {
	switch {
	case row.Kind == credits.KindState:
		s.settle(row)
		if row.Success {
			r.mark(s, row)
		}
	case row.Kind == credits.KindCall && !row.Malformed:
		if c, ok := parseCall(row, r.target); ok {
			if o, seen := s.Cached[c.ID]; seen {
				c.settle(o)
				delete(s.Cached, c.ID)
			}
			s.Open = append(s.Open, c)
		}
	}
	r.drain(s, row.ID.Seq)
}

// mark notes that some call succeeded by the time of this state row: it is all that matters of the calls not kept.
// Rewards takes the time of it; Mint also closes the epochs ended by then, once the calls before it are applied.
func (r *rwReader) mark(s *rwState, row credits.ContractTx) {
	s.LastMs = max(s.LastMs, row.TimeMs)
	if r.target != cert.TargetMint || row.TimeMs-rwWitnessMs < r.t0 {
		return
	}
	ep := period.Epoch(row.TimeMs-rwWitnessMs, r.t0)
	if _, ok := s.Marks[ep]; !ok {
		s.Marks[ep] = rwMark{row.ID, row.TimeMs}
	}
}

// drain applies the open calls from the first on, up to one without an outcome; seq is the block of the row read.
func (r *rwReader) drain(s *rwState, seq int64) {
	for len(s.Open) > 0 {
		c := s.Open[0]
		if c.StateTx == (credits.TxID{}) {
			// the search ahead has passed the rows up to Ahead too, unless it could not keep this call's
			searched := seq
			if s.Dropped == (credits.TxID{}) || laterTx(s.Dropped, c.ID) {
				searched = max(seq, s.Ahead.Row.ID.Seq)
			}
			// a call whose state row never came, that far into the history, changed nothing
			if searched-c.ID.Seq <= credits.GiveUpBlocks {
				break
			}
		}
		var minted [32]byte
		if r.target == cert.TargetMint && c.State == credits.StateSuccess && c.Method == rwMintMethod && c.Args != nil {
			if minted, r.err = r.e.mintedHash(r.ctx, c.Args, c.Answer == rwApplied); r.err != nil {
				return
			}
		}
		s.Open = s.Open[1:]
		if c.State != credits.StateSuccess {
			continue
		}
		if r.target == cert.TargetMint {
			r.e.mintCall(s, c, minted, r.t0)
		} else {
			rewardsCall(s, c, r.t0)
		}
		s.LastMs = max(s.LastMs, c.TimeMs)
		s.prune(c.TimeMs, r.t0)
	}
	marks := make([]uint64, 0, len(s.Marks))
	for ep := range s.Marks {
		marks = append(marks, ep)
	}
	slices.Sort(marks)
	for _, ep := range marks {
		if x := s.Marks[ep]; len(s.Open) == 0 || laterTx(s.Open[0].ID, x.Pos) {
			s.mintClose(x.TimeMs, r.t0)
			delete(s.Marks, ep)
		}
	}
}

// prune drops what no open epoch needs, as of a call at ms.
func (s *rwState) prune(ms, t0 int64) {
	for id, x := range s.Mints {
		if ms-x.TimeMs > rwWitnessMs {
			delete(s.Mints, id)
		}
	}
	for seq := range s.Seen {
		if seq+rwSeqWindow < s.MaxSeq {
			delete(s.Seen, seq)
		}
	}
	if ms < t0 {
		return
	}
	cur := period.Epoch(ms, t0)
	for ep := range s.Epochs {
		if ep+rwKeptEpochs < cur {
			delete(s.Epochs, ep)
		}
	}
	for ep := range s.Built {
		if ep+rwKeptEpochs < cur {
			delete(s.Built, ep)
		}
	}
	for ep := range s.Unreadable {
		if ep+rwKeptEpochs < cur {
			delete(s.Unreadable, ep)
		}
	}
}

func fieldU64(f cert.Fact, i int) uint64 {
	v, _ := strconv.ParseUint(f.Fields[i], 10, 64) // cert.Parse accepted it
	return v
}

func fieldWord(f cert.Fact, i int) (w [32]byte) {
	b, err := hexutil.Decode(f.Fields[i])
	if err == nil && len(b) == len(w) {
		copy(w[:], b)
	}
	return w
}

// rwMembers reads signer:nodeWallet:evmWallet,...
func rwMembers(payload string) ([]cert.Member, bool) {
	var out []cert.Member
	for _, row := range strings.Split(payload, ",") {
		p := strings.Split(row, ":")
		if len(p) != 3 || len(out) == rwMaxWallets || !common.IsHexAddress(p[0]) || !common.IsHexAddress(p[2]) {
			return nil, false
		}
		node, err := base58.Decode(p[1])
		if err != nil || len(node) != 32 {
			return nil, false
		}
		out = append(out, cert.Member{Signer: common.HexToAddress(p[0]), NodeWallet: [32]byte(node),
			EvmWallet: common.HexToAddress(p[2])})
	}
	return out, true
}

// setRelayed takes a Genesis or SignerSet the copy applied: the contract keeps the current set alone, and since when
// each wallet is in it follows from these calls, as in Rewards' Accounting.members.
func setRelayed(s *rwState, f cert.Fact, ms int64) bool {
	payload, nonce, joined := f.Payload, uint64(0), ms
	switch f.Type {
	case cert.Genesis:
		payload, _, _ = strings.Cut(payload, "|")
		joined = 0
	case cert.SignerSet:
		nonce = fieldU64(f, 0)
	default:
		return false
	}
	members, ok := rwMembers(payload)
	if !ok {
		return true
	}
	since := map[string]int64{}
	for _, m := range members {
		k := base58.Encode(m.NodeWallet[:])
		if old, ok := s.Joined[k]; ok {
			since[k] = old
		} else {
			since[k] = joined
		}
	}
	s.Set, s.Joined = &rwSignerSet{Nonce: nonce, Members: members}, since
	s.changed()
	return true
}

// changed marks the closes under way: their inputs were taken before this.
func (s *rwState) changed() {
	for _, x := range s.Epochs {
		x.Changed = x.Changed || x.Inputs != nil
	}
}

// runDue applies the waiting raise once due, as the contract does at the start of each call.
func (s *rwState) runDue(ms int64) {
	if s.Raise != nil && s.Raise.DueMs <= ms {
		s.Owner, s.Raise = s.Raise.Value, nil
	}
}

// decideOwner takes an ownerShare decision applied at ms: a cut at once, a raise 7 days later, and either one takes
// the place of a raise still waiting.
func (s *rwState) decideOwner(value string, ms int64) {
	s.runDue(ms)
	v, err := units.ParseCS(value)
	if err != nil || v < 0 || v > rwOwnerMax {
		return
	}
	s.Raise = nil
	if uint64(v) > s.Owner {
		s.Raise = &rwRaise{DueMs: ms + rwRaiseDelayMs, Value: uint64(v)}
		return
	}
	s.Owner = uint64(v)
}

func (s *rwState) epoch(ep uint64) *rwEpoch {
	x := s.Epochs[ep]
	if x == nil {
		x = &rwEpoch{Parts: map[uint8]string{}, Payees: map[string]string{}}
		s.Epochs[ep] = x
	}
	if x.Parts == nil {
		x.Parts = map[uint8]string{}
	}
	if x.Payees == nil {
		x.Payees = map[string]string{}
	}
	return x
}

// closeCall takes a successful closeAccounting: the first one of an epoch fixes its inputs.
func (s *rwState) closeCall(ep uint64, ms, t0 int64) {
	s.runDue(ms)
	x := s.epoch(ep)
	if x.Inputs != nil {
		x.Unsure = x.Unsure || x.Changed
		return
	}
	if s.Set == nil {
		return
	}
	in := &RewardInputs{Epoch: ep, EpochStartMs: rwEpochStart(ep, t0), OwnerPpm: s.Owner}
	sources := make([]uint8, 0, len(x.Parts))
	for src := range x.Parts {
		sources = append(sources, src)
	}
	slices.Sort(sources)
	for _, src := range sources {
		entries, err := rwEntries(x.Parts[src])
		if err != nil {
			return
		}
		in.Participation = append(in.Participation, entries)
	}
	for _, m := range s.Set.Members {
		k := base58.Encode(m.NodeWallet[:])
		member := RewardMember{NodeWallet: m.NodeWallet, JoinedMs: s.Joined[k]}
		if st, ok := s.Status[k]; ok {
			member.Active, member.CsReturn = st.Status == rwActive, st.Cs
		}
		var err error
		if member.Payees, err = rwPayeeList(x.Payees[k]); err != nil {
			return
		}
		in.Members = append(in.Members, member)
	}
	x.Inputs = in
}

// rewardsCall takes one successful call of Rewards.
func rewardsCall(s *rwState, c rwCall, t0 int64) {
	if _, ok := relayedFact(c); c.Method == rwRelayCall && !ok {
		// it may be the payees of the last ended epoch: its split is not derived
		if c.TimeMs >= t0 {
			if cur := period.Epoch(c.TimeMs, t0); cur > 0 {
				s.epoch(cur - 1).Unreadable = true
			}
		}
		return
	}
	if c.Method == rwCloseAccountingCall {
		if c.TimeMs >= t0 {
			s.closeCall(c.Epoch, c.TimeMs, t0)
		}
		return
	}
	f, ok := relayedFact(c)
	if !ok || setRelayed(s, f, c.TimeMs) {
		return
	}
	switch f.Type {
	case cert.Participation:
		src := fieldU64(f, 1)
		s.epoch(fieldU64(f, 0)).Parts[uint8(src)] = f.Payload
		s.Counts[rwCountParts+strings.ToLower(cert.Target(src).String())]++
	case cert.Payees:
		w := fieldWord(f, 1)
		s.epoch(fieldU64(f, 0)).Payees[base58.Encode(w[:])] = f.Payload
	case cert.RelayerStatus:
		seq, w := fieldU64(f, 0), fieldWord(f, 2)
		if !s.Seen[seq] {
			s.Seen[seq], s.MaxSeq = true, max(s.MaxSeq, seq)
			s.Counts[rwCountStatuses]++
		}
		k := base58.Encode(w[:])
		if old, ok := s.Status[k]; !ok || seq > old.Seq {
			s.Status[k] = rwStatusRec{Seq: seq, Status: uint8(fieldU64(f, 3)), Cs: fieldWord(f, 4)}
			s.changed()
		}
	case cert.Decision:
		key, value, _ := strings.Cut(f.Payload, "|")
		if f.Fields[1] == rwKindParam && key == "ownerShare" {
			s.decideOwner(value, c.TimeMs)
		}
	}
}

// rwSets reads Registry's past signer sets once each: it keeps them, the copies keep only their current one.
type rwSets struct {
	e    *Env
	seen map[uint64]contracts.CopySet
}

var errSetGone = errors.New("loops: a past signer set is not kept")

func (s *rwSets) set(ctx context.Context, nonce int64) (contracts.CopySet, error) {
	if v, ok := s.seen[uint64(nonce)]; ok && nonce >= 0 {
		return v, nil
	}
	v, err := s.e.Ten.Registry.CopySet(ctx, nonce)
	if errors.Is(err, contracts.ErrNoRecord) || err == nil && len(v.Members) == 0 {
		return v, fmt.Errorf("%w: set %d", errSetGone, nonce)
	}
	if err != nil {
		return v, fmt.Errorf("loops: set %d: %w", nonce, err)
	}
	s.seen[v.Nonce] = v
	return v, nil
}

func memberOfSet(set contracts.CopySet, node [32]byte) bool {
	return slices.ContainsFunc(set.Members, func(m cert.Member) bool { return m.NodeWallet == node })
}

// mintClose closes the epochs ended 10 minutes before ms, with the set in force then: the lazy step of a call runs
// before what the call does.
func (s *rwState) mintClose(ms, t0 int64) {
	if ms-rwWitnessMs < t0 {
		return
	}
	cur := period.Epoch(ms-rwWitnessMs, t0)
	for back := uint64(1); back <= 2 && back <= cur; back++ {
		if _, open := s.Mint[cur-back]; !open {
			if _, built := s.Built[cur-back]; !built {
				s.Built[cur-back] = "" // an epoch without a mint has no record
			}
		}
	}
	for ep, x := range s.Mint {
		if ep >= cur {
			continue
		}
		delete(s.Mint, ep)
		if s.Set != nil {
			s.Built[ep] = buildMint(s.Set.Members, x)
		}
	}
}

// buildMint is the Participation payload of a mint epoch as Mint's Witness makes it: per member of the copy at the
// closing call, then the other counted wallets by their base58 text, each with its done and the mints of the epoch.
func buildMint(members []cert.Member, x *rwMintEpoch) string {
	var rows []string
	seen := map[string]bool{}
	add := func(w string) {
		if len(seen) < rwMaxWallets && !seen[w] {
			seen[w] = true
			rows = append(rows, w+":"+strconv.FormatUint(x.Done[w], 10)+":"+strconv.FormatUint(x.Expected, 10))
		}
	}
	for _, m := range members {
		add(base58.Encode(m.NodeWallet[:]))
	}
	others := make([]string, 0, len(x.Done))
	for w := range x.Done {
		others = append(others, w)
	}
	slices.Sort(others)
	for _, w := range others {
		add(w)
	}
	return strings.Join(rows, ",")
}

// count gives w one signature of epoch ep, if that epoch is still open.
func (s *rwState) count(ep uint64, w string) {
	x := s.Mint[ep]
	if x == nil {
		return
	}
	if _, ok := x.Done[w]; ok || len(x.Done) < rwMaxWallets {
		x.Done[w]++
	}
}

// mintedHash is the hash of the certificate a successful mint applied, which is the one its members signed. It is of
// the values sent when they can be read. Else, if the call answered "applied", it is that of the deposit id, as the own
// node's Mint record has it, else the archived record, else the deposit DepositStep read in the vault at a finalised
// block: the contract took the values, so they need not be read here. Zero when none of them says.
func (e *Env) mintedHash(ctx context.Context, a *rwMintArgs, applied bool) ([32]byte, error) {
	var none [32]byte
	if f, ok := mintFactOf(a); ok {
		return f.StructHash(e.bridge()), nil
	}
	if !applied {
		return none, nil
	}
	rec, err := e.Ten.Mint.MintRecord(ctx, a.ID)
	if err != nil {
		return none, fmt.Errorf("loops: mint %d: %w", a.ID, err)
	}
	if rec.Status == 1 && rec.Hash != none {
		return rec.Hash, nil
	}
	raw, _, _, ok, err := e.Store.Record("mints", a.ID)
	if err != nil {
		return none, fmt.Errorf("loops: %w", err)
	}
	if ok {
		var kept contracts.MintRecord
		if err := json.Unmarshal(raw, &kept); err != nil {
			return none, fmt.Errorf("loops: record of mint %d: %w", a.ID, errors.Join(store.ErrCorrupt, err))
		}
		if kept.Status == 1 && kept.Hash != none {
			return kept.Hash, nil
		}
	}
	f, ok, err := e.ownMint(a.ID)
	if err != nil || !ok || f.Fields == nil {
		return none, err
	}
	return f.StructHash(e.bridge()), nil
}

// mintCall takes one successful call of Mint: the closing of epochs, then a set change, a mint or a witness report.
// minted is the hash of a mint's certificate, zero if unknown. A report counts as many members as Mint answered it
// added, their signatures recovered over the certificate of the mint of its id: a report that adds nobody (other data,
// whatever else it carries, or signatures already counted) counts nobody. Without an answer only values that can be
// read say whether it was that certificate. Mint refuses a report before the mint.
func (e *Env) mintCall(s *rwState, c rwCall, minted [32]byte, t0 int64) {
	s.mintClose(c.TimeMs, t0)
	if c.Method == rwRelayCall {
		if f, ok := relayedFact(c); ok {
			setRelayed(s, f, c.TimeMs)
		} else {
			s.unreadable(c.TimeMs, t0)
		}
		return
	}
	if c.Method != rwMintMethod && c.Method != rwReportMethod {
		return
	}
	if c.Method == rwMintMethod {
		s.Counts[rwCountMints]++
		if c.Args == nil || minted == ([32]byte{}) {
			s.unreadable(c.TimeMs, t0)
			return
		}
	}
	if c.Args == nil || s.Set == nil || c.TimeMs < t0 {
		return
	}
	id := c.Args.ID
	var r *rwRecord
	if c.Method == rwReportMethod {
		if r = s.Mints[id]; r == nil {
			return
		}
		minted = r.Hash
	}
	// how many the report must add, when Mint said
	joined, answered := c.Answer.joined()
	if c.Method == rwReportMethod {
		e.mintReport(s, r, c, joined, answered, t0)
		return
	}
	who := e.mintSigners(s, minted, c.Args.Sigs)
	ep := period.Epoch(c.TimeMs, t0)
	x := s.Mint[ep]
	if x == nil {
		x = &rwMintEpoch{Done: map[string]uint64{}}
		s.Mint[ep] = x
	}
	x.Expected++
	if x.Last = append(x.Last, rwMintID{id, minted}); len(x.Last) > rwLastMints {
		x.Last = x.Last[1:]
	}
	r = &rwRecord{Epoch: ep, TimeMs: c.TimeMs, Hash: minted, Nonce: s.Set.Nonce, Mask: map[string]bool{}}
	s.Mints[id] = r
	for _, w := range who {
		if !r.Mask[w] {
			r.Mask[w] = true
			s.count(ep, w)
		}
	}
}

// mintReport takes a report on the record r; a set change since its mint restarts the mask and ends its counting.
func (e *Env) mintReport(s *rwState, r *rwRecord, c rwCall, joined int, answered bool, t0 int64) {
	if r.Nonce != s.Set.Nonce {
		r.Nonce, r.Mask, r.Frozen = s.Set.Nonce, map[string]bool{}, true
	}
	if r.Mask == nil {
		r.Mask = map[string]bool{}
	}
	switch {
	case answered:
		if joined == 0 {
			return
		}
	case !c.Args.Valued:
		s.Unreadable[r.Epoch] = true
		return
	default:
		if f, ok := mintFactOf(c.Args); !ok || f.StructHash(e.bridge()) != r.Hash {
			return
		}
	}
	added := 0
	for _, w := range e.mintSigners(s, r.Hash, c.Args.Sigs) {
		if !r.Mask[w] {
			r.Mask[w] = true
			added++
			if !r.Frozen && c.TimeMs-r.TimeMs <= rwWitnessMs {
				s.count(r.Epoch, w)
			}
		}
	}
	// the signatures give another number than Mint counted: this history is not believed
	if answered && !r.Frozen && added != joined {
		s.Unreadable[r.Epoch] = true
	}
}

// mintSigners are the members of the copy (base58) that signed the certificate of hash.
func (e *Env) mintSigners(s *rwState, hash [32]byte, sigs [][]byte) (who []string) {
	digest := e.certDigest(hash)
	for _, sig := range sigs {
		if len(sig) != 65 {
			continue
		}
		signer, err := eip712.Recover(digest, [65]byte(sig))
		if err != nil {
			continue
		}
		i := slices.IndexFunc(s.Set.Members, func(m cert.Member) bool { return m.Signer == signer })
		if i >= 0 {
			who = append(who, base58.Encode(s.Set.Members[i].NodeWallet[:]))
		}
	}
	return who
}

// unreadable marks the Mint epoch of ms as one that cannot be rebuilt.
func (s *rwState) unreadable(ms, t0 int64) {
	if ms >= t0 {
		s.Unreadable[period.Epoch(ms, t0)] = true
	}
}

// certDigest is what the members sign of a certificate of hash, as cert.Digest makes it of its fact.
func (e *Env) certDigest(hash [32]byte) [32]byte {
	d := eip712.Domain{Name: "CreditsUsdcBridgeCert", Version: "1", ChainID: new(big.Int).SetUint64(e.Cfg.Polygon.ChainID)}
	sep := d.Separator()
	return [32]byte(crypto.Keccak256([]byte{0x19, 0x01}, sep[:], hash[:]))
}

// setsCurrent reports that the set of the history is the one the copy holds now.
func (e *Env) setsCurrent(ctx context.Context, t cert.Target, s rwState) (bool, error) {
	now, err := e.Ten.Target(t).CopySet(ctx, -1)
	if err != nil {
		return false, fmt.Errorf("loops: set of %s: %w", t, err)
	}
	return s.Set != nil && s.Set.Nonce == now.Nonce, nil
}

// channelsMatch reports that the history holds as many calls of each channel as the contract counts.
func (e *Env) channelsMatch(ctx context.Context, t cert.Target, s rwState, names ...string) (bool, error) {
	ends, err := e.Ten.Target(t).Channels(ctx)
	if err != nil {
		return false, fmt.Errorf("loops: channels of %s: %w", t, err)
	}
	for _, name := range names {
		i := slices.IndexFunc(ends, func(c contracts.ChannelEnd) bool { return c.Channel == name })
		if i < 0 || ends[i].Counter != s.Counts[name]+s.Waiting[name] {
			return false, nil
		}
	}
	return true, nil
}
