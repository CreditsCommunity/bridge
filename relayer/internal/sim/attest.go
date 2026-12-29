package sim

import (
	"math/big"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// CsUsdcAttest (contracts/credits/src/attest, spec 5.9.1), its view in attestview.go: the conditions of every relayer
// and the participation reports of the trusted wallets, ConditionsDay, the conditions flag, the participation of each
// epoch and the decisions (versions, delegation parameters, block).

const (
	maxHashesPerKey = 4
	slotOpen        = 0
	slotAccepted    = 1
	slotDone        = 2

	trustWindow     = 30
	trustMinDays    = 20
	maxTrusted      = 1024
	reportChunk     = 64
	maxReportList   = 128
	maxBodies       = 8
	condFailDays    = 30
	condReason      = 2
	attestKept      = 4
	maxAttestEpochs = 2
	attestPartMs    = 10 * 60 * 1000

	minDelegation = 500_000_000_000
	maxDelegation = 100_000_000_000_000
	maxShare      = 1_000_000
)

type exactKey struct {
	day   uint64
	chunk int
}

type hashEntry struct {
	hash  [32]byte
	mask  uint64
	state int
	info  []byte
}

type exactTally struct {
	hashes  []*hashEntry
	evicted uint64
}

func (t *exactTally) seen() (s uint64) {
	for _, h := range t.hashes {
		s |= h.mask
	}
	return s
}

func (t *exactTally) find(h [32]byte) *hashEntry {
	for _, e := range t.hashes {
		if e.hash == h {
			return e
		}
	}
	return nil
}

type elemTally struct {
	submitted uint64
	yes, no   [mirrorSize][4]uint64
	decided   [mirrorSize][4]uint8 // 0 open, 1 yes, 2 no
}

type trustT struct {
	recent     map[[32]byte]uint32
	reportDays uint32
	baseDay    uint64
}

func movedBits(b uint32, from, to uint64) uint32 {
	if to <= from {
		return b
	}
	if to-from >= trustWindow {
		return 0
	}
	return b << (to - from) & (1<<trustWindow - 1)
}

func (t *trustT) base(today uint64) uint64 { return max(today, t.baseDay) }

func (t *trustT) accept(day uint64, keys [][32]byte, today uint64) {
	b0 := t.base(today)
	if day >= b0 || day+trustWindow < b0 {
		throw("time", "day")
	}
	if today > t.baseDay {
		for _, k := range sortedWords(t.recent) {
			if t.recent[k] = movedBits(t.recent[k], t.baseDay, today); t.recent[k] == 0 {
				delete(t.recent, k)
			}
		}
		t.reportDays = movedBits(t.reportDays, t.baseDay, today)
		t.baseDay = today
	}
	bit := uint32(1) << (t.baseDay - 1 - day)
	fresh := 0
	for _, k := range keys {
		if _, ok := t.recent[k]; !ok {
			fresh++
		}
	}
	if len(t.recent)+fresh > maxTrusted {
		throw("limit", "wallets")
	}
	t.reportDays |= bit
	if t.recent == nil {
		t.recent = map[[32]byte]uint32{}
	}
	for _, k := range keys {
		t.recent[k] |= bit
	}
}

func (t *trustT) state(k [32]byte, today uint64) (trusted, days, reports int) {
	days = bits.OnesCount32(movedBits(t.recent[k], t.baseDay, t.base(today)))
	reports = bits.OnesCount32(movedBits(t.reportDays, t.baseDay, t.base(today)))
	switch {
	case days > 0:
		return 1, days, reports
	case reports >= trustMinDays:
		return 0, days, reports
	}
	return -1, days, reports
}

func (t *trustT) days(today uint64) (out []uint64) {
	b := t.base(today)
	v := movedBits(t.reportDays, t.baseDay, b)
	for i := trustWindow - 1; i >= 0; i-- {
		if v>>i&1 != 0 {
			out = append(out, b-1-uint64(i))
		}
	}
	return out
}

// versionSet is the admitted versions of a target: a version -> when it retires.
type versionSet map[string]int64

func (v versionSet) admitted(s string, now int64) bool {
	at, ok := v[s]
	return ok && now < at
}

func (v versionSet) prune(now int64) {
	for _, k := range sortedKeys(v) {
		if at := v[k]; at != permanent && now >= at+skewMs {
			delete(v, k)
		}
	}
}

func versionKey(s string) {
	ok := s != "" && len(s) <= 80
	for i := 0; ok && i < len(s); i++ {
		ok = s[i] > 0x20 && s[i] < 0x7f
	}
	if !ok {
		throw("version", "1-80 printable characters")
	}
}

// risk is the risk of admitVersion (2) and retireVersion (3).
func (v versionSet) risk(kind uint8, key, value string) int {
	versionKey(key)
	if value != "" {
		throw("mismatch", "value")
	}
	at, ok := v[key]
	if kind == 2 && ok && at == permanent || kind == 3 && (!ok || at != permanent) {
		throw("state", "version")
	}
	if kind == 2 && !ok && len(v) >= maxRegVersions {
		throw("limit", "versions")
	}
	return riskNow
}

func (v versionSet) apply(kind uint8, key string, now int64) {
	v[key] = permanent
	if kind == 3 {
		v[key] = now + retireMs
	}
}

type attestOutputs struct {
	lastDay, lastExpect uint64
	days                map[uint64]string
	open                map[uint64]map[[32]byte]*[3]int64 // done, expected, penalty
	closed              map[uint64]string
}

type attestModel struct {
	base
	mirror                             mirrorT
	statusWin                          seqWin
	flags                              flagTable
	exact                              map[exactKey]*exactTally
	elems                              map[uint64]*elemTally
	okSince, failSince                 [mirrorSize]int64
	acceptedDay                        [mirrorSize]uint64
	failDays, diverge, penal           [mirrorSize]int
	condDay, repDay                    [mirrorSize]uint64
	trust                              trustT
	versions                           versionSet
	blocked                            bool
	delegationMin, minDonors, donorMax int64
	out                                attestOutputs
}

func newAttest() *attestModel {
	return &attestModel{
		base: base{target: cert.TargetAttest, ends: ends("sets", "statuses", ">flags.attest", ">conditionsDays",
			">participation.attest", "decisions.attest")},
		flags: flagTable{source: cert.TargetAttest}, exact: map[exactKey]*exactTally{}, elems: map[uint64]*elemTally{},
		versions: versionSet{}, delegationMin: minDelegation, minDonors: 1, donorMax: maxShare,
		out: attestOutputs{days: map[uint64]string{}, open: map[uint64]map[[32]byte]*[3]int64{},
			closed: map[uint64]string{}},
	}
}

func (m *attestModel) opened(c *callCtx, _ uint64) {
	for _, v := range c.w.versions {
		m.versions[v] = permanent
	}
}

func (m *attestModel) setApplied(*callCtx) {}

func (m *attestModel) begin(c *callCtx) {
	m.snapshot(c.now, m.nonce())
	if !m.linked {
		return
	}
	today := uint64(c.now / dayMs)
	m.versions.prune(c.now)
	m.dec.runDue(c, false, m)
	m.closeParts(c) // first: it makes room for the epoch of now
	m.expectDay(today, c.now)
	m.conditionsDay(c, today)
	m.flagWork(c)
}

// ---- attest --------------------------------------------------------------------------------

func (m *attestModel) member(c *callCtx) int {
	s := m.mirror.slot(c.caller)
	if m.copy.indexOfNode(c.caller) < 0 || s < 0 {
		throw("not relayer", "caller")
	}
	return s
}

func checkPayload(payload string) {
	ok := payload != "" && len(payload) <= 4096
	for i := 0; ok && i < len(payload); i++ {
		ok = payload[i] > 0x20 && payload[i] < 0x7f
	}
	if !ok {
		throw("mismatch", "payload")
	}
}

func (m *attestModel) attest(c *callCtx, period uint64, kind, payload, version string) string {
	if kind != "conditions" && kind != "participation" {
		throw("mismatch", "kind")
	}
	me := m.member(c)
	if !m.versions.admitted(version, c.now) {
		throw("version", "not admitted")
	}
	checkPayload(payload)
	today := uint64(c.now / dayMs)
	cond := kind == "conditions"
	var r string
	if cond {
		r = m.conditions(me, period, payload, today)
	} else {
		r = m.participation(me, period, payload, today)
	}
	want := today
	if !cond {
		want--
	}
	if r != "evicted" && period == want {
		m.creditPart(me, cond, period, c.now)
	}
	m.penalize(c.now)
	return r
}

// number is a canonical decimal of 1 to 18 digits.
func number(s string) uint64 {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || len(s) > 18 || s != strconv.FormatUint(n, 10) {
		throw("mismatch", "a decimal number")
	}
	return n
}

func (m *attestModel) accepted(votes uint64, positive bool) bool {
	n := bits.OnesCount64(votes & m.mirror.attesters(m.copy))
	if positive {
		return n >= m.copy.th().T
	}
	return 2*n > len(m.copy.members)
}

func (m *attestModel) differs(day uint64, slot, subject, k int) bool {
	e := m.elems[day]
	if e == nil {
		return false
	}
	bit := uint64(1) << slot
	return e.decided[subject][k] == 1 && e.no[subject][k]&bit != 0 ||
		e.decided[subject][k] == 2 && e.yes[subject][k]&bit != 0
}

// diverged counts one divergence per pair of consecutive days for each slot of mask.
func (m *attestModel) diverged(mask, day uint64, subject, k int) {
	for ; mask != 0; mask &= mask - 1 {
		slot := bits.TrailingZeros64(mask)
		n := boolInt(m.differs(day-1, slot, subject, k)) + boolInt(m.differs(day+1, slot, subject, k))
		m.diverge[slot] += n
		m.penal[slot] += n
	}
}

func (m *attestModel) removeElemsBefore(min uint64) {
	for d := range m.elems {
		if d < min {
			delete(m.elems, d)
		}
	}
}

func (m *attestModel) conditions(me int, day uint64, payload string, today uint64) string {
	if day != today && day+1 != today {
		throw("time", "period")
	}
	items := strings.Split(payload, ",")
	if len(items) > mirrorSize {
		throw("limit", "entries")
	}
	subjects := make([]int, len(items))
	values := make([][4]int, len(items))
	prev := -1
	for i, it := range items {
		id, v, ok := strings.Cut(it, ":")
		if !ok || len(v) != 4 {
			throw("mismatch", "entry")
		}
		n := number(id)
		if int(n) <= prev {
			throw("mismatch", "order")
		}
		prev = int(n)
		s := m.mirror.slotOfID(n)
		if s < 0 || !m.mirror.subject(s) {
			throw("mismatch", "subject")
		}
		for k := range 4 {
			switch v[k] {
			case '1':
				values[i][k] = 1
			case '0':
				values[i][k] = 0
			case 'u':
				values[i][k] = -1
			default:
				throw("mismatch", "value")
			}
			if s == me && values[i][k] >= 0 {
				throw("mismatch", "own entry")
			}
		}
		subjects[i] = s
	}
	m.removeElemsBefore(today - 1)
	bit := uint64(1) << me
	e := m.elems[day]
	resend := false
	if e != nil && e.submitted&bit != 0 {
		var want [mirrorSize][4]int
		for s := range want {
			want[s] = [4]int{-1, -1, -1, -1}
		}
		for i, s := range subjects {
			want[s] = values[i]
		}
		for s := range want {
			for k := range 4 {
				have := -1
				if e.yes[s][k]&bit != 0 {
					have = 1
				} else if e.no[s][k]&bit != 0 {
					have = 0
				}
				if have != want[s][k] {
					throw("limit", "submitted")
				}
			}
		}
		resend = true
	}
	if !resend {
		if e == nil {
			if len(m.elems) >= 2 {
				old := sortedIDs(m.elems)[0]
				if day < old {
					throw("time", "period")
				}
				delete(m.elems, old)
			}
			e = &elemTally{}
			m.elems[day] = e
		}
		e.submitted |= bit
		for i, s := range subjects {
			for k := range 4 {
				switch values[i][k] {
				case 1:
					e.yes[s][k] |= bit
				case 0:
					e.no[s][k] |= bit
				}
			}
		}
	}
	definite, open := 0, 0
	attesters := m.mirror.attesters(m.copy)
	for i, s := range subjects {
		changed := false
		for k := range 4 {
			d := e.decided[s][k]
			if d == 0 {
				switch {
				case m.accepted(e.yes[s][k], true):
					d = 1
				case m.accepted(e.no[s][k], false):
					d = 2
				}
				if d != 0 {
					e.decided[s][k], changed = d, true
					lost := e.yes[s][k]
					if d == 1 {
						lost = e.no[s][k]
					}
					m.diverged(lost&attesters, day, s, k)
				}
			} else if !resend && m.differs(day, me, s, k) {
				m.diverged(bit&attesters, day, s, k)
			}
			if values[i][k] >= 0 {
				definite++
				open += boolInt(d == 0)
			}
		}
		if changed {
			m.run(s, day)
		}
	}
	if definite > 0 && open == 0 {
		return "accepted"
	}
	return "pending " + strconv.Itoa(bits.OnesCount64(e.submitted&attesters))
}

// run updates the ok and fail runs of subject s after a decision about day.
func (m *attestModel) run(s int, day uint64) {
	ok, fail := 0, false
	for _, d := range m.elems[day].decided[s] {
		ok += boolInt(d == 1)
		fail = fail || d == 2
	}
	if !fail && ok < 4 || day < m.acceptedDay[s] {
		return
	}
	if fail {
		if m.failSince[s] == 0 {
			m.failSince[s], m.failDays[s] = int64(day)*dayMs, 1
		} else if day > m.acceptedDay[s] {
			m.failDays[s]++
		}
		m.okSince[s] = 0
	} else {
		if m.okSince[s] == 0 {
			m.okSince[s] = int64(day) * dayMs
		}
		m.failSince[s], m.failDays[s] = 0, 0
	}
	m.acceptedDay[s] = day
}

// text is the decided values of subject s on day.
func (m *attestModel) text(s int, day uint64) (out [4]cert.Tri) {
	if e := m.elems[day]; e != nil && s >= 0 {
		for k, d := range e.decided[s] {
			out[k] = [3]cert.Tri{cert.Unknown, cert.True, cert.False}[d]
		}
	}
	return out
}

// ---- participation reports -------------------------------------------------------------------

func sortedKeyList(keys [][32]byte) bool {
	return slices.IsSortedFunc(keys, func(a, b [32]byte) int { return slices.Compare(a[:], b[:]) }) &&
		len(slices.Compact(slices.Clone(keys))) == len(keys)
}

func keysHash(keys [][32]byte) [32]byte {
	var all []byte
	for _, k := range keys {
		all = append(all, k[:]...)
	}
	return crypto.Keccak256Hash(all)
}

// room makes room in the exact tallies for a new day: at most 30 days.
func (m *attestModel) roomForDay(day uint64) {
	seen := map[uint64]bool{}
	for k := range m.exact {
		seen[k.day] = true
	}
	if !seen[day] && len(seen) >= trustWindow {
		throw("limit", "periods")
	}
}

func (m *attestModel) submitExact(day uint64, chunk int, hash [32]byte, slot int) *hashEntry {
	bit := uint64(1) << slot
	k := exactKey{day, chunk}
	t := m.exact[k]
	var h *hashEntry
	if t != nil {
		h = t.find(hash)
		if t.seen()&bit != 0 {
			if h != nil && h.mask&bit != 0 {
				return h
			}
			throw("limit", "submitted")
		}
		if h == nil && t.evicted&bit != 0 {
			return nil
		}
	}
	victim := -1
	if h == nil && t != nil && len(t.hashes) >= maxHashesPerKey {
		counted, low := m.mirror.attesters(m.copy), 65
		for i, e := range t.hashes {
			if n := bits.OnesCount64(e.mask & counted); e.state == slotOpen && n <= low {
				victim, low = i, n
			}
		}
		if victim < 0 {
			throw("limit", "accepted")
		}
	}
	if t == nil {
		m.roomForDay(day)
		t = &exactTally{}
		m.exact[k] = t
	}
	if h == nil {
		if victim >= 0 {
			t.evicted |= t.hashes[victim].mask
			t.hashes = slices.Delete(t.hashes, victim, victim+1)
		}
		h = &hashEntry{hash: hash}
		t.hashes = append(t.hashes, h)
	}
	h.mask |= bit
	return h
}

func (m *attestModel) participation(me int, period uint64, payload string, today uint64) string {
	f := strings.Split(payload, "|")
	if len(f) != 5 {
		throw("mismatch", "fields")
	}
	day := number(f[0])
	if day != period {
		throw("mismatch", "day")
	}
	chunk, count := int(min(number(f[1]), 99)), int(min(number(f[2]), 99))
	if count < 1 || count > maxReportList/reportChunk || chunk >= count {
		throw("mismatch", "chunk")
	}
	listHash, ok := hexWord32(f[3])
	if !ok {
		throw("mismatch", "listHash")
	}
	var ws []string
	if f[4] != "" {
		ws = strings.Split(f[4], ",")
	}
	if len(ws) > reportChunk || chunk < count-1 && len(ws) != reportChunk || len(ws) == 0 && count != 1 {
		throw("mismatch", "wallets")
	}
	keys := make([][32]byte, len(ws))
	for i, w := range ws {
		k, ok := base58Word(w)
		if !ok {
			throw("address", "wallet")
		}
		keys[i] = k
	}
	if !sortedKeyList(keys) {
		throw("mismatch", "order")
	}
	if day >= today || day+trustWindow < today {
		throw("time", "day")
	}
	if count == 1 && keysHash(keys) != listHash {
		throw("mismatch", "listHash")
	}
	for k := range m.exact {
		if k.day+trustWindow < today {
			delete(m.exact, k)
		}
	}
	h := m.submitExact(day, chunk, crypto.Keccak256Hash([]byte(payload)), me)
	if h == nil {
		return "evicted"
	}
	if h.state != slotOpen {
		return "accepted"
	}
	if !m.accepted(h.mask, true) {
		return "pending " + strconv.Itoa(bits.OnesCount64(h.mask&m.mirror.attesters(m.copy)))
	}
	head := append(slices.Clone(listHash[:]), byte(count))
	if count == 1 {
		m.trust.accept(day, keys, today)
		h.state, h.info = slotDone, head
		return "accepted"
	}
	candidate := false
	if o := m.exact[exactKey{day, 1 - chunk}]; o != nil {
		for _, e := range o.hashes {
			if e.state != slotAccepted || !slices.Equal(e.info[:33], head) {
				continue
			}
			candidate = true
			var theirs [][32]byte
			for b := e.info[33:]; len(b) > 0; b = b[32:] {
				theirs = append(theirs, [32]byte(b[:32]))
			}
			all := append(slices.Clone(keys), theirs...)
			if chunk != 0 {
				all = append(theirs, keys...)
			}
			if sortedKeyList(all) && keysHash(all) == listHash {
				m.trust.accept(day, all, today)
				h.state, h.info = slotDone, head
				e.state, e.info = slotDone, head
				return "accepted"
			}
		}
	}
	if candidate {
		throw("mismatch", "chunks")
	}
	waiting := 0
	for _, t := range m.exact {
		for _, e := range t.hashes {
			waiting += boolInt(e.state == slotAccepted)
		}
	}
	if waiting >= maxBodies {
		throw("limit", "bodies")
	}
	h.state, h.info = slotAccepted, head
	for _, k := range keys {
		h.info = append(h.info, k[:]...)
	}
	return "accepted"
}

// ---- outputs ---------------------------------------------------------------------------------

func (m *attestModel) epochOf(now int64) uint64 {
	if now < m.genesis.t0 {
		return 0
	}
	return uint64((now - m.genesis.t0) / weekMs)
}

func (m *attestModel) entry(e uint64, node [32]byte) *[3]int64 {
	p := m.out.open[e]
	if p == nil {
		if len(m.out.open) >= maxAttestEpochs {
			return nil
		}
		p = map[[32]byte]*[3]int64{}
		m.out.open[e] = p
	}
	w := p[node]
	if w == nil && len(p) < 64 {
		w = &[3]int64{}
		p[node] = w
	}
	return w
}

// expectDay adds 2 expected for each member at the first call of a UTC day.
func (m *attestModel) expectDay(today uint64, now int64) {
	if today <= m.out.lastExpect {
		return
	}
	m.out.lastExpect = today
	for _, x := range m.copy.members {
		if w := m.entry(m.epochOf(now), x.NodeWallet); w != nil {
			w[1] += 2
		}
	}
}

func (m *attestModel) creditPart(s int, cond bool, day uint64, now int64) {
	a := &m.repDay
	if cond {
		a = &m.condDay
	}
	if a[s] >= day {
		return
	}
	a[s] = day
	if w := m.entry(m.epochOf(now), m.mirror.recs[s].node); w != nil {
		w[0]++
	}
}

func (m *attestModel) penalize(now int64) {
	for s := range mirrorSize {
		if m.penal[s] == 0 {
			continue
		}
		if r := m.mirror.recs[s]; r != nil {
			if w := m.entry(m.epochOf(now), r.node); w != nil {
				w[2] += int64(m.penal[s])
			}
		}
		m.penal[s] = 0
	}
}

// conditionsDay records the relayers with all four true of each ended day not yet recorded.
func (m *attestModel) conditionsDay(c *callCtx, today uint64) {
	for _, d := range sortedIDs(m.elems) {
		if d >= today || d <= m.out.lastDay {
			continue
		}
		var ids []uint64
		for s := range mirrorSize {
			ok := 0
			for _, v := range m.elems[d].decided[s] {
				ok += boolInt(v == 1)
			}
			if ok == 4 && m.mirror.subject(s) && m.mirror.recs[s].id >= 0 {
				ids = append(ids, uint64(m.mirror.recs[s].id))
			}
		}
		m.out.lastDay = d
		if len(ids) == 0 {
			continue
		}
		f := mustFact(cert.NewConditionsDay(d, ids))
		m.end("conditionsDays").add(f.Key(), f.StructHash(c.w.bridge))
		m.out.days[d] = f.FieldsText() + "|" + f.Payload
		if len(m.out.days) > attestKept {
			delete(m.out.days, sortedIDs(m.out.days)[0])
		}
	}
}

func (m *attestModel) closeParts(c *callCtx) {
	for len(m.out.open) > 0 {
		e := sortedIDs(m.out.open)[0]
		if m.genesis.t0+int64(e+1)*weekMs+attestPartMs > c.now {
			return
		}
		p := m.out.open[e]
		delete(m.out.open, e)
		var entries []cert.PartEntry
		seen := map[[32]byte]bool{}
		expected := int64(0)
		add := func(k [32]byte) {
			if w := p[k]; w != nil && len(seen) < 64 && !seen[k] {
				seen[k] = true
				expected += w[1]
				entries = append(entries, cert.PartEntry{NodeWallet: k, Done: uint64(max(0, w[0]-w[2])), Expected: uint64(w[1])})
			}
		}
		for _, x := range m.copy.members {
			add(x.NodeWallet)
		}
		others := map[string][32]byte{}
		for k := range p {
			others[b58(k)] = k
		}
		for _, s := range sortedKeys(others) {
			add(others[s])
		}
		if expected > 0 {
			closePart(c, &m.base, m.out.closed, e, cert.TargetAttest, "participation.attest", entries, attestKept)
		}
	}
}

// closePart records the Participation of a source for epoch e.
func closePart(c *callCtx, b *base, closed map[uint64]string, e uint64, source cert.Target, channel string,
	entries []cert.PartEntry, kept int) {
	f := mustFact(cert.NewParticipation(e, source, entries))
	b.end(channel).add(f.Key(), f.StructHash(c.w.bridge))
	closed[e] = f.FieldsText() + "|" + f.Payload
	if len(closed) > kept {
		delete(closed, sortedIDs(closed)[0])
	}
}

func (m *attestModel) flagWork(c *callCtx) {
	wanted := func(s int) bool { return m.mirror.subject(s) && m.failDays[s] >= condFailDays }
	for s := range mirrorSize {
		if wanted(s) && m.flags.room(m.mirror.recs[s].node, condReason, c.now) {
			m.flags.set(m.end("flags.attest"), c.w.bridge, m.mirror.recs[s].node, condReason, true, c.now)
		}
	}
	m.lowerFlags(c, &m.flags, condReason, "flags.attest", func(node [32]byte) bool {
		s := m.mirror.slot(node)
		return s >= 0 && wanted(s)
	})
}

// lowerFlags turns off each raised flag of reason that is no longer wanted.
func (b *base) lowerFlags(c *callCtx, f *flagTable, reason uint8, channel string, wanted func(node [32]byte) bool) {
	keys := make([]flagKey, 0, len(f.entries))
	for k, e := range f.entries {
		if e.on && k.reason == reason {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, compareFlagKeys)
	for _, k := range keys {
		if !wanted(k.node) {
			f.set(b.end(channel), c.w.bridge, k.node, reason, false, c.now)
		}
	}
}

// ---- relay ---------------------------------------------------------------------------------

func (m *attestModel) free(s int) {
	bit := ^(uint64(1) << s)
	for _, t := range m.exact {
		t.evicted &= bit
		for _, h := range t.hashes {
			h.mask &= bit
		}
	}
	for _, e := range m.elems {
		e.submitted &= bit
		for i := range mirrorSize {
			for k := range 4 {
				e.yes[i][k] &= bit
				e.no[i][k] &= bit
			}
		}
	}
	m.diverge[s], m.penal[s], m.condDay[s], m.repDay[s] = 0, 0, 0, 0
	m.reset(s)
}

// reset drops the subject state of slot s: a new life of the record.
func (m *attestModel) reset(s int) {
	for _, e := range m.elems {
		e.yes[s], e.no[s], e.decided[s] = [4]uint64{}, [4]uint64{}, [4]uint8{}
	}
	m.okSince[s], m.failSince[s], m.acceptedDay[s], m.failDays[s] = 0, 0, 0, 0
}

func (m *attestModel) relay(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	switch f.Type {
	case cert.Decision:
		return m.receiveDecision(c, f, m.verify(c, f, sigs, 0), false, m)
	case cert.RelayerStatus:
		return m.mirror.relayStatus(c, &m.base, &m.statusWin, f, sigs, m.free, m.reset)
	}
	throw("state", "type")
	return ""
}

// ---- decisions -----------------------------------------------------------------------------

var attestKeys = []string{"delegationMin", "minDonors", "maxDonorShare"}

func (m *attestModel) param(key string) *int64 {
	switch key {
	case "delegationMin":
		return &m.delegationMin
	case "minDonors":
		return &m.minDonors
	case "maxDonorShare":
		return &m.donorMax
	}
	return nil
}

func attestValue(key, v string) int64 {
	if key == "minDonors" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || len(v) > 3 || n < 0 {
			throw("mismatch", "value")
		}
		return n
	}
	x, ok := new(big.Rat).SetString(v)
	if !ok || !decimal6(v) {
		throw("mismatch", "value")
	}
	return x.Mul(x, big.NewRat(1_000_000, 1)).Num().Int64()
}

// decimal6 is a plain decimal of at most 12 and 6 digits.
func decimal6(v string) bool {
	i, frac, dot := strings.Cut(v, ".")
	digits := func(s string, max int) bool {
		return s != "" && len(s) <= max && strings.Trim(s, "0123456789") == ""
	}
	return digits(i, 12) && (!dot || digits(frac, 6))
}

func attestFits(key string, v int64) bool {
	switch key {
	case "delegationMin":
		return v >= minDelegation && v <= maxDelegation
	case "minDonors":
		return v >= 1 && v <= 64
	}
	return v > 0 && v <= maxShare
}

func (m *attestModel) risk(_ *callCtx, kind uint8, key, value string) int {
	switch kind {
	case kindBlock:
		return riskNow
	case 2, 3:
		return m.versions.risk(kind, key, value)
	}
	p := m.param(key)
	if kind != kindParam || p == nil {
		return -1
	}
	v := attestValue(key, value)
	if !attestFits(key, v) {
		throw("cap", "%s", key)
	}
	if key == "maxDonorShare" && v > *p || key != "maxDonorShare" && v < *p {
		return riskRaise
	}
	return riskLower
}

func (m *attestModel) threshold(_ *callCtx, _ uint8, _ string, n int) int {
	return cert.ThresholdsOf(n).Majority
}

func (m *attestModel) apply(c *callCtx, kind uint8, key, value string, _ uint64, _ int64) {
	switch kind {
	case kindBlock:
		m.blocked = true
	case 2, 3:
		m.versions.apply(kind, key, c.now)
	default:
		if v := attestValue(key, value); attestFits(key, v) {
			*m.param(key) = v
		}
	}
}

// ---- getters -------------------------------------------------------------------------------

func (m *attestModel) certDone(_ *callCtx, t cert.Type, key string) string {
	if t == cert.RelayerStatus {
		return m.mirror.statusDone(&m.statusWin, key)
	}
	throw("state", "type")
	return ""
}

func (m *attestModel) params() map[string]string {
	return map[string]string{"delegationMin": units.CS(m.delegationMin).String(),
		"minDonors": strconv.FormatInt(m.minDonors, 10), "maxDonorShare": units.CS(m.donorMax).String(),
		"blocked": strconv.Itoa(boolInt(m.blocked)), "pending": strconv.Itoa(len(m.dec.pending))}
}

func (m *attestModel) state() string {
	n, t := 0, 0
	if m.linked {
		n, t = len(m.copy.members), m.copy.th().T
	}
	return bar(linkState(m.linked), m.nonce(), n, t, m.mirror.count(), boolInt(m.blocked))
}
