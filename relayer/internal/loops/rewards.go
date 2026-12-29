package loops

// The rewards (spec 5.9.4, plan Task 29): the participation of the last ended epoch, the payees of each member, the
// close of the accounting, the Payout parts and the hourly buyback slice.
//
// A derived fact is signed only from the source's record read at depth, and only when the relayer's own derivation
// agrees with it. One that contradicts is never signed and raises an alarm; one whose inputs are not at hand is left
// unsigned, with a warning that names the missing one, and tried again.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/attest"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/period"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The alarms of the rewards: a source that shows what the relayer's own derivation contradicts.
const (
	AlarmParticipationDiffers = "participation-differs"
	AlarmPayoutDiffers        = "payout-differs"
	// AlarmPayeesDiffer: the payees Rewards took for a member are not the list this relayer signed, or it signed none.
	AlarmPayeesDiffer = "payees-differ"
)

// ErrNotAtHand is a derivation that lacks an input: not signed, and not a contradiction.
var ErrNotAtHand = errors.New("loops: an input of the derivation is not at hand")

func missing(what string) error { return fmt.Errorf("%w: %s", ErrNotAtHand, what) }

const (
	rwWaitMs   = 2 * 86_400_000 // closeAccounting takes what arrived after it
	rwPayeesMs = 24 * 3_600_000 // the payees of an epoch are signed in its first day
	// rwPayeesMarginMs is added to that window: a delegation that ends within it is not of the epoch's list.
	rwPayeesMarginMs = 3_600_000
	rwSources        = 7 // getAccounting: all three arrived
	rwPPB            = 1_000_000_000
	rwMinPayee       = 1_000_000
	rwPartWallets    = 64
	rwActive         = 1
	// rwClosesPerStep bounds the closeAccounting calls of one step.
	rwClosesPerStep = 5
	rwCloseDelayMs  = 60_000
	rwSliceDelayMs  = 120_000
	rwSliceSends    = 3
	rwRetryMs       = 600_000
	rwNudgeMs       = 3_600_000
	rwNudgeAfterMs  = 120_000
	rwSourceEpochs  = 169 // most hours of an epoch
	// Attest: 2 expected at the first call of each UTC day, in the epoch of the call, and at most 2 done a day. An
	// epoch of 7 days from a t0 inside a day touches 8 UTC days, so both can reach 16. done may pass expected by the
	// day whose first call was before the epoch and by the day a member joins on.
	rwAttestDays    = 8
	rwAttestMax     = 2 * rwAttestDays
	rwAttestExcess  = 4
	rwDigestsReport = "rewards/digests"
	rwSliceReport   = "rewards/slice"
	rwCloseReport   = "rewards/close"
	rwPayeesReport  = "rewards/payees"
	rwNudgeReport   = "rewards/nudge"
	rwMintChecked   = "rewards/mint-checked"
	rwPrunedReport  = "rewards/pruned"
	// rwPruneBack bounds the epochs one pruning goes back over.
	rwPruneBack      = 16
	rwDigestsKeptHrs = 3 * 168
)

// ParticipationArchive is what the relayer archived; its store is one.
type ParticipationArchive interface {
	Report(key string) ([]byte, bool, error)
}

// ParticipationPayload is the Participation payload of src for epoch, rebuilt from what the relayer archived (plan
// Decision 14). Only Mint's (source 9) can be rebuilt: from Mint's own calls, as ParticipationStep archives them.
// Tally names mirror slots that no getter resolves, and Attest's reports and penalties are shown by no getter: their
// payloads are only checked (checkDigests, checkAttest).
func ParticipationPayload(src cert.Target, epoch uint64, archive ParticipationArchive) (string, error) {
	switch src {
	case cert.TargetMint:
	case cert.TargetAttest:
		return "", missing("the Attest reports and penalties of the epoch, which no getter gives")
	default:
		return "", missing("the wallet of each slot, which no getter of " + src.String() + " gives")
	}
	st, err := loadStored(archive.Report, rwInputsMint)
	if err != nil {
		return "", err
	}
	if st.Now.Unreadable[epoch] {
		return "", missing("a successful call of Mint in the epoch, which cannot be read")
	}
	payload, built := st.Now.Built[epoch]
	if !built {
		return "", missing("the history of Mint for the epoch")
	}
	return payload, nil
}

// rwEntries reads nodeWallet:done:expected,..., each wallet once.
func rwEntries(payload string) ([]cert.PartEntry, error) {
	rows := strings.Split(payload, ",")
	if len(rows) > rwPartWallets {
		return nil, fmt.Errorf("loops: participation of %d wallets", len(rows))
	}
	out := make([]cert.PartEntry, 0, len(rows))
	for _, row := range rows {
		p := strings.Split(row, ":")
		if len(p) != 3 {
			return nil, errors.New("loops: participation entry")
		}
		node, err := base58.Decode(p[0])
		done, err1 := strconv.ParseUint(p[1], 10, 64)
		expected, err2 := strconv.ParseUint(p[2], 10, 64)
		if errors.Join(err, err1, err2) != nil || len(node) != 32 ||
			slices.ContainsFunc(out, func(x cert.PartEntry) bool { return x.NodeWallet == [32]byte(node) }) {
			return nil, errors.New("loops: participation entry")
		}
		out = append(out, cert.PartEntry{NodeWallet: [32]byte(node), Done: done, Expected: expected})
	}
	return out, nil
}

// deepSame reports that value was also read under name at a block that is deep now.
func (e *Env) deepSame(name, value string) (bool, error) {
	type seen struct {
		Hash [32]byte
		Seq  int64
	}
	var s seen
	if err := e.loadState("rewards/seen/"+name, &s); err != nil {
		return false, err
	}
	hash := sha256.Sum256([]byte(value))
	deep, ok := e.deepSeq()
	if s.Seq > 0 && s.Hash == hash && s.Seq > e.Health.Uncertain() {
		return ok && s.Seq <= deep, nil
	}
	return false, e.saveState("rewards/seen/"+name, seen{hash, e.Health.Head})
}

// warnMissing says once an hour which input holds a signature back.
func (e *Env) warnMissing(key string, lacks error) error {
	var hour uint64
	if err := e.loadState("rewards/warned/"+key, &hour); err != nil {
		return err
	}
	now := period.Hour(e.View.NowMs)
	if hour == now {
		return nil
	}
	e.log().Warn("not signed: input not at hand", "certificate", key, "missing", lacks)
	return e.saveState("rewards/warned/"+key, now)
}

