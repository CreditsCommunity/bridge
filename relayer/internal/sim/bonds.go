package sim

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// CsUsdcBonds (contracts/credits/src/bonds): bond deposits, bound bonds and signer keys, the signer-set copy, the
// slash reserve and the end of life; no pause. The calls of the relayers are in bondscalls.go and the reserve in
// reserve.go.

const (
	bondInitial    = 100_000 * oneUsd // CS units
	minBond        = 50_000 * oneUsd
	bondMinPayment = 10_000 * oneUsd
	applicantMs    = 7 * dayMs
	valveMs        = 180 * dayMs
	exitMs         = 30 * dayMs
	returnMs       = 60 * dayMs
	poolMs         = 90 * dayMs
	appealMs       = 30 * dayMs
	maxFalseID     = 2048
	maxDeposits    = 64
	maxBonds       = 64
	maxKeys        = 2048
	maxWallets     = 2048
	maxKeysPerBond = 16
	maxSlashes     = 256
	maxLists       = 4
	maxEntries     = 16
	maxReleases    = 64

	rsExiting   = 3
	rsExited    = 4
	rsSlashed   = 5
	rsRejected  = 6
	rsCancelled = 7
)

type deposit struct {
	units, at int64
}

// bond is one life of a node wallet; times in ms, 0 none; exitNonce, clearedExit and slashID -1 none.
type bond struct {
	node                                     [32]byte
	evm                                      common.Address
	ret                                      [32]byte
	cs                                       int64
	bindNonce, startNonce, keyNonce          uint64
	retNonce                                 uint64
	signer                                   common.Address
	keys, life                               int
	status                                   int
	statusAt                                 int64
	locked                                   bool
	lockedAt                                 int64
	member, everMember, listed               bool
	leftAt                                   int64
	exitNonce, exitAt, removedAt             int64
	clearedExit, excessAt, slashID, setKeyAt int64
	setKey                                   *common.Address
	boundAt                                  int64
}

func (b *bond) held() bool { return b.cs > 0 && b.slashID < 0 }

type keyRec struct {
	node        [32]byte
	from, until int64
	life        int
}

type walletRec struct {
	statusSeq, nextNonce uint64
	lives                int
	slashed              bool
}

type bondsModel struct {
	base
	view       heldView
	deposits   map[[32]byte]deposit
	bonds      map[[32]byte]*bond
	keys       map[common.Address]*keyRec
	wallets    map[[32]byte]*walletRec
	bondAmount int64

	statusWin seqWin
	// statusFloor is the highest statusSeq ever evicted from wallets (Bonds.statusFloor).
	statusFloor           uint64
	falseDone, falseSlash [maxFalseID / 64]uint64
	reserve
	blocked   bool
	blockedAt int64
	released  bool
	releases  map[[32]byte]bool
	atBlock   map[[32]byte]bool
	// withdrawn remembers the node wallets whose bond was paid back (for the test's inspection).
	withdrawn map[[32]byte]bool
}

func newBonds() *bondsModel {
	return &bondsModel{
		base: base{target: cert.TargetBonds, ends: ends("sets", "falseClaims", ">slashes", "statuses",
			"decisions.bonds")},
		deposits: map[[32]byte]deposit{}, bonds: map[[32]byte]*bond{}, keys: map[common.Address]*keyRec{},
		wallets: map[[32]byte]*walletRec{}, bondAmount: bondInitial, reserve: newReserve(),
		releases: map[[32]byte]bool{}, atBlock: map[[32]byte]bool{}, withdrawn: map[[32]byte]bool{},
	}
}

func (m *bondsModel) bondTotal() (s int64) {
	for _, b := range m.bonds {
		s += b.cs
	}
	return s
}

func (m *bondsModel) depositTotal() (s int64) {
	for _, d := range m.deposits {
		s += d.units
	}
	return s
}

