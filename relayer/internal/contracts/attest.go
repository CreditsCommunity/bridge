package contracts

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// Methods of CsUsdcAttest.
const (
	mAttest        = "attest"
	mAttestation   = "getAttestation"
	mConditions    = "getConditions"
	mConditionsDay = "getConditionsDay"
	mTrust         = "getTrust"
	mReportDays    = "getReportDays"
)

const (
	maxSlot    = 63
	maxHashes  = 4    // of one attestation key
	maxPayload = 4096 // Cert.MAX_PAYLOAD
	maxDays    = 31
)

var attestParams = []string{"delegationMin", "minDonors", "maxDonorShare", "blocked", "pending"}

// AttestationHash is one payload hash submitted for a key: the slots that back it, of which Count count now.
type AttestationHash struct {
	Hash  [32]byte
	Count int
	Slots []uint8
	State string // open, accepted or done
}

// AttestationState is getAttestation; the zero value (no Hashes, nothing Evicted) is "nothing pending". Slots are the
// mirror slots, a relayer's own being ConditionsState.Slot. A relayer whose slot is not Counted sends again.
type AttestationState struct {
	Kind    string
	Period  uint64
	Chunk   int
	Evicted []uint8 // the slots evicted and not counted now
	Hashes  []AttestationHash
}

// Pending reports that the contract holds something for the key.
func (a AttestationState) Pending() bool { return a.Kind != "" }

// Counted reports that slot backs one of the hashes.
func (a AttestationState) Counted(slot uint8) bool {
	return slices.ContainsFunc(a.Hashes, func(h AttestationHash) bool { return slices.Contains(h.Slots, slot) })
}

// IsEvicted reports that slot was evicted from the key.
func (a AttestationState) IsEvicted(slot uint8) bool { return slices.Contains(a.Evicted, slot) }

// ConditionsState is getConditions. Today and Yesterday are the decided D, T, F and B.
type ConditionsState struct {
	ID                     uint64
	OkSinceMs, FailSinceMs int64
	AcceptedDay            uint64
	Today, Yesterday       [4]cert.Tri
	Divergences            uint64
	Slot                   uint8
	Status                 uint8
	NodeWallet             [32]byte
}

// TrustState is getTrust: Trusted is 1, 0 or -1 (not known).
type TrustState struct {
	Wallet                  [32]byte
	Trusted                 int8
	TrustedDays, ReportDays uint64
}

// Attest is CsUsdcAttest.
type Attest interface {
	Common
	// Attest answers "pending k", "accepted" or "evicted".
	Attest(ctx context.Context, period uint64, kind, payload, version string) (string, error)
	Attestation(ctx context.Context, kind string, period uint64, chunk int) (AttestationState, error)
	Conditions(ctx context.Context, relayerID uint64) (ConditionsState, error)
	// ConditionsDay is day|payloadHash|payload of an ended day, checked.
	ConditionsDay(ctx context.Context, day uint64) (string, bool, error)
	Trust(ctx context.Context, wallet [32]byte) (TrustState, error)
	// ReportDays are the accepted report days, ascending.
	ReportDays(ctx context.Context) ([]uint64, error)
	Flag(ctx context.Context, nodeWallet [32]byte, reason uint8) (Flag, error)
	// Participation is epoch|source|payloadHash|payload of a closed epoch (as Mint answers), checked; "" before it closes.
	Participation(ctx context.Context, epoch uint64) (string, error)
}

type attest struct{ conn }

// NewAttest is Attest at addr, called by key; maxFee below 0.03 CS panics.
func NewAttest(n *credits.Node, key credits.Signer, addr [32]byte, maxFee uint16, opts ...Option) Attest {
	return &attest{newConn(n, key, addr, maxFee, cert.TargetAttest, attestParams, opts)}
}