// signReward signs f, to be relayed from notBefore on, unless the watchdog forbids it.
func (e *Env) signReward(ctx context.Context, f cert.Fact, notBefore int64) error {
	if !e.CanSign(f.Type, false) {
		return nil
	}
	if err := e.Pipe.Sign(ctx, pipeline.Item{Fact: f, NotBefore: notBefore}); err != nil {
		return fmt.Errorf("loops: %s %s: %w", f.Type.Name(), f.Key(), err)
	}
	return nil
}

// rewardsClock is the block time, the genesis time and the current epoch; ok is false while a step cannot run.
func (e *Env) rewardsClock() (now, t0 int64, cur uint64, ok bool) {
	t0, known := e.t0()
	now = e.View.NowMs
	if !known || now <= 0 || now < t0 || !e.Health.Synced {
		return 0, 0, 0, false
	}
	return now, t0, period.Epoch(now, t0), true
}

// ---- participation -----------------------------------------------------------------------------------------

// ParticipationStep signs the Participation of the last ended epoch of Mint, Attest and Tally, and keeps the archive
// its checks of Tally need: the digests, which Tally keeps for two periods only. Mint's is signed from the history
// MintHistoryStep keeps.
func ParticipationStep(ctx context.Context, e *Env) error {
	now, t0, cur, ok := e.rewardsClock()
	if !ok || e.Ten.Rewards == nil {
		return nil
	}
	errs := []error{e.pruneNotes(cur)}
	if e.Ten.Tally != nil {
		errs = append(errs, e.keepDigests(ctx, t0))
	}
	if !e.memberOf(cert.TargetRewards) {
		return errors.Join(errs...)
	}
	if cur == 0 {
		return errors.Join(errs...)
	}
	ep := cur - 1
	for _, src := range []cert.Target{cert.TargetAttest, cert.TargetTally, cert.TargetMint} {
		if err := e.participationCert(ctx, src, ep, now, t0); err != nil {
			errs = append(errs, fmt.Errorf("loops: participation of %s, epoch %d: %w", src, ep, err))
		}
	}
	return errors.Join(errs...)
}

// pruneNotes drops the notes of the certificates of epochs no step signs any more.
func (e *Env) pruneNotes(cur uint64) error {
	var next uint64
	if err := e.loadState(rwPrunedReport, &next); err != nil {
		return err
	}
	if cur < rwKeptEpochs || next > cur-rwKeptEpochs {
		return nil
	}
	// after a long stop only the last epochs can have left notes worth their deletes
	for ep := max(next, cur-min(cur, rwPruneBack)); ep <= cur-rwKeptEpochs; ep++ {
		n := strconv.FormatUint(ep, 10)
		keys := []string{"rewards/warned/Payout " + n}
		for _, src := range []cert.Target{cert.TargetAttest, cert.TargetTally, cert.TargetMint} {
			k := n + ":" + strconv.Itoa(int(src))
			keys = append(keys, "rewards/seen/participation/"+k, "rewards/warned/Participation "+k)
		}
		for part := range rwPartWallets {
			k := n + ":" + strconv.Itoa(part)
			keys = append(keys, "rewards/seen/payout/"+k, "rewards/warned/Payout "+k)
		}
		for _, key := range keys {
			if _, ok, err := e.Store.Report(key); err != nil {
				return fmt.Errorf("loops: %w", err)
			} else if ok {
				if err := e.Store.DeleteReport(key); err != nil {
					return fmt.Errorf("loops: %w", err)
				}
			}
		}
	}
	return e.saveState(rwPrunedReport, cur-rwKeptEpochs+1)
}

// mintHistoryEveryMs paces the reading of Mint's history while nothing waits for it.
const mintHistoryEveryMs = 10 * 60_000

// MintHistoryStep reads on in the history of Mint's calls, within a step's budget. Anybody lengthens that history with
// failed calls, so it reads every cycle while it is behind: while the history is not read through, and while the Mint
// participation of the last ended epoch is not signed and Rewards still takes it (until it closes the accounting, at
// the latest up to the end of the next epoch).
func MintHistoryStep(ctx context.Context, e *Env) error {
	now, t0, cur, ok := e.rewardsClock()
	if !ok || e.Ten.Rewards == nil || e.Ten.Mint == nil || !e.memberOf(cert.TargetRewards) {
		return nil
	}
	behind, err := e.mintHistoryBehind(ctx, cur)
	if err != nil {
		return err
	}
	if !behind && now >= e.mintReadMs && now-e.mintReadMs < mintHistoryEveryMs {
		return nil
	}
	e.mintReadMs = now
	return e.keepMint(ctx, t0)
}

func (e *Env) mintHistoryBehind(ctx context.Context, cur uint64) (bool, error) {
	st, err := loadStored(e.Store.Report, rwInputsMint)
	if err != nil {
		return false, err
	}
	// a replaced block puts what was read in doubt
	if !st.Now.Complete || st.Now.Uncertain != e.Health.Uncertain() {
		return true, nil
	}
	if cur == 0 {
		return false, nil
	}
	key := strconv.FormatUint(cur-1, 10) + ":" + strconv.Itoa(int(cert.TargetMint))
	if _, signed, err := e.signed(cert.Participation, key); err != nil || signed {
		return false, err
	}
	acc, err := e.Ten.Rewards.Accounting(ctx, cur-1)
	if err != nil {
		return false, fmt.Errorf("loops: accounting of %d: %w", cur-1, err)
	}
	return !acc.Closed, nil
}

// keepMint reads on in Mint's history, and drops the payloads built from a history that does not match Mint.
func (e *Env) keepMint(ctx context.Context, t0 int64) error {
	h, err := e.readInputs(ctx, rwInputsMint, cert.TargetMint, t0)
	if err != nil {
		return err
	}
	match := false
	if h.Complete {
		match, err = e.channelsMatch(ctx, cert.TargetMint, h, rwCountMints)
		if err == nil && match {
			match, err = e.setsCurrent(ctx, cert.TargetMint, h)
		}
		if err != nil {
			return err
		}
	}
	return e.saveState(rwMintChecked, match)
}

