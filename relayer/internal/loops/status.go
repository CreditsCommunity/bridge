package loops

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/period"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// The certificates of Registry's facts: statuses, flags, slashes, conditions days and vote outcomes. A fact is kept
// from its first reading until that reading is deep, and is signed then, also when the source shows a later one by
// that time: every change is carried, not only the latest.

const (
	// AlarmStatusDiffers is a RelayerStatus that is not what Registry's record shows: it is not signed.
	AlarmStatusDiffers = "status-differs"
	// AlarmFlagUnderived is a flag change this relayer's own reading does not give: it is not signed.
	AlarmFlagUnderived = "flag-not-rederived"
	// AlarmConditionsDiffer is a ConditionsDay listing an id whose conditions are not all true: it is not signed.
	AlarmConditionsDiffer = "conditions-day-differs"
	// AlarmOutcomeUnderived is a vote outcome this relayer's own reading does not give: it is not signed.
	AlarmOutcomeUnderived = "vote-outcome-not-rederived"
	// AlarmSourceUnreadable is a source record that could not be read; the others are dealt with.
	AlarmSourceUnreadable = "source-unreadable"

	walletsReport = "facts/wallets"
	// maxKnownWallets is Registry's 64 records and 1,024 floors.
	maxKnownWallets = 1088
	// formerPerStep bounds the wallets without a record that one step visits.
	formerPerStep = 128
	maxPending    = 1024
	slashesPerRun = 256
	// mintIds are the ids on each side of Mint's mintedBelow whose records give the orphan marks.
	mintIds = 256
	// markLagMs is how late a mark may be first seen: a longer pause between two complete passes breaks the watched
	// window.
	markLagMs = 3_600_000
	// markKeptMs is how long the times of a mark are kept.
	markKeptMs = 8 * dayMillis
	// episodeKeptMs is how long a pause episode is remembered; unfoundedMs is how long its flag stands.
	episodeKeptMs = 90 * dayMillis
	unfoundedMs   = 30 * dayMillis
)

// A paid read or call that a transient error stopped is made again after a wait, which doubles from retryFirstMs up
// to retryMaxMs, until triesPerDay of them have failed in a day (spec 7.3).
const (
	triesPerDay  = 8
	retryFirstMs = int64(60_000)
	retryMaxMs   = 30 * retryFirstMs
	// readRoom is the least time left for which a paid read is started after the first of a run.
	readRoom = 5 * time.Second
)

// failedTries are the failures of a day of a paid read or call that may be made again.
type failedTries struct {
	Day         uint64
	N           int
	NotBeforeMs int64
}

// dayReads is what has been read of the conditions of the relayers a ConditionsDay lists, over the runs it takes.
type dayReads struct {
	Day uint64
	IDs []uint64
	// From is the node's head after the first read: an uncertain block since makes all of them stale.
	From   int64
	States []contracts.ConditionsState // of the first IDs
}

// pendingFact is a fact read at the head, with the node's head after that reading.
type pendingFact struct {
	Type            cert.Type
	Fields, Payload string
	Head            int64
	// From is the head after the first of the reads behind it, where there are several.
	From int64 `json:",omitempty"`
	// Paid is the subject of the paid read behind it, freed when the reading is dropped.
	Paid string `json:",omitempty"`
}

// episode is a pause of Token as seen.
type episode struct {
	State      contracts.PauseState
	LastSeenMs int64
}

// verdict is what a re-derivation says of a source record.
type verdict int

const (
	// notAtHand: an input cannot be read, or this relayer did not see the period. Nothing is signed; it is tried again.
	notAtHand verdict = iota
	// agrees: sign.
	agrees
	// contradicts: never sign, and alarm.
	contradicts
)

func verdictOf(ok bool) verdict {
	if ok {
		return agrees
	}
	return contradicts
}

// missing warns that a fact is not signed for want of an input.
func (e *Env) missing(input string, args ...any) {
	e.log().Warn("not signed: an input is not at hand", append([]any{"missing", input}, args...)...)
}

// seenOn is a flag of Token as last seen on.
type seenOn struct {
	Seq  uint64
	AtMs int64
}

// factBook is what a step keeps between cycles.
type factBook struct {
	Pending map[string]pendingFact `json:",omitempty"`
	// Tried is the day a paid read or call was last made for a subject.
	Tried map[string]uint64 `json:",omitempty"`
	// Failed are the subjects whose read or call a transient error stopped, and that are not given up.
	Failed   map[string]failedTries `json:",omitempty"`
	Reads    *dayReads              `json:",omitempty"`
	Episodes map[uint64]*episode    `json:",omitempty"`
	// Ons are Token's flags seen on, by node wallet (base58).
	Ons map[string]seenOn `json:",omitempty"`
	// Marks are the orphan marks seen, by "mintId:nodeWallet" (both bounds 0 once older than 8 days); complete passes
	// over the records have followed one another without a break from MarksSince to MarksAt.
	Marks      map[string]MarkSpan `json:",omitempty"`
	MarksSince int64               `json:",omitempty"`
	MarksAt    int64               `json:",omitempty"`
	// MarksTop is one past the highest id read by the pass at MarksAt.
	MarksTop uint64 `json:",omitempty"`
	// A pass over the records that a step's time cut goes on in the next step: MarksBegan is when it began (0: none is
	// under way), MarksNext the next id it reads, MarksBroken that a record it passed could not be read.
	MarksBegan  int64  `json:",omitempty"`
	MarksNext   uint64 `json:",omitempty"`
	MarksBroken bool   `json:",omitempty"`

	name  string
	fresh []string // added by this step, still without a head
}

func (e *Env) book(name string) (*factBook, error) {
	b := &factBook{name: name}
	raw, ok, err := e.Store.Report(name)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	if ok {
		if err := json.Unmarshal(raw, b); err != nil {
			return nil, fmt.Errorf("loops: %s: %w", name, errors.Join(store.ErrCorrupt, err))
		}
	}
	if b.Pending == nil {
		b.Pending = map[string]pendingFact{}
	}
	if b.Tried == nil {
		b.Tried = map[string]uint64{}
	}
	if b.Failed == nil {
		b.Failed = map[string]failedTries{}
	}
	if b.Episodes == nil {
		b.Episodes = map[uint64]*episode{}
	}
	if b.Ons == nil {
		b.Ons = map[string]seenOn{}
	}
	if b.Marks == nil {
		b.Marks = map[string]MarkSpan{}
	}
	return b, nil
}

