package sim

import (
	"bytes"
	"fmt"
	"math"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
)

// What every contract keeps (lib/Core.java, lib/Copy.java, lib/Genesis.java): the signer-set copy, the genesis,
// the channel ends, the hourly snapshot and the decisions; and how a certificate is counted on it.

const (
	hourMs = int64(3_600_000)
	dayMs  = 24 * hourMs
)

// revert is a contract's throw: the call changes nothing and answers a refusal; the word is kept for the test.
type revert struct{ reason string }

func throw(word, format string, args ...any) {
	panic(revert{word + ": " + fmt.Sprintf(format, args...)})
}

// callCtx is one call: who makes it, the contract's time and the CS the contract emits (applied when it succeeds).
type callCtx struct {
	w      *World
	caller [32]byte
	now    int64
	emits  []emission
	// answer is the call's return value, when a test or a relayer reads it
	answer string
}

type emission struct {
	to    [32]byte
	units int64 // CS, 10^-6
}

func (c *callCtx) emit(to [32]byte, units int64) {
	if units > 0 {
		c.emits = append(c.emits, emission{to, units})
	}
}

type genesisData struct {
	bridge                           [32]byte
	contracts                        map[cert.Target][32]byte
	vault                            common.Address
	cap, dailyCap, conservativePrice int64
	t0                               int64
	hash                             [32]byte
}

type copySet struct {
	nonce     uint64
	appliedAt int64
	members   []cert.Member // by signer
}

func (s *copySet) th() cert.Thresholds { return cert.ThresholdsOf(len(s.members)) }

func (s *copySet) indexOfNode(node [32]byte) int {
	return slices.IndexFunc(s.members, func(m cert.Member) bool { return m.NodeWallet == node })
}

func (s *copySet) set() contracts.CopySet {
	return contracts.CopySet{Nonce: s.nonce, AppliedAtMs: s.appliedAt, Members: slices.Clone(s.members)}
}

// signersOf is lib/Cert.java signers: the mask of the members who signed digest. Signatures that recover must be of
// strictly ascending signers; one that does not recover counts for nothing.
func signersOf(digest [32]byte, sigs [][65]byte, members []cert.Member, excluded uint64) (mask uint64) {
	if len(sigs) > 64 {
		throw("limit", "more than 64 signatures")
	}
	var prev *common.Address
	for _, sig := range sigs {
		a, err := eip712.Recover(digest, sig)
		if err != nil {
			continue
		}
		if prev != nil && bytes.Compare(a[:], prev[:]) <= 0 {
			throw("signature", "signers unsorted or repeated")
		}
		prev = &a
		for i, m := range members {
			if m.Signer == a {
				mask |= 1 << i
			}
		}
	}
	return mask &^ excluded
}

func need(mask uint64, n int) {
	if bits.OnesCount64(mask) < n {
		throw("signature", "%d of %d needed", bits.OnesCount64(mask), n)
	}
}

// base is the part of a contract every contract has.
type base struct {
	target   cert.Target
	lastTime int64
	linked   bool
	genesis  genesisData
	copy     copySet
	ends     []*chanEnd
	snaps    []contracts.Snapshot
	dec      decisions
	decWin   seqWin
	late     []uint64 // the last 16 proposal ids applied below the decisions window
}

func (b *base) core() *base { return b }

func (b *base) open(g genesisData, set0 []cert.Member, now int64) {
	b.linked, b.genesis = true, g
	b.copy = copySet{appliedAt: now, members: slices.Clone(set0)}
}

func (b *base) nonce() int64 {
	if !b.linked {
		return -1
	}
	return int64(b.copy.nonce)
}

func (b *base) end(name string) *chanEnd {
	for _, e := range b.ends {
		if e.name == name {
			return e
		}
	}
	panic("sim: " + b.target.String() + " has no channel " + name)
}

// snapshot takes the digest values of now's hour at its first call, the latest two hours kept (lib/Chan.java Snap).
func (b *base) snapshot(now int64, values ...int64) {
	p := uint64(now / hourMs)
	if len(b.snaps) > 0 && p <= b.snaps[len(b.snaps)-1].Period {
		return
	}
	s := contracts.Snapshot{Period: p}
	for _, v := range values {
		s.Words = append(s.Words, longWord(v))
	}
	for _, e := range b.ends {
		s.Words = append(s.Words, longWord(int64(e.count)), e.acc)
	}
	b.snaps = append(b.snaps, s)
	if len(b.snaps) > 2 {
		b.snaps = b.snaps[1:]
	}
}

// longWord is a long as a 32-byte word, two's complement.
func longWord(v int64) (w [32]byte) {
	if v < 0 {
		for i := range w {
			w[i] = 0xff
		}
	}
	for i := 0; i < 8; i++ {
		w[31-i] = byte(uint64(v) >> (8 * i))
	}
	return w
}

// digest is what a signer of the fact signs on this bridge.
func (w *World) digest(f cert.Fact) [32]byte { return cert.Digest(w.chainID, f, w.bridge, w.vaultAddr) }