func (e *Env) participationCert(ctx context.Context, src cert.Target, ep uint64, now, t0 int64) error {
	var read func(context.Context, uint64) (string, error)
	switch {
	case src == cert.TargetMint && e.Ten.Mint != nil:
		read = e.Ten.Mint.Participation
	case src == cert.TargetAttest && e.Ten.Attest != nil:
		read = e.Ten.Attest.Participation
	case src == cert.TargetTally && e.Ten.Tally != nil:
		read = e.Ten.Tally.Participation
	default:
		return nil
	}
	key := strconv.FormatUint(ep, 10) + ":" + strconv.Itoa(int(src))
	if _, signed, err := e.signed(cert.Participation, key); err != nil || signed {
		return err
	}
	text, err := read(ctx, ep)
	if err != nil {
		return err
	}
	if text == "" {
		if src == cert.TargetMint {
			return e.nudgeMint(ctx, ep, now, t0)
		}
		return nil
	}
	p := strings.SplitN(text, "|", 4)
	if len(p) != 4 || p[0] != strconv.FormatUint(ep, 10) || p[1] != strconv.Itoa(int(src)) ||
		p[2] != fmt.Sprintf("0x%x", crypto.Keccak256([]byte(p[3]))) {
		e.alarm(AlarmParticipationDiffers, "critical", true, "key", key, "error", "not the record's format or hash")
		return nil
	}
	if deep, err := e.deepSame("participation/"+key, text); err != nil || !deep {
		return err
	}
	entries, err := rwEntries(p[3])
	if err == nil {
		switch src {
		case cert.TargetAttest:
			err = e.checkAttest(ctx, ep, entries, t0)
		case cert.TargetTally:
			err = e.checkDigests(ctx, ep, entries, t0)
		default:
			var matched bool
			if err = e.loadState(rwMintChecked, &matched); err != nil {
				return err
			}
			var own string
			if !matched {
				err = missing("the whole history of Mint, as its counters show it")
			} else if own, err = ParticipationPayload(src, ep, e.Store); err == nil && own != p[3] {
				err = errors.New("the source's payload is not the rebuilt one")
			}
		}
	}
	var f cert.Fact
	if err == nil {
		f, err = cert.NewParticipation(ep, src, entries)
		if err == nil && f.Payload != p[3] {
			err = errors.New("the payload is not canonical")
		}
	}
	switch {
	case errors.Is(err, ErrNotAtHand):
		return e.warnMissing("Participation "+key, err)
	case errors.Is(err, errRead):
		return err
	case err != nil:
		e.alarm(AlarmParticipationDiffers, "critical", true, "key", key, "error", err)
		return nil
	}
	return e.signReward(ctx, f, period.EpochEndMs(ep, t0))
}

// errRead marks a failed read inside a check, which says nothing about the source.
var errRead = errors.New("loops: not read")

// nudgeMint makes a harmless call on Mint when an epoch it counted has not closed for lack of calls: a report of this
// relayer's own signature on a mint of the epoch, after the time in which it would count. At most once an hour, and
// never while Token is paused.
func (e *Env) nudgeMint(ctx context.Context, ep uint64, now, t0 int64) error {
	end := period.EpochEndMs(ep, t0)
	if now < end+rwWitnessMs+rwNudgeAfterMs || e.View.TokenPause.Kind != 0 {
		return nil
	}
	var last int64
	if err := e.loadState(rwNudgeReport, &last); err != nil {
		return err
	}
	if last != 0 && now-last < rwNudgeMs {
		return nil
	}
	st, err := loadStored(e.Store.Report, rwInputsMint)
	if err != nil {
		return err
	}
	x := st.Now.Mint[ep]
	if x == nil {
		return nil
	}
	for k := len(x.Last) - 1; k >= 0; k-- {
		id := x.Last[k].ID
		mine, signed, err := e.signed(cert.Mint, strconv.FormatUint(id, 10))
		if err != nil {
			return err
		}
		if !signed || mine.Hash != x.Last[k].Hash {
			continue
		}
		f, err := cert.Parse(cert.Mint, mine.Fields, mine.Payload)
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		sig, err := e.ownSig(mine, f)
		if err != nil {
			return err
		}
		if err := e.saveState(rwNudgeReport, now); err != nil {
			return err
		}
		if _, err := e.Ten.Mint.ReportMintSigs(ctx, f, [][65]byte{sig}); err != nil {
			// the record may be gone; another call, ours or another's, closes the epoch
			e.log().Warn("participation: Mint not woken", "epoch", ep, "error", err)
		}
		return nil
	}
	return nil
}

// digestSeen is what the relayer saw of Tally's digests.
type digestSeen struct {
	// Since is the first hour of the unbroken run of hourly readings up to Last.
	Since, Last uint64
	Counts      map[uint64]int // period -> submitters of its accepted digest
	Whole       map[uint64]bool
}

// keepDigests reads getDigests, at least once an hour of block time.
func (e *Env) keepDigests(ctx context.Context, t0 int64) error {
	d, err := e.Ten.Tally.Digests(ctx)
	if err != nil {
		return fmt.Errorf("loops: digests: %w", err)
	}
	var s digestSeen
	if err := e.loadState(rwDigestsReport, &s); err != nil {
		return err
	}
	if s.Counts == nil {
		s.Counts, s.Whole = map[uint64]int{}, map[uint64]bool{}
	}
	hour := period.Hour(e.View.NowMs)
	if s.Last == 0 || hour > s.Last+1 {
		s.Since = hour
	}
	s.Last = max(s.Last, hour)
	for _, p := range d.Periods {
		for _, h := range p.Hashes {
			if p.HasAccepted && h.Hash == p.Accepted {
				s.Counts[p.Period] = max(s.Counts[p.Period], h.Count)
			}
		}
	}
	// an epoch is seen whole once the last of its periods is final
	if cur := period.Epoch(e.View.NowMs, t0); cur > 0 {
		ep := cur - 1
		if s.Since <= period.Hour(rwEpochStart(ep, t0)) && s.Last >= period.Hour(period.EpochEndMs(ep, t0))+2 {
			s.Whole[ep] = true
		}
		for old := range s.Whole {
			if old+rwKeptEpochs < cur {
				delete(s.Whole, old)
			}
		}
	}
	for p := range s.Counts {
		if p+rwDigestsKeptHrs < hour {
			delete(s.Counts, p)
		}
	}
	return e.saveState(rwDigestsReport, s)
}

