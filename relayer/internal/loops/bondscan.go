package loops

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The part of Bonds' history that tells whether a wallet paid a new bond life. Anyone can lengthen that history with
// paid calls, so it is read over the SetsStep calls, a share at each, the keys by turns: the step must not hold up
// the rest of the cycle. The scans are kept in memory; a restart begins them again.

const (
	// scanStepPages and scanStepTime bound the reading of one SetsStep, for all keys together.
	scanStepPages = 20
	scanStepTime  = time.Second
	// maxHistoryPages is the longest history that accounts for a key: with every read answered, a longer one is a
	// definite answer.
	maxHistoryPages = 10_000
	// freshBlocks is the oldest start, behind the head, of a pass that may count a key as bound.
	freshBlocks = 100
)

var (
	// errHistoryLimit: every read of Bonds' history was answered and it is longer than a scan reads. The key cannot
	// be accounted: a definite answer, unlike a failed read, since anyone can lengthen the history.
	errHistoryLimit = errors.New("history of Bonds: longer than a scan reads")
	// errScanning: the history is still being read.
	errScanning = errors.New("history of Bonds: not read to its place yet")
)

// historyOf names the part of Bonds' history that accounts for a key bound at fromMs.
type historyOf struct {
	key    boundKey
	fromMs int64
}

// keyScan is the reading of one key's part of Bonds' history, over the steps.
type keyScan struct {
	scanner credits.Scanner
	from    credits.Position
	// the blocks from first to lastAt are of the key's own time, fromMs; lastAt is first-1 when none is
	first, lastAt int64
	// calls are the rows handed over by the completed passes.
	calls []credits.ContractTx
	// read is set once a pass reached the start; pages counts those of that pass.
	read  bool
	pages int
	// inPass is set while a pass is in progress; began is the step it started in, beganHead the head then.
	inPass    bool
	began     uint64
	beganHead int64
	// uncertain is the last uncertain block at the last step, lastHead the head then. redo, when not 0, is the block
	// from which the rows are to be read again; beganSettled is set when the pass in progress, begun with a settled
	// mark, is one that reads them.
	uncertain, redo, lastHead int64
	beganSettled              bool
	// verdictHead is the head at the start of the last pass that gave an answer, 0 when none did; paid and verdictMark
	// are that answer and the last uncertain block then.
	verdictHead, verdictMark int64
	paid                     bool
}

// verdict is the answer of an earlier step, for one that has not read so far: kept while its pass began at most
// freshBlocks ago and the mark is settled and has not moved. So keys that are read by turns are known together.
func (s *keyScan) verdict(h credits.Health, depth int64) (paid, ok bool) {
	return s.paid, s.verdictHead > 0 && s.verdictMark == h.LastUncertain && h.Head-h.LastUncertain > depth &&
		h.Head-s.verdictHead <= freshBlocks
}

// observe takes one step of the block watch. The last uncertain block is a maximum: while the head is not more than
// depth (the proof depth) past it, blocks below it can be replaced without moving it, so every such step marks rows
// to be read again. Past that, any replaced block moves it. It is the highest block that changed, and the watch looks
// depth and 2*confirmations down: the rows from that far below the lower of mark and head are read again.
func (s *keyScan) observe(h credits.Health, depth, confirmations int64) {
	if h.Head-h.LastUncertain <= depth || h.LastUncertain != s.uncertain {
		cut := max(min(h.Head, h.LastUncertain)-depth-2*confirmations, s.first, 1)
		if s.redo == 0 || cut < s.redo {
			s.redo = cut
		}
	}
	s.uncertain, s.lastHead = h.LastUncertain, h.Head
}

// readAgain drops what was read from block redo on; true when there was such a block.
func (s *keyScan) readAgain() bool {
	cut := s.redo
	if cut == 0 {
		return false
	}
	s.calls = slices.DeleteFunc(s.calls, func(r credits.ContractTx) bool { return r.ID.Seq >= cut })
	if s.from.Last.Seq >= cut {
		s.from = credits.Position{Last: credits.TxID{Seq: cut - 1, Index: math.MaxInt32}, Approximate: true}
	}
	s.from.Done = slices.DeleteFunc(slices.Clone(s.from.Done), func(id credits.TxID) bool { return id.Seq >= cut })
	return true
}

