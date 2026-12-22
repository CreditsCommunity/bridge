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
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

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
)

// ErrNotAtHand is a derivation that lacks an input: not signed, and not a contradiction.
var ErrNotAtHand = errors.New("loops: an input of the derivation is not at hand")

func missing(what string) error { return fmt.Errorf("%w: %s", ErrNotAtHand, what) }

const (
	rwWaitMs      = 2 * 86_400_000 // closeAccounting takes what arrived after it
	rwPayeesMs    = 24 * 3_600_000 // the payees of an epoch are signed in its first day
	rwSources     = 7              // getAccounting: all three arrived
	rwPPB         = 1_000_000_000
	rwMinPayee    = 1_000_000
	rwPartWallets = 64
	rwActive      = 1
	// rwClosesPerStep bounds the closeAccounting calls of one step.
	rwClosesPerStep  = 5
	rwCloseDelayMs   = 60_000
	rwSliceDelayMs   = 120_000
	rwSliceSends     = 3
	rwRetryMs        = 600_000
	rwNudgeMs        = 3_600_000
	rwNudgeAfterMs   = 120_000
	rwSourceEpochs   = 169 // most hours of an epoch
	rwDigestsReport  = "rewards/digests"
	rwSliceReport    = "rewards/slice"
	rwCloseReport    = "rewards/close"
	rwPayeesReport   = "rewards/payees"
	rwNudgeReport    = "rewards/nudge"
	rwDigestsKeptHrs = 3 * 168
)

// ParticipationArchive is what the relayer archived; its store is one.
type ParticipationArchive interface {
	Report(key string) ([]byte, bool, error)
}