// membersOfEpoch checks that every entry names a relayer that was in a set of the epoch: Registry's sets back to the
// one in force a day before it, since a copy follows Registry with some delay.
func (e *Env) membersOfEpoch(ctx context.Context, start int64, entries []cert.PartEntry) error {
	sets := rwSets{e: e, seen: map[uint64]contracts.CopySet{}}
	var in []contracts.CopySet
	for nonce := int64(-1); ; {
		set, err := sets.set(ctx, nonce)
		if errors.Is(err, errSetGone) {
			return missing("the signer sets of the epoch")
		} else if err != nil {
			return errors.Join(errRead, err)
		}
		in = append(in, set)
		if set.Nonce == 0 || set.AppliedAtMs <= start-rwWaitMs/2 {
			break
		}
		nonce = int64(set.Nonce - 1)
	}
	for _, x := range entries {
		if !slices.ContainsFunc(in, func(s contracts.CopySet) bool { return memberOfSet(s, x.NodeWallet) }) {
			return fmt.Errorf("%s is no member of the epoch", base58.Encode(x.NodeWallet[:]))
		}
	}
	return nil
}

// checkAttest tests the conditions of Attest's participation that can be read (source 5): the members, and the bounds
// of 2 a day. done may pass expected by a little: the 2 expected of a day go to the epoch and the members of its first
// call, so a member that attests after an epoch's turn in that day, or joins during a day, is credited without them
// (Rewards clamps).
func (e *Env) checkAttest(ctx context.Context, ep uint64, entries []cert.PartEntry, t0 int64) error {
	if err := e.membersOfEpoch(ctx, rwEpochStart(ep, t0), entries); err != nil {
		return err
	}
	for _, x := range entries {
		if x.Expected > rwAttestMax || x.Done > min(x.Expected+rwAttestExcess, rwAttestMax) {
			return fmt.Errorf("done %d of %d expected", x.Done, x.Expected)
		}
	}
	return nil
}

// checkDigests tests every condition of Tally's participation that can be read (source 6): the members, the expected
// count, done at most expected, and the total done against the agreeing submitters of the epoch's periods.
func (e *Env) checkDigests(ctx context.Context, ep uint64, entries []cert.PartEntry, t0 int64) error {
	start, end := rwEpochStart(ep, t0), period.EpochEndMs(ep, t0)
	if err := e.membersOfEpoch(ctx, start, entries); err != nil {
		return err
	}
	done := uint64(0)
	for _, x := range entries {
		if x.Done > x.Expected || x.Expected > rwSourceEpochs {
			return fmt.Errorf("done %d of %d expected", x.Done, x.Expected)
		}
		done += x.Done
	}
	var s digestSeen
	if err := e.loadState(rwDigestsReport, &s); err != nil {
		return errors.Join(errRead, err)
	}
	if !s.Whole[ep] {
		return missing("the digests of the whole epoch")
	}
	agreeing := uint64(0)
	// the submissions made in the epoch are for the hour before it (a previous hour) to its last one
	for p := period.Hour(start); p < period.Hour(end); p++ {
		agreeing += uint64(s.Counts[p])
	}
	if first := period.Hour(start); first > 0 {
		agreeing += uint64(s.Counts[first-1])
	}
	if done > agreeing {
		return fmt.Errorf("%d digests done, %d submissions agreed", done, agreeing)
	}
	return nil
}

// ---- payees ------------------------------------------------------------------------------------------------

// The payees of an epoch (review F3-2). Reading and signing are two things. The lists can only be READ in the first
// day of the epoch (the node deletes ended delegations, spec 5.9.4), so they are derived then, whatever the watchdog
// says and whether or not this relayer may sign, and kept in the store. They are SIGNED as soon as signing is allowed,
// also days later, for as long as Rewards takes them: until the end of the epoch after theirs. A relayer whose
// watchdog did not pass in that one day no longer loses the epoch for every delegator. The data signed is the same.

// AlarmPayeesUnsigned stands while, past the first hour of an epoch, a member of Rewards' copy has no list derived (a
// read that fails: critical in the last 6 hours of the day they can be read in), or a list derived more than an hour
// ago is not signed (signing is not allowed: the watchdog, the restart checks).
const AlarmPayeesUnsigned = "payees-unsigned"

const (
	rwPayeesLists = "rewards/payees-lists"
	// rwPayeesAgainMs is how soon a reading that failed for a member is made again.
	rwPayeesAgainMs = 5 * 60_000
	rwPayeesGraceMs = 3_600_000
)

// payeesList is a list derived in its window, as the fact to sign.
type payeesList struct {
	Fields, Payload string
	AtMs            int64 // when it was derived
}

// payeesBook is the lists derived, by epoch and by key (epoch:nodeWallet), of the running epoch and the one before.
type payeesBook struct {
	Lists   map[uint64]map[string]payeesList
	TriedMs int64 // the last reading that failed for a member
}

func (e *Env) payeesBook(cur uint64) (payeesBook, error) {
	var b payeesBook
	if err := e.loadState(rwPayeesLists, &b); err != nil {
		return b, err
	}
	if b.Lists == nil {
		b.Lists = map[uint64]map[string]payeesList{}
	}
	maps.DeleteFunc(b.Lists, func(ep uint64, _ map[string]payeesList) bool { return ep+1 < cur || ep > cur })
	return b, nil
}

// PayeesReadStep derives, in the first day of an epoch and normally in its first hour, the payees of each member of
// Rewards' copy from its delegations, as attest.Payees derives them from the start of the epoch: every relayer has
// the same list whenever it reads them, once its deep block is past that start. It signs nothing and needs no
// verdict of the watchdog. A reading that fails is made again after five minutes.
func PayeesReadStep(ctx context.Context, e *Env) error {
	now, t0, cur, ok := e.rewardsClock()
	if !ok || e.Ten.Rewards == nil || !e.memberOf(cert.TargetRewards) {
		return nil
	}
	b, err := e.payeesBook(cur)
	if err != nil {
		return err
	}
	err = e.readPayees(ctx, &b, now, t0, cur)
	e.payeesAlarm(b, now, t0, cur)
	return err
}