// watchScans shows every scan the block watch of this step, whether it gets a page or not. A scan is dropped when the
// head moved by more than the proof depth since the step before: blocks nobody watched can have been replaced.
func (e *Env) watchScans() {
	depth := e.Cfg.ProofDepth()
	for of, s := range e.scans {
		if moved := e.Health.Head - s.lastHead; moved > depth || moved < -depth {
			delete(e.scans, of)
			continue
		}
		s.observe(e.Health, depth, e.Cfg.Credits.Confirmations)
	}
}

// scanAnswer is what one step learnt of a key: paid, or why not known.
type scanAnswer struct {
	paid bool
	err  error
}

// advanceScans reads on for the keys the last judging asked for and this step has not read for, within what is left of
// the step's share: a page for each in turn, so that no long history starves another.
func (e *Env) advanceScans(ctx context.Context, run *setsRun) (advanced bool, err error) {
	var active []historyOf
	for of := range run.wanted {
		if !run.tried[of] {
			run.tried[of] = true
			active = append(active, of)
		}
	}
	if len(active) == 0 {
		return false, nil
	}
	slices.SortFunc(active, func(a, b historyOf) int {
		return cmp.Or(bytes.Compare(a.key.signer[:], b.key.signer[:]),
			bytes.Compare(a.key.nodeWallet[:], b.key.nodeWallet[:]), cmp.Compare(a.fromMs, b.fromMs))
	})
	turn := int(e.scanTurn % uint64(len(active)))
	e.scanTurn++
	active = append(active[turn:], active[:turn]...)
	// the keys of the oldest unsigned sets first: with more keys than pages, no set waits for those of later ones
	need, err := e.neededBy(run, active)
	if err != nil {
		return false, err
	}
	slices.SortStableFunc(active, func(a, b historyOf) int { return cmp.Compare(need[a], need[b]) })
	if run.deadline.IsZero() {
		run.deadline = e.Clock.Now().Add(scanStepTime)
	}
	share := e.stepPages
	if share <= 0 {
		share = scanStepPages
	}
	for len(active) > 0 {
		var again []historyOf
		for _, of := range active {
			// a page at least a step, however slow the node
			if run.pages >= share || run.pages > 0 && e.Clock.Now().After(run.deadline) {
				return true, nil
			}
			answer, done := e.scanPage(ctx, run, of)
			if err := ctx.Err(); err != nil {
				return true, fmt.Errorf("loops: %w", err)
			}
			if done {
				run.answers[of] = answer
			} else {
				again = append(again, of)
			}
		}
		active = again
	}
	return true, nil
}

// neededBy is, of each key, the first unsigned set that holds it; the highest number for one only signed sets hold.
func (e *Env) neededBy(run *setsRun, keys []historyOf) (map[historyOf]uint64, error) {
	need := map[historyOf]uint64{}
	for _, of := range keys {
		need[of] = math.MaxUint64
	}
	for n, s := range run.sets {
		if s == nil {
			continue
		}
		_, signed, err := e.signed(cert.SignerSet, strconv.FormatUint(n, 10))
		if err != nil {
			return nil, err
		}
		if signed {
			continue
		}
		for _, of := range keys {
			if n < need[of] && slices.ContainsFunc(s.members, func(m cert.Member) bool {
				return m.Signer == of.key.signer && m.NodeWallet == of.key.nodeWallet
			}) {
				need[of] = n
			}
		}
	}
	return need, nil
}

