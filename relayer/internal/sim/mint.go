package sim

import (
	"math"
	"slices"
	"strconv"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// CsUsdcMint (contracts/credits/src/mint): mint, the records and orders (spec 5.5b), the witness (reportMintSigs,
// orphans, participation, mismatch), the block and Mint's decisions.

const (
	mintsKept = 256
	// mintAhead is the ids above the vault view's nextDepositId that Mint takes.
	mintAhead    = 4096
	ordersKept   = 1024
	ppm          = 1_000_000
	orphanReason = 8
	maxOrphans   = 128
	maxMarks     = 4
	maxOpenParts = 2
	partsKept    = 4
	partWindowMs = 600_000
	weekMs       = 7 * dayMs
	countCap     = 9_999_999
)

type otherHash struct {
	hash [32]byte
	mask uint64
}

type mintRec struct {
	hash             [32]byte
	mask             uint64
	time             int64
	nonce            uint64
	otherAll         uint64
	others           []otherHash // at most 2
	orphans          uint64
	resolved, frozen bool
}

func (r *mintRec) best() int {
	b := -1
	for i, o := range r.others {
		if o.mask != 0 && (b < 0 || popcount(o.mask) > popcount(r.others[b].mask)) {
			b = i
		}
	}
	return b
}

type partOpen struct {
	expected uint64
	done     map[[32]byte]uint64
}

type orphan struct {
	marks []int64
	on    bool
}

func (o *orphan) live(now int64) (n int) {
	for _, t := range o.marks {
		if now-t < weekMs {
			n++
		}
	}
	return n
}

type mintParams struct {
	bridgeFee, minDeposit, rate, convMin, convMax, swapFee, bridgeFeeRate int64
}

type mintModel struct {
	base
	view   heldView
	flags  flagTable
	done   doneSet
	above  uint64
	recs   map[uint64]*mintRec
	orders map[uint64]contracts.OrderRecord
	// mismatch is the deposit id of an open conflict, -1 none
	mismatch   int64
	mmA, mmB   [32]byte
	mmSince    int64
	blocked    bool
	blockedAt  int64
	blockLimit int64
	p          mintParams
	orphanMap  map[[32]byte]*orphan
	openParts  map[uint64]*partOpen
	closed     map[uint64]string
}

func newMint() *mintModel {
	return &mintModel{
		base: base{target: cert.TargetMint, ends: ends("mints", ">mintOrders", "sets", ">flags.mint",
			">participation.mint", "decisions.mint")},
		flags: flagTable{source: cert.TargetMint}, recs: map[uint64]*mintRec{},
		orders: map[uint64]contracts.OrderRecord{}, mismatch: -1, blockLimit: -1,
		p:         mintParams{50_000, 5_000_000, 20_000, 1_000_000, 20_000_000, 1_000, 5_000},
		orphanMap: map[[32]byte]*orphan{}, openParts: map[uint64]*partOpen{}, closed: map[uint64]string{},
	}
}

func (m *mintModel) opened(c *callCtx, _ uint64) {
	if m.genesis.cap > vaultFounderCap || m.genesis.dailyCap > m.genesis.cap/5 {
		throw("cap", "genesis")
	}
	m.view = heldView{cap: m.genesis.cap, dailyCap: m.genesis.dailyCap, at: c.now}
}

func (m *mintModel) setApplied(*callCtx) {}

func (m *mintModel) begin(c *callCtx) {
	m.snapshot(c.now, int64(m.done.below), int64(m.above), int64(boolInt(m.mismatch >= 0)), m.nonce())
	if !m.linked {
		return
	}
	m.closeEpochs(c)
	m.dec.runDue(c, false, m)
	m.flagWork(c)
}

func (m *mintModel) epoch(now int64) uint64 {
	if now < m.genesis.t0 {
		return 0
	}
	return uint64((now - m.genesis.t0) / weekMs)
}

// split is MintParams.split: the net, fee and conversion of a deposit.
func (m *mintModel) split(a int64, noConversion bool) (net, fee, conv int64) {
	bridge := bridgeFee(a, m.p.bridgeFee, m.p.bridgeFeeRate)
	if m.blocked {
		bridge = 0
	}
	n := a - bridge
	var budget, swap int64
	if !m.blocked && !noConversion {
		budget = min(n*m.p.rate/ppm, m.p.convMax)
		if budget < m.p.convMin && n >= 10*m.p.convMin {
			budget = m.p.convMin
		}
		swap = (budget*m.p.swapFee + ppm - 1) / ppm
	}
	return n - budget, bridge + swap, budget - swap
}

// mint is Mint.mint: T of the copy, once per id, within the window.
func (m *mintModel) mint(c *callCtx, f cert.Fact, sigs [][65]byte) {
	m.begin(c)
	if !m.linked {
		throw("state", "closed")
	}
	bounds(f)
	mask := m.verify(c, f, sigs, 0)
	need(mask, m.copy.th().T)
	if m.mismatch >= 0 {
		throw("paused", "mismatch")
	}
	if w := m.refusal(num(f, 0)); w != "" {
		throw(w, "mint")
	}
	m.applyMint(c, f, mask)
}

// applyMint records a Mint certificate that passed every check, its mint order, the participation of its signers and
// both channel ends: the one way to apply it (mint, mintMany).
func (m *mintModel) applyMint(c *callCtx, f cert.Fact, mask uint64) {
	id, to, a, price := num(f, 0), word(f, 1), amt(f, 2), amt(f, 3)
	own := to == m.genesis.bridge
	for _, k := range m.genesis.contracts {
		own = own || k == to
	}
	net, fee, conv := m.split(a, own)
	hash := f.StructHash(c.w.bridge)
	m.done.add(id)
	m.above = max(m.above, id+1)
	m.recs[id] = &mintRec{hash: hash, mask: mask, time: c.now, nonce: m.copy.nonce}
	if len(m.recs) > mintsKept {
		delete(m.recs, sortedIDs(m.recs)[0])
	}
	m.orders[id] = contracts.OrderRecord{DepositID: id, To: to, Net: units.CsUSDC(net), Fee: units.CsUSDC(fee),
		Conversion: units.CsUSDC(conv), MaxCsPrice: units.Price(price)}
	if len(m.orders) > ordersKept {
		delete(m.orders, sortedIDs(m.orders)[0])
	}
	e := m.epoch(c.now)
	m.expect(e)
	for i, x := range m.copy.members {
		if mask>>i&1 != 0 {
			m.count(e, x.NodeWallet)
		}
	}
	key := strconv.FormatUint(id, 10)
	m.end("mints").add(key, hash)
	m.end("mintOrders").add(key, m.orders[id].Fact().StructHash(c.w.bridge))
}

func (m *mintModel) expect(e uint64) {
	p := m.openParts[e]
	if p == nil && len(m.openParts) < maxOpenParts {
		p = &partOpen{done: map[[32]byte]uint64{}}
		m.openParts[e] = p
	}
	if p != nil {
		p.expected = min(p.expected+1, countCap)
	}
}

func (m *mintModel) count(e uint64, node [32]byte) {
	if p := m.openParts[e]; p != nil {
		if _, ok := p.done[node]; ok || len(p.done) < 64 {
			p.done[node] = min(p.done[node]+1, countCap)
		}
	}
}

// closeEpochs closes the epochs ended 10 minutes ago into their Participation.
func (m *mintModel) closeEpochs(c *callCtx) {
	for len(m.openParts) > 0 {
		e := sortedIDs(m.openParts)[0]
		if m.genesis.t0+int64(e+1)*weekMs+partWindowMs > c.now {
			return
		}
		p := m.openParts[e]
		delete(m.openParts, e)
		var entries []cert.PartEntry
		seen := map[[32]byte]bool{}
		add := func(k [32]byte) {
			if len(seen) < 64 && !seen[k] {
				seen[k] = true
				entries = append(entries, cert.PartEntry{NodeWallet: k, Done: p.done[k], Expected: p.expected})
			}
		}
		for _, x := range m.copy.members {
			add(x.NodeWallet)
		}
		// the other counted wallets in the order of their base58 text (a TreeMap in the contract)
		others := map[string][32]byte{}
		for k := range p.done {
			others[b58(k)] = k
		}
		for _, s := range sortedKeys(others) {
			add(others[s])
		}
		fact := mustFact(cert.NewParticipation(e, cert.TargetMint, entries))
		m.end("participation.mint").add(fact.Key(), fact.StructHash(c.w.bridge))
		m.closed[e] = fact.FieldsText() + "|" + fact.Payload
		if len(m.closed) > partsKept {
			delete(m.closed, sortedIDs(m.closed)[0])
		}
	}
}

// ---- witness -------------------------------------------------------------------------------

func popcount(v uint64) (n int) {
	for ; v != 0; v &= v - 1 {
		n++
	}
	return n
}

func (m *mintModel) report(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	m.begin(c)
	if !m.linked {
		throw("state", "closed")
	}
	id := num(f, 0)
	mask := m.verify(c, f, sigs, 0)
	need(mask, 1)
	r := m.recs[id]
	if r == nil {
		if m.done.has(id) {
			throw("done", "record")
		}
		throw("state", "record")
	}
	return m.reportOne(c, f, mask, r)
}

// reportOne counts the signers of a certificate for a deposit with a record: the one way to report it (report,
// reportMany).
func (m *mintModel) reportOne(c *callCtx, f cert.Fact, mask uint64, r *mintRec) string {
	id, hash := num(f, 0), f.StructHash(c.w.bridge)
	epoch := m.epoch(r.time)
	if r.nonce != m.copy.nonce {
		r.nonce, r.mask, r.otherAll, r.others, r.frozen = m.copy.nonce, 0, 0, nil, true
	}
	joined, marks := 0, 0
	if hash == r.hash {
		add := mask &^ r.mask
		r.mask |= add
		joined = popcount(add)
		for i, x := range m.copy.members {
			if !r.frozen && add>>i&1 != 0 && c.now-r.time <= partWindowMs {
				m.count(epoch, x.NodeWallet)
			}
		}
		return "ok " + strconv.Itoa(joined) + " 0"
	}
	if !r.resolved {
		r.other(hash, mask)
	}
	for i, x := range m.copy.members {
		if !r.frozen && mask>>i&1 != 0 && r.orphans>>i&1 == 0 && m.mark(x.NodeWallet, c.now) {
			r.orphans |= 1 << i
			marks++
		}
	}
	if !r.resolved && m.mismatch < 0 && popcount(r.otherAll) >= m.copy.th().T {
		m.mismatch, m.mmA, m.mmB, m.mmSince = int64(id), r.hash, hash, c.now
		if b := r.best(); b >= 0 {
			m.mmB = r.others[b].hash
		}
		return "mismatch"
	}
	return "ok " + strconv.Itoa(joined) + " " + strconv.Itoa(marks)
}

func (r *mintRec) other(hash [32]byte, mask uint64) {
	r.otherAll |= mask
	slot := -1
	for i := range r.others {
		if r.others[i].hash == hash {
			slot = i
		} else {
			r.others[i].mask &^= mask
		}
	}
	if slot < 0 {
		slot = slices.IndexFunc(r.others, func(o otherHash) bool { return o.mask == 0 })
		if slot < 0 && len(r.others) < 2 {
			r.others = append(r.others, otherHash{})
			slot = len(r.others) - 1
		}
		if slot >= 0 {
			r.others[slot].hash = hash
		}
	}
	if slot >= 0 {
		r.others[slot].mask |= mask
	}
}

func (m *mintModel) mark(node [32]byte, now int64) bool {
	o := m.orphanMap[node]
	if o == nil {
		if len(m.orphanMap) >= maxOrphans {
			var victim *[32]byte
			oldest := int64(math.MaxInt64)
			for _, k := range sortedWords(m.orphanMap) {
				x := m.orphanMap[k]
				last := int64(-1)
				if len(x.marks) > 0 {
					last = x.marks[len(x.marks)-1]
				}
				if !x.on && x.live(now) == 0 && last < oldest {
					victim, oldest = &k, last
				}
			}
			if victim == nil {
				return false
			}
			delete(m.orphanMap, *victim)
		}
		o = &orphan{}
		m.orphanMap[node] = o
	}
	keep := min(len(o.marks), maxMarks-1)
	o.marks = append(slices.Clone(o.marks[len(o.marks)-keep:]), now)
	return true
}

func (m *mintModel) flagWork(c *callCtx) {
	for _, n := range sortedWords(m.orphanMap) {
		o := m.orphanMap[n]
		live := o.live(c.now)
		if want := live > 3; want != o.on {
			if m.flags.room(n, orphanReason, c.now) {
				m.flags.set(m.end("flags.mint"), c.w.bridge, n, orphanReason, want, c.now)
				o.on = want
			}
		} else if live == 0 && !o.on {
			delete(m.orphanMap, n)
		}
	}
}

// forceConflict is the knob ForceMintConflict: a second hash at T on a kept record.
func (m *mintModel) forceConflict(id uint64, now int64) {
	r := m.recs[id]
	if r == nil {
		panic("sim: no mint record to conflict with")
	}
	mask := uint64(1)<<m.copy.th().T - 1
	hash := r.hash
	hash[0] ^= 1
	r.other(hash, mask)
	m.mismatch, m.mmA, m.mmB, m.mmSince = int64(id), r.hash, hash, now
}

// ---- relay ---------------------------------------------------------------------------------

func (m *mintModel) relay(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	switch f.Type {
	case cert.Decision:
		r := m.receiveDecision(c, f, m.verify(c, f, sigs, 0), false, m)
		m.limitBlock()
		return r
	case cert.VaultView:
		m.relayVaultView(c, f, sigs, 0, &m.view)
		m.limitBlock()
		return "applied"
	}
	throw("state", "type")
	return ""
}

func (m *mintModel) limitBlock() {
	if m.blocked && m.view.withdrawOnly && m.blockLimit < 0 {
		m.blockLimit = int64(m.view.blockedDepositID)
	}
}

var mintKeys = []string{"bridgeFee", "minDeposit", "conversionRate", "conversionMin", "conversionMax", "swapFee",
	"bridgeFeeRate"}

func (m *mintModel) paramAt(i int) *int64 {
	p := &m.p
	return []*int64{&p.bridgeFee, &p.minDeposit, &p.rate, &p.convMin, &p.convMax, &p.swapFee, &p.bridgeFeeRate}[i]
}

func (m *mintModel) fits(i int, v int64) bool {
	switch i {
	case 0:
		return v <= oneUsd && m.p.minDeposit > v
	case 1:
		return v >= 2_000_000 && v <= 1_000_000_000 && v > m.p.bridgeFee
	case 2:
		return v <= 100_000
	case 3:
		return v <= m.p.convMax
	case 4:
		return v >= m.p.convMin && v <= 100_000_000
	}
	return v <= 10_000 // swapFee and bridgeFeeRate
}

func paramIndex(kind uint8, key string) int {
	switch kind {
	case kindMinDeposit:
		return 1
	case kindParam:
		return slices.Index(mintKeys, key)
	}
	return -1
}

func (m *mintModel) risk(_ *callCtx, kind uint8, key, value string) int {
	switch kind {
	case kindBlock:
		return riskNow
	case kindConflict:
		if m.mismatch < 0 || key != strconv.FormatInt(m.mismatch, 10) {
			throw("state", "no conflict")
		}
		if value != hexWord(m.mmA) && value != hexWord(m.mmB) {
			throw("mismatch", "hash")
		}
		return riskNow
	}
	i := paramIndex(kind, key)
	if i < 0 {
		return -1
	}
	v := decimalValue(value)
	if !m.fits(i, v) {
		throw("cap", "%s", mintKeys[i])
	}
	if i == 1 {
		return riskNow
	}
	if v > *m.paramAt(i) {
		return riskRaise
	}
	return riskLower
}

func (m *mintModel) threshold(_ *callCtx, kind uint8, key string, n int) int {
	th := cert.ThresholdsOf(n)
	if kind == kindMinDeposit || key == "minDeposit" {
		return th.TwoThirds
	}
	return th.Majority
}

func (m *mintModel) apply(_ *callCtx, kind uint8, key, value string, _ uint64, executedAt int64) {
	switch kind {
	case kindBlock:
		if !m.blocked {
			m.blocked, m.blockedAt = true, executedAt
		}
	case kindConflict:
		if m.mismatch >= 0 && key == strconv.FormatInt(m.mismatch, 10) {
			if r := m.recs[uint64(m.mismatch)]; r != nil {
				r.otherAll, r.others, r.resolved = 0, nil, true
			}
			m.mismatch, m.mmA, m.mmB = -1, [32]byte{}, [32]byte{}
		}
	default:
		i := paramIndex(kind, key)
		if v := decimalValue(value); m.fits(i, v) {
			*m.paramAt(i) = v
		}
	}
}

// ---- getters -------------------------------------------------------------------------------

func (m *mintModel) certDone(_ *callCtx, t cert.Type, key string) string {
	n, ok := keyNum(key)
	switch t {
	case cert.VaultView:
		return m.view.done(key)
	case cert.Mint:
		return yes(ok && m.done.has(n))
	}
	throw("state", "type")
	return ""
}

func (m *mintModel) params() map[string]string {
	out := map[string]string{}
	for i, k := range mintKeys {
		out[k] = units.CsUSDC(*m.paramAt(i)).String()
	}
	return out
}

func (m *mintModel) state() string {
	t0 := int64(-1)
	if m.linked {
		t0 = m.genesis.t0
	}
	return bar(linkState(m.linked), boolInt(m.blocked), m.blockedAt, m.nonce(), m.blockLimit,
		boolInt(m.mismatch >= 0), t0)
}