func (e *Env) readPayees(ctx context.Context, b *payeesBook, now, t0 int64, cur uint64) error {
	start := rwEpochStart(cur, t0)
	members := e.View.Copies[cert.TargetRewards].Members
	key := func(m cert.Member) string { return strconv.FormatUint(cur, 10) + ":" + base58.Encode(m.NodeWallet[:]) }
	missing := slices.ContainsFunc(members, func(m cert.Member) bool { _, ok := b.Lists[cur][key(m)]; return !ok })
	if !missing || now-start >= rwPayeesMs || b.TriedMs != 0 && now >= b.TriedMs && now-b.TriedMs < rwPayeesAgainMs {
		return nil
	}
	seq, safe := e.deepSeq()
	if !safe {
		return nil
	}
	block, err := e.Chain.Block(ctx, seq)
	if err != nil {
		return fmt.Errorf("loops: block %d: %w", seq, err)
	}
	if block.TimeMs < start {
		return nil // the node may not show yet all that was delegated before the epoch
	}
	if b.Lists[cur] == nil {
		b.Lists[cur] = map[string]payeesList{}
	}
	var errs []error
	for _, m := range members {
		k := key(m)
		if _, ok := b.Lists[cur][k]; ok {
			continue
		}
		// the first list signed for a member stands
		if _, signed, err := e.signed(cert.Payees, k); err != nil {
			errs = append(errs, err)
			continue
		} else if signed {
			b.Lists[cur][k] = payeesList{AtMs: now}
			continue
		}
		ds, err := e.Chain.Delegations(ctx, m.NodeWallet)
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: delegations of %s: %w", k, err))
			continue
		}
		list, err := attest.Payees(ds, m.NodeWallet, start, start+rwPayeesMs+rwPayeesMarginMs, attest.DefaultRule)
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: payees %s: %w", k, err))
			continue
		}
		f, err := cert.NewPayees(cur, m.NodeWallet, list)
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: payees %s: %w", k, err))
			continue
		}
		b.Lists[cur][k] = payeesList{Fields: f.FieldsText(), Payload: f.Payload, AtMs: now}
	}
	b.TriedMs = 0
	if len(errs) > 0 {
		b.TriedMs = now
	}
	return errors.Join(append(errs, e.saveState(rwPayeesLists, *b))...)
}

// payeesAlarm raises AlarmPayeesUnsigned for what is missing or unsigned past its hour.
func (e *Env) payeesAlarm(b payeesBook, now, t0 int64, cur uint64) {
	start := rwEpochStart(cur, t0)
	if age := now - start; age >= rwPayeesGraceMs {
		var missing []string
		// since when each wallet is in the set, as far as Rewards' history is read; unreadable, nobody is left out
		var joined map[string]int64
		if st, err := loadStored(e.Store.Report, rwInputsRewards); err == nil {
			joined = st.Now.Joined
		}
		for _, m := range e.View.Copies[cert.TargetRewards].Members {
			wallet := base58.Encode(m.NodeWallet[:])
			k := strconv.FormatUint(cur, 10) + ":" + wallet
			// one that joined after the first day has no list and can get none (review night M-8)
			if _, ok := b.Lists[cur][k]; !ok && joined[wallet] < start+rwPayeesMs {
				missing = append(missing, k)
			}
		}
		if len(missing) > 0 {
			why := "the delegations are not read; the log of the step PayeesRead says why"
			if age >= rwPayeesMs {
				why = "they were not read in the first day of the epoch and cannot be any more: the delegators of " +
					"these members get nothing for this epoch unless enough other relayers signed their lists"
			}
			e.alarm(AlarmPayeesUnsigned, "critical", age >= rwPayeesMs-6*3_600_000 && age < rwPayeesMs, "missing",
				strings.Join(missing, ","), "why", why)
		}
	}
	var unsigned []string
	for ep, lists := range b.Lists {
		for k, l := range lists {
			if l.Fields == "" || now-l.AtMs < rwPayeesGraceMs || now >= period.EpochEndMs(ep, t0)+7*dayMillis {
				continue
			}
			if _, signed, err := e.signed(cert.Payees, k); err == nil && !signed {
				unsigned = append(unsigned, k)
			}
		}
	}
	if len(unsigned) > 0 {
		slices.Sort(unsigned)
		e.alarm(AlarmPayeesUnsigned, "critical", false, "unsigned", strings.Join(unsigned, ","), "why",
			"the lists are derived and kept, and this relayer may not sign now (the watchdog has not passed, or the "+
				"restart checks): they are signed as soon as it may, until the end of the epoch after theirs")
	}
}

// PayeesStep signs the lists PayeesReadStep derived, of the running epoch and of the one before, each as soon as
// signing is allowed. It derives those still missing itself, so that it stands alone. Rewards takes a list only after
// its epoch has ended.
func PayeesStep(ctx context.Context, e *Env) error {
	now, t0, cur, ok := e.rewardsClock()
	if !ok || e.Ten.Rewards == nil || !e.memberOf(cert.TargetRewards) {
		return nil
	}
	b, err := e.payeesBook(cur)
	if err != nil {
		return err
	}
	errs := []error{e.readPayees(ctx, &b, now, t0, cur)}
	for _, ep := range sortedKeys(b.Lists) {
		for _, k := range sortedKeys(b.Lists[ep]) {
			l := b.Lists[ep][k]
			if l.Fields == "" {
				continue
			}
			if _, signed, err := e.signed(cert.Payees, k); err != nil || signed {
				if err != nil {
					errs = append(errs, err)
				}
				continue
			}
			f, err := cert.Parse(cert.Payees, l.Fields, l.Payload)
			if err != nil || f.Key() != k {
				errs = append(errs, fmt.Errorf("loops: the kept payees %s: %w", k, errors.Join(store.ErrCorrupt, err)))
				continue
			}
			errs = append(errs, e.signReward(ctx, f, period.EpochEndMs(ep, t0)))
		}
	}
	return errors.Join(errs...)
}

// ---- close -------------------------------------------------------------------------------------------------

type rwCloseState struct {
	Epoch    uint64
	DueMs    int64
	Failures int
}

// CloseStep calls closeAccounting for the last ended epoch once Rewards can close it: the three sources and every
// eligible member's payees are in, or two days have passed and something arrived. At most 5 calls a cycle.
func CloseStep(ctx context.Context, e *Env) error {
	now, t0, cur, ok := e.rewardsClock()
	r := e.Ten.Rewards
	if !ok || cur == 0 || r == nil || !e.memberOf(cert.TargetRewards) {
		return nil
	}
	ep := cur - 1
	acc, err := r.Accounting(ctx, ep)
	if err != nil {
		return fmt.Errorf("loops: accounting of %d: %w", ep, err)
	}
	if acc.Closed || acc.Sources == 0 {
		return nil
	}
	if now < period.EpochEndMs(ep, t0)+rwWaitMs {
		if acc.Sources != rwSources {
			return nil
		}
		if in, err := e.payeesIn(ctx, ep, t0); err != nil || !in {
			return err
		}
	}
	var st rwCloseState
	if err := e.loadState(rwCloseReport, &st); err != nil {
		return err
	}
	if st.Epoch != ep || st.DueMs == 0 {
		// the relayers spread, so that they do not all pay for one close
		st = rwCloseState{Epoch: ep, DueMs: now + e.Rand.Int63n(rwCloseDelayMs+1)}
		if err := e.saveState(rwCloseReport, st); err != nil {
			return err
		}
	}
	if now < st.DueMs {
		return nil
	}
	for range rwClosesPerStep {
		answer, err := r.CloseAccounting(ctx, ep)
		switch {
		case errors.Is(err, contracts.ErrRefused):
			st.Failures++
			st.DueMs = now + min(deliverBackOff(st.Failures), deliverBackOff(2)).Milliseconds()
			e.log().Warn("closeAccounting refused", "epoch", ep, "error", err)
			return e.saveState(rwCloseReport, st)
		case outcomeUnknown(err):
			// read back before the next one
			st.DueMs = now + rwRetryMs
			return errors.Join(fmt.Errorf("loops: close of %d: %w", ep, err), e.saveState(rwCloseReport, st))
		case err != nil:
			return fmt.Errorf("loops: close of %d: %w", ep, err)
		case answer == "done":
			return nil
		}
	}
	return nil
}

