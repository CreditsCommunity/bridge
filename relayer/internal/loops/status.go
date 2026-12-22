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

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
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
	// episodeKeptMs is how long a pause episode is remembered; unfoundedMs is how long its flag stands.
	episodeKeptMs = 90 * dayMillis
	unfoundedMs   = 30 * dayMillis
)

// pendingFact is a fact read at the head, with the node's head after that reading.
type pendingFact struct {
	Type            cert.Type
	Fields, Payload string
	Head            int64
	// Paid is the subject of the paid read behind it, freed when the reading is dropped.
	Paid string `json:",omitempty"`
}

// episode is a pause of Token as seen.
type episode struct {
	State      contracts.PauseState
	LastSeenMs int64
}

// factBook is what a step keeps between cycles.
type factBook struct {
	Pending map[string]pendingFact `json:",omitempty"`
	// Tried is the day a paid read or call was last made for a subject.
	Tried    map[string]uint64   `json:",omitempty"`
	Episodes map[uint64]*episode `json:",omitempty"`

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
	if b.Episodes == nil {
		b.Episodes = map[uint64]*episode{}
	}
	return b, nil
}

func (e *Env) saveBook(b *factBook) error {
	today := uint64(e.View.NowMs / dayMillis)
	maps.DeleteFunc(b.Tried, func(_ string, day uint64) bool { return day+1 < today })
	raw, err := json.Marshal(b)
	if err == nil {
		err = e.Store.PutReport(b.name, raw)
	}
	if err != nil {
		return fmt.Errorf("loops: %s: %w", b.name, err)
	}
	return nil
}

// tried reports that the paid read or call of subject was made today; try marks it.
func (e *Env) tried(b *factBook, subject string) bool {
	day, ok := b.Tried[subject]
	return ok && day == uint64(e.View.NowMs/dayMillis)
}

func (e *Env) try(b *factBook, subject string) { b.Tried[subject] = uint64(e.View.NowMs / dayMillis) }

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
		if p.Head <= e.Health.LastUncertain {
			delete(b.Pending, k)
			delete(b.Tried, p.Paid)
			continue
		}
		if !e.Health.SafeToSign(p.Head) || !e.CanSign(p.Type, false) {
			continue
		}
		f, err := cert.Parse(p.Type, p.Fields, p.Payload)
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: %s: %w", k, err))
			delete(b.Pending, k)
			continue
		}
		switch err := e.Pipe.Sign(ctx, pipeline.Item{Fact: f, Seq: p.Head}); {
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

	records map[[32]byte]contracts.Relayer
	visit   [][32]byte // the wallets of this step
}

