package sim

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The slash reserve of Bonds (spec 5.6.4): the slash records (the source of Slashed) and the executed payout lists.

type slashRec struct {
	id                           uint64
	node                         [32]byte
	signer                       common.Address
	at                           int64
	prover                       [32]byte
	cs, left                     int64
	falseID, appealAt            int64
	evidence                     [32]byte
	self, paid, upheld, returned bool
}

func (s *slashRec) share() int64 {
	if s.self {
		return 0
	}
	return s.cs / 10
}

func (s *slashRec) unpaid() int64 {
	if s.paid || s.returned {
		return 0
	}
	return s.share()
}

func (s *slashRec) appealed() bool { return s.appealAt != 0 && !s.upheld }

const (
	payReturn = iota
	payProver
	payReimburse
)

type payoutEntry struct {
	to    [32]byte
	units int64
	paid  bool
}

type payoutList struct {
	kind    int
	slashID uint64
	entries []payoutEntry
}

type reserve struct {
	total     int64
	nextSlash uint64
	slashes   map[uint64]*slashRec
	payouts   map[uint64]*payoutList
}

func newReserve() reserve {
	return reserve{slashes: map[uint64]*slashRec{}, payouts: map[uint64]*payoutList{}}
}

func (r *reserve) slash(id uint64) *slashRec { return r.slashes[id] }

func (r *reserve) unpaidShares() (s int64) {
	for _, x := range r.slashes {
		s += x.unpaid()
	}
	return s
}

// free is what is left of every slash not under appeal, less its unpaid prover share (M-6).
func (r *reserve) free() (s int64) {
	for _, x := range r.slashes {
		if !x.appealed() {
			s += x.left - x.unpaid()
		}
	}
	return s
}

// slashBond slashes b at once: its CS to the reserve, the prover's 10 % earmarked unless it is the slashed node
// itself, and the record that is the source of Slashed.
func (m *bondsModel) slashBond(c *callCtx, b *bond, signer common.Address, prover [32]byte, falseID int64) uint64 {
	cs := b.cs
	id := m.nextSlash
	if len(m.slashes) >= maxSlashes {
		old := -1
		for _, k := range sortedIDs(m.slashes) {
			if m.slashes[k].left == 0 {
				old = int(k)
				break
			}
		}
		if old < 0 {
			throw("limit", "slashes")
		}
		delete(m.slashes, uint64(old))
	}
	s := &slashRec{id: id, node: b.node, signer: signer, at: c.now, prover: prover, cs: cs, left: cs,
		falseID: falseID, self: prover == b.node || prover == b.ret}
	m.slashes[id] = s
	m.nextSlash++
	m.total += cs
	m.end("slashes").add(strconv.FormatUint(id, 10), m.slashFact(s).StructHash(c.w.bridge))
	b.slashID, b.cs = int64(id), 0
	m.wallet(b.node).slashed = true
	return id
}

func (m *bondsModel) slashFact(s *slashRec) cert.Fact {
	return mustFact(cert.NewSlashed(cert.SlashValues{SlashID: s.id, NodeWallet: s.node, Signer: s.signer,
		SlashedAt: uint64(s.at), Prover: s.prover, ReserveCS: units.CS(s.cs)}))
}

// lower takes u from a slash; a slash left with nothing settles and its bond record is compacted.
func (m *bondsModel) lower(s *slashRec, u int64) {
	s.left -= u
	m.total -= u
	if b := m.bonds[s.node]; s.left == 0 && b != nil && b.slashID == int64(s.id) {
		delete(m.bonds, b.node)
	}
}

// spend is a reimbursement: the slashes not under appeal, oldest first, never below an unpaid share.
func (m *bondsModel) spend(u int64) {
	for _, k := range sortedIDs(m.slashes) {
		s := m.slashes[k]
		if u <= 0 {
			return
		}
		if !s.appealed() {
			if t := min(u, s.left-s.unpaid()); t > 0 {
				m.lower(s, t)
				u -= t
			}
		}
	}
}