// payeesIn reports that Rewards holds the payees of every member it would pay: those eligible on the participation in
// its history, or every member while that history is not read.
func (e *Env) payeesIn(ctx context.Context, ep uint64, t0 int64) (bool, error) {
	h, err := e.readInputs(ctx, rwInputsRewards, cert.TargetRewards, t0)
	if err != nil {
		// without the history every member is waited for; the close goes on
		e.log().Warn("close: history of Rewards", "error", err)
		h = rwState{}
	}
	sum := map[[32]byte][2]uint64{}
	if x := h.Epochs[ep]; x != nil {
		for _, payload := range x.Parts {
			entries, err := rwEntries(payload)
			if err != nil {
				return false, err
			}
			for _, p := range entries {
				v := sum[p.NodeWallet]
				sum[p.NodeWallet] = [2]uint64{v[0] + min(p.Done, p.Expected), v[1] + p.Expected}
			}
		}
	}
	for _, m := range e.View.Copies[cert.TargetRewards].Members {
		if v := sum[m.NodeWallet]; h.Complete && 5*v[0] < 4*v[1] {
			continue
		}
		cd, err := e.Ten.Rewards.CertDone(ctx, cert.Payees,
			strconv.FormatUint(ep, 10)+":"+base58.Encode(m.NodeWallet[:]))
		if err != nil {
			return false, fmt.Errorf("loops: payees of %d: %w", ep, err)
		}
		if cd.State == "none" {
			return false, nil
		}
	}
	return true, nil
}

// ---- payouts -----------------------------------------------------------------------------------------------

// RewardMember is a member of Rewards' copy at the close of an epoch, as Rewards' mirror held it.
type RewardMember struct {
	NodeWallet [32]byte
	JoinedMs   int64 // since when it is a member; 0 for set 0
	Active     bool
	CsReturn   [32]byte
	Payees     []cert.Payee // the applied list, empty without one
	// Listed: Rewards held a Payees of this member when the epoch closed, be it empty.
	Listed bool `json:",omitempty"`
}

// RewardInputs is what the close of an epoch splits with.
type RewardInputs struct {
	Epoch        uint64
	EpochStartMs int64
	OwnerPpm     uint64 // ownerShare in parts per million, as in force when the epoch ended
	// Participation is the applied entries of each source that arrived.
	Participation [][]cert.PartEntry
	Members       []RewardMember
}

// PayoutParts are the Payout payloads of an epoch by the split of spec 5.9.4, as Rewards' Accounting makes them. A
// closed accounting whose eligible members or parts differ is an error.
func PayoutParts(acc contracts.Accounting, in RewardInputs) ([]string, error) {
	if in.OwnerPpm < rwOwnerMin || in.OwnerPpm > rwOwnerMax || len(in.Members) > rwPartWallets || acc.Epoch != in.Epoch {
		return nil, fmt.Errorf("loops: payout inputs of epoch %d out of range", in.Epoch)
	}
	sum := map[[32]byte][2]uint64{}
	for _, source := range in.Participation {
		for _, p := range source {
			v := sum[p.NodeWallet]
			sum[p.NodeWallet] = [2]uint64{v[0] + min(p.Done, p.Expected), v[1] + p.Expected}
		}
	}
	var eligible []RewardMember
	for _, m := range in.Members {
		if v := sum[m.NodeWallet]; m.Active && m.JoinedMs <= in.EpochStartMs && 5*v[0] >= 4*v[1] {
			eligible = append(eligible, m)
		}
	}
	plan := map[[32]byte]uint64{}
	for _, m := range eligible {
		share := uint64(rwPPB / len(eligible))
		rest := share - share*in.OwnerPpm/1_000_000
		total := new(big.Int)
		for _, p := range m.Payees {
			total.Add(total, big.NewInt(p.WholeCS))
		}
		// exact is what the payees' floors add up to: csReturn gets the owner's share and the rounding, a part below
		// the floor is nobody's, and so is the whole rest of a member without a list (Accounting.split)
		exact := uint64(0)
		if !m.Listed && len(m.Payees) == 0 {
			exact = rest
		}
		for _, p := range m.Payees {
			if p.WholeCS < 1 {
				return nil, errors.New("loops: a payee without an amount")
			}
			part := new(big.Int).Mul(new(big.Int).SetUint64(rest), big.NewInt(p.WholeCS))
			v := part.Div(part, total).Uint64()
			exact += v
			if v >= rwMinPayee {
				plan[p.Wallet] += v
			}
		}
		if own := share - exact; own > 0 {
			plan[m.CsReturn] += own
		}
	}
	keys := make([][32]byte, 0, len(plan))
	for k := range plan {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b [32]byte) int { return bytes.Compare(a[:], b[:]) })
	var out []string
	for i := 0; i < len(keys); i += rwPartWallets {
		var shares []cert.Share
		for _, k := range keys[i:min(len(keys), i+rwPartWallets)] {
			shares = append(shares, cert.Share{Wallet: k, Ppb: plan[k]})
		}
		f, err := cert.NewPayout(in.Epoch, uint32(i/rwPartWallets), shares)
		if err != nil {
			return nil, fmt.Errorf("loops: payout: %w", err)
		}
		out = append(out, f.Payload)
	}
	if acc.Closed && (acc.Eligible != uint64(len(eligible)) || acc.Parts != uint64(len(out))) {
		return nil, fmt.Errorf("loops: epoch %d: %d eligible and %d parts derived, Rewards has %d and %d", in.Epoch,
			len(eligible), len(out), acc.Eligible, acc.Parts)
	}
	return out, nil
}