// pendingAnswer reports "pending k".
func pendingAnswer(s string) bool {
	k, ok := strings.CutPrefix(s, "pending ")
	if !ok {
		return false
	}
	v, ok := decimal(k)
	return ok && v <= maxSigners
}

func (a *attest) Attest(ctx context.Context, period uint64, kind, payload, version string) (string, error) {
	p, err := long(period)
	if err != nil {
		return "", err
	}
	s, err := a.sendString(ctx, mAttest, p, credits.VString(kind), credits.VString(payload), credits.VString(version))
	if err != nil {
		return "", err
	}
	if s != "accepted" && s != "evicted" && !pendingAnswer(s) {
		return "", unreadable(badAnswer("attest answered %q", clip(s)))
	}
	return s, nil
}

// slotList is ascending slots joined by sep, "" none.
func (r *record) slotList(sep string) []uint8 {
	s := r.next()
	if s == "" {
		return nil
	}
	parts := strings.Split(s, sep)
	if len(parts) > maxSlot+1 {
		r.fail("slots", s)
		return nil
	}
	out := make([]uint8, 0, len(parts))
	for _, p := range parts {
		v, ok := decimal(p)
		if !ok || v > maxSlot || len(out) > 0 && uint8(v) <= out[len(out)-1] {
			r.fail("slots", s)
			return nil
		}
		out = append(out, uint8(v))
	}
	return out
}

func (a *attest) Attestation(ctx context.Context, kind string, period uint64, chunk int) (AttestationState, error) {
	var none AttestationState
	p, err := long(period)
	if err != nil {
		return none, err
	}
	if chunk < 0 || chunk > math.MaxInt32 {
		return none, fmt.Errorf("contracts: chunk %d", chunk)
	}
	s, err := a.text(ctx, mAttestation, credits.VString(kind), p, credits.VInt(int32(chunk)))
	if err != nil || s == "" {
		return none, err
	}
	l, err := lines(s, 1+maxHashes)
	if err != nil {
		return none, err
	}
	head, err := parseRecord(l[0], 4)
	if err != nil {
		return none, err
	}
	out := AttestationState{Kind: head.next(), Period: head.u64(), Chunk: int(head.small(math.MaxInt32)),
		Evicted: head.slotList(",")}
	if err := head.done(); err != nil {
		return none, err
	}
	if out.Kind != kind || out.Period != period || out.Chunk != chunk {
		return none, badAnswer("attestation of another key")
	}
	for _, line := range l[1:] {
		h, err := parseOne(line, 4, func(r *record, h *AttestationHash) {
			h.Hash, h.Count, h.Slots, h.State = r.word(), int(r.small(maxSigners)), r.slotList(","), r.next()
			if h.State != "open" && h.State != "accepted" && h.State != "done" {
				r.fail("state", h.State)
			}
		})
		if err != nil {
			return none, err
		}
		out.Hashes = append(out.Hashes, h)
	}
	return out, nil
}

// conditions is four of 1, 0 and u.
func (r *record) conditions() (out [4]cert.Tri) {
	s := r.next()
	if len(s) != 4 {
		r.fail("conditions", s)
		return out
	}
	for i := range out {
		v, ok := tri(s[i : i+1])
		if !ok {
			r.fail("conditions", s)
		}
		out[i] = v
	}
	return out
}

func (a *attest) Conditions(ctx context.Context, relayerID uint64) (ConditionsState, error) {
	var none ConditionsState
	p, err := long(relayerID)
	if err != nil {
		return none, err
	}
	s, err := a.timed(ctx, mConditions, false, p)
	if err != nil {
		return none, err
	}
	if s == "" {
		return none, fmt.Errorf("%w: no conditions of relayer %d", ErrNoRecord, relayerID)
	}
	v, err := parseOne(s, 10, func(r *record, v *ConditionsState) {
		v.ID, v.OkSinceMs, v.FailSinceMs, v.AcceptedDay = r.u64(), int64(r.u64()), int64(r.u64()), r.u64()
		v.Today, v.Yesterday = r.conditions(), r.conditions()
		v.Divergences, v.Slot = r.u64(), uint8(r.small(maxSlot))
		v.Status, v.NodeWallet = uint8(r.small(uint64(RelayerCancelled))), r.key()
	})
	if err == nil && v.ID != relayerID {
		return none, badAnswer("conditions of %d answered %d", relayerID, v.ID)
	}
	return v, err
}

