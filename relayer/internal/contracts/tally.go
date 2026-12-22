package contracts

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// Methods of CsUsdcTally.
const (
	mRegisterVoter   = "registerVoter"
	mSubmitVoters    = "submitVoters"
	mVoteApplication = "voteApplication"
	mSubmitDigest    = "submitDigest"
	mVoter           = "getVoter"
	mVoters          = "getVoters"
	mApplication     = "getApplication"
	mVoteOutcome     = "getVoteOutcome"
	mDigests         = "getDigests"
)

const (
	maxVoterSlots    = 1024
	maxDigestPeriods = 2
)

var tallyParams = []string{"blocked", "versions"}

// VoterState is a registered community voter. Eligible is 1, 0 or -1 (not decided). LastPositiveDay (-1 never) is
// given by Voter only.
type VoterState struct {
	Slot            uint64
	Wallet          [32]byte
	RegisteredAtMs  int64
	Eligible        int8
	LastPositiveDay int64
}

// ApplicationVotes is getApplication: the vote of an application, evaluated now. Decided is 0 open, 1 passed,
// 2 rejected.
type ApplicationVotes struct {
	ID                                         uint64
	Status                                     uint8
	VoteStartMs, VoteEndMs, PassedAtMs         int64
	Decided                                    uint8
	YesVoters, No, YesRelayers, N, YesTotal, E uint64
	NeedRelayers, NeedTotal                    uint64
	Passes                                     bool
}

// DigestHash is one digest hash of a period.
type DigestHash struct {
	Hash  [32]byte
	Count int
	Slots []uint8
}

// DigestPeriod is a kept period of getDigests.
type DigestPeriod struct {
	Period      uint64
	Accepted    [32]byte
	HasAccepted bool
	Marked      []uint8
	Hashes      []DigestHash
}

// DigestsState is getDigests: at most two periods, oldest first.
type DigestsState struct{ Periods []DigestPeriod }

// Tally is CsUsdcTally.
type Tally interface {
	Common
	// RegisterVoter answers the voter slot.
	RegisterVoter(ctx context.Context) (uint64, error)
	// SubmitVoters answers "pending k" or "accepted".
	SubmitVoters(ctx context.Context, day uint64, chunk int, payload, version string) (string, error)
	VoteApplication(ctx context.Context, relayerID uint64, yes bool) error
	SubmitDigest(ctx context.Context, period uint64, digest [32]byte, version string) error
	// Voter is ErrNoRecord for a wallet not registered.
	Voter(ctx context.Context, wallet [32]byte) (VoterState, error)
	Voters(ctx context.Context, from, count int) ([]VoterState, error)
	Application(ctx context.Context, relayerID uint64) (ApplicationVotes, bool, error)
	VoteOutcome(ctx context.Context, relayerID uint64) (cert.Fact, bool, error)
	Digests(ctx context.Context) (DigestsState, error)
	// Participation is epoch|source|payloadHash|payload of a closed epoch (source 6), checked; "" before it closes.
	Participation(ctx context.Context, epoch uint64) (string, error)
	Flag(ctx context.Context, nodeWallet [32]byte, reason uint8) (Flag, error)
	// VotersAttestation is ErrNoGetter: Tally has no getter of the pending voters tallies.
	VotersAttestation(ctx context.Context, day uint64, chunk int) (AttestationState, error)
}

type tally struct{ conn }

// NewTally is Tally at addr, called by key; maxFee below 0.03 CS panics.
func NewTally(n *credits.Node, key credits.Signer, addr [32]byte, maxFee uint16, opts ...Option) Tally {
	return &tally{newConn(n, key, addr, maxFee, cert.TargetTally, tallyParams, opts)}
}

func (t *tally) RegisterVoter(ctx context.Context) (uint64, error) {
	return t.sendLong(ctx, mRegisterVoter)
}

func (t *tally) SubmitVoters(ctx context.Context, day uint64, chunk int, payload, version string) (string, error) {
	d, err := long(day)
	if err != nil {
		return "", err
	}
	if chunk < 0 || chunk > math.MaxInt32 {
		return "", fmt.Errorf("contracts: chunk %d", chunk)
	}
	s, err := t.sendString(ctx, mSubmitVoters, d, credits.VInt(int32(chunk)), credits.VString(payload),
		credits.VString(version))
	if err != nil {
		return "", err
	}
	if s != "accepted" && !pendingAnswer(s) {
		return "", unreadable(badAnswer("submitVoters answered %q", clip(s)))
	}
	return s, nil
}

func (t *tally) VoteApplication(ctx context.Context, relayerID uint64, yes bool) error {
	p, err := long(relayerID)
	if err != nil {
		return err
	}
	return t.call(ctx, mVoteApplication, p, credits.VBool(yes))
}

func (t *tally) SubmitDigest(ctx context.Context, period uint64, digest [32]byte, version string) error {
	p, err := long(period)
	if err != nil {
		return err
	}
	return t.call(ctx, mSubmitDigest, p, credits.VString(hexWordText(digest)), credits.VString(version))
}

func fillVoter(r *record, v *VoterState) {
	v.Slot, v.Wallet, v.RegisteredAtMs = r.small(maxVoterSlots-1), r.key(), int64(r.u64())
	e := r.i64()
	if e > 1 {
		r.fail("eligible", r.f[r.i-1])
	}
	v.Eligible, v.LastPositiveDay = int8(e), -1
}