// scanPage reads one page for of; done when the step has its answer.
//
// A pass reads from the newest row of its start down to the position, however many rows arrive above it meanwhile
// (credits.Scanner), and says nothing of those. So the first one, to the start of the key's life, when it took more
// than one step, is followed by another, of the newer rows only, and so is every step that asks again. "Not paid"
// counts only from a pass that began at most freshBlocks ago, with the watch's mark settled (observe), and read the
// rows to be read again; "paid" counts at once. This converges: a pass reads only the rows above the place of the one
// before, which under steady traffic are those that came while that one ran, so each is shorter than the last while a
// step reads more rows than a step's time brings.
func (e *Env) scanPage(ctx context.Context, run *setsRun, of historyOf) (scanAnswer, bool) {
	s := e.scans[of]
	if s == nil {
		var err error
		if s, err = e.newKeyScan(ctx, of); err != nil {
			return scanAnswer{err: err}, true
		}
		if e.scans == nil {
			e.scans = map[historyOf]*keyScan{}
		}
		e.scans[of] = s
	}
	if !s.inPass {
		// between passes, what is to be read again is dropped before this one, which reads it
		s.inPass, s.began, s.beganHead = true, e.scanStep, e.Health.Head
		s.beganSettled = e.Health.Head-e.Health.LastUncertain > e.Cfg.ProofDepth()
		if s.readAgain(); s.beganSettled {
			s.redo = 0
		}
	}
	deep, _ := e.deepSeq()
	got, err := s.scanner.Scan(ctx, s.from, deep)
	run.pages++
	if err != nil {
		// a first pass goes on where it was; one of the newer rows is begun again, so that its answer is not of the
		// time before the failure
		if s.read {
			s.scanner.Reset()
			s.inPass = false
		}
		return scanAnswer{err: err}, true
	}
	if got.Restarted {
		s.inPass, s.pages = false, 0
		return scanAnswer{err: errors.New("history of Bonds: lost rows while it was read")}, true
	}
	if !s.read {
		s.pages++
	}
	if !got.Complete {
		limit := e.maxPages
		if limit <= 0 {
			limit = maxHistoryPages
		}
		if !s.read && s.pages >= limit {
			if e.beyond == nil {
				e.beyond = map[historyOf]bool{}
			}
			e.beyond[of] = true
			delete(e.scans, of)
			return scanAnswer{err: errHistoryLimit}, true
		}
		return scanAnswer{}, false
	}
	s.inPass, s.from = false, got.Position
	for _, c := range got.Calls {
		s.calls = append(s.calls, c.ContractTx)
	}
	first := !s.read
	s.read = true
	rows := append(slices.Clone(s.calls), got.Pending...)
	again := s.readAgain()
	if again {
		rows = slices.Clone(s.calls)
	}
	paid, err := e.paidBond(ctx, s, of.key, rows)
	if err != nil {
		s.verdictHead = 0
		return scanAnswer{err: err}, true
	}
	recent := e.Health.Head-s.beganHead <= freshBlocks && !(first && s.began != e.scanStep)
	if s.beganSettled && !again && (paid || recent) {
		s.verdictHead, s.verdictMark, s.paid = s.beganHead, s.uncertain, paid
	}
	if paid {
		return scanAnswer{paid: true}, true
	}
	if !s.beganSettled {
		// no pass counts before the mark settles: one a step is enough
		return scanAnswer{err: errScanning}, true
	}
	return scanAnswer{}, !again && recent
}

func (e *Env) newKeyScan(ctx context.Context, of historyOf) (*keyScan, error) {
	first, err := e.blockOfTime(ctx, of.fromMs)
	if err != nil {
		return nil, err
	}
	info, err := e.Chain.Sync(ctx)
	if err != nil {
		return nil, err
	}
	lastAt := first - 1
	for seq := first; seq <= info.LastBlock; seq++ {
		b, err := e.Chain.Block(ctx, seq)
		if err != nil {
			return nil, fmt.Errorf("block %d: %w", seq, err)
		}
		if b.TimeMs != of.fromMs {
			break
		}
		lastAt = seq
	}
	wallet, key := of.key.nodeWallet, of.key.signer
	s := &keyScan{
		scanner: credits.Scanner{History: e.Chain, Contract: key32(e.Cfg.Contracts.Bonds), MaxPages: 1, Resync: true,
			Want: func(r credits.ContractTx) bool { return paysBonds(r, wallet) || bindsKey(r, key) }},
		// a place made up just before that block: rows up to it are not read
		from:  credits.Position{Last: credits.TxID{Seq: max(first-1, 0), Index: math.MaxInt32}, Approximate: true},
		first: first, lastAt: lastAt, uncertain: e.Health.LastUncertain,
	}
	s.observe(e.Health, e.Cfg.ProofDepth(), e.Cfg.Credits.Confirmations)
	return s, nil
}