// wallets reads Registry's records; name is the step's own turn among the former wallets.
func (e *Env) wallets(ctx context.Context, name string) (*knownWallets, error) {
	relayers, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	w := &knownWallets{}
	report := walletsReport + "/" + name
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
	if len(former) > 0 {
		w.Turn %= len(former)
		n := min(formerPerStep, len(former))
		for i := range n {
			w.visit = append(w.visit, former[(w.Turn+i)%len(former)])
		}
		w.Turn += n
	}
	if raw, err = json.Marshal(w); err == nil {
		err = e.Store.PutReport(report, raw)
	}
	if err != nil {
		return nil, fmt.Errorf("loops: %s: %w", report, err)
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
	for _, node := range w.visit {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := e.status(ctx, b, w, node); err != nil {
			e.unreadable(err, "nodeWallet", base58.Encode(node[:]))
		}
	}
	return e.signDue(ctx, b)
}

// agrees reports that s is what the record r shows; a wallet without a record holds only the status of a record that
// Registry compacts.
func agrees(s cert.StatusValues, r contracts.Relayer, held bool) bool {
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
	if !agrees(s, r, held) {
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
		if !agrees(again, r, held) {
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

// flagRun is what one FlagStep reads once.
type flagRun struct {
	mints     []contracts.MintRecord
	mintsRead bool
}

// FlagStep signs each flag change its own reading gives (plan Decision 14), and calls updateStatus for a record whose
// status does not follow from its reasons.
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
	run := &flagRun{}
	for _, node := range w.visit {
		for _, g := range e.flagGetters() {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := e.flag(ctx, b, run, w, node, g); err != nil {
				e.unreadable(err, "source", g.source.String(), "nodeWallet", base58.Encode(node[:]))
			}
		}
	}
	e.spuriousFlag(b, w)
	err = e.signDue(ctx, b)
	return errors.Join(err, e.updateStatuses(ctx, w))
}

// watchPause remembers Token's pause episodes: getPause shows nothing of an ended one.
func (e *Env) watchPause(b *factBook) {
	if p := e.View.TokenPause; p.Kind != 0 {
		b.Episodes[p.Nonce] = &episode{State: p, LastSeenMs: e.View.NowMs}
	}
	maps.DeleteFunc(b.Episodes, func(_ uint64, x *episode) bool { return x.LastSeenMs < e.View.NowMs-episodeKeptMs })
}

func (e *Env) flag(ctx context.Context, b *factBook, run *flagRun, w *knownWallets, node [32]byte,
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
	if known, err := e.known(b, f); err != nil || known {
		return err
	}
	if cd, err := e.Ten.Registry.CertDone(ctx, cert.RelayerFlag, f.Key()); err != nil || cd.State != "none" {
		return err
	}
	on, ok, paid, err := e.deriveFlag(ctx, b, run, w, node, g.source, v)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if on != v.On {
		e.alarm(AlarmFlagUnderived, "source", g.source.String(), "nodeWallet", base58.Encode(node[:]), "seq", v.Seq,
			"on", v.On)
		return nil
	}
	b.observe(f, paid)
	return nil
}

// deriveFlag is what the source's inputs give for the flag v; ok is false when they are not at hand (now, or at all).
func (e *Env) deriveFlag(ctx context.Context, b *factBook, run *flagRun, w *knownWallets, node [32]byte,
	source cert.Target, v contracts.Flag) (on, ok bool, paid string, err error) {
	switch source {
	case cert.TargetToken:
		for _, x := range b.Episodes {
			on = on || UnfoundedFlag(x.State, node) && x.State.SinceMs <= v.AtMs && x.LastSeenMs > v.AtMs-unfoundedMs
		}
		return on, true, "", nil
	case cert.TargetMint:
		records, err := e.mintRecords(ctx, run)
		if err != nil {
			return false, false, "", err
		}
		return OrphanFlag(records, e.View.Copies[cert.TargetMint].Members, node, v.AtMs), true, "", nil
	case cert.TargetAttest:
		r, held := w.records[node]
		subject := "conditions/" + strconv.FormatUint(r.ID, 10) + "/" + strconv.FormatUint(v.Seq, 10)
		if !held || e.tried(b, subject) {
			return false, false, "", nil
		}
		c, err := e.Ten.Attest.Conditions(ctx, r.ID)
		if errors.Is(err, contracts.ErrTimedBudget) {
			return false, false, "", nil
		}
		e.try(b, subject)
		if err != nil {
			return false, false, "", err
		}
		if c.NodeWallet != node {
			return false, false, "", nil
		}
		return ConditionsFlag(c), true, subject, nil
	case cert.TargetRewards:
		on, ok, err = e.participationFlag(ctx, node, v.AtMs)
		return on, ok, "", err
	}
	// Tally's digests name mirror slots, and no getter of Tally says whose a slot is
	e.alarm(AlarmFlagUnderived, "source", source.String(), "nodeWallet", base58.Encode(node[:]), "seq", v.Seq)
	return false, false, "", nil
}

// mintRecords are the records around Mint's watermark, live or, once evicted, archived, of the current signer set:
// the masks of an earlier one cannot be read.
func (e *Env) mintRecords(ctx context.Context, run *flagRun) ([]contracts.MintRecord, error) {
	if run.mintsRead {
		return run.mints, nil
	}
	below, err := e.Ten.Mint.MintedBelow(ctx)
	if err != nil {
		return nil, err
	}
	since := e.View.Copies[cert.TargetMint].AppliedAtMs
	for id := below - min(below, mintIds); id < below+mintIds; id++ {
		r, err := e.Ten.Mint.MintRecord(ctx, id)
		if err != nil {
			e.unreadable(err, "mint", id)
			continue
		}
		if r.Status != 1 {
			raw, _, _, ok, err := e.Store.Record("mints", id)
			if err != nil {
				return nil, fmt.Errorf("loops: %w", err)
			}
			if !ok {
				continue
			}
			if err := json.Unmarshal(raw, &r); err != nil {
				e.unreadable(err, "mint", id)
				continue
			}
		}
		if r.TimeMs > since {
			run.mints = append(run.mints, r)
		}
	}
	run.mintsRead = true
	return run.mints, nil
}

// participationFlag is the flag from the Participation facts of the two epochs closed before atMs, when Rewards set
// it. ok is false without the genesis time, or without a fact of the later one.
func (e *Env) participationFlag(ctx context.Context, node [32]byte, atMs int64) (on, ok bool, err error) {
	g := e.View.Genesis
	if g == nil || g.T0 > math.MaxInt64 || atMs < int64(g.T0) {
		return false, false, nil
	}
	current := period.Epoch(atMs, int64(g.T0))
	var last2 [2][]cert.PartEntry
	for i := range last2 {
		if current < uint64(i)+1 {
			break
		}
		if last2[i], err = e.participationOf(ctx, current-uint64(i)-1); err != nil {
			return false, false, err
		}
	}
	return ParticipationFlag(last2, node), len(last2[0]) > 0, nil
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
	day := uint64(e.View.NowMs/dayMillis) - 1
	if err := e.conditionsDay(ctx, b, day); err != nil {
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
// are true.
func (e *Env) conditionsDay(ctx context.Context, b *factBook, day uint64) error {
	subject := "conditionsDay/" + strconv.FormatUint(day, 10)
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
	var states []contracts.ConditionsState
	for _, id := range ids {
		c, err := e.Ten.Attest.Conditions(ctx, id)
		if errors.Is(err, contracts.ErrTimedBudget) {
			return nil // read again when the budget allows
		}
		if err != nil {
			e.try(b, subject)
			return err
		}
		states = append(states, c)
	}
	e.try(b, subject)
	if !slices.Equal(ConditionsDayIDs(states, day), ids) {
		e.alarm(AlarmConditionsDiffer, "day", day)
		return nil
	}
	b.observe(f, subject)
	return nil
}

// outcome keeps the VoteOutcome of r's application when getApplication, a paid read, gives the same one.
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
		return nil
	}
	e.try(b, subject)
	if err != nil || !found {
		return err
	}
	passed, at := f.Fields[2] == "1", f.Fields[3]
	got, gotAt := VotePassed(app, int(min(app.N, math.MaxInt32)), int(min(app.E, math.MaxInt32)))
	over := e.View.NowMs >= app.VoteEndMs
	if uint64(app.VoteStartMs) != uint64(r.VoteStartMs) || got != passed || strconv.FormatUint(gotAt, 10) != at ||
		!passed && !over {
		e.alarm(AlarmOutcomeUnderived, "relayerId", r.ID, "passed", passed)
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
		}
		return nil
	}
	return nil
}