func (m *bondsModel) begin(c *callCtx) {
	m.snapshot(c.now, m.bondTotal(), m.depositTotal(), m.total, int64(m.nextSlash), m.nonce())
	if m.linked {
		m.dec.runDue(c, false, m)
	}
}

// opened is checkBonded's hook: every member of set 0 has a held bond of bondAmount bound with its set-0 key, and the
// bonds of the signers are locked.
func (m *bondsModel) opened(c *callCtx, signed uint64) {
	set := m.copy.members
	for _, x := range set {
		b := m.bonds[x.NodeWallet]
		if b == nil || m.current(x.Signer) != b || !b.held() || b.cs < m.bondAmount {
			throw("bond", "set 0")
		}
	}
	for i, x := range set {
		if signed>>i&1 != 0 {
			m.lockDirect(x.NodeWallet, c.now)
		}
	}
	m.track(0, c.now)
}

func (m *bondsModel) setApplied(c *callCtx) { m.track(int64(m.copy.nonce), c.now) }

// lockDirect and bindDirect make the bonds of the world's identities without their payments and signatures.
func (m *bondsModel) lockDirect(node [32]byte, now int64) {
	b := m.bonds[node]
	b.locked, b.lockedAt = true, now
}

func (m *bondsModel) bindDirect(x cert.Member, ret [32]byte, now int64) {
	m.deposits[x.NodeWallet] = deposit{m.bondAmount, now}
	// the nonce of the Bind that Registry's record was made with (seed.go), as a founder's bond and apply share it
	m.bind(x.NodeWallet, x.EvmWallet, x.Signer, ret, 0, now, nil)
}

// ---- wallets and keys ----

func (m *bondsModel) wallet(node [32]byte) *walletRec {
	if w := m.wallets[node]; w != nil {
		return w
	}
	m.walletRoom(node)
	if len(m.wallets) >= maxWallets {
		old, _ := m.evictable()
		m.statusFloor = max(m.statusFloor, m.wallets[old].statusSeq)
		delete(m.wallets, old)
	}
	w := &walletRec{statusSeq: m.statusFloor}
	m.wallets[node] = w
	return w
}

// evictable is the row a full table gives up: the lowest statusSeq (then node) among the rows that hold nothing else,
// no nonce floor, life or slashed mark.
func (m *bondsModel) evictable() (pick [32]byte, ok bool) {
	for _, k := range sortedWords(m.wallets) {
		w := m.wallets[k]
		if w.nextNonce == 0 && w.lives == 0 && !w.slashed && (!ok || w.statusSeq < m.wallets[pick].statusSeq) {
			pick, ok = k, true
		}
	}
	return pick, ok
}

func (m *bondsModel) walletRoom(node [32]byte) {
	if len(m.wallets) >= maxWallets && m.wallets[node] == nil {
		if _, ok := m.evictable(); !ok {
			throw("limit", "wallets")
		}
	}
}

func (m *bondsModel) statusSeq(node [32]byte) uint64 {
	if w := m.wallets[node]; w != nil {
		return w.statusSeq
	}
	return m.statusFloor
}

func (m *bondsModel) nextNonce(node [32]byte) uint64 {
	if w := m.wallets[node]; w != nil {
		return w.nextNonce
	}
	return 0
}

func (m *bondsModel) seen(node [32]byte, nonce uint64) {
	w := m.wallet(node)
	if nonce >= w.nextNonce {
		w.nextNonce = nonce + 1
	}
}

func (m *bondsModel) slashed(node [32]byte) bool {
	w := m.wallets[node]
	return w != nil && w.slashed
}

// current is the bond whose current life the key is bound to.
func (m *bondsModel) current(a common.Address) *bond {
	k := m.keys[a]
	if k == nil {
		return nil
	}
	if b := m.bonds[k.node]; b != nil && k.life == b.life {
		return b
	}
	return nil
}