// paidBond reports that the wallet of a key may have paid for a later bond life than the one the key was bound in: its
// payments to Bonds after the call that bound the key add up to a bond. A payment before that call is of the key's own
// life: by block time, a contract's clock and getKey's from alike, and within the block of the call by place. A
// payment counts unless its state row, deep, says it failed: one not yet settled, or of unknown outcome, may have been
// taken; and one that cannot be placed counts. Smaller sums are no deposit of a bond, so a stray payment, which Bonds
// refuses while the wallet is bound, changes nothing. rows are those of s from its first block on.
func (e *Env) paidBond(ctx context.Context, s *keyScan, of boundKey, rows []credits.ContractTx) (bool, error) {
	least, err := e.smallestBond(ctx)
	if err != nil {
		return false, err
	}
	atKeyTime := func(r credits.ContractTx) bool { return r.ID.Seq >= s.first && r.ID.Seq <= s.lastAt }
	// the call that bound the key: the first of its time that names it and did not fail
	var bound *credits.TxID
	for _, r := range rows {
		if bindsKey(r, of.signer) && r.State != credits.StateFailed && atKeyTime(r) &&
			(bound == nil || earlier(r.ID, *bound)) {
			bound = &r.ID
		}
	}
	var sum units.CS
	for _, r := range rows {
		if !paysBonds(r, of.nodeWallet) || r.ID.Seq < s.first ||
			atKeyTime(r) && bound != nil && earlier(r.ID, *bound) {
			continue
		}
		if sum += units.CSFromAmount(r.Amount.Integral, r.Amount.Fraction); sum >= least {
			return true, nil
		}
	}
	return false, nil
}

// dropScans forgets the scans of keys that are in none of the sets still needed.
func (e *Env) dropScans(sets map[uint64]*recordedSet) {
	for of := range e.scans {
		needed := false
		for _, s := range sets {
			needed = needed || s != nil && slices.ContainsFunc(s.members, func(m cert.Member) bool {
				return m.Signer == of.key.signer && m.NodeWallet == of.key.nodeWallet
			})
		}
		if !needed {
			delete(e.scans, of)
		}
	}
}

// smallestBond is the least a new bond life can have taken in: the bond amount, never set below MIN_BOND.
func (e *Env) smallestBond(ctx context.Context) (units.CS, error) {
	params, err := e.Ten.Bonds.Params(ctx)
	if err != nil {
		return 0, err
	}
	amount, err1 := units.ParseCS(params["bondAmount"])
	floor, err2 := units.ParseCS(params["MIN_BOND"])
	if err := errors.Join(err1, err2); err != nil {
		return 0, fmt.Errorf("parameters of Bonds: %w", err)
	}
	return max(min(amount, floor), 1), nil
}

func earlier(a, b credits.TxID) bool { return a.Seq < b.Seq || a.Seq == b.Seq && a.Index < b.Index }

func paysBonds(r credits.ContractTx, wallet [32]byte) bool {
	return r.Source == wallet && r.Kind != credits.KindState && r.Amount.Integral >= 0 && r.Amount.Fraction >= 0 &&
		(r.Amount.Integral > 0 || r.Amount.Fraction > 0)
}

// bindsKey reports a call of bindBond or bindUpdate that names key.
func bindsKey(r credits.ContractTx, key common.Address) bool {
	i := map[string]int{"bindBond": 2, "bindUpdate": 1}[r.Method]
	return i > 0 && r.Kind == credits.KindCall && len(r.Params) > i && r.Params[i] != nil && r.Params[i].VString != nil &&
		common.IsHexAddress(*r.Params[i].VString) && common.HexToAddress(*r.Params[i].VString) == key
}

// blockOfTime is the first block of time ms or later; one past the head when there is none yet.
func (e *Env) blockOfTime(ctx context.Context, ms int64) (int64, error) {
	info, err := e.Chain.Sync(ctx)
	if err != nil {
		return 0, err
	}
	low, high := int64(1), info.LastBlock+1
	for low < high {
		mid := low + (high-low)/2
		b, err := e.Chain.Block(ctx, mid)
		if err != nil {
			return 0, fmt.Errorf("block %d: %w", mid, err)
		}
		if b.TimeMs >= ms {
			high = mid
		} else {
			low = mid + 1
		}
	}
	return low, nil
}