// ParticipationPayload is the Participation payload of src for epoch, rebuilt from what the relayer archived (plan
// Decision 14). Only Mint's (source 9) can be rebuilt: from Mint's own calls, as ParticipationStep archives them.
// Tally names mirror slots that no getter resolves, so its payload is only checked (checkDigests); Attest's reports
// and penalties are shown by no getter.
func ParticipationPayload(src cert.Target, epoch uint64, archive ParticipationArchive) (string, error) {
	switch src {
	case cert.TargetMint:
	case cert.TargetAttest:
		return "", missing("the Attest reports and penalties of the epoch, which no getter gives")
	default:
		return "", missing("the wallet of each slot, which no getter of " + src.String() + " gives")
	}
	raw, ok, err := archive.Report(rwInputsMint)
	if err != nil {
		return "", fmt.Errorf("loops: %w", err)
	}
	var h rwHistory
	if ok {
		if err := json.Unmarshal(raw, &h); err != nil {
			return "", fmt.Errorf("loops: %s: %w", rwInputsMint, errors.Join(store.ErrCorrupt, err))
		}
	}
	payload, built := h.Built[epoch]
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

// ParticipationStep signs the Participation of the last ended epoch of Mint, Attest and Tally, and keeps the archives
// its checks need: the digests of Tally, which keeps two periods only, and the calls of Mint.
func ParticipationStep(ctx context.Context, e *Env) error {
	now, t0, cur, ok := e.rewardsClock()
	if !ok || e.Ten.Rewards == nil {
		return nil
	}
	var errs []error
	if e.Ten.Tally != nil {
		errs = append(errs, e.keepDigests(ctx, t0))
	}
	if !e.memberOf(cert.TargetRewards) {
		return errors.Join(errs...)
	}
	if e.Ten.Mint != nil {
		errs = append(errs, e.keepMint(ctx, t0))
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

// keepMint reads on in Mint's history and builds the payload of each ended epoch.
func (e *Env) keepMint(ctx context.Context, t0 int64) error {
	h, err := e.scanInputs(ctx, rwInputsMint, cert.TargetMint, &e.mintInputs, t0)
	if err != nil || !h.Complete {
		return err
	}
	match, err := e.channelsMatch(ctx, cert.TargetMint, h, rwCountMints)
	if err == nil && match {
		match, err = e.setsCurrent(ctx, cert.TargetMint, h)
	}
	if err != nil {
		return err
	}
	clear(h.Built)
	if match {
		for ep, closed := range h.CloseMs {
			// a call still without an outcome before the close could still change the counts
			if h.Unsettled != 0 && closed >= e.Health.HeadTimeMs-rwWitnessMs {
				continue
			}
			if payload, ok := buildMint(&h, ep); ok {
				h.Built[ep] = payload
			}
		}
	}
	return e.saveState(rwInputsMint, h)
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
		case cert.TargetTally:
			err = e.checkDigests(ctx, ep, entries, t0)
		default:
			var own string
			if own, err = ParticipationPayload(src, ep, e.Store); err == nil && own != p[3] {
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
	h, err := e.loadHistory(rwInputsMint)
	if err != nil {
		return err
	}
	for i := len(h.Events) - 1; i >= 0; i-- {
		x := h.Events[i]
		if x.Kind != rwMint || x.Epoch != ep {
			continue
		}
		mine, signed, err := e.signed(cert.Mint, strconv.FormatUint(x.Mint, 10))
		if err != nil {
			return err
		}
		if !signed || mine.Hash != x.Hash {
			continue
		}
		f, err := cert.Parse(cert.Mint, mine.Fields, mine.Payload)
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		if err := e.saveState(rwNudgeReport, now); err != nil {
			return err
		}
		if _, err := e.Ten.Mint.ReportMintSigs(ctx, f, [][65]byte{mine.Sig}); err != nil {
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

// checkDigests tests every condition of Tally's participation that can be read (source 6): the members, the expected
// count, done at most expected, and the total done against the agreeing submitters of the epoch's periods.
func (e *Env) checkDigests(ctx context.Context, ep uint64, entries []cert.PartEntry, t0 int64) error {
	start, end := rwEpochStart(ep, t0), period.EpochEndMs(ep, t0)
	// Registry's sets back to the one in force a day before the epoch: Tally's copy follows Registry with some delay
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
	done := uint64(0)
	for _, x := range entries {
		if !slices.ContainsFunc(in, func(s contracts.CopySet) bool { return memberOfSet(s, x.NodeWallet) }) {
			return fmt.Errorf("%s is no member of the epoch", base58.Encode(x.NodeWallet[:]))
		}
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

// PayeesStep signs, in the first day of an epoch and normally in its first hour, the payees of each member of Rewards'
// copy from its delegations as the node shows them then. The first list signed for a member stands. Rewards takes it
// only after the epoch has ended.
func PayeesStep(ctx context.Context, e *Env) error {
	now, t0, cur, ok := e.rewardsClock()
	if !ok || e.Ten.Rewards == nil || !e.memberOf(cert.TargetRewards) || now-rwEpochStart(cur, t0) >= rwPayeesMs {
		return nil
	}
	if _, safe := e.deepSeq(); !safe {
		return nil
	}
	var tried struct{ Epoch, Hour uint64 }
	if err := e.loadState(rwPayeesReport, &tried); err != nil {
		return err
	}
	hour := period.Hour(now)
	if tried.Epoch == cur && tried.Hour == hour {
		return nil
	}
	var errs []error
	for _, m := range e.View.Copies[cert.TargetRewards].Members {
		key := strconv.FormatUint(cur, 10) + ":" + base58.Encode(m.NodeWallet[:])
		if _, signed, err := e.signed(cert.Payees, key); err != nil {
			return err
		} else if signed {
			continue
		}
		ds, err := e.Chain.Delegations(ctx, m.NodeWallet)
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: delegations of %s: %w", key, err))
			continue
		}
		f, err := cert.NewPayees(cur, m.NodeWallet, attest.Payees(ds, m.NodeWallet, now/1000, attest.DefaultRule))
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: payees %s: %w", key, err))
			continue
		}
		errs = append(errs, e.signReward(ctx, f, period.EpochEndMs(cur, t0)))
	}
	tried.Epoch, tried.Hour = cur, hour
	return errors.Join(append(errs, e.saveState(rwPayeesReport, tried))...)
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
	h, err := e.scanInputs(ctx, rwInputsRewards, cert.TargetRewards, &e.rewardsInputs, t0)
	if err != nil {
		return false, err
	}
	sum := map[[32]byte][2]uint64{}
	for _, x := range h.Events {
		if x.Kind != rwParticipation || x.Epoch != ep {
			continue
		}
		entries, err := rwEntries(x.Text)
		if err != nil {
			return false, err
		}
		for _, p := range entries {
			v := sum[p.NodeWallet]
			sum[p.NodeWallet] = [2]uint64{v[0] + min(p.Done, p.Expected), v[1] + p.Expected}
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
}

// RewardInputs is what the close of an epoch splits with.
type RewardInputs struct {
	Epoch        uint64
	EpochStartMs int64
	OwnerPpm     uint64 // ownerShare in parts per million, as of the start of the close
	// Participation is the applied entries of each source that arrived.
	Participation [][]cert.PartEntry
	Members       []RewardMember
}

// PayoutParts are the Payout payloads of an epoch by the split of spec 5.9.4, as Rewards' Accounting makes them. A
// closed accounting whose eligible members or parts differ is an error.
func PayoutParts(acc contracts.Accounting, in RewardInputs) ([]string, error) {
	if in.OwnerPpm > rwOwnerMax || len(in.Members) > rwPartWallets || acc.Epoch != in.Epoch {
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
		given := uint64(0)
		for _, p := range m.Payees {
			if p.WholeCS < 1 {
				return nil, errors.New("loops: a payee without an amount")
			}
			part := new(big.Int).Mul(new(big.Int).SetUint64(rest), big.NewInt(p.WholeCS))
			if v := part.Div(part, total).Uint64(); v >= rwMinPayee {
				plan[p.Wallet] += v
				given += v
			}
		}
		if own := share - given; own > 0 {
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

// ownerAt replays the ownerShare decisions of events before the row until, as of the time ms: a cut applies at once, a
// raise 7 days after its arrival.
func ownerAt(events []rwEvent, until int, ms int64) (uint64, error) {
	type raise struct {
		due int64
		v   uint64
	}
	current := uint64(rwOwnerDefault)
	var pending *raise
	apply := func(at int64) {
		if pending != nil && pending.due <= at {
			current, pending = pending.v, nil
		}
	}
	for _, x := range events[:until] {
		if x.Kind != rwOwner {
			continue
		}
		apply(x.TimeMs)
		v, err := units.ParseCS(x.Text)
		if err != nil || v < 0 || v > rwOwnerMax {
			return 0, missing("an ownerShare decision that can be read")
		}
		// a newer decision takes the place of one still waiting
		pending = nil
		if uint64(v) > current {
			pending = &raise{x.TimeMs + rwRaiseDelayMs, uint64(v)}
		} else {
			current = uint64(v)
		}
	}
	apply(ms)
	return current, nil
}

// rewardInputs are the inputs of the close of ep from Rewards' own history; unsure says that something changed while
// the close was running, so that a different result is no contradiction.
func (e *Env) rewardInputs(ctx context.Context, h rwHistory, ep uint64, t0 int64) (in RewardInputs, unsure bool,
	err error) {
	first, last := -1, -1
	for i, x := range h.Events {
		if x.Kind == rwClose && x.Epoch == ep {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return in, false, missing("the call that closed the epoch")
	}
	at := h.Events[first].TimeMs
	in = RewardInputs{Epoch: ep, EpochStartMs: rwEpochStart(ep, t0)}
	status := map[[32]byte]rwEvent{}
	payees := map[[32]byte]string{}
	for i, x := range h.Events {
		switch {
		case x.Kind == rwStatus && i < first:
			if old, ok := status[x.Wallet]; !ok || x.Seq > old.Seq {
				status[x.Wallet] = x
			}
		case x.Kind == rwStatus && i < last:
			unsure = true
		case x.Kind == rwParticipation && x.Epoch == ep:
			entries, err := rwEntries(x.Text)
			if err != nil {
				return in, unsure, missing("a participation that can be read")
			}
			in.Participation = append(in.Participation, entries)
		case x.Kind == rwPayees && x.Epoch == ep:
			payees[x.Wallet] = x.Text
		}
	}
	if in.OwnerPpm, err = ownerAt(h.Events, first, at); err != nil {
		return in, unsure, err
	}
	// what Rewards shows now confirms the replay
	params, err := e.Ten.Rewards.Params(ctx)
	if err != nil {
		return in, unsure, errors.Join(errRead, err)
	}
	now, err := ownerAt(h.Events, len(h.Events), h.LastMs)
	if err != nil {
		return in, unsure, err
	}
	if shown, err := units.ParseCS(params["ownerShare"]); err != nil || uint64(shown) != now {
		return in, unsure, missing("the ownerShare in force")
	}
	set, row, ok := setBefore(h.Events, first)
	if !ok {
		return in, unsure, missing("the signer sets of Rewards")
	}
	for _, m := range set.Members {
		joined, old, i := set.TimeMs, set, row
		for old.Nonce > 0 {
			before, j, ok := setBefore(h.Events, i)
			if !ok || before.Nonce != old.Nonce-1 {
				return in, unsure, missing("the signer sets of Rewards")
			}
			if !slices.ContainsFunc(before.Members, func(x cert.Member) bool { return x.NodeWallet == m.NodeWallet }) {
				break
			}
			old, joined, i = before, before.TimeMs, j
		}
		if old.Nonce == 0 {
			joined = 0
		}
		member := RewardMember{NodeWallet: m.NodeWallet, JoinedMs: joined}
		if s, ok := status[m.NodeWallet]; ok {
			member.Active, member.CsReturn = s.Status == rwActive, s.Cs
		}
		if member.Payees, err = rwPayeeList(payees[m.NodeWallet]); err != nil {
			return in, unsure, missing("a payee list that can be read")
		}
		in.Members = append(in.Members, member)
	}
	return in, unsure, nil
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
			return err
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
			return err
		}
		if deep {
			todo = append(todo, part{n, key, payload})
		}
	}
	if len(todo) == 0 {
		return errors.Join(errs...)
	}
	own, unsure, err := e.derivePayout(ctx, acc, t0)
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

func (e *Env) derivePayout(ctx context.Context, acc contracts.Accounting, t0 int64) ([]string, bool, error) {
	h, err := e.scanInputs(ctx, rwInputsRewards, cert.TargetRewards, &e.rewardsInputs, t0)
	if err != nil {
		return nil, false, errors.Join(errRead, err)
	}
	if !h.Complete || h.Unsettled != 0 && h.Unsettled <= e.Health.Head-e.Cfg.Credits.Confirmations {
		return nil, false, missing("the history of Rewards, read to its end with every outcome")
	}
	match, err := e.channelsMatch(ctx, cert.TargetRewards, h, rwCountStatuses, "participation.attest",
		"participation.mint", "participation.tally")
	if err != nil {
		return nil, false, errors.Join(errRead, err)
	}
	if match {
		match, err = e.setsCurrent(ctx, cert.TargetRewards, h)
		if err != nil {
			return nil, false, errors.Join(errRead, err)
		}
	}
	if !match {
		return nil, false, missing("the whole history of Rewards, as its counters show it")
	}
	in, unsure, err := e.rewardInputs(ctx, h, acc.Epoch, t0)
	if err != nil {
		return nil, unsure, err
	}
	parts, err := PayoutParts(acc, in)
	return parts, unsure, err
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
// while Token is paused.
func SliceStep(ctx context.Context, e *Env) error {
	now, t0, cur, ok := e.rewardsClock()
	if !ok || e.Ten.Token == nil || !e.memberOf(cert.TargetToken) || e.View.TokenPause.Kind != 0 {
		return nil
	}
	got, err := e.Ten.Token.Epoch(ctx)
	if err != nil {
		return fmt.Errorf("loops: epoch of Token: %w", err)
	}
	slot := period.Slot(now, t0)
	if got.Epoch == cur && got.Slot >= 0 && uint64(got.Slot) == slot {
		return nil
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
	err = e.Ten.Token.Register(ctx)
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
