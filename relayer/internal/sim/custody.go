package sim

import (
	"context"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// CsUsdcCustody (contracts/credits/src/custody): Burn certificates strictly in id order make the withdrawal records
// and their roots; proveFalseSignature with the signer history and the false-claim records; no pause.

const (
	bucketSize       = 256
	foldSize         = 1024
	maxFolds         = 256
	maxHistory       = 2048
	falseKept        = 256
	proofMargin      = 64
	proofBlockMs     = 2000
	confirmationsMin = 10
	confirmationsMax = 10_000
)

type histEntry struct {
	signer common.Address
	node   [32]byte
	claim  int64 // falseId, -1 none
}

type custodyModel struct {
	base
	recs      []contracts.Withdrawal // the kept ones, from firstKept
	firstKept uint64
	next      uint64
	// Roots: the leaves of the open bucket, the bucket roots of the open fold and the fold roots.
	leaves, buckets, folds [][32]byte

	history    []histEntry
	unrecorded int
	falses     map[uint64]contracts.FalseClaimRec // the last falseKept
	nextFalse  uint64
	confirms   int64
}

func newCustody() *custodyModel {
	return &custodyModel{
		base:   base{target: cert.TargetCustody, ends: ends("burns", "sets", ">falseClaims", "decisions.custody")},
		falses: map[uint64]contracts.FalseClaimRec{}, confirms: confirmationsMin,
	}
}

func (m *custodyModel) opened(*callCtx, uint64) { m.addHistory() }

func (m *custodyModel) setApplied(*callCtx) { m.addHistory() }

func (m *custodyModel) addHistory() {
	for _, x := range m.copy.members {
		if m.find(x.Signer) >= 0 {
			continue
		}
		if len(m.history) >= maxHistory {
			m.unrecorded++
			continue
		}
		m.history = append(m.history, histEntry{x.Signer, x.NodeWallet, -1})
	}
}

func (m *custodyModel) find(a common.Address) int {
	return slices.IndexFunc(m.history, func(e histEntry) bool { return e.signer == a })
}

func (m *custodyModel) begin(c *callCtx) {
	m.snapshot(c.now, int64(m.next), int64(len(m.folds)), int64(m.nextFalse), m.nonce())
	if m.linked {
		m.dec.runDue(c, false, m)
	}
}

func merkle(leaves [][32]byte) [32]byte {
	level := slices.Clone(leaves)
	for len(level) > 1 {
		up := make([][32]byte, (len(level)+1)/2)
		for i := range up {
			if 2*i+1 < len(level) {
				up[i] = crypto.Keccak256Hash(level[2*i][:], level[2*i+1][:])
			} else {
				up[i] = level[2*i]
			}
		}
		level = up
	}
	return level[0]
}

func (m *custodyModel) record(id uint64) (contracts.Withdrawal, bool) {
	if id < m.firstKept || id >= m.next {
		return contracts.Withdrawal{}, false
	}
	return m.recs[id-m.firstKept], true
}

// add records the withdrawal of a Burn certificate, at the next id.
func (m *custodyModel) add(c *callCtx, f cert.Fact) {
	id, kind := num(f, 0), uint8(num(f, 1))
	from, to, a := word(f, 2), addr(f, 3), amt(f, 4)
	creditsTo, fallback := word(f, 5), addr(f, 6)
	k1 := kind == 1
	if id != m.next {
		throw("state", "withdrawal id")
	}
	if kind > 1 || (creditsTo == [32]byte{}) == k1 || (fallback == common.Address{}) == k1 {
		throw("mismatch", "kind")
	}
	if a <= 0 {
		throw("amount", "net")
	}
	if m.next >= uint64(maxFolds)*foldSize*bucketSize {
		throw("limit", "roots")
	}
	w := contracts.Withdrawal{ID: id, Kind: kind, From: from, To: to, CreditsTo: creditsTo, Fallback: fallback,
		Amount: units.CsUSDC(a), TimeMs: c.now}
	w.Hash = eip712.HashStruct(w.Claim())
	m.leaves = append(m.leaves, w.Hash)
	m.next++
	if len(m.leaves) == bucketSize {
		m.buckets = append(m.buckets, merkle(m.leaves))
		m.leaves = nil
		if len(m.buckets) == foldSize {
			m.folds = append(m.folds, merkle(m.buckets))
			m.buckets = nil
		}
	}
	m.recs = append(m.recs, w)
	if len(m.recs) >= 2*bucketSize {
		m.recs = slices.Clone(m.recs[bucketSize:])
		m.firstKept += bucketSize
	}
}

func (m *custodyModel) relay(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	mask := m.verify(c, f, sigs, 0)
	switch f.Type {
	case cert.Burn:
		need(mask, m.copy.th().Majority)
		if num(f, 0) < m.next {
			throw("done", "burn")
		}
		m.burn(c, f)
		return "applied"
	case cert.Decision:
		return m.receiveDecision(c, f, mask, false, m)
	}
	throw("state", "type")
	return ""
}

// burn records the withdrawal of a Burn certificate and its `burns` target end: the one way to apply it.
func (m *custodyModel) burn(c *callCtx, f cert.Fact) {
	m.add(c, f)
	m.end("burns").add(f.Key(), f.StructHash(c.w.bridge))
}

func depth(value string) int64 {
	v, err := strconv.ParseInt(value, 10, 64)
	if err != nil || v < 0 || value != strconv.FormatInt(v, 10) || len(value) > 5 {
		throw("mismatch", "value")
	}
	if v < confirmationsMin || v > confirmationsMax {
		throw("cap", "creditsConfirmations")
	}
	return v
}

func (m *custodyModel) risk(_ *callCtx, kind uint8, key, value string) int {
	if kind != kindParam || key != "creditsConfirmations" {
		return -1
	}
	if depth(value) < m.confirms {
		return riskRaise
	}
	return riskLower
}

func (m *custodyModel) threshold(_ *callCtx, _ uint8, _ string, n int) int {
	return cert.ThresholdsOf(n).Majority
}

func (m *custodyModel) apply(_ *callCtx, _ uint8, _, value string, _ uint64, _ int64) {
	m.confirms = depth(value)
}

func (m *custodyModel) proofDepthMs() int64 { return max(100, 10*m.confirms) * proofBlockMs }

// prove is proveFalseSignature (spec 5.6.4).
func (m *custodyModel) prove(c *callCtx, p contracts.Proof) uint64 {
	m.begin(c)
	if !m.linked {
		throw("state", "closed")
	}
	if p.Kind > 1 {
		throw("proof", "kind")
	}
	if p.Amount <= 0 {
		throw("amount", "claim")
	}
	zero := common.Address{}
	if p.To == zero || p.Kind == 0 && (p.CreditsTo != [32]byte{} || p.Fallback != zero) ||
		p.Kind == 1 && (p.CreditsTo == [32]byte{} || p.Fallback == zero) {
		throw("address", "claim")
	}
	claim := eip712.Claim{WithdrawalID: p.ID, Kind: p.Kind, To: p.To, Amount: big.NewInt(int64(p.Amount)),
		CreditsTo: p.CreditsTo, Fallback: p.Fallback}
	hash := eip712.HashStruct(claim)
	signer, err := eip712.Recover(eip712.Digest(c.w.vaultDomain(), claim), p.Sig)
	if err != nil {
		throw("proof", "signature")
	}
	i := m.find(signer)
	if i < 0 {
		throw("proof", "signer")
	}
	if m.history[i].claim >= 0 {
		throw("done", "false claim")
	}
	if c.caller == m.history[i].node {
		throw("proof", "prover")
	}
	if !m.isFalse(p.ID, hash, c.now, p.MerklePath) {
		throw("proof", "not false")
	}
	f := m.nextFalse
	m.nextFalse++
	rec := contracts.FalseClaimRec{FalseID: f, Signer: signer, WithdrawalID: p.ID, ClaimHash: hash, Prover: c.caller,
		ProvedAt: uint64(c.now)}
	m.falses[f] = rec
	if f >= falseKept {
		delete(m.falses, f-falseKept)
	}
	m.history[i].claim = int64(f)
	m.end("falseClaims").add(strconv.FormatUint(f, 10), rec.Fact().StructHash(c.w.bridge))
	return f
}

func (m *custodyModel) isFalse(id uint64, signed [32]byte, now int64, path []byte) bool {
	if id >= m.next+proofMargin {
		return true
	}
	if id >= m.next {
		return false
	}
	if w, kept := m.record(id); kept {
		if len(path) > 0 {
			throw("proof", "kept")
		}
		return w.Hash != signed && now-w.TimeMs >= m.proofDepthMs()
	}
	return m.proven(id, path) != signed
}

// proven is the leaf of id that path (the leaf, then its siblings bottom first) proves under a root.
func (m *custodyModel) proven(id uint64, path []byte) [32]byte {
	b := id / bucketSize
	if b >= m.next/bucketSize {
		throw("proof", "not in a root")
	}
	folded := b < uint64(len(m.folds))*foldSize
	depth, index, top := 8, id%bucketSize, [32]byte{}
	if folded {
		depth, index, top = 18, id%(bucketSize*foldSize), m.folds[b/foldSize]
	} else {
		top = m.buckets[b-uint64(len(m.folds))*foldSize]
	}
	if len(path) != 32*(1+depth) {
		throw("proof", "path length")
	}
	leaf := [32]byte(path[:32])
	node := leaf
	for d := 0; d < depth; d++ {
		s := path[32*(1+d) : 32*(2+d)]
		if index>>d&1 == 0 {
			node = crypto.Keccak256Hash(node[:], s)
		} else {
			node = crypto.Keccak256Hash(s, node[:])
		}
	}
	if node != top {
		throw("proof", "path")
	}
	return leaf
}

func (m *custodyModel) certDone(_ *callCtx, t cert.Type, key string) string {
	n, ok := keyNum(key)
	if t == cert.Burn {
		return yes(ok && n < m.next)
	}
	throw("state", "type")
	return ""
}

func (m *custodyModel) params() map[string]string {
	return map[string]string{"creditsConfirmations": strconv.FormatInt(m.confirms, 10),
		"proofDepthMs": strconv.FormatInt(m.proofDepthMs(), 10)}
}

func (m *custodyModel) state() string {
	t0 := int64(-1)
	if m.linked {
		t0 = m.genesis.t0
	}
	return bar(linkState(m.linked), m.nonce(), t0, m.next)
}

// ---- view ----------------------------------------------------------------------------------

type custodyView struct{ contractView }

var _ contracts.Custody = (*custodyView)(nil)

// Custody is CsUsdcCustody as identity i calls it.
func (w *World) Custody(i int) contracts.Custody {
	return &custodyView{contractView{w, i, cert.TargetCustody}}
}

func (v *custodyView) read(fn func(m *custodyModel)) {
	defer v.lock()()
	fn(v.w.custody())
}

func (v *custodyView) Withdrawal(_ context.Context, id uint64) (out contracts.Withdrawal, ok bool, err error) {
	v.read(func(m *custodyModel) { out, ok = m.record(id) })
	return out, ok, nil
}

func (v *custodyView) WithdrawalsFrom(_ context.Context, id uint64, n int) (out []contracts.Withdrawal, err error) {
	if err := listRange(n); err != nil {
		return nil, err
	}
	v.read(func(m *custodyModel) {
		for k := max(id, m.firstKept); len(out) < n && k < m.next; k++ {
			r, _ := m.record(k)
			out = append(out, r)
		}
	})
	return out, nil
}

func (v *custodyView) WithdrawalRoot(_ context.Context, bucket uint64) (out [32]byte, ok bool, err error) {
	v.read(func(m *custodyModel) {
		base := uint64(len(m.folds)) * foldSize
		if bucket >= base && bucket-base < uint64(len(m.buckets)) {
			out, ok = m.buckets[bucket-base], true
		}
	})
	return out, ok, nil
}

func (v *custodyView) WithdrawalFoldRoot(_ context.Context, fold uint64) (out [32]byte, ok bool, err error) {
	v.read(func(m *custodyModel) {
		if fold < uint64(len(m.folds)) {
			out, ok = m.folds[fold], true
		}
	})
	return out, ok, nil
}

func (v *custodyView) NextWithdrawalID(context.Context) (out uint64, err error) {
	v.read(func(m *custodyModel) { out = m.next })
	return out, nil
}

func (v *custodyView) FalseClaim(_ context.Context, id uint64) (out contracts.FalseClaimRec, ok bool, err error) {
	v.read(func(m *custodyModel) { out, ok = m.falses[id] })
	return out, ok, nil
}

func (v *custodyView) FalseClaimOf(_ context.Context, signer common.Address) (out uint64, ok bool, err error) {
	v.read(func(m *custodyModel) {
		if i := m.find(signer); i >= 0 && m.history[i].claim >= 0 {
			out, ok = uint64(m.history[i].claim), true
		}
	})
	return out, ok, nil
}

func (v *custodyView) SignerHistory(_ context.Context, from, count int) (out []contracts.HistoryRec, err error) {
	if from < 0 || from > math.MaxInt32 || count < 1 || count > 100 {
		return nil, errListSize
	}
	v.read(func(m *custodyModel) {
		for i := from; i < len(m.history) && len(out) < count; i++ {
			e := m.history[i]
			out = append(out, contracts.HistoryRec{Signer: e.signer, NodeWallet: e.node, Marked: e.claim >= 0})
		}
	})
	return out, nil
}

func (v *custodyView) ProveFalseSignature(_ context.Context, p contracts.Proof) (id uint64, err error) {
	creditsTo, fallback := "", ""
	if p.Kind == 1 {
		creditsTo, fallback = b58(p.CreditsTo), strings.ToLower(p.Fallback.Hex())
	}
	path := ""
	if len(p.MerklePath) > 0 {
		path = hexutil.Encode(p.MerklePath)
	}
	params := []*general.Variant{credits.VLong(int64(p.ID)), credits.VInt(int32(p.Kind)),
		credits.VString(hexutil.Encode(p.To[:])), credits.VDecimal(p.Amount.String()), credits.VString(creditsTo),
		credits.VString(fallback), credits.VString(hexutil.Encode(p.Sig[:])), credits.VString(path)}
	defer v.lock()()
	err = v.send("proveFalseSignature", params, func(c *callCtx, m model) { id = m.(*custodyModel).prove(c, p) })
	if err != nil {
		return 0, err
	}
	return id, nil
}