func (m *bondsModel) addKey(b *bond, a common.Address, now int64, current bool) {
	if b.keys >= maxKeysPerBond || len(m.keys) >= maxKeys {
		throw("limit", "keys")
	}
	k := &keyRec{node: b.node, from: now, life: b.life}
	if !current {
		k.until = now
	}
	m.keys[a] = k
	b.keys++
}

// excluded are the members whose node wallet, or the wallet of whose key, was slashed: they count for SignerSet only.
func (m *bondsModel) excluded() (x uint64) {
	for i, mem := range m.copy.members {
		k := m.keys[mem.Signer]
		if m.slashed(mem.NodeWallet) || k != nil && m.slashed(k.node) {
			x |= 1 << i
		}
	}
	return x
}

func (m *bondsModel) track(nonce, now int64) {
	for _, node := range sortedWords(m.bonds) {
		b := m.bonds[node]
		if i := m.copy.indexOfNode(node); i >= 0 {
			b.listed = true
			if !b.member {
				b.member, b.everMember = true, true
				b.exitNonce, b.exitAt, b.removedAt = -1, 0, 0
			}
			if a := m.copy.members[i].Signer; b.setKey == nil || *b.setKey != a {
				b.setKey, b.setKeyAt = &a, now
			}
		} else if b.member {
			b.member, b.exitNonce, b.exitAt, b.removedAt, b.setKey = false, nonce, now, 0, nil
		}
	}
	for _, x := range m.copy.members {
		if b := m.current(x.Signer); b != nil {
			b.listed = true
		}
	}
}

// atStake are the ex-members whose bond is still at stake (C-2).
func (m *bondsModel) atStake(now int64) (k int) {
	for _, b := range m.bonds {
		if !b.locked || !b.everMember || b.member {
			continue
		}
		if b.slashID < 0 {
			if b.cs > 0 && b.clearedExit != b.exitNonce {
				k++
			}
			continue
		}
		if s := m.slash(uint64(b.slashID)); s != nil && (s.appealed() || s.appealAt == 0 && now < s.at+appealMs) {
			k++
		}
	}
	return k
}

// ---- relay ---------------------------------------------------------------------------------

func (m *bondsModel) relay(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	mask := m.verify(c, f, sigs, m.excluded())
	th := m.copy.th()
	switch f.Type {
	case cert.RelayerStatus:
		need(mask, th.Majority)
		return m.status(c, f)
	case cert.Decision:
		return m.receiveDecision(c, f, mask, false, m)
	case cert.VaultView:
		need(mask, th.T)
		if !m.view.apply(f, m.copy.nonce, c.now) {
			throw("done", "hour")
		}
		for _, b := range m.bonds {
			if b.exitNonce >= 0 && b.removedAt == 0 && int64(m.view.signerNonce) >= b.exitNonce {
				b.removedAt = c.now
			}
		}
		return "applied"
	case cert.BondClear:
		need(mask, th.TwoThirds)
		b := m.bonds[word(f, 0)]
		en, at := int64(num(f, 1)), int64(num(f, 2))
		if b != nil && b.clearedExit == en {
			throw("done", "BondClear")
		}
		if b == nil || !b.locked || !b.held() || b.member || en != b.exitNonce || b.removedAt == 0 ||
			int64(m.view.signerNonce) < en || at < max(b.exitAt, b.removedAt)+exitMs || at > c.now {
			throw("state", "BondClear")
		}
		b.clearedExit = en
		return "applied"
	case cert.FalseClaim:
		need(mask, th.Majority)
		return m.falseClaim(c, f)
	}
	throw("state", "type")
	return ""
}

func bit(set *[maxFalseID / 64]uint64, id uint64) bool { return set[id/64]>>(id%64)&1 != 0 }