// rwPayeeList reads wallet:amount,...
func rwPayeeList(payload string) ([]cert.Payee, error) {
	var out []cert.Payee
	if payload == "" {
		return out, nil
	}
	for _, row := range strings.Split(payload, ",") {
		w, a, ok := strings.Cut(row, ":")
		wallet, err := base58.Decode(w)
		amount, err1 := strconv.ParseInt(a, 10, 64)
		if !ok || errors.Join(err, err1) != nil || len(wallet) != 32 {
			return nil, errors.New("loops: payee")
		}
		out = append(out, cert.Payee{Wallet: [32]byte(wallet), WholeCS: amount})
	}
	return out, nil
}

// PayoutStep signs the Payout parts of the epoch Rewards closed last, each only when the relayer's own split of the
// inputs gives the same payload.
func PayoutStep(ctx context.Context, e *Env) error {
	_, t0, cur, ok := e.rewardsClock()
	if !ok || cur == 0 || e.Ten.Rewards == nil || e.Ten.Exchange == nil || !e.memberOf(cert.TargetExchange) {
		return nil
	}
	var errs []error
	for back := uint64(1); back <= 2 && back <= cur; back++ {
		errs = append(errs, e.payouts(ctx, cur-back, t0))
	}
	return errors.Join(errs...)
}

func (e *Env) payouts(ctx context.Context, ep uint64, t0 int64) error {
	pot, err := e.Ten.Exchange.Pot(ctx, ep)
	switch {
	case errors.Is(err, contracts.ErrNoRecord):
	case err != nil:
		return fmt.Errorf("loops: pot of %d: %w", ep, err)
	case pot.Closed:
		return nil
	}
	acc, err := e.Ten.Rewards.Accounting(ctx, ep)
	if err != nil {
		return fmt.Errorf("loops: accounting of %d: %w", ep, err)
	}
	if !acc.Closed || acc.Parts == 0 {
		return nil
	}
	type part struct {
		n       uint32
		key     string
		payload string
	}
	var todo []part
	var errs []error
	for n := uint32(0); uint64(n) < min(acc.Parts, rwPartWallets); n++ {
		key := strconv.FormatUint(ep, 10) + ":" + strconv.FormatUint(uint64(n), 10)
		if _, signed, err := e.signed(cert.Payout, key); err != nil {
			errs = append(errs, err)
			continue
		} else if signed {
			continue
		}
		payload, ok, err := e.Ten.Rewards.Payout(ctx, ep, n)
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: payout %s: %w", key, err))
			continue
		}
		if !ok {
			continue
		}
		deep, err := e.deepSame("payout/"+key, payload)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if deep {
			todo = append(todo, part{n, key, payload})
		}
	}
	if len(todo) == 0 {
		return errors.Join(errs...)
	}
	own, inputs, unsure, err := e.derivePayout(ctx, acc, t0)
	switch {
	case errors.Is(err, ErrNotAtHand):
		return errors.Join(append(errs, e.warnMissing("Payout "+strconv.FormatUint(ep, 10), err))...)
	case errors.Is(err, errRead):
		return errors.Join(append(errs, err)...)
	case err != nil && unsure:
		return errors.Join(append(errs, e.warnMissing("Payout "+strconv.FormatUint(ep, 10),
			missing("the order of a change made while the close ran")))...)
	case err != nil:
		e.alarm(AlarmPayoutDiffers, "critical", true, "epoch", ep, "error", err)
		return errors.Join(errs...)
	}
	if ok, err := e.ownPayees(inputs); err != nil || !ok {
		return errors.Join(append(errs, err)...)
	}
	for _, p := range todo {
		if int(p.n) >= len(own) || own[p.n] != p.payload {
			if unsure {
				errs = append(errs, e.warnMissing("Payout "+p.key,
					missing("the order of a change made while the close ran")))
			} else {
				e.alarm(AlarmPayoutDiffers, "critical", true, "key", p.key)
			}
			continue
		}
		f, err := payoutFact(ep, p.n, p.payload)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, e.signReward(ctx, f, 0))
	}
	return errors.Join(errs...)
}

// ownPayees says whether the payees the epoch is split by are those this relayer signed. Rewards keeps the first list
// certified, so T relayers can put their own wallets in one before the honest list has its signatures: no honest
// signature is then given to the split. A member of whom this relayer signed no list cannot be compared: an alarm only.
func (e *Env) ownPayees(in RewardInputs) (bool, error) {
	ok := true
	for _, m := range in.Members {
		if !m.Listed {
			continue
		}
		key := strconv.FormatUint(in.Epoch, 10) + ":" + base58.Encode(m.NodeWallet[:])
		rec, signed, err := e.signed(cert.Payees, key)
		if err != nil {
			return false, err
		}
		if !signed {
			e.alarm(AlarmPayeesDiffer, "key", key, "why", "no list of this relayer to compare with")
			continue
		}
		list, err := rwPayeeList(rec.Payload)
		if err != nil {
			return false, fmt.Errorf("loops: payees %s: %w", key, err)
		}
		if !slices.Equal(list, m.Payees) {
			e.alarm(AlarmPayeesDiffer, "critical", true, "key", key)
			ok = false
		}
	}
	return ok, nil
}

func (e *Env) derivePayout(ctx context.Context, acc contracts.Accounting, t0 int64) ([]string, RewardInputs, bool,
	error) {
	var none RewardInputs
	h, err := e.readInputs(ctx, rwInputsRewards, cert.TargetRewards, t0)
	if err != nil {
		return nil, none, false, errors.Join(errRead, err)
	}
	if !h.Complete {
		return nil, none, false, missing("the history of Rewards, read to its end")
	}
	match, err := e.channelsMatch(ctx, cert.TargetRewards, h, rwCountStatuses, "participation.attest",
		"participation.mint", "participation.tally")
	if err == nil && match {
		match, err = e.setsCurrent(ctx, cert.TargetRewards, h)
	}
	if err != nil {
		return nil, none, false, errors.Join(errRead, err)
	}
	if !match {
		return nil, none, false, missing("the whole history of Rewards, as its counters show it")
	}
	x := h.Epochs[acc.Epoch]
	if x == nil || x.Inputs == nil {
		return nil, none, false, missing("the call that closed the epoch")
	}
	if x.Unreadable {
		return nil, none, false, missing("a successful relay of Rewards after the epoch, which cannot be read")
	}
	// what Rewards shows now confirms the replay of ownerShare
	params, err := e.Ten.Rewards.Params(ctx)
	if err != nil {
		return nil, none, false, errors.Join(errRead, err)
	}
	h.runDue(h.LastMs, t0)
	if shown, err := units.ParseCS(params["ownerShare"]); err != nil || uint64(shown) != h.Owner {
		return nil, none, false, missing("the ownerShare in force")
	}
	parts, err := PayoutParts(acc, *x.Inputs)
	return parts, *x.Inputs, x.Unsure, err
}