func (e *Env) saveBook(b *factBook) error {
	today := uint64(e.View.NowMs / dayMillis)
	maps.DeleteFunc(b.Tried, func(_ string, day uint64) bool { return day+1 < today })
	maps.DeleteFunc(b.Failed, func(_ string, f failedTries) bool { return f.Day+1 < today })
	raw, err := json.Marshal(b)
	if err == nil {
		err = e.Store.PutReport(b.name, raw)
	}
	if err != nil {
		return fmt.Errorf("loops: %s: %w", b.name, err)
	}
	return nil
}

// tried reports that the paid read or call of subject is not to be made now: it was made today, which try marks, or
// it failed and its wait is not over.
func (e *Env) tried(b *factBook, subject string) bool {
	today := uint64(e.View.NowMs / dayMillis)
	day, ok := b.Tried[subject]
	f := b.Failed[subject]
	return ok && day == today || f.Day == today && e.View.NowMs < f.NotBeforeMs
}

func (e *Env) try(b *factBook, subject string) { b.Tried[subject] = uint64(e.View.NowMs / dayMillis) }

// transient says that err tells nothing of what was asked: the node did not answer in time, or not at all. A
// malformed answer is not: asking again would give it again.
func transient(err error) bool {
	return !errors.Is(err, contracts.ErrAnswer) && (outcomeUnknown(err) || errors.Is(err, credits.ErrUnreachable) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled))
}

// failed records that the paid read or call of subject ended in err: after a transient one it is made again later, up
// to triesPerDay a day; after any other, and after the last, subject is given up for the day.
func (e *Env) failed(b *factBook, subject string, err error) {
	today := uint64(e.View.NowMs / dayMillis)
	f := b.Failed[subject]
	if f.Day != today {
		f = failedTries{Day: today}
	}
	f.N++
	delete(b.Tried, subject)
	if !transient(err) || f.N >= triesPerDay {
		e.try(b, subject)
	}
	f.NotBeforeMs = e.View.NowMs + min(retryFirstMs<<min(f.N-1, 10), retryMaxMs)
	b.Failed[subject] = f
}