func (m *bondsModel) falseClaim(c *callCtx, f cert.Fact) string {
	id := num(f, 0)
	if id >= maxFalseID {
		throw("cap", "falseId")
	}
	if bit(&m.falseDone, id) {
		throw("done", "falseId")
	}
	signer := addr(f, 1)
	k := m.keys[signer]
	var b *bond
	if k != nil {
		b = m.bonds[k.node]
	}
	if k == nil {
		throw("state", "unbound")
	}
	if b != nil && !b.locked {
		throw("state", "inert")
	}
	m.falseDone[id/64] |= 1 << (id % 64)
	m.end("falseClaims").add(f.Key(), f.StructHash(c.w.bridge))
	if b == nil || !b.held() || m.current(signer) != b {
		return "received"
	}
	m.falseSlash[id/64] |= 1 << (id % 64)
	m.slashBond(c, b, signer, word(f, 4), int64(id))
	return "applied"
}

// status applies a RelayerStatus by the wallet's own seq.
func (m *bondsModel) status(c *callCtx, f cert.Fact) string {
	seq, node, st := num(f, 0), word(f, 2), int(num(f, 3))
	if st > rsCancelled {
		throw("mismatch", "status")
	}
	if seq > m.statusSeq(node) {
		m.walletRoom(node)
	}
	first := m.statusWin.first(seq)
	if seq > m.statusSeq(node) {
		m.wallet(node).statusSeq = seq
		if b := m.bonds[node]; b != nil && b.locked && b.status != st {
			b.status, b.statusAt = st, c.now
			if b.leftAt == 0 && (st == rsExiting || st == rsExited || st == rsRejected || st == rsCancelled ||
				st == rsSlashed && b.slashID < 0) {
				b.leftAt = c.now
			}
		}
		if first {
			m.end("statuses").add(f.Key(), f.StructHash(c.w.bridge))
		}
		return "applied"
	}
	if !first {
		throw("done", "status")
	}
	m.end("statuses").add(f.Key(), f.StructHash(c.w.bridge))
	return "received"
}

// ---- decisions -----------------------------------------------------------------------------

var bondValue = regexp.MustCompile(`^[0-9]{1,9}\.[0-9]{6}$`)

// bondDecision is a bond decision's value in CS units.
func bondDecision(key, value string) int64 {
	if key != "" || !bondValue.MatchString(value) {
		throw("mismatch", "bond")
	}
	u, _ := strconv.ParseInt(strings.Replace(value, ".", "", 1), 10, 64)
	if u < minBond {
		throw("cap", "bond")
	}
	return u
}

func (m *bondsModel) risk(c *callCtx, kind uint8, key, value string) int {
	switch kind {
	case kindBlock:
		return riskNow
	case kindBond:
		bondDecision(key, value)
		return riskNow
	case kindReserve:
		if !m.reserveDecision(c, key, value, -1, 0) {
			throw("state", "reserve")
		}
		if value == "uphold" || value == "cancel" {
			return riskNow
		}
		return riskRaise
	case kindBondRelease:
		if !m.releasable(releaseNode(key), c.now) {
			throw("state", "bondRelease")
		}
		return riskRaise
	case kindParam:
		throw("state", "param")
	}
	return -1
}

// threshold: two thirds of the copy plus the ex-members at stake for bond and reserve (C-2), a majority otherwise.
func (m *bondsModel) threshold(c *callCtx, kind uint8, _ string, n int) int {
	if kind == kindBond || kind == kindReserve {
		return cert.ThresholdsOf(n + m.atStake(c.now)).TwoThirds
	}
	return cert.ThresholdsOf(n).Majority
}