// payoutFact is the certificate of the payload as Rewards shows it.
func payoutFact(ep uint64, n uint32, payload string) (cert.Fact, error) {
	var shares []cert.Share
	for _, row := range strings.Split(payload, ",") {
		w, a, ok := strings.Cut(row, ":")
		wallet, err := base58.Decode(w)
		ppb, err1 := strconv.ParseUint(a, 10, 64)
		if !ok || errors.Join(err, err1) != nil || len(wallet) != 32 {
			return cert.Fact{}, errors.New("loops: payout line")
		}
		shares = append(shares, cert.Share{Wallet: [32]byte(wallet), Ppb: ppb})
	}
	f, err := cert.NewPayout(ep, n, shares)
	if err == nil && f.Payload != payload {
		err = errors.New("the payload is not canonical")
	}
	if err != nil {
		return cert.Fact{}, fmt.Errorf("loops: payout %d:%d: %w", ep, n, err)
	}
	return f, nil
}

// ---- buyback slice -----------------------------------------------------------------------------------------

type rwSliceState struct {
	Hour   uint64
	DueMs  int64
	Sends  int
	Landed bool
}

// SliceStep calls Token's register(), which runs its lazy updates, in each hour slot that no call has taken yet (plan
// Decision 18): after a random delay of 0-120 s, at most once a slot (a lost call again, at most 3 times), and never
// while Token is paused. A paused Token takes no slot, but its snapshot of the hour is still needed (a replay of its
// records is confirmed only by a snapshot of a later hour): then the call is made in an hour that has no snapshot.
func SliceStep(ctx context.Context, e *Env) error {
	now, t0, cur, ok := e.rewardsClock()
	if !ok || e.Ten.Token == nil || !e.memberOf(cert.TargetToken) {
		return nil
	}
	slot := period.Slot(now, t0)
	if e.View.TokenPause.Kind != 0 {
		snaps, err := e.Ten.Token.Snapshot(ctx)
		if err != nil {
			return fmt.Errorf("loops: snapshot of Token: %w", err)
		}
		if len(snaps) > 0 && snaps[len(snaps)-1].Period >= uint64(now)/3_600_000 {
			return nil
		}
	} else {
		got, err := e.Ten.Token.Epoch(ctx)
		if err != nil {
			return fmt.Errorf("loops: epoch of Token: %w", err)
		}
		if got.Epoch == cur && got.Slot >= 0 && uint64(got.Slot) == slot {
			return nil
		}
	}
	var st rwSliceState
	if err := e.loadState(rwSliceReport, &st); err != nil {
		return err
	}
	hour := cur*168 + slot
	if st.Hour != hour || st.DueMs == 0 {
		st = rwSliceState{Hour: hour, DueMs: now + e.Rand.Int63n(rwSliceDelayMs+1)}
		if err := e.saveState(rwSliceReport, st); err != nil {
			return err
		}
	}
	if st.Landed || st.Sends >= rwSliceSends || now < st.DueMs {
		return nil
	}
	// counted before the call, so that a restart does not send more
	st.Sends, st.DueMs = st.Sends+1, now+rwRetryMs
	if err := e.saveState(rwSliceReport, st); err != nil {
		return err
	}
	err := e.Ten.Token.Register(ctx)
	switch {
	case err == nil:
		st.Landed = true
		return e.saveState(rwSliceReport, st)
	case errors.Is(err, contracts.ErrRefused), outcomeUnknown(err):
		e.log().Warn("buyback slice not confirmed", "slot", slot, "error", err)
		return nil
	}
	// nothing was sent: it does not count
	st.Sends, st.DueMs = st.Sends-1, now
	return errors.Join(fmt.Errorf("loops: register: %w", err), e.saveState(rwSliceReport, st))
}

const rwWakeReport = "rewards/exchange-wake"

// ExchangeWakeStep calls Exchange's register(), which takes its hourly snapshot, when a replay of the debits waits for
// a snapshot of a later hour and the hour has none: users make debits without any relayer, and after more than 512 of
// them in Exchange's last active hour nothing else would call it (the watchdog needs the debits, so no relay is
// signed). As SliceStep: after a random delay of 0-120 s, at most once an hour (a lost call again, at most 3 times).
func ExchangeWakeStep(ctx context.Context, e *Env) error {
	w, can := e.Records.(SnapshotWaiter)
	if !can || e.Ten.Exchange == nil || !e.memberOf(cert.TargetExchange) || !e.Health.Synced || e.View.NowMs <= 0 ||
		!w.AwaitsSnapshot(archive.Debits) {
		return nil
	}
	now := e.View.NowMs
	hour := uint64(now) / 3_600_000
	snaps, err := e.Ten.Exchange.Snapshot(ctx)
	if err != nil {
		return fmt.Errorf("loops: snapshot of Exchange: %w", err)
	}
	if len(snaps) > 0 && snaps[len(snaps)-1].Period >= hour {
		return nil // the hour has its snapshot: the next replay, or the next hour, tells
	}
	var st rwSliceState
	if err := e.loadState(rwWakeReport, &st); err != nil {
		return err
	}
	if st.Hour != hour || st.DueMs == 0 {
		st = rwSliceState{Hour: hour, DueMs: now + e.Rand.Int63n(rwSliceDelayMs+1)}
		if err := e.saveState(rwWakeReport, st); err != nil {
			return err
		}
	}
	if st.Landed || st.Sends >= rwSliceSends || now < st.DueMs {
		return nil
	}
	st.Sends, st.DueMs = st.Sends+1, now+rwRetryMs
	if err := e.saveState(rwWakeReport, st); err != nil {
		return err
	}
	err = e.Ten.Exchange.Register(ctx)
	switch {
	case err == nil:
		st.Landed = true
		return e.saveState(rwWakeReport, st)
	case errors.Is(err, contracts.ErrRefused), outcomeUnknown(err):
		e.log().Warn("Exchange's register not confirmed", "error", err)
		return nil
	}
	st.Sends, st.DueMs = st.Sends-1, now
	return errors.Join(fmt.Errorf("loops: register of Exchange: %w", err), e.saveState(rwWakeReport, st))
}