var (
	reserveKeyRP   = regexp.MustCompile(`^[0-9]{1,18}:[rp]$`)
	reserveKeyID   = regexp.MustCompile(`^[0-9]{1,18}$`)
	reimburseValue = regexp.MustCompile(`^[0-9]{1,9}\.[0-9]{6}$`)
)

// reserveDecision is a reserve decision (Decision 35), checked at arrival (pid -1) and again at application.
func (m *bondsModel) reserveDecision(c *callCtx, key, value string, pid, executedAt int64) bool {
	rp := value == "return" || value == "prover"
	n := int64(-1)
	if rp && reserveKeyRP.MatchString(key) || !rp && reserveKeyID.MatchString(key) {
		id, _, _ := strings.Cut(key, ":")
		n, _ = strconv.ParseInt(id, 10, 64)
	}
	if value == "cancel" {
		if pid < 0 {
			return n >= 0 && m.payouts[uint64(n)] != nil
		}
		ok := n >= 0 && m.payouts[uint64(n)] != nil
		if ok {
			delete(m.payouts, uint64(n))
		}
		return ok
	}
	var s *slashRec
	if n >= 0 {
		s = m.slash(uint64(n))
	}
	if value == "uphold" {
		ok := s != nil && s.appealed() && s.left > 0 && c.now < s.appealAt+returnMs
		if ok && pid >= 0 {
			s.upheld = true
			s.appealAt = max(s.appealAt, executedAt) // the pooling date counts from here
		}
		return ok
	}
	if rp {
		if s == nil || key[len(key)-1] != value[0] {
			return false
		}
	} else if key != "pool" {
		decisionKey(key) // a wallet's subject; anything else throws `address`
	}
	lists := len(m.payouts)
	for _, p := range m.dec.pending {
		if p.kind == kindReserve {
			lists++
		}
	}
	if pid < 0 && lists >= maxLists {
		throw("limit", "payouts")
	}
	var l *payoutList
	if rp {
		ret := value == "return"
		if !ret && (s.unpaid() == 0 || s.appealed()) || pid >= 0 && executedAt >= max(s.at, s.appealAt)+poolMs {
			return false
		}
		e := payoutEntry{to: s.prover}
		l = &payoutList{kind: payProver, slashID: s.id}
		if ret {
			l.kind, e.to = payReturn, s.node
		}
		l.entries = []payoutEntry{e}
	} else {
		var ok bool
		if l, ok = m.reimburseList(value); !ok {
			throw("mismatch", "reimburse")
		}
		var sum int64
		for _, e := range l.entries {
			sum += e.units
		}
		if sum > m.total-m.unpaidShares() {
			if pid < 0 {
				throw("cap", "reserve")
			}
			return false
		}
	}
	if pid >= 0 {
		m.payouts[uint64(pid)] = l
	}
	return true
}

// reimburseList reads `reimburse|0x<keccak of list>|<wallet:CS,...>`, sorted by key, 1 to 16 entries.
func (m *bondsModel) reimburseList(value string) (*payoutList, bool) {
	p := strings.SplitN(value, "|", 3)
	if len(p) != 3 || p[0] != "reimburse" || p[1] != hexWord(crypto.Keccak256Hash([]byte(p[2]))) {
		return nil, false
	}
	es := strings.Split(p[2], ",")
	if len(es) > maxEntries {
		throw("limit", "list")
	}
	l := &payoutList{kind: payReimburse}
	for i, e := range es {
		wallet, amount, ok := strings.Cut(e, ":")
		if !ok || !reimburseValue.MatchString(amount) {
			return nil, false
		}
		w := m.csReturn(wallet)
		u, _ := strconv.ParseInt(strings.Replace(amount, ".", "", 1), 10, 64)
		if u < 1000 {
			throw("amount", "entry")
		}
		if i > 0 && bytes.Compare(l.entries[i-1].to[:], w[:]) >= 0 {
			return nil, false
		}
		l.entries = append(l.entries, payoutEntry{to: w, units: u})
	}
	return l, true
}