func sortedKeys[K cmp.Ordered, V any](m map[K]V) []K {
	out := make([]K, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func pendingKey(t cert.Type, key string) string { return t.Name() + "/" + key }

// known reports that f is signed, or waits for its depth: nothing has to be read for it again.
func (e *Env) known(b *factBook, f cert.Fact) (bool, error) {
	hash := f.StructHash(e.bridge())
	rec, signed, err := e.signed(f.Type, f.Key())
	if err != nil || signed && rec.Hash == hash {
		return signed, err
	}
	p, ok := b.Pending[pendingKey(f.Type, f.Key())]
	return ok && p.Head > e.Health.LastUncertain && p.Fields == f.FieldsText() && p.Payload == f.Payload, nil
}

// observe keeps f, just read, until its depth.
func (b *factBook) observe(f cert.Fact, paid string) {
	k := pendingKey(f.Type, f.Key())
	if _, ok := b.Pending[k]; !ok && len(b.Pending) >= maxPending {
		return // read again once there is room
	}
	b.Pending[k] = pendingFact{Type: f.Type, Fields: f.FieldsText(), Payload: f.Payload, Paid: paid}
	b.fresh = append(b.fresh, k)
}

// signDue dates the facts just read, signs those whose reading is deep and saves the book. A reading at or before an
// uncertain block is dropped: what it saw is read again if it is still there.
func (e *Env) signDue(ctx context.Context, b *factBook) error {
	if len(b.fresh) > 0 {
		info, err := e.Chain.Sync(ctx)
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		for _, k := range b.fresh {
			p := b.Pending[k]
			p.Head = info.LastBlock
			b.Pending[k] = p
		}
		b.fresh = nil
	}
	var errs []error
	for _, k := range sortedKeys(b.Pending) {
		p := b.Pending[k]
		if p.Head <= e.Health.LastUncertain || p.From != 0 && p.From <= e.Health.LastUncertain {
			delete(b.Pending, k)
			delete(b.Tried, p.Paid)
			continue
		}
		lowering := false
		if p.Type == cert.Slashed {
			id, err := strconv.ParseUint(strings.TrimPrefix(k, p.Type.Name()+"/"), 10, 64)
			lowering = err == nil && e.slashMatched(id)
		}
		if !e.Health.SafeToSign(p.Head) || !e.CanSign(p.Type, lowering) {
			continue
		}
		f, err := cert.Parse(p.Type, p.Fields, p.Payload)
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: %s: %w", k, err))
			delete(b.Pending, k)
			continue
		}
		signing := ctx
		if lowering {
			signing = pipeline.WithLowering(ctx)
		}
		switch err := e.Pipe.Sign(signing, pipeline.Item{Fact: f, Seq: p.Head}); {
		case errors.Is(err, store.ErrConflict):
			e.alarm(AlarmCertConflict, "type", p.Type.Name(), "key", f.Key(), "error", err)
		case errors.Is(err, pipeline.ErrQueueFull):
			continue
		case err != nil:
			errs = append(errs, fmt.Errorf("loops: %s: %w", k, err))
			continue
		default:
			if _, signed, err := e.signed(p.Type, f.Key()); err != nil || !signed {
				errs = append(errs, err) // withheld: it stays
				continue
			}
		}
		delete(b.Pending, k)
	}
	return errors.Join(append(errs, e.saveBook(b))...)
}

func (e *Env) unreadable(err error, args ...any) {
	e.alarm(AlarmSourceUnreadable, append(args, "error", err)...)
}

// ---- the known node wallets -------------------------------------------------------------------

// knownWallets are the node wallets of Registry's records and those seen before: a compacted record still has a status
// and flags.
type knownWallets struct {
	Wallets []string // base58, oldest first
	Turn    int      // where the next step goes on among those without a record
	// From is where the next step starts among those with a record, when the last one was cut before it had visited
	// them all.
	From int `json:",omitempty"`

	records map[[32]byte]contracts.Relayer
	visit   [][32]byte // the wallets of this step: those with a record, then some of the others
	held    int        // how many of visit have a record
	former  int        // all those without a record
	report  string
}

// ErrGoesOn is the answer of a step that stopped at its time budget and kept where: nothing failed, and the relayer
// runs it again soon (stress S3-2, review F3-1).
var ErrGoesOn = errors.New("loops: the pass goes on in the next run")

// passed saves where the next step goes on, after the first visited wallets of visit were dealt with. A step that was
// cut starts at the first it did not reach, so that every wallet is reached in turn whatever a pass can hold.
func (w *knownWallets) passed(e *Env, visited int) error {
	if visited < w.held {
		w.From += visited
	} else {
		w.From = 0
		w.Turn += visited - w.held
	}
	raw, err := json.Marshal(w)
	if err == nil {
		err = e.Store.PutReport(w.report, raw)
	}
	if err != nil {
		return fmt.Errorf("loops: %s: %w", w.report, err)
	}
	return nil
}

// budgetOver says that a step that keeps its place should stop reading: three quarters of its time are spent, or its
// context has ended.
func (e *Env) budgetOver(ctx context.Context, start time.Time) bool {
	return ctx.Err() != nil || e.Clock.Now().Sub(start) > stepBudget
}

// endCut ends a pass that was cut: the book is saved with what was read, and the answer says that the pass goes on.
// With the step's context ended nothing can be dated or signed any more: what was just read is read again.
func (e *Env) endCut(ctx context.Context, b *factBook, errs ...error) error {
	if ctx.Err() != nil {
		for _, k := range b.fresh {
			delete(b.Tried, b.Pending[k].Paid)
			delete(b.Pending, k)
		}
		b.fresh = nil
		return errors.Join(append(errs, e.saveBook(b), ctx.Err())...)
	}
	return errors.Join(append(errs, e.signDue(ctx, b), ErrGoesOn)...)
}

// wallets reads Registry's records; name is the step's own turn among the former wallets.
func (e *Env) wallets(ctx context.Context, name string) (*knownWallets, error) {
	relayers, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	report := walletsReport + "/" + name
	w := &knownWallets{report: report}
	raw, ok, err := e.Store.Report(report)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	if ok {
		if err := json.Unmarshal(raw, w); err != nil {
			return nil, fmt.Errorf("loops: %s: %w", report, errors.Join(store.ErrCorrupt, err))
		}
	}
	w.records = map[[32]byte]contracts.Relayer{}
	seen := map[string]bool{}
	for _, k := range w.Wallets {
		seen[k] = true
	}
	for _, r := range relayers {
		w.records[r.NodeWallet] = r
		w.visit = append(w.visit, r.NodeWallet)
		if k := base58.Encode(r.NodeWallet[:]); !seen[k] {
			seen[k] = true
			w.Wallets = append(w.Wallets, k)
		}
	}
	w.held = len(w.visit)
	if w.From = max(w.From, 0); w.held > 0 && w.From%w.held != 0 {
		w.From %= w.held
		w.visit = append(slices.Clone(w.visit[w.From:]), w.visit[:w.From]...)
	} else {
		w.From = 0
	}
	if n := len(w.Wallets) - maxKnownWallets; n > 0 {
		w.Wallets = w.Wallets[n:]
	}
	var former [][32]byte
	for _, k := range w.Wallets {
		if node := key32(k); node != ([32]byte{}) {
			if _, ok := w.records[node]; !ok {
				former = append(former, node)
			}
		}
	}
	// the turn among them moves on by what a step visited, which the step saves (passed)
	if w.former = len(former); len(former) > 0 {
		w.Turn = max(w.Turn, 0) % len(former)
		for i := range min(formerPerStep, len(former)) {
			w.visit = append(w.visit, former[(w.Turn+i)%len(former)])
		}
	}
	return w, nil
}

// ---- statuses ---------------------------------------------------------------------------------

// StatusStep signs the RelayerStatus of every known node wallet whose status agrees with its record (spec 5.8, M6).
func StatusStep(ctx context.Context, e *Env) error {
	if e.Ten.Registry == nil || e.View.NowMs == 0 {
		return nil
	}
	w, err := e.wallets(ctx, "status")
	if err != nil {
		return err
	}
	b, err := e.book("facts/status")
	if err != nil {
		return err
	}
	start := e.Clock.Now()
	for i, node := range w.visit {
		// a pass that is cut keeps what it read and where it stopped (review F3-1)
		if e.budgetOver(ctx, start) {
			return e.endCut(ctx, b, w.passed(e, i))
		}
		if err := e.status(ctx, b, w, node); err != nil {
			if ctx.Err() != nil {
				return e.endCut(ctx, b, w.passed(e, i))
			}
			e.unreadable(err, "nodeWallet", base58.Encode(node[:]))
		}
	}
	return errors.Join(w.passed(e, len(w.visit)), e.signDue(ctx, b))
}

// recordAgrees reports that s is what the record r shows; a wallet without a record holds only the status of a record that
// Registry compacts.
func recordAgrees(s cert.StatusValues, r contracts.Relayer, held bool) bool {
	if !held {
		return s.Status == contracts.RelayerRejected || s.Status == contracts.RelayerCancelled ||
			s.Status == contracts.RelayerExited
	}
	return s.RelayerID == r.ID && s.Status == r.Status && s.CsReturn == r.CsReturn &&
		s.VoteStart == uint64(r.VoteStartMs) && s.VoteEnd == uint64(r.VoteEndMs)
}

func (e *Env) status(ctx context.Context, b *factBook, w *knownWallets, node [32]byte) error {
	s, ok, err := e.Ten.Registry.RelayerStatus(ctx, node)
	if err != nil || !ok {
		return err
	}
	f, err := cert.NewRelayerStatus(s)
	if err != nil {
		return err
	}
	if known, err := e.known(b, f); err != nil || known {
		return err
	}
	r, held := w.records[node]
	if !recordAgrees(s, r, held) {
		// the two were read at different times: again, together
		relayers, err := e.Ten.Registry.Relayers(ctx)
		if err != nil {
			return err
		}
		again, ok, err := e.Ten.Registry.RelayerStatus(ctx, node)
		if err != nil || !ok || again.Seq != s.Seq {
			return err // it moved on: the next cycle
		}
		i := slices.IndexFunc(relayers, func(x contracts.Relayer) bool { return x.NodeWallet == node })
		r, held = contracts.Relayer{}, i >= 0
		if held {
			r = relayers[i]
		}
		if !recordAgrees(again, r, held) {
			e.alarm(AlarmStatusDiffers, "nodeWallet", base58.Encode(node[:]), "seq", s.Seq)
			return nil
		}
	}
	b.observe(f, "")
	return nil
}

// ---- flags ------------------------------------------------------------------------------------

// flagGetter is a source of RelayerFlag and the one reason it may set (Registry's pairs; Custody and Bonds emit none).
type flagGetter struct {
	source cert.Target
	reason uint8
	get    func(context.Context, [32]byte, uint8) (contracts.Flag, error)
}

func (e *Env) flagGetters() (out []flagGetter) {
	t := e.Ten
	if t.Token != nil {
		out = append(out, flagGetter{cert.TargetToken, 16, t.Token.Flag})
	}
	if t.Mint != nil {
		out = append(out, flagGetter{cert.TargetMint, 8, t.Mint.Flag})
	}
	if t.Attest != nil {
		out = append(out, flagGetter{cert.TargetAttest, 2, t.Attest.Flag})
	}
	if t.Tally != nil {
		out = append(out, flagGetter{cert.TargetTally, 4, t.Tally.Flag})
	}
	if t.Rewards != nil {
		out = append(out, flagGetter{cert.TargetRewards, 1, t.Rewards.Flag})
	}
	return out
}

// FlagStep signs each flag change its own reading agrees with (plan Decision 14), and calls updateStatus for a record
// whose status does not follow from its reasons.
func FlagStep(ctx context.Context, e *Env) error {
	if e.Ten.Registry == nil || e.View.NowMs == 0 {
		return nil
	}
	w, err := e.wallets(ctx, "flag")
	if err != nil {
		return err
	}
	b, err := e.book("facts/flag")
	if err != nil {
		return err
	}
	e.watchPause(b)
	start := e.Clock.Now()
	over := func() bool { return e.budgetOver(ctx, start) }
	// a pass that is cut, over Mint's records or over the wallets, keeps what it read and where it stopped (stress
	// S3-2, review F3-1): on a slow node it would else begin again for ever and sign nothing
	complete, ended, err := e.watchMarks(ctx, b, over)
	if err != nil {
		return err
	}
	if !ended {
		return e.endCut(ctx, b, w.passed(e, 0))
	}
	for i, node := range w.visit {
		for _, g := range e.flagGetters() {
			if over() {
				return e.endCut(ctx, b, w.passed(e, i))
			}
			if err := e.flag(ctx, b, complete, w, node, g); err != nil {
				if ctx.Err() != nil {
					return e.endCut(ctx, b, w.passed(e, i))
				}
				e.unreadable(err, "source", g.source.String(), "nodeWallet", base58.Encode(node[:]))
			}
		}
	}
	e.spuriousFlag(b, w)
	err = errors.Join(w.passed(e, len(w.visit)), e.signDue(ctx, b))
	return errors.Join(err, e.updateStatuses(ctx, w))
}

const episodesReport = "pause/episodes"

// episodesMu: the noted pauses are read and written by the guard's refresh and by the flag step, which run beside each
// other.
var episodesMu sync.Mutex

// noteEpisode keeps a pause of Token seen open, in every cycle: getPause shows nothing of an ended one, and the flag
// step runs only every few minutes.
func (e *Env) noteEpisode(p contracts.PauseState, now int64) {
	if p.Kind == 0 || e.Store == nil {
		return
	}
	episodesMu.Lock()
	defer episodesMu.Unlock()
	seen := map[uint64]*episode{}
	err := e.load(episodesReport, &seen)
	if err == nil {
		seen[p.Nonce] = &episode{State: p, LastSeenMs: now}
		maps.DeleteFunc(seen, func(_ uint64, x *episode) bool { return x.LastSeenMs < now-episodeKeptMs })
		err = e.save(episodesReport, seen)
	}
	if err != nil {
		e.log().Warn("pause episode not noted", "error", err)
	}
}

// watchPause takes the noted episodes into the flag step's book.
func (e *Env) watchPause(b *factBook) {
	e.noteEpisode(e.View.TokenPause, e.View.NowMs)
	seen := map[uint64]*episode{}
	if err := e.load(episodesReport, &seen); err != nil {
		e.log().Warn("pause episodes not read", "error", err)
	}
	maps.Copy(b.Episodes, seen)
	old := e.View.NowMs - episodeKeptMs
	maps.DeleteFunc(b.Episodes, func(_ uint64, x *episode) bool { return x.LastSeenMs < old })
	maps.DeleteFunc(b.Ons, func(_ string, x seenOn) bool { return x.AtMs < old })
}

// watchMarks reads the records around Mint's watermark and notes each orphan mark the first time it is seen: Mint
// counts a mark from the report, which no getter dates, and keeps it over a change of the signer set. complete is
// false when a record of that range could not be read, or was evicted before this relayer archived it.
//
// A pass that over cuts is kept in the book and goes on at the next call (ended false), for at most markLagMs. The
// time of a pass is the time it began: every record was read at or after it, so a mark the pass did not see on a
// record was made after that time, and a complete pass has seen what there was at that time.
func (e *Env) watchMarks(ctx context.Context, b *factBook, over func() bool) (complete, ended bool, err error) {
	if e.Ten.Mint == nil {
		return false, true, nil
	}
	now := e.View.NowMs
	window, err := e.Ten.Mint.Window(ctx)
	below := window.MintedBelow
	if err != nil {
		e.unreadable(err, "getter", "mintedBelow")
		return false, true, nil
	}
	set := e.View.Copies[cert.TargetMint]
	first := below - min(below, mintIds)
	top := min(window.MintedAbove, below+mintIds) // no id from above on has a record
	began, from := now, first
	complete = len(set.Members) > 0
	if b.MarksBegan != 0 && now >= b.MarksBegan && now-b.MarksBegan <= markLagMs && b.MarksNext >= first {
		began, from, complete = b.MarksBegan, b.MarksNext, complete && !b.MarksBroken
	}
	b.MarksBegan, b.MarksNext, b.MarksBroken = 0, 0, false
	// a mark not seen by the last complete pass, on a record it read, was made after it
	unbroken := b.MarksAt != 0 && began-b.MarksAt <= markLagMs
	records := e.mintPages()
	for id := from; id < top; id++ {
		if over() {
			b.MarksBegan, b.MarksNext, b.MarksBroken = began, id, !complete
			return false, false, nil
		}
		r, err := records.record(ctx, id)
		if err != nil {
			if ctx.Err() != nil {
				b.MarksBegan, b.MarksNext, b.MarksBroken = began, id, !complete
				return false, false, nil
			}
			e.unreadable(err, "mint", id)
			complete = false
			continue
		}
		if r.Status == 2 {
			_, _, _, ok, err := e.Store.Record("mints", id)
			if err != nil {
				return false, true, fmt.Errorf("loops: %w", err)
			}
			complete = complete && ok
		}
		// a record minted before the set took over is frozen: its mask gets no new mark, and may be over another set
		if r.Status != 1 || r.TimeMs <= set.AppliedAtMs {
			continue
		}
		for _, node := range MarkedWallets(r, set.Members) {
			k := strconv.FormatUint(id, 10) + ":" + base58.Encode(node[:])
			if _, ok := b.Marks[k]; !ok {
				from := r.TimeMs
				if unbroken && id < b.MarksTop {
					from = max(from, b.MarksAt)
				}
				b.Marks[k] = MarkSpan{FromMs: from, ToMs: now}
			}
		}
	}
	for k, m := range b.Marks {
		id, _, _ := strings.Cut(k, ":")
		if n, err := strconv.ParseUint(id, 10, 64); err != nil || n < first {
			delete(b.Marks, k) // not read any more
		} else if m.ToMs < now-markKeptMs {
			b.Marks[k] = MarkSpan{} // kept so that it is not seen as new
		}
	}
	if complete {
		if !unbroken {
			b.MarksSince = began
		}
		b.MarksAt, b.MarksTop = began, top
	}
	return complete, true, nil
}

// orphanVerdict judges Mint's flag v of node by the marks seen. complete is this cycle's pass. An `off` stands unless
// the marks certainly contradict it: Mint clears the flag as a mark leaves the 7 days, when its time within the bounds
// decides, and an `off` nobody signs would keep the relayer out.
func orphanVerdict(b *factBook, complete bool, node [32]byte, v contracts.Flag) (verdict, string) {
	suffix := ":" + base58.Encode(node[:])
	var marks []MarkSpan
	for k, m := range b.Marks {
		if strings.HasSuffix(k, suffix) {
			marks = append(marks, m)
		}
	}
	certain, possible := OrphanFlag(marks, v.AtMs)
	whole := complete && b.MarksSince > 0 && b.MarksSince <= v.AtMs-weekDays*dayMillis && b.MarksAt >= v.AtMs
	switch {
	case certain:
		return verdictOf(v.On), ""
	case !v.On:
		return agrees, ""
	case !whole:
		return notAtHand, "the mint records of the whole 7 days"
	case !possible:
		return contradicts, ""
	}
	return notAtHand, "the times of the marks at the edges of the 7 days"
}

// pauserOf reports an observed episode that made node a pauser and fits a flag raised at atMs; since is its start.
func pauserOf(b *factBook, node [32]byte, atMs int64) (since int64, ok bool) {
	for _, x := range b.Episodes {
		if UnfoundedFlag(x.State, node) && x.State.SinceMs <= atMs && x.LastSeenMs > atMs-unfoundedMs &&
			x.State.SinceMs >= since {
			since, ok = x.State.SinceMs, true
		}
	}
	return since, ok
}

// pauseVerdict judges Token's flag v of node. Off needs the flag seen on and its episode: the flag stands until 30 days
// after the pause ended, which no getter dates, so not before 30 days after it began.
func pauseVerdict(b *factBook, node [32]byte, v contracts.Flag) (verdict, string) {
	if v.On {
		if _, ok := pauserOf(b, node, v.AtMs); !ok {
			return notAtHand, "the pause episode"
		}
		return agrees, ""
	}
	on, seen := b.Ons[base58.Encode(node[:])]
	if !seen || on.Seq >= v.Seq {
		return notAtHand, "the flag as it was on"
	}
	since, ok := pauserOf(b, node, on.AtMs)
	if !ok {
		return notAtHand, "the pause episode"
	}
	return verdictOf(v.AtMs >= since+unfoundedMs), ""
}

func (e *Env) flag(ctx context.Context, b *factBook, complete bool, w *knownWallets, node [32]byte,
	g flagGetter) error {
	v, err := g.get(ctx, node, g.reason)
	if err != nil || v.Seq == 0 {
		return err
	}
	if v.AtMs < 0 {
		return fmt.Errorf("loops: flag at %d", v.AtMs)
	}
	f, err := cert.NewRelayerFlag(g.source, v.Seq, node, g.reason, v.On, uint64(v.AtMs))
	if err != nil {
		return err
	}
	if g.source == cert.TargetToken && v.On {
		b.Ons[base58.Encode(node[:])] = seenOn{Seq: v.Seq, AtMs: v.AtMs}
	}
	if known, err := e.known(b, f); err != nil || known {
		return err
	}
	if cd, err := e.Ten.Registry.CertDone(ctx, cert.RelayerFlag, f.Key()); err != nil || cd.State != "none" {
		return err
	}
	var say verdict
	var lacks, paid string
	switch g.source {
	case cert.TargetToken:
		say, lacks = pauseVerdict(b, node, v)
	case cert.TargetMint:
		say, lacks = orphanVerdict(b, complete, node, v)
	case cert.TargetAttest:
		say, lacks, paid = e.conditionsVerdict(ctx, b, w, node, v)
	case cert.TargetTally:
		// getDigests names mirror slots and no getter of Tally says whose a slot is: the source record is all there is
		say = agrees
	case cert.TargetRewards:
		say, lacks = e.participationVerdict(ctx, node, v)
	}
	args := []any{"source", g.source.String(), "nodeWallet", base58.Encode(node[:]), "seq", v.Seq, "on", v.On}
	switch say {
	case agrees:
		b.observe(f, paid)
	case contradicts:
		e.alarm(AlarmFlagUnderived, args...)
	case notAtHand:
		if lacks != "" {
			e.missing(lacks, args...)
		}
	}
	return nil
}

// conditionsVerdict judges Attest's flag by getConditions, a paid read. The getter shows the run's start and the last
// accepted day, not how many of its days were decided: it can contradict the flag, not prove it.
func (e *Env) conditionsVerdict(ctx context.Context, b *factBook, w *knownWallets, node [32]byte,
	v contracts.Flag) (say verdict, lacks, paid string) {
	r, held := w.records[node]
	if !held {
		return notAtHand, "the relayer id of a wallet without a record", ""
	}
	subject := "conditions/" + strconv.FormatUint(r.ID, 10) + "/" + strconv.FormatUint(v.Seq, 10)
	if e.tried(b, subject) {
		return notAtHand, "", "" // said when it was read
	}
	c, err := e.Ten.Attest.Conditions(ctx, r.ID)
	if errors.Is(err, contracts.ErrTimedBudget) {
		return notAtHand, "getConditions: the daily budget", ""
	}
	if err != nil {
		e.failed(b, subject, err)
		return notAtHand, "getConditions: " + err.Error(), ""
	}
	e.try(b, subject)
	if c.NodeWallet != node {
		return notAtHand, "the conditions of this wallet", ""
	}
	return verdictOf(ConditionsFlag(c) == v.On), "", subject
}

// participationVerdict judges Rewards' flag. On: under 50 % by the Participation facts of the two epochs closed before
// it was set. Off: Rewards also lifts the flag of a relayer under 50 % (it keeps max(3, T) Active, joins only the epoch
// just before, and clears a slot that is gone), none of which can be read for the moment of the close: the source record
// is enough, and a wallet under 50 % is logged.
func (e *Env) participationVerdict(ctx context.Context, node [32]byte, v contracts.Flag) (verdict, string) {
	low, lacks := e.underHalf(ctx, node, v.AtMs)
	switch {
	case !v.On:
		if lacks == "" && low {
			e.log().Info("Rewards lifted the flag of a wallet under 50 %", "nodeWallet", base58.Encode(node[:]),
				"seq", v.Seq)
		}
		return agrees, ""
	case lacks != "":
		return notAtHand, lacks
	}
	return verdictOf(low), ""
}

// underHalf reports whether node did under 50 % over the two epochs closed before atMs; lacks names a missing input.
func (e *Env) underHalf(ctx context.Context, node [32]byte, atMs int64) (low bool, lacks string) {
	g := e.View.Genesis
	if g == nil || g.T0 > math.MaxInt64 || atMs < int64(g.T0) {
		return false, "the genesis time"
	}
	current := period.Epoch(atMs, int64(g.T0))
	var last2 [2][]cert.PartEntry
	for i := range last2 {
		if current < uint64(i)+1 {
			break
		}
		var err error
		if last2[i], err = e.participationOf(ctx, current-uint64(i)-1); err != nil {
			return false, err.Error()
		}
		if len(last2[i]) == 0 {
			return false, "the participation of epoch " + strconv.FormatUint(current-uint64(i)-1, 10)
		}
	}
	if current == 0 {
		return false, "a closed epoch"
	}
	return ParticipationFlag(last2, node), ""
}

// participationOf are the entries of the epoch's facts: those this relayer signed, else the source's own record.
func (e *Env) participationOf(ctx context.Context, epoch uint64) ([]cert.PartEntry, error) {
	sources := map[cert.Target]func(context.Context, uint64) (string, error){}
	if t := e.Ten.Mint; t != nil {
		sources[cert.TargetMint] = t.Participation
	}
	if t := e.Ten.Attest; t != nil {
		sources[cert.TargetAttest] = t.Participation
	}
	if t := e.Ten.Tally; t != nil {
		sources[cert.TargetTally] = t.Participation
	}
	var out []cert.PartEntry
	for _, source := range sortedKeys(sources) {
		rec, signed, err := e.signed(cert.Participation,
			strconv.FormatUint(epoch, 10)+":"+strconv.Itoa(int(source)))
		if err != nil {
			return nil, err
		}
		payload := rec.Payload
		if !signed {
			s, err := sources[source](ctx, epoch)
			if err != nil {
				return nil, fmt.Errorf("loops: participation of %s: %w", source, err)
			}
			if s == "" {
				continue
			}
			payload = s[strings.LastIndexByte(s, '|')+1:]
		}
		entries, err := partEntries(payload)
		if err != nil {
			return nil, fmt.Errorf("loops: participation of %s, epoch %d: %w", source, epoch, err)
		}
		out = append(out, entries...)
	}
	return out, nil
}

// partEntries reads nodeWallet:done:expected,...
func partEntries(payload string) ([]cert.PartEntry, error) {
	var out []cert.PartEntry
	for _, row := range strings.Split(payload, ",") {
		p := strings.Split(row, ":")
		if len(p) != 3 {
			return nil, fmt.Errorf("entry %q", row)
		}
		done, err1 := strconv.ParseUint(p[1], 10, 32)
		expected, err2 := strconv.ParseUint(p[2], 10, 32)
		node := key32(p[0])
		if err1 != nil || err2 != nil || node == ([32]byte{}) {
			return nil, fmt.Errorf("entry %q", row)
		}
		out = append(out, cert.PartEntry{NodeWallet: node, Done: done, Expected: expected})
	}
	return out, nil
}

// spuriousFlag is the fault false-cert=RelayerFlag: an orphan flag no source raised against the first record, the same
// for all who have it.
func (e *Env) spuriousFlag(b *factBook, w *knownWallets) {
	if e.Faults.Arg(faults.FalseCert) != cert.RelayerFlag.Name() || len(w.visit) == 0 {
		return
	}
	if f, err := cert.NewRelayerFlag(cert.TargetMint, 1, w.visit[0], 8, true, 1); err == nil {
		if known, err := e.known(b, f); err == nil && !known {
			b.observe(f, "")
		}
	}
}

// updateStatuses calls updateStatus, once a day, for each record whose status does not follow from its reasons (spec
// 5.8): Registry refreshes it at a flag, but may leave it waiting.
func (e *Env) updateStatuses(ctx context.Context, w *knownWallets) error {
	b, err := e.book("facts/update")
	if err != nil {
		return err
	}
	for _, node := range w.visit {
		r, held := w.records[node]
		wrong := r.Status == contracts.RelayerActive && r.InactiveReasons != 0 ||
			r.Status == contracts.RelayerInactive && r.InactiveReasons == 0
		subject := "updateStatus/" + strconv.FormatUint(r.ID, 10)
		if !held || !wrong || e.tried(b, subject) {
			continue
		}
		// stored before the call, so that a crash does not pay twice
		e.try(b, subject)
		if err := e.saveBook(b); err != nil {
			return err
		}
		if _, err := e.Ten.Registry.UpdateStatus(ctx, r.ID); err != nil {
			e.log().Warn("updateStatus not made", "relayerId", r.ID, "error", err)
			switch {
			case notSent(err):
				delete(b.Tried, subject) // nothing left: again at the next cycle
			case transient(err):
				e.failed(b, subject, err) // the record says then whether it is still wanted
			}
			if err := e.saveBook(b); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- slashes ----------------------------------------------------------------------------------

// SlashedStep signs the Slashed of every slash Bonds holds (H5), from the cursor to the count of Bonds' channel.
func SlashedStep(ctx context.Context, e *Env) error {
	if e.Ten.Bonds == nil || e.View.NowMs == 0 {
		return nil
	}
	ends, err := e.Ten.Bonds.Channels(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	var count uint64
	for _, x := range ends {
		if x.Channel == "slashes" && x.Role == "source" {
			count = x.Counter
		}
	}
	b, err := e.book("facts/slashed")
	if err != nil {
		return err
	}
	cursor, err := e.Store.Cursor(store.CurNextSlashToCertify)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	// an id below a deep count that Bonds does not hold was evicted, settled
	deep, err := e.deepMark(ctx, store.CurNextSlashToCertify, count)
	if err != nil {
		return err
	}
	var passed []bool // by id from the cursor
	for id := cursor; id < count && id < cursor+slashesPerRun; id++ {
		rec, ok, err := e.Ten.Bonds.Slash(ctx, id)
		if err != nil {
			e.unreadable(err, "slashId", id)
			passed = append(passed, false)
			continue
		}
		if !ok {
			passed = append(passed, id < deep)
			continue
		}
		f, err := cert.NewSlashed(cert.SlashValues{SlashID: rec.SlashID, NodeWallet: rec.NodeWallet, Signer: rec.Signer,
			SlashedAt: rec.SlashedAt, Prover: rec.Prover, ReserveCS: rec.ReserveCS})
		if err != nil {
			e.unreadable(err, "slashId", id)
			passed = append(passed, false)
			continue
		}
		known, err := e.known(b, f)
		if err != nil {
			return err
		}
		if !known {
			b.observe(f, "")
		}
		_, signed, err := e.signed(cert.Slashed, f.Key())
		if err != nil {
			return err
		}
		passed = append(passed, signed)
	}
	if err := e.signDue(ctx, b); err != nil {
		return err
	}
	at := cursor
	for i, ok := range passed {
		id := cursor + uint64(i)
		if !ok {
			if _, signed, err := e.signed(cert.Slashed, strconv.FormatUint(id, 10)); err != nil || !signed {
				break
			}
		}
		at = id + 1
	}
	if at > cursor {
		if err := e.Store.SetCursor(store.CurNextSlashToCertify, at); err != nil {
			return fmt.Errorf("loops: %w", err)
		}
	}
	return nil
}

// ---- admission --------------------------------------------------------------------------------

// AdmissionStep signs yesterday's ConditionsDay and the vote outcomes of the open applications, and calls activate
// once both are applied (spec 5.8).
func AdmissionStep(ctx context.Context, e *Env) error {
	if e.Ten.Registry == nil || e.View.NowMs < dayMillis {
		return nil
	}
	relayers, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	b, err := e.book("facts/admission")
	if err != nil {
		return err
	}
	start, day := e.Clock.Now(), uint64(e.View.NowMs/dayMillis)-1
	if err := e.conditionsDay(ctx, b, day, start); err != nil {
		e.unreadable(err, "conditionsDay", day)
	}
	for _, r := range relayers {
		if r.Status != contracts.RelayerApplied || e.Ten.Tally == nil {
			continue
		}
		if err := e.outcome(ctx, b, r); err != nil {
			e.unreadable(err, "relayerId", r.ID)
		}
	}
	if err := e.signDue(ctx, b); err != nil {
		return err
	}
	for _, r := range relayers {
		if r.Status != contracts.RelayerApplied || e.Ten.Tally == nil || e.Ten.Attest == nil {
			continue
		}
		if err := e.activate(ctx, b, r, day); err != nil {
			e.unreadable(err, "relayerId", r.ID)
		}
	}
	return nil
}

// dayIDs is the ConditionsDay Attest shows of day, ok false for none.
func (e *Env) dayIDs(ctx context.Context, day uint64) (f cert.Fact, ids []uint64, ok bool, err error) {
	s, ok, err := e.Ten.Attest.ConditionsDay(ctx, day)
	if err != nil || !ok {
		return f, nil, false, err
	}
	p := strings.Split(s, "|")
	if len(p) != 3 {
		return f, nil, false, fmt.Errorf("loops: conditions day %q", p[0])
	}
	for _, x := range strings.Split(p[2], ",") {
		id, err := strconv.ParseUint(x, 10, 64)
		if err != nil {
			return f, nil, false, fmt.Errorf("loops: conditions day id: %w", err)
		}
		ids = append(ids, id)
	}
	if f, err = cert.NewConditionsDay(day, ids); err != nil {
		return f, nil, false, err
	}
	if f.Payload != p[2] {
		return f, nil, false, fmt.Errorf("loops: conditions day %d: payload not canonical", day)
	}
	return f, ids, true, nil
}

// conditionsDay reads the conditions of each listed relayer, a paid read, and keeps the fact when all four of each
// are true. What a run has no time to read, or could not, a later one reads: nothing is read twice, and a read is
// started only with room for it in the run that began at start.
func (e *Env) conditionsDay(ctx context.Context, b *factBook, day uint64, start time.Time) error {
	subject := "conditionsDay/" + strconv.FormatUint(day, 10)
	if b.Reads != nil && b.Reads.Day != day {
		b.Reads = nil
	}
	if e.Ten.Attest == nil || e.tried(b, subject) {
		return nil
	}
	if cd, err := e.Ten.Registry.CertDone(ctx, cert.ConditionsDay, strconv.FormatUint(day, 10)); err != nil ||
		cd.State != "none" {
		return err
	}
	f, ids, ok, err := e.dayIDs(ctx, day)
	if err != nil || !ok {
		return err
	}
	if known, err := e.known(b, f); err != nil || known {
		return err
	}
	r := b.Reads
	if r == nil || !slices.Equal(r.IDs, ids) || len(r.States) > 0 && r.From <= e.Health.LastUncertain {
		r = &dayReads{Day: day, IDs: ids}
		b.Reads = r
	}
	longest, asked := readRoom, false
	for len(r.States) < len(ids) {
		before := e.Clock.Now()
		if asked && before.Sub(start)+longest > stepBudget {
			return nil // the next run goes on
		}
		c, err := e.Ten.Attest.Conditions(ctx, ids[len(r.States)])
		asked, longest = true, max(longest, e.Clock.Now().Sub(before))
		if errors.Is(err, contracts.ErrTimedBudget) {
			e.missing("getConditions: the daily budget", "conditionsDay", day)
			return nil // read again when the budget allows
		}
		if err != nil {
			e.failed(b, subject, err)
			e.missing("getConditions: "+err.Error(), "conditionsDay", day)
			return e.saveBook(b)
		}
		if len(r.States) == 0 {
			// dated as a pending fact is, by the head after the reading
			info, err := e.Chain.Sync(ctx)
			if err != nil {
				return fmt.Errorf("loops: %w", err)
			}
			r.From = info.LastBlock
		}
		r.States = append(r.States, c)
		if err := e.saveBook(b); err != nil { // paid for: not to be read again
			return err
		}
	}
	e.try(b, subject)
	b.Reads = nil
	if !slices.Equal(ConditionsDayIDs(r.States, day), ids) {
		e.alarm(AlarmConditionsDiffer, "day", day)
		return nil
	}
	b.observe(f, subject)
	if p, ok := b.Pending[pendingKey(f.Type, f.Key())]; ok {
		p.From = r.From
		b.Pending[pendingKey(f.Type, f.Key())] = p
	}
	return nil
}

// outcome keeps the VoteOutcome of r's application when getApplication, a paid read, is consistent with it.
func (e *Env) outcome(ctx context.Context, b *factBook, r contracts.Relayer) error {
	f, ok, err := e.Ten.Tally.VoteOutcome(ctx, r.ID)
	if err != nil || !ok || f.Fields[1] != strconv.FormatInt(r.VoteStartMs, 10) {
		return err
	}
	subject := "application/" + f.Key()
	if e.tried(b, subject) {
		return nil
	}
	if known, err := e.known(b, f); err != nil || known {
		return err
	}
	if cd, err := e.Ten.Registry.CertDone(ctx, cert.VoteOutcome, f.Key()); err != nil || cd.State != "none" {
		return err
	}
	app, found, err := e.Ten.Tally.Application(ctx, r.ID)
	if errors.Is(err, contracts.ErrTimedBudget) {
		e.missing("getApplication: the daily budget", "relayerId", r.ID)
		return nil
	}
	if err != nil {
		e.failed(b, subject, err)
		e.missing("getApplication", "relayerId", r.ID, "error", err)
		return nil
	}
	e.try(b, subject)
	if !found {
		e.missing("getApplication", "relayerId", r.ID, "error", err)
		return nil
	}
	passed := f.Fields[2] == "1"
	at, err := strconv.ParseUint(f.Fields[3], 10, 64)
	if err != nil {
		return fmt.Errorf("loops: vote outcome passed at: %w", err)
	}
	if !OutcomeConsistent(app, r.ID, r.VoteStartMs, passed, at, e.View.NowMs) {
		e.alarm(AlarmOutcomeUnderived, "relayerId", r.ID, "passed", passed, "decided", app.Decided)
		return nil
	}
	b.observe(f, subject)
	return nil
}

// activate calls activate, at most once a day, for an application whose passed outcome and a ConditionsDay of today or
// yesterday that lists it are both applied.
func (e *Env) activate(ctx context.Context, b *factBook, r contracts.Relayer, yesterday uint64) error {
	subject := "activate/" + strconv.FormatUint(r.ID, 10)
	if e.tried(b, subject) {
		return nil
	}
	f, ok, err := e.Ten.Tally.VoteOutcome(ctx, r.ID)
	if err != nil || !ok || f.Fields[1] != strconv.FormatInt(r.VoteStartMs, 10) || f.Fields[2] != "1" {
		return err
	}
	if cd, err := e.Ten.Registry.CertDone(ctx, cert.VoteOutcome, f.Key()); err != nil || cd.State == "none" {
		return err
	}
	for _, day := range []uint64{yesterday + 1, yesterday} {
		cd, err := e.Ten.Registry.CertDone(ctx, cert.ConditionsDay, strconv.FormatUint(day, 10))
		if err != nil {
			return err
		}
		if cd.State == "none" {
			continue
		}
		_, ids, ok, err := e.dayIDs(ctx, day)
		if err != nil {
			return err
		}
		if !ok || !slices.Contains(ids, r.ID) {
			continue
		}
		e.try(b, subject)
		if err := e.saveBook(b); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, stepBudget)
		defer cancel()
		if _, err := e.Ten.Registry.Activate(ctx, r.ID); err != nil {
			e.log().Warn("activate not made", "relayerId", r.ID, "error", err)
			if transient(err) {
				e.failed(b, subject, err) // Registry says then whether it is still wanted
				return e.saveBook(b)
			}
		}
		return nil
	}
	return nil
}