// verify counts the signatures of f on the contract's own copy.
func (b *base) verify(c *callCtx, f cert.Fact, sigs [][65]byte, excluded uint64) uint64 {
	return signersOf(c.w.digest(f), sigs, b.copy.members, excluded)
}

// applyGenesisCert is lib/Genesis.java check (checkBonded for Bonds): once, the certificate of this bridge, signed by
// more than half of set 0. It returns the mask of the signers.
//
// Bonds is wave 1 and has no SET0_HASH: it takes any well-formed genesis of this bridge signed by more than half of
// that genesis' own set 0; what protects a bond is its hook (opened), which locks only the signers'.
func (b *base) applyGenesisCert(c *callCtx, f cert.Fact, sigs [][65]byte) uint64 {
	if b.linked {
		throw("done", "genesis")
	}
	set0, g := c.w.set0, c.w.genesisData()
	if b.target == cert.TargetBonds {
		members, _, _ := strings.Cut(f.Payload, "|")
		set0, g.vault, g.hash = membersOf(members), common.HexToAddress(f.Fields[9]), f.StructHash(c.w.bridge)
	} else if want := c.w.genesisFact(); f.StructHash(c.w.bridge) != want.StructHash(c.w.bridge) || f.Payload != want.Payload {
		throw("mismatch", "genesis")
	}
	signed := signersOf(c.w.digest(f), sigs, set0, 0)
	need(signed, len(set0)/2+1)
	b.open(g, set0, c.now)
	return signed
}

// applySignerSet is lib/Copy.java: set nonce+1 by a majority of the current members, hashed in the vault's domain.
func (b *base) applySignerSet(c *callCtx, f cert.Fact, sigs [][65]byte) {
	next := num(f, 0)
	if next <= b.copy.nonce {
		throw("done", "signer set applied")
	}
	if next != b.copy.nonce+1 {
		throw("state", "signer set nonce ahead")
	}
	need(signersOf(cert.Digest(c.w.chainID, f, c.w.bridge, b.genesis.vault), sigs, b.copy.members, 0), b.copy.th().Majority)
	b.copy = copySet{nonce: next, appliedAt: c.now, members: membersOf(f.Payload)}
	b.end("sets").add(f.Key(), f.StructHash(c.w.bridge))
}

// receiveDecision is the Decision branch of relay: receive, then count it on decisions.<target>.
func (b *base) receiveDecision(c *callCtx, f cert.Fact, mask uint64, paused bool, t decisionTarget) string {
	r := b.dec.receive(c, f, mask, len(b.copy.members), paused, t)
	b.countDecision(c, f)
	return r
}

// certDone answers the types every contract has; ok is false for another type.
func (b *base) certDone(t cert.Type, key string) (string, bool) {
	n, isNum := keyNum(key)
	switch t {
	case cert.Genesis:
		return yes(b.linked), true
	case cert.SignerSet:
		return yes(b.linked && isNum && n <= b.copy.nonce), true
	case cert.Decision:
		for _, p := range b.dec.pending {
			if isNum && p.proposalID == n {
				return "pending " + strconv.FormatInt(p.due, 10), true
			}
		}
		if isNum && n < b.decWin.below {
			if slices.Contains(b.late, n) {
				return "late", true
			}
			return "none", true
		}
		if !isNum {
			return "none", true
		}
		return b.decWin.receipt(n, true, true), true
	}
	return "", false
}

func yes(v bool) string {
	if v {
		return "applied"
	}
	return "none"
}

func keyNum(s string) (uint64, bool) {
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil && len(s) <= 18
}

// The fields of a fact that cert.Parse accepted.

func num(f cert.Fact, i int) uint64 {
	v, err := strconv.ParseUint(f.Fields[i], 10, 64)
	if err != nil {
		panic("sim: malformed " + f.Type.Name())
	}
	return v
}

// amt is a units field, within the range of a long.
func amt(f cert.Fact, i int) int64 {
	v := num(f, i)
	if v > math.MaxInt64 {
		throw("amount", "above a long")
	}
	return int64(v)
}

func word(f cert.Fact, i int) [32]byte { return [32]byte(hexutil.MustDecode(f.Fields[i])) }

func addr(f cert.Fact, i int) common.Address {
	return common.BytesToAddress(hexutil.MustDecode(f.Fields[i]))
}

// membersOf reads a SignerSet payload that cert.Parse accepted.
func membersOf(payload string) []cert.Member {
	var out []cert.Member
	for _, row := range strings.Split(payload, ",") {
		p := strings.Split(row, ":")
		out = append(out, cert.Member{Signer: common.HexToAddress(p[0]), NodeWallet: key58(p[1]),
			EvmWallet: common.HexToAddress(p[2])})
	}
	return out
}

func mustFact(f cert.Fact, err error) cert.Fact {
	if err != nil {
		panic("sim: " + err.Error())
	}
	return f
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func sortedIDs[V any](m map[uint64]V) []uint64 {
	out := make([]uint64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func sortedWords[V any](m map[[32]byte]V) [][32]byte {
	out := make([][32]byte, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b [32]byte) int { return bytes.Compare(a[:], b[:]) })
	return out
}