func (m *bondsModel) apply(c *callCtx, kind uint8, key, value string, pid uint64, executedAt int64) {
	switch kind {
	case kindBlock:
		if !m.blocked {
			m.blocked, m.blockedAt = true, executedAt
			for _, x := range m.copy.members {
				m.atBlock[x.NodeWallet] = true
			}
		}
	case kindBond:
		u := bondDecision(key, value)
		for _, b := range m.bonds {
			if u < m.bondAmount && b.held() && b.cs > u && b.excessAt == 0 {
				b.excessAt = c.now + exitMs
			}
		}
		m.bondAmount = u
	case kindReserve:
		m.reserveDecision(c, key, value, int64(pid), executedAt)
	case kindBondRelease:
		if m.releasable(releaseNode(key), c.now) {
			if key == "final" {
				m.released = true
			} else if len(m.releases) < maxReleases {
				m.releases[key58(key)] = true
			}
		}
	}
}

// releaseNode is a bondRelease's key: nil for `final`.
func releaseNode(key string) *[32]byte {
	if key == "final" {
		return nil
	}
	k := decisionKey(key)
	return &k
}

// releasable is the hard check of a bondRelease (spec 5.6.5).
func (m *bondsModel) releasable(node *[32]byte, now int64) bool {
	if !m.blocked {
		return false
	}
	v := &m.view
	if node == nil {
		return now >= m.blockedAt+730*dayMs || v.held && int64(v.hour)*hourMs > m.blockedAt && v.userUsdc == 0
	}
	b := m.bonds[*node]
	return m.atBlock[*node] && now >= m.blockedAt+365*dayMs && b != nil && b.held() && m.copy.indexOfNode(*node) < 0 &&
		b.exitNonce >= 0 && int64(v.signerNonce) >= b.exitNonce && b.removedAt > 0 && now >= b.removedAt+exitMs
}

func (m *bondsModel) holdsBond(node [32]byte) bool {
	return m.blocked && m.atBlock[node] && !m.released && !m.releases[node]
}

// ---- getters shared with the view ----

func (m *bondsModel) certDone(_ *callCtx, t cert.Type, key string) string {
	n, ok := keyNum(key)
	switch t {
	case cert.VaultView:
		return m.view.done(key)
	case cert.FalseClaim:
		if !ok || n >= maxFalseID || !bit(&m.falseDone, n) {
			return "none"
		}
		if bit(&m.falseSlash, n) {
			return "applied"
		}
		return "received"
	case cert.BondClear:
		node, rest, found := strings.Cut(key, ":")
		k, good := base58Word(node)
		b := m.bonds[k]
		return yes(found && good && b != nil && strconv.FormatInt(b.clearedExit, 10) == rest)
	case cert.RelayerStatus:
		node, rest, found := strings.Cut(key, ":")
		k, good := base58Word(node)
		seq, isNum := keyNum(rest)
		if !found || !good || !isNum {
			return "none"
		}
		last := m.statusSeq(k)
		return m.statusWin.receipt(seq, seq == last && m.wallets[k] != nil, seq > last)
	}
	throw("state", "type")
	return ""
}

func (m *bondsModel) params() map[string]string {
	return map[string]string{"bondAmount": units.CS(m.bondAmount).String(), "MIN_BOND": units.CS(minBond).String()}
}

// unbonded lists the members of the copy without a locked, held bond, or (keys) whose key is not bound to it.
func (m *bondsModel) unbonded(keysToo bool) (out [][32]byte) {
	for _, x := range m.copy.members {
		b := m.bonds[x.NodeWallet]
		bad := b == nil || !b.locked || !b.held()
		if keysToo {
			bad = b == nil || m.current(x.Signer) != b
		}
		if bad {
			out = append(out, x.NodeWallet)
		}
	}
	return out
}

func wallets(k [][32]byte) string {
	s := make([]string, len(k))
	for i, x := range k {
		s[i] = b58(x)
	}
	return strings.Join(s, ",")
}

func (m *bondsModel) state() string {
	un, keys := "", ""
	if m.linked {
		un, keys = wallets(m.unbonded(false)), wallets(m.unbonded(true))
	}
	return bar(linkState(m.linked), boolInt(m.blocked), m.nonce(), len(m.bonds), len(m.deposits), un, keys)
}