func (t *tally) Voter(ctx context.Context, wallet [32]byte) (VoterState, error) {
	var none VoterState
	s, err := t.text(ctx, mVoter, credits.VString(b58(wallet)))
	if err != nil {
		return none, err
	}
	if s == "" {
		return none, fmt.Errorf("%w: not a voter", ErrNoRecord)
	}
	v, err := parseOne(s, 5, func(r *record, v *VoterState) {
		fillVoter(r, v)
		v.LastPositiveDay = r.i64()
	})
	if err == nil && v.Wallet != wallet {
		return none, badAnswer("voter of another wallet")
	}
	return v, err
}

func (t *tally) Voters(ctx context.Context, from, count int) ([]VoterState, error) {
	if from < 0 || from > math.MaxInt32 || count < 1 || count > maxList {
		return nil, fmt.Errorf("contracts: %d voters from %d", count, from)
	}
	s, err := t.text(ctx, mVoters, credits.VInt(int32(from)), credits.VInt(int32(count)))
	if err != nil {
		return nil, err
	}
	return parseList(s, count, 4, fillVoter)
}

func (t *tally) Application(ctx context.Context, relayerID uint64) (ApplicationVotes, bool, error) {
	var none ApplicationVotes
	p, err := long(relayerID)
	if err != nil {
		return none, false, err
	}
	s, err := t.timed(ctx, mApplication, false, p)
	if err != nil || s == "" {
		return none, false, err
	}
	v, err := parseOne(s, 15, func(r *record, v *ApplicationVotes) {
		v.ID, v.Status = r.u64(), uint8(r.small(uint64(RelayerCancelled)))
		v.VoteStartMs, v.VoteEndMs, v.PassedAtMs = int64(r.u64()), int64(r.u64()), int64(r.u64())
		v.Decided, v.YesVoters, v.No = uint8(r.small(2)), r.u64(), r.u64()
		v.YesRelayers, v.N, v.YesTotal, v.E = r.u64(), r.u64(), r.u64(), r.u64()
		v.NeedRelayers, v.NeedTotal, v.Passes = r.u64(), r.u64(), r.bit()
	})
	if err != nil {
		return none, false, err
	}
	if v.ID != relayerID {
		return none, false, badAnswer("application of %d answered %d", relayerID, v.ID)
	}
	return v, true, nil
}

func (t *tally) VoteOutcome(ctx context.Context, relayerID uint64) (cert.Fact, bool, error) {
	var none cert.Fact
	p, err := long(relayerID)
	if err != nil {
		return none, false, err
	}
	s, err := t.text(ctx, mVoteOutcome, p)
	if err != nil || s == "" {
		return none, false, err
	}
	r, err := parseRecord(s, 4)
	if err != nil {
		return none, false, err
	}
	id, start, passed, at := r.u64(), r.u64(), r.bit(), r.u64()
	if err := r.done(); err != nil {
		return none, false, err
	}
	if id != relayerID {
		return none, false, badAnswer("outcome of %d answered %d", relayerID, id)
	}
	f, err := cert.NewVoteOutcome(id, start, passed, at)
	if err != nil {
		return none, false, badAnswer("outcome: %v", err)
	}
	return f, true, nil
}

// digestHashes reads hash/count/slots,... (slots joined by `.`).
func (r *record) digestHashes() []DigestHash {
	s := r.next()
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	if len(parts) > maxSigners {
		r.fail("hashes", s)
		return nil
	}
	out := make([]DigestHash, 0, len(parts))
	for _, p := range parts {
		f := strings.Split(p, "/")
		if len(f) != 3 {
			r.fail("digest hash", p)
			return nil
		}
		x := &record{f: f}
		h := DigestHash{Hash: x.word(), Count: int(x.small(maxSigners)), Slots: x.slotList(".")}
		if x.done() != nil {
			r.fail("digest hash", p)
			return nil
		}
		out = append(out, h)
	}
	return out
}

func (t *tally) Digests(ctx context.Context) (DigestsState, error) {
	var none DigestsState
	s, err := t.text(ctx, mDigests)
	if err != nil {
		return none, err
	}
	periods, err := parseList(s, maxDigestPeriods, 4, func(r *record, p *DigestPeriod) {
		p.Period = r.u64()
		if r.f[r.i] == "" {
			r.i++
		} else {
			p.Accepted, p.HasAccepted = r.word(), true
		}
		p.Marked, p.Hashes = r.slotList("."), r.digestHashes()
	})
	if err != nil {
		return none, err
	}
	if len(periods) == 2 && periods[1].Period <= periods[0].Period {
		return none, badAnswer("digest periods not ascending")
	}
	return DigestsState{periods}, nil
}

func (t *tally) Participation(ctx context.Context, epoch uint64) (string, error) {
	return t.checkedParticipation(ctx, epoch)
}

func (t *tally) Flag(ctx context.Context, nodeWallet [32]byte, reason uint8) (Flag, error) {
	return t.flag(ctx, nodeWallet, reason)
}

func (t *tally) VotersAttestation(context.Context, uint64, int) (AttestationState, error) {
	return AttestationState{}, ErrNoGetter
}