// hashedPayload checks the last two fields of r, payloadHash and payload.
func (r *record) hashedPayload() {
	hash, payload := r.word(), r.next()
	if len(payload) > maxPayload || keccak([]byte(payload)) != hash {
		r.fail("payload of the hash", payload)
	}
}

func (a *attest) ConditionsDay(ctx context.Context, day uint64) (string, bool, error) {
	p, err := long(day)
	if err != nil {
		return "", false, err
	}
	s, err := a.text(ctx, mConditionsDay, p)
	if err != nil || s == "" {
		return "", false, err
	}
	r, err := parseRecord(s, 3)
	if err != nil {
		return "", false, err
	}
	got := r.u64()
	r.hashedPayload()
	if err := r.done(); err != nil {
		return "", false, err
	}
	if got != day {
		return "", false, badAnswer("day %d answered %d", day, got)
	}
	return s, true, nil
}

// checkedParticipation is conn.participation (mint.go), the answer "" or epoch|source|payloadHash|payload of this
// contract and of epoch with the hash of its payload.
func (c *conn) checkedParticipation(ctx context.Context, epoch uint64) (string, error) {
	s, err := c.participation(ctx, epoch)
	if err != nil || s == "" {
		return "", err
	}
	r, err := parseRecord(s, 4)
	if err != nil {
		return "", err
	}
	got, source := r.u64(), r.u64()
	r.hashedPayload()
	if err := r.done(); err != nil {
		return "", err
	}
	if got != epoch || source != uint64(c.target) {
		return "", badAnswer("participation of epoch %d source %d answered", got, source)
	}
	return s, nil
}

func (a *attest) Participation(ctx context.Context, epoch uint64) (string, error) {
	return a.checkedParticipation(ctx, epoch)
}

func (a *attest) Trust(ctx context.Context, wallet [32]byte) (TrustState, error) {
	var none TrustState
	s, err := a.timed(ctx, mTrust, false, credits.VString(b58(wallet)))
	if err != nil {
		return none, err
	}
	v, err := parseOne(s, 4, func(r *record, v *TrustState) {
		v.Wallet = r.key()
		t := r.i64()
		if t > 1 {
			r.fail("trusted", r.f[r.i-1])
		}
		v.Trusted, v.TrustedDays, v.ReportDays = int8(t), r.u64(), r.u64()
	})
	if err == nil && v.Wallet != wallet {
		return none, badAnswer("trust of another wallet")
	}
	return v, err
}

func (a *attest) ReportDays(ctx context.Context) ([]uint64, error) {
	s, err := a.timed(ctx, mReportDays, false)
	if err != nil {
		return nil, err
	}
	r, err := parseRecord(s, 2)
	if err != nil {
		return nil, err
	}
	r.u64() // today
	list := r.next()
	if err := r.done(); err != nil || list == "" {
		return nil, err
	}
	parts := strings.Split(list, ",")
	if len(parts) > maxDays {
		return nil, badAnswer("%d report days", len(parts))
	}
	out := make([]uint64, 0, len(parts))
	for _, p := range parts {
		v, ok := decimal(p)
		if !ok || v > math.MaxInt64 || len(out) > 0 && v <= out[len(out)-1] {
			return nil, badAnswer("report days %q", clip(list))
		}
		out = append(out, v)
	}
	return out, nil
}

func (a *attest) Flag(ctx context.Context, nodeWallet [32]byte, reason uint8) (Flag, error) {
	return a.flag(ctx, nodeWallet, reason)
}
