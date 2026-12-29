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
	"time"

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
	rwOwnerMin      = 500_000 // also the value at the genesis
	rwOwnerMax      = 800_000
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

// rwOwnerBefore is ownerShare before the first change of an epoch: what the epochs ended before it are split with.
type rwOwnerBefore struct {
	Epoch, Value uint64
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
	Missed    int // times Last's block was read from one side to the other without showing Last
	// Newer: the rows from a newer block, or the top, down to Offset were read and did not show Last. Up: the newer
	// side of Last's block is being looked for.
	Newer, Up bool
	// Head and Tail number the calls read and not applied yet; open holds them while a step runs.
	Head, Tail uint64
	open       []*rwOpen
	byID       map[credits.TxID]*rwOpen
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
	// Before is nil while ownerShare never changed.
	Before *rwOwnerBefore `json:",omitempty"`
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

// rwStored is the state, and how far the one kept to go back to had read.
type rwStored struct {
	Now      rwState
	CheckSeq int64 `json:",omitempty"`
}

func (s *rwState) init() {
	if s.Owner == 0 && s.Last == (rwAnchor{}) {
		s.Owner = rwOwnerMin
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
	if s.byID == nil {
		s.byID = map[credits.TxID]*rwOpen{}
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
	err      error         // of a read a call needed while it was applied: the pass stops
	moved    bool          // a page was read in this pass
	slowest  time.Duration // the longest reading of a page in this pass
	found    func()        // the history showed the place reached
}

// AlarmRewardsHistoryBehind: Rewards' history has not been read to its end for more than an hour, so this relayer
// derives no payout and counts no payees from it. Mint's history has mint-history-incomplete.
const AlarmRewardsHistoryBehind = "rewards-history-behind"

// readInputs goes on with the history of contract t for one step and stores what it learnt with its place. It notes
// since when Rewards' history is behind, by this relayer's clock, and raises the alarm after an hour (review F3-9).
func (e *Env) readInputs(ctx context.Context, key string, t cert.Target, t0 int64) (rwState, error) {
	st, err := e.readInputsPass(ctx, key, t, t0)
	if t != cert.TargetRewards || e.Clock == nil {
		return st, err
	}
	var since int64
	name := "rewards/history-behind/" + key
	if lerr := e.loadState(name, &since); lerr != nil {
		return st, errors.Join(err, lerr)
	}
	now := e.Clock.Now().UnixMilli()
	switch {
	case err == nil && st.Complete:
		if since != 0 {
			err = e.saveState(name, int64(0))
		}
	case since == 0 || since > now:
		err = errors.Join(err, e.saveState(name, now))
	case now-since > 3_600_000:
		e.alarm(AlarmRewardsHistoryBehind, "sinceMs", since)
	}
	return st, err
}

func (e *Env) readInputsPass(ctx context.Context, key string, t cert.Target, t0 int64) (rwState, error) {
	st, err := loadStored(e.Store.Report, key)
	if err != nil {
		return rwState{}, err
	}
	deep, ok := e.deepSeq()
	if !ok {
		st.Now.Complete = false
		return st.Now, nil
	}
	if err := e.loadQueue(key, &st.Now); err != nil {
		return rwState{}, err
	}
	head, tail := st.Now.Head, st.Now.Tail
	// a block replaced at or below the place reached: what was read from there on is in doubt
	if u := e.Health.Uncertain(); u != st.Now.Uncertain {
		if err := e.replaced(key, &st, u); err != nil {
			return rwState{}, err
		}
	}
	r := &rwReader{e: e, ctx: ctx, target: t, t0: t0, deep: deep, reads: rwScanPages, rows: rwScanRows,
		contract: key32(e.Cfg.Contracts.Rewards)}
	if t == cert.TargetMint {
		r.contract = e.mintAddress()
	}
	if e.HistoryPages > 0 {
		r.reads = e.HistoryPages
	}
	if e.HistoryRows > 1 {
		r.rows = int64(min(e.HistoryRows, rwScanRows))
	}
	r.found = func() {
		if st.Now.Last.ID.Seq >= st.CheckSeq+rwCheckpointBlocks {
			e.checkpoint(key, &st)
		}
	}
	lost, err := r.run(&st.Now)
	if err != nil {
		st.Now.Complete = false
		return st.Now, fmt.Errorf("loops: history of %s: %w", t, err)
	}
	if lost {
		if err := e.rewind(key, &st, math.MaxInt64); err != nil {
			return rwState{}, err
		}
	}
	// what was read holds for this step even if it cannot be kept
	if err := e.keep(key, st, head, tail); err != nil {
		e.log().Error("history not stored: read again next step", "contract", t.String(), "error", err)
	}
	return st.Now, nil
}

func (r *rwReader) page(offset, limit int64) ([]credits.ContractTx, error) {
	r.reads--
	began := time.Now()
	rows, err := r.e.Chain.ContractTxs(r.ctx, r.contract, offset, limit)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	r.moved, r.slowest = true, max(r.slowest, time.Since(began))
	return rows, nil
}

// cut reports that the pass ends here without a failure: a page could not be read (err) after others were, or the
// step's time no longer holds another page. What was applied row by row is whole and is kept, the pass is not
// Complete and goes on at the next step. Before, the error dropped everything the step had read, and on a slow node
// the reading never moved (review F3-9).
func (r *rwReader) cut(err error) bool {
	if err != nil {
		if !r.moved {
			return false
		}
		r.e.log().Warn("history: the pass is cut and goes on at the next step", "contract", r.target.String(),
			"error", err)
		return true
	}
	end, ok := r.ctx.Deadline()
	return ok && r.moved && time.Until(end) < 2*r.slowest
}

// run reads while the step's budget lasts; lost reports that the history no longer holds the row Last.
func (r *rwReader) run(s *rwState) (lost bool, err error) {
	s.Complete = false
	for r.reads > 0 {
		if r.cut(nil) {
			return false, nil
		}
		var fresh []credits.ContractTx // newer than Last, oldest first
		var top int64                  // the offset of the newest of them
		if s.Last == (rwAnchor{}) {
			rows, from, err := r.oldest(s)
			if err != nil && r.cut(err) {
				return false, nil
			}
			if err != nil || rows == nil {
				return false, err
			}
			fresh, top = rows, from
		} else {
			from := max(s.Offset-r.rows+1, 0)
			rows, err := r.page(from, r.rows)
			if err != nil && r.cut(err) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			i := slices.IndexFunc(rows, func(x credits.ContractTx) bool { return anchorOf(x) == s.Last })
			if i >= 0 {
				s.Missed, s.Newer, s.Up = 0, false, false
				r.found()
			}
			switch {
			case i == 0 && from == 0:
				s.Offset = 0
				return false, r.finish(s)
			case i == 0:
				s.Offset = from
				continue
			case i > 0:
				fresh, top = rows[:i], from
			default:
				if r.seek(s, rows, from) {
					return true, nil
				}
				continue
			}
		}
		slices.Reverse(fresh)
		for k, row := range fresh {
			if row.ID.Seq > r.deep {
				return false, r.finish(s)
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

// seek moves Offset towards Last, which the page of rows at from did not show; lost reports that the history no
// longer holds it. That is so only when Last's block was read from one side to the other: rows are added at the newer
// end only, so they move Last down, past any number of rows of its own block.
func (r *rwReader) seek(s *rwState, rows []credits.ContractTx, from int64) (lost bool) {
	// the pages overlap, and Offset is the last row of the next one
	overlap := max(r.rows/10, 1)
	down := func() { s.Offset = from + int64(len(rows)) - overlap + r.rows - 1 }
	up := func() { s.Offset = max(from-(r.rows-overlap), 0) + r.rows - 1 }
	newer := from == 0 || len(rows) > 0 && newestSeq(rows) > s.Last.ID.Seq
	older := int64(len(rows)) < r.rows || oldestSeq(rows) < s.Last.ID.Seq
	switch {
	case from == 0 && (len(rows) == 0 || newestSeq(rows) < s.Last.ID.Seq):
		return true // the history ends below the place reached
	case len(rows) > 0 && oldestSeq(rows) > s.Last.ID.Seq:
		s.Newer, s.Up = true, false
		down()
	case s.Up && !newer:
		up()
	case newer && older, older && s.Newer: // read from one side to the other
		if s.Missed++; s.Missed > 3 {
			return true
		}
		s.Newer, s.Up = false, true
		up()
	case older:
		s.Up = true
		up()
	default:
		s.Newer, s.Up = s.Newer || newer, false
		down()
	}
	return false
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

// finish notes the successful calls that are not applied yet: the open ones and those above the deep rows. It reads
// from the newest row down to a row at or below the deep block, within the step's reads: not reached, the step is not
// Complete, and nothing is counted. Rows added while it reads move the others down, so the pages overlap and a call is
// taken once.
func (r *rwReader) finish(s *rwState) error {
	calls := make([]rwCall, 0, len(s.open))
	for _, o := range s.open {
		calls = append(calls, o.rwCall)
	}
	seen := map[credits.TxID]bool{}
	// the answers of batch calls, from their state rows: newer than the calls, so read first
	answers := map[credits.TxID]string{}
	overlap := max(r.rows/10, 1)
	for offset := int64(0); ; {
		rows, err := r.page(offset, r.rows)
		if err != nil && r.cut(err) {
			return nil // not Complete: nothing is counted
		}
		if err != nil {
			return err
		}
		deep := false
		for _, x := range rows {
			if x.Kind == credits.KindState && x.Success {
				answers[x.StartTx] = x.Return
			}
			if x.ID.Seq <= r.deep {
				deep = true
			} else if x.Succeeded() && !seen[x.ID] {
				seen[x.ID] = true
				if c, ok := parseCall(x, r.target); ok {
					c.State, c.Lines = credits.StateSuccess, answers[x.ID]
					calls = append(calls, c)
				}
			}
		}
		if deep || int64(len(rows)) < r.rows {
			break
		}
		if r.reads <= 0 {
			return nil
		}
		offset += r.rows - overlap
	}
	for _, c := range calls {
		if c.State != credits.StateSuccess {
			continue
		}
		if r.target == cert.TargetMint {
			if c.Method == rwMintMethod {
				s.Waiting[rwCountMints]++
			}
			if c.Method == rwMintBatch {
				// not told: not counted, and the history does not match the channel until it is read
				applied, _ := c.entries()
				s.Waiting[rwCountMints] += uint64(len(applied))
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

func laterTx(a, b credits.TxID) bool { return a.Seq > b.Seq || a.Seq == b.Seq && a.Index > b.Index }

// apply takes the next row, oldest first: a call waits for its state row, and the calls are applied in order. A call
// made by another contract has no call row here; such calls fail on mainnet (spec 13.1), and enabling them needs a
// review of this replay first.
func (r *rwReader) apply(s *rwState, row credits.ContractTx) {
	switch {
	case row.Kind == credits.KindState:
		s.settle(row)
		if row.Success {
			r.mark(s, row)
		}
	case row.Kind == credits.KindCall && !row.Malformed:
		if c, ok := parseCall(row, r.target); ok {
			s.push(c)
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

// drain applies the waiting calls from the first on, up to one without an outcome; seq is the block of the row read.
func (r *rwReader) drain(s *rwState, seq int64) {
	for len(s.open) > 0 {
		c := s.open[0].rwCall
		// a call whose state row is not there that far into the history changed nothing, as for the node
		if c.StateTx == (credits.TxID{}) && seq-c.ID.Seq <= credits.GiveUpBlocks {
			break
		}
		// a batch is applied as the calls its answer says it stands for
		calls, told := []rwCall{c}, true
		if c.batch() {
			calls, told = nil, false
			if c.State == credits.StateSuccess {
				calls, told = c.entries()
			}
		}
		// every hash is found before anything is applied: a pass that stops here applies the whole call again
		minted := make([][32]byte, len(calls))
		for i, one := range calls {
			if r.target == cert.TargetMint && one.State == credits.StateSuccess && one.Method == rwMintMethod &&
				one.Args != nil {
				if minted[i], r.err = r.e.mintedHash(r.ctx, one.Args, one.Answer == rwApplied); r.err != nil {
					return
				}
			}
		}
		s.pop()
		if c.State != credits.StateSuccess {
			continue
		}
		if r.target == cert.TargetMint {
			// a successful call closes the epochs that are due, whatever it applied
			s.mintClose(c.TimeMs, r.t0)
			if !told {
				if c.State == credits.StateSuccess {
					r.e.log().Warn("a batch call cannot be read: its epoch cannot be rebuilt", "tx", c.ID)
				}
				s.unknownBatch(c, r.t0)
			}
			for i, one := range calls {
				r.e.mintCall(s, one, minted[i], r.t0)
			}
		} else if !c.batch() { // no batch is Rewards'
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
		if x := s.Marks[ep]; len(s.open) == 0 || laterTx(s.open[0].ID, x.Pos) {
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

// runDue applies the waiting raise once due, as the contract does at the start of each call: it is in force from its
// due time.
func (s *rwState) runDue(ms, t0 int64) {
	if s.Raise != nil && s.Raise.DueMs <= ms {
		s.setOwner(s.Raise.Value, s.Raise.DueMs, t0)
		s.Raise = nil
	}
}

// setOwner changes ownerShare at ms, keeping the value the epochs ended before ms are split with (Accounting's
// shareChanged).
func (s *rwState) setOwner(v uint64, ms, t0 int64) {
	if v == s.Owner {
		return
	}
	ep := uint64(0)
	if ms > t0 && t0 >= 0 {
		ep = period.Epoch(ms, t0)
	}
	if s.Before == nil || s.Before.Epoch != ep {
		s.Before = &rwOwnerBefore{Epoch: ep, Value: s.Owner}
	}
	s.Owner = v
}

// ownerAt is the ownerShare in force when epoch ep ended.
func (s *rwState) ownerAt(ep uint64) uint64 {
	if s.Before != nil && s.Before.Epoch > ep {
		return s.Before.Value
	}
	return s.Owner
}

// decideOwner takes an ownerShare decision applied at ms: a cut at once, a raise 7 days later, and either one takes
// the place of a raise still waiting.
func (s *rwState) decideOwner(value string, ms, t0 int64) {
	s.runDue(ms, t0)
	v, err := units.ParseCS(value)
	if err != nil || v < rwOwnerMin || v > rwOwnerMax {
		return
	}
	s.Raise = nil
	if uint64(v) > s.Owner {
		s.Raise = &rwRaise{DueMs: ms + rwRaiseDelayMs, Value: uint64(v)}
		return
	}
	s.setOwner(uint64(v), ms, t0)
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
	s.runDue(ms, t0)
	x := s.epoch(ep)
	if x.Inputs != nil {
		x.Unsure = x.Unsure || x.Changed
		return
	}
	if s.Set == nil {
		return
	}
	in := &RewardInputs{Epoch: ep, EpochStartMs: rwEpochStart(ep, t0), OwnerPpm: s.ownerAt(ep)}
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
		_, member.Listed = x.Payees[k]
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
			s.decideOwner(value, c.TimeMs, t0)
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

// unknownBatch is a successful batch whose answer does not say what it did: neither the epoch of its time nor those of
// the mints it names can be rebuilt.
func (s *rwState) unknownBatch(c rwCall, t0 int64) {
	s.unreadable(c.TimeMs, t0)
	for _, a := range c.Batch {
		if a == nil {
			continue
		}
		if rec := s.Mints[a.ID]; rec != nil {
			s.Unreadable[rec.Epoch] = true
		}
	}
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
