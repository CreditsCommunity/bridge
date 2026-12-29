package sim

import (
	"fmt"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// CsUsdcTally (contracts/credits/src/tally, spec 5.9.2, 7.6, 7.7), its view in tallyview.go: the community voters and
// their attestation, the vote on the applications (VoteOutcome), the hourly digests with their divergence flag, the
// digest participation (source 6) and its own decisions.

const (
	maxVoterSlots  = 1024
	voterChunk     = 64
	staleDays      = 90
	votersUnknown  = -1
	maxRelayVotes  = 64
	keptOutcomes   = 64
	digestKept     = 2
	digestWindow   = 24
	digestMarks    = 3
	digestReason   = 4
	partsKeptTally = 4
)

type voterRec struct {
	used                    bool
	wallet                  [32]byte
	registeredAt            int64
	eligible                int // -1 unknown, 0, 1
	lastPositive, decidedOn int64
}

// voterElem is the voters attestation of one day, by voter slot.
type voterElem struct {
	submitted uint64
	yes, no   map[int]uint64
	decided   map[int]uint8
	chunks    [16]uint64
}

type application struct {
	id        uint64
	voteStart int64
	voted     map[int]bool // voter slots
	relayer   map[[32]byte]bool
	yesVoters int
	no        int
	passedAt  int64
	out       int // 0 open, 1 passed, 2 rejected
}

type digestHash struct {
	hash [32]byte
	mask uint64
}

type digestTally struct {
	accepted int // index, -1 none
	marked   uint64
	hashes   []digestHash
}

func (e *digestTally) find(h [32]byte) int {
	return slices.IndexFunc(e.hashes, func(x digestHash) bool { return x.hash == h })
}

func (e *digestTally) seen() uint64 {
	s := e.marked
	for _, h := range e.hashes {
		s |= h.mask
	}
	return s
}

type tallyModel struct {
	base
	mirror    mirrorT
	statusWin seqWin
	flags     flagTable

	voters []voterRec
	elec   map[uint64]*voterElem

	apps [mirrorSize]*application
	hist []string

	digests map[uint64]*digestTally
	top     [mirrorSize]int64
	marks   [mirrorSize]uint32

	lastHour  int64
	ep        [2]int64
	done, exp [2][mirrorSize]uint64
	closed    map[uint64]string

	versions versionSet
	blocked  bool
	subjects map[string]uint64
	late     []uint64
}

func newTally() *tallyModel {
	return &tallyModel{
		base: base{target: cert.TargetTally, ends: ends("sets", "statuses", ">flags.tally", ">voteOutcomes",
			">participation.tally", "decisions.tally")},
		flags: flagTable{source: cert.TargetTally}, elec: map[uint64]*voterElem{}, digests: map[uint64]*digestTally{},
		lastHour: -1, ep: [2]int64{-1, -1}, closed: map[uint64]string{}, versions: versionSet{},
		subjects: map[string]uint64{},
	}
}

func (m *tallyModel) opened(c *callCtx, _ uint64) {
	for _, v := range c.w.versions {
		m.versions[v] = permanent
	}
}

func (m *tallyModel) setApplied(*callCtx) {}

func (m *tallyModel) begin(c *callCtx) {
	m.snapshot(c.now, m.nonce())
	today := c.now / dayMs
	m.pruneElections(today)
	m.evictStale(today)
	if !m.linked {
		return
	}
	for _, v := range sortedKeys(m.versions) {
		if at := m.versions[v]; at != permanent && c.now >= at+skewMs {
			delete(m.subjects, "2:"+v)
			delete(m.subjects, "3:"+v)
			delete(m.versions, v)
		}
	}
	m.settle(c)
	m.flagWork(c)
	m.closeEpochs(c)
	m.expect(c.now)
}

// gate is Tally's row of the state matrix.
func (m *tallyModel) gate(method string) {
	if !m.linked && method != "relay" && method != "registerVoter" {
		throw("state", "closed")
	}
	if m.blocked && method == "voteApplication" {
		throw("blocked", "closed")
	}
}

// ---- voters ----------------------------------------------------------------------------------

func (m *tallyModel) voterSlot(k [32]byte) int {
	return slices.IndexFunc(m.voters, func(v voterRec) bool { return v.used && v.wallet == k })
}

func (m *tallyModel) stale(s int, day int64) bool {
	v := &m.voters[s]
	if !v.used {
		return false
	}
	last := v.lastPositive
	if last < 0 {
		last = v.registeredAt / dayMs
	}
	return last+staleDays <= day
}

// kept is a voter with a vote on an open application or with pending evidence.
func (m *tallyModel) kept(s int) bool {
	for _, a := range m.apps {
		if a != nil && a.voted[s] {
			return true
		}
	}
	for _, e := range m.elec {
		if e.decided[s] == 0 && e.yes[s]|e.no[s] != 0 {
			return true
		}
	}
	return false
}

func (m *tallyModel) pruneElections(today int64) {
	for d := range m.elec {
		if int64(d) < today-1 {
			delete(m.elec, d)
		}
	}
}

func (m *tallyModel) evictStale(today int64) {
	for s := range m.voters {
		if m.stale(s, today) && !m.kept(s) {
			m.voters[s] = voterRec{}
		}
	}
	for len(m.voters) > 0 && !m.voters[len(m.voters)-1].used {
		m.voters = m.voters[:len(m.voters)-1]
	}
}

func (m *tallyModel) register(c *callCtx) uint64 {
	k := c.caller
	if m.voterSlot(k) >= 0 {
		throw("state", "registered")
	}
	slot := slices.IndexFunc(m.voters, func(v voterRec) bool { return !v.used })
	if slot < 0 && len(m.voters) < maxVoterSlots {
		slot = len(m.voters)
		m.voters = append(m.voters, voterRec{})
	}
	if slot < 0 {
		for s := range m.voters {
			if (m.voters[s].eligible == 0 || m.stale(s, c.now/dayMs)) && !m.kept(s) &&
				(slot < 0 || m.voters[s].registeredAt < m.voters[slot].registeredAt) {
				slot = s
			}
		}
		if slot < 0 {
			throw("limit", "voters")
		}
	}
	m.voters[slot] = voterRec{used: true, wallet: k, registeredAt: c.now, eligible: votersUnknown, lastPositive: -1,
		decidedOn: -1}
	for _, e := range m.elec {
		delete(e.yes, slot)
		delete(e.no, slot)
		delete(e.decided, slot)
	}
	return uint64(slot)
}

func (m *tallyModel) eligibleOn(s int, day int64) bool {
	v := &m.voters[s]
	return v.used && v.eligible == 1 && day-v.lastPositive < staleDays
}

// submitVoters is Voters.submit.
func (m *tallyModel) submitVoters(c *callCtx, period uint64, chunk int, payload, version string) string {
	me := m.mirror.slot(c.caller)
	if m.copy.indexOfNode(c.caller) < 0 || me < 0 {
		throw("not relayer", "caller")
	}
	if !m.versions.admitted(version, c.now) {
		throw("version", "not admitted")
	}
	checkPayload(payload)
	today := uint64(c.now / dayMs)
	if period != today && period+1 != today {
		throw("time", "period")
	}
	f := strings.Split(payload, "|")
	if len(f) != 3 || number(f[0]) != uint64(chunk) {
		throw("mismatch", "fields")
	}
	count := number(f[1])
	if count < 1 || count > maxVoterSlots/voterChunk || uint64(chunk) >= count {
		throw("mismatch", "chunk")
	}
	var items []string
	if f[2] != "" {
		items = strings.Split(f[2], ",")
	}
	if len(items) > voterChunk || uint64(chunk) < count-1 && len(items) != voterChunk || len(items) == 0 && count != 1 {
		throw("mismatch", "wallets")
	}
	keys := make([][32]byte, len(items))
	vals := make([]int, len(items))
	for i, it := range items {
		w, v, ok := strings.Cut(it, ":")
		if !ok || v != "1" && v != "0" && v != "u" {
			throw("mismatch", "entry")
		}
		k, good := base58Word(w)
		if !good {
			throw("mismatch", "wallet")
		}
		keys[i] = k
		vals[i] = map[string]int{"1": 1, "0": 0, "u": -1}[v]
	}
	if !sortedKeyList(keys) {
		throw("mismatch", "order")
	}
	m.pruneElections(int64(today))
	e := m.elec[period]
	if e == nil {
		e = &voterElem{yes: map[int]uint64{}, no: map[int]uint64{}, decided: map[int]uint8{}}
		m.elec[period] = e
	}
	bit := uint64(1) << me
	repeat := e.chunks[chunk]&bit != 0
	var subjects, values []int
	for i, k := range keys {
		s := m.voterSlot(k)
		if s < 0 {
			continue
		}
		yes, no := e.yes[s]&bit != 0, e.no[s]&bit != 0
		want := vals[i]
		if repeat && (want == 1 && !yes || want == 0 && !no || want < 0 && (yes || no)) {
			throw("limit", "submitted")
		}
		if !repeat && (want == 1 && no || want == 0 && yes) {
			throw("mismatch", "opposite")
		}
		subjects, values = append(subjects, s), append(values, want)
	}
	if !repeat {
		e.chunks[chunk] |= bit
		e.submitted |= bit
		for i, s := range subjects {
			switch values[i] {
			case 1:
				e.yes[s] |= bit
			case 0:
				e.no[s] |= bit
			}
		}
	}
	attesters := m.mirror.attesters(m.copy)
	definite, open := 0, 0
	for i, s := range subjects {
		d := e.decided[s]
		if d == 0 {
			yes, no := bits.OnesCount64(e.yes[s]&attesters), bits.OnesCount64(e.no[s]&attesters)
			switch {
			case yes >= m.copy.th().T:
				d = 1
			case 2*no > len(m.copy.members):
				d = 2
			}
			if d != 0 {
				e.decided[s] = d
				if v := &m.voters[s]; int64(period) >= v.decidedOn {
					v.eligible, v.decidedOn = boolInt(d == 1), int64(period)
					if d == 1 && int64(period) > v.lastPositive {
						v.lastPositive = int64(period)
					}
				}
			}
		}
		if values[i] >= 0 {
			definite++
			open += boolInt(d == 0)
		}
	}
	if definite > 0 && open == 0 {
		return "accepted"
	}
	return "pending " + strconv.Itoa(bits.OnesCount64(e.chunks[chunk]&attesters))
}

// ---- the community vote ----------------------------------------------------------------------

func openApp(r *mirrorRec) bool {
	return r != nil && r.status == 0 && r.id >= 0 && r.voteStart != 0 && r.voteEnd != 0
}

func (m *tallyModel) current(s int) bool {
	a, r := m.apps[s], m.mirror.recs[s]
	return a != nil && openApp(r) && a.id == uint64(r.id) && a.voteStart == r.voteStart
}

func appText(a *application) string {
	at := int64(0)
	if a.out == 1 {
		at = a.passedAt
	}
	return fmt.Sprintf("%d|%d|%d|%d", a.id, a.voteStart, boolInt(a.out == 1), at)
}

func (m *tallyModel) retire(s int) {
	if a := m.apps[s]; a.out != 0 {
		m.hist = append(m.hist, appText(a))
		if len(m.hist) > keptOutcomes {
			m.hist = m.hist[1:]
		}
	}
	m.apps[s] = nil
}

// count is {yesRelayers, N, yesTotal, E} of application a (nil: no votes) of record r.
func (m *tallyModel) count(r *mirrorRec, a *application, now int64) (t [4]int) {
	yes := 0
	if a != nil {
		for who, y := range a.relayer {
			yes += boolInt(y && m.copy.indexOfNode(who) >= 0)
		}
	}
	e := len(m.copy.members)
	for s := range m.voters {
		if m.eligibleOn(s, now/dayMs) && m.voters[s].registeredAt < r.voteStart &&
			m.copy.indexOfNode(m.voters[s].wallet) < 0 {
			e++
		}
	}
	total := yes
	if a != nil {
		total += a.yesVoters
	}
	return [4]int{yes, len(m.copy.members), total, e}
}

func need3(n int) int { return max(1, (n+2)/3) }

func passes(t [4]int) bool { return t[0] >= need3(t[1]) && t[2] >= need3(t[3]) }

func (m *tallyModel) decide(c *callCtx, a *application, passed bool) {
	a.out = 2
	if passed {
		a.out = 1
	}
	a.voted, a.relayer = nil, nil
	f := mustFact(cert.NewVoteOutcome(a.id, uint64(a.voteStart), passed, uint64(a.passedAtIf(passed))))
	m.end("voteOutcomes").add(f.Key(), f.StructHash(c.w.bridge))
}

func (a *application) passedAtIf(passed bool) int64 {
	if passed {
		return a.passedAt
	}
	return 0
}

func (m *tallyModel) vote(c *callCtx, id uint64, yes bool) {
	s := m.mirror.slotOfID(id)
	var r *mirrorRec
	if s >= 0 {
		r = m.mirror.recs[s]
	}
	if !openApp(r) {
		throw("state", "no application")
	}
	if m.apps[s] != nil && !m.current(s) {
		m.retire(s)
	}
	a := m.apps[s]
	if a != nil && a.out != 0 {
		throw("state", "decided")
	}
	if c.now >= r.voteEnd {
		throw("time", "vote ended")
	}
	who := c.caller
	if who == r.node {
		throw("vote", "own application")
	}
	v := m.voterSlot(who)
	if a != nil {
		if _, ok := a.relayer[who]; ok || v >= 0 && a.voted[v] {
			throw("vote", "voted")
		}
	}
	member := m.copy.indexOfNode(who) >= 0
	if member && a != nil && len(a.relayer) >= maxRelayVotes {
		throw("limit", "relayer votes")
	}
	if !member && (v < 0 || m.voters[v].registeredAt >= r.voteStart || !m.eligibleOn(v, c.now/dayMs)) {
		throw("vote", "not a voter of this vote")
	}
	if a == nil {
		a = &application{id: id, voteStart: r.voteStart, voted: map[int]bool{}, relayer: map[[32]byte]bool{}}
		m.apps[s] = a
	}
	if member {
		a.relayer[who] = yes
	} else if yes {
		a.yesVoters++
	}
	if v >= 0 {
		a.voted[v] = true
	}
	if !yes {
		a.no++
	}
	if a.passedAt == 0 && passes(m.count(r, a, c.now)) {
		a.passedAt = c.now
		m.decide(c, a, true)
	}
}

// settle is the lazy step of the applications.
func (m *tallyModel) settle(c *callCtx) {
	for s := range mirrorSize {
		r := m.mirror.recs[s]
		if m.apps[s] != nil && !m.current(s) {
			m.retire(s)
		}
		a := m.apps[s]
		if !openApp(r) || a != nil && a.out != 0 {
			continue
		}
		ended := c.now >= r.voteEnd
		switch {
		case a != nil && a.passedAt == 0 && !ended:
			if passes(m.count(r, a, c.now)) {
				a.passedAt = c.now
				m.decide(c, a, true)
			}
		case a != nil && a.passedAt != 0 || ended:
			if a == nil {
				a = &application{id: uint64(r.id), voteStart: r.voteStart}
				m.apps[s] = a
			}
			m.decide(c, a, a.passedAt != 0)
		}
	}
}

func (m *tallyModel) outcome(id uint64) string {
	if s := m.mirror.slotOfID(id); s >= 0 && m.apps[s] != nil && m.apps[s].id == id && m.apps[s].out != 0 {
		return appText(m.apps[s])
	}
	for i := len(m.hist) - 1; i >= 0; i-- {
		if strings.HasPrefix(m.hist[i], strconv.FormatUint(id, 10)+"|") {
			return m.hist[i]
		}
	}
	return ""
}

// ---- digests ---------------------------------------------------------------------------------

// counted are the slots of the Active members of the copy.
func (m *tallyModel) counted() uint64 {
	mask := m.mirror.attesters(m.copy)
	for s, r := range m.mirror.recs {
		if r != nil && r.status != 1 {
			mask &^= 1 << s
		}
	}
	return mask
}

func (m *tallyModel) markSlot(s int, period int64) {
	switch {
	case m.marks[s] == 0:
		m.top[s], m.marks[s] = period, 1
	case period > m.top[s]:
		if d := period - m.top[s]; d >= 32 {
			m.marks[s] = 1
		} else {
			m.marks[s] = m.marks[s]<<d | 1
		}
		m.top[s] = period
	case m.top[s]-period < 32:
		m.marks[s] |= 1 << (m.top[s] - period)
	}
}

func (m *tallyModel) marked(s int, hour int64) (n int) {
	for k := range int64(32) {
		if m.marks[s]>>k&1 != 0 && m.top[s]-k > hour-digestWindow {
			n++
		}
	}
	return n
}

func (m *tallyModel) submitDigest(c *callCtx, period uint64, hash [32]byte, version string) {
	me := m.mirror.slot(c.caller)
	if m.copy.indexOfNode(c.caller) < 0 || me < 0 || m.mirror.recs[me].status != 1 && m.mirror.recs[me].status != 2 {
		throw("not relayer", "caller")
	}
	if !m.versions.admitted(version, c.now) {
		throw("version", "not admitted")
	}
	hour := uint64(c.now / hourMs)
	if period != hour && period+1 != hour {
		throw("time", "a digest is for the current or the previous hour")
	}
	bit := uint64(1) << me
	e := m.digests[period]
	if e == nil {
		if len(m.digests) >= digestKept && period < sortedIDs(m.digests)[0] {
			throw("time", "digest period")
		}
		e = &digestTally{accepted: -1}
	}
	var marks, credit uint64
	i := e.find(hash)
	mine := i >= 0 && e.hashes[i].mask&bit != 0
	if e.accepted >= 0 && i != e.accepted {
		if !mine {
			if e.seen()&bit != 0 {
				throw("limit", "one digest per relayer per period")
			}
			e.marked |= bit
			marks = bit
		}
	} else {
		if !mine {
			if e.seen()&bit != 0 {
				throw("limit", "one digest per relayer per period")
			}
			if i < 0 {
				i = len(e.hashes)
				e.hashes = append(e.hashes, digestHash{hash: hash})
			}
			e.hashes[i].mask |= bit
			credit = bit
		}
		if e.accepted < 0 {
			if bits.OnesCount64(e.hashes[i].mask&m.counted()) < m.copy.th().T {
				credit = 0
			} else {
				e.accepted = i
				var others uint64
				for j, h := range e.hashes {
					if j != i {
						others |= h.mask
					}
				}
				marks = others &^ e.hashes[i].mask &^ e.marked
				e.marked |= marks
				credit = e.hashes[i].mask
			}
		}
	}
	m.digests[period] = e
	for len(m.digests) > digestKept {
		delete(m.digests, sortedIDs(m.digests)[0])
	}
	for ; marks != 0; marks &= marks - 1 {
		m.markSlot(bits.TrailingZeros64(marks), int64(period))
	}
	for v := credit & m.counted(); v != 0; v &= v - 1 {
		m.done[m.bucket(c.now)][bits.TrailingZeros64(v)]++
	}
}

func (m *tallyModel) flagWork(c *callCtx) {
	hour := c.now / hourMs
	wanted := func(s int) bool { return m.mirror.subject(s) && m.marked(s, hour) >= digestMarks }
	for s := range mirrorSize {
		if wanted(s) && m.flags.room(m.mirror.recs[s].node, digestReason, c.now) {
			m.flags.set(m.end("flags.tally"), c.w.bridge, m.mirror.recs[s].node, digestReason, true, c.now)
		}
	}
	m.lowerFlags(c, &m.flags, digestReason, "flags.tally", func(node [32]byte) bool {
		s := m.mirror.slot(node)
		return s >= 0 && wanted(s)
	})
}

// ---- the digests' own participation ----------------------------------------------------------

func (m *tallyModel) epochOf(now int64) int64 {
	if now < m.genesis.t0 {
		return 0
	}
	return (now - m.genesis.t0) / weekMs
}

func (m *tallyModel) bucket(now int64) int {
	e := m.epochOf(now)
	b := int(e & 1)
	if m.ep[b] != e {
		m.ep[b], m.done[b], m.exp[b] = e, [mirrorSize]uint64{}, [mirrorSize]uint64{}
	}
	return b
}

func (m *tallyModel) expect(now int64) {
	hour := now / hourMs
	if hour == m.lastHour {
		return
	}
	m.lastHour = hour
	k := m.bucket(now)
	for v := m.counted(); v != 0; v &= v - 1 {
		m.exp[k][bits.TrailingZeros64(v)]++
	}
}

func (m *tallyModel) closeEpochs(c *callCtx) {
	for range 2 {
		k := 1
		if m.ep[0] >= 0 && (m.ep[1] < 0 || m.ep[0] < m.ep[1]) {
			k = 0
		}
		e := m.ep[k]
		if e < 0 || m.genesis.t0+(e+1)*weekMs+attestPartMs > c.now {
			return
		}
		var entries []cert.PartEntry
		expected := uint64(0)
		for _, x := range m.copy.members {
			if s := m.mirror.slot(x.NodeWallet); s >= 0 && m.exp[k][s] > 0 {
				entries = append(entries, cert.PartEntry{NodeWallet: x.NodeWallet, Done: min(m.done[k][s], m.exp[k][s]),
					Expected: m.exp[k][s]})
				expected += m.exp[k][s]
			}
		}
		m.ep[k] = -1
		if expected > 0 {
			closePart(c, &m.base, m.closed, uint64(e), cert.TargetTally, "participation.tally", entries, partsKeptTally)
		}
	}
}

// ---- relay ---------------------------------------------------------------------------------

func (m *tallyModel) free(s int) {
	bit := ^(uint64(1) << s)
	for _, e := range m.elec {
		e.submitted &= bit
		for i := range e.chunks {
			e.chunks[i] &= bit
		}
		for k := range e.yes {
			e.yes[k] &= bit
		}
		for k := range e.no {
			e.no[k] &= bit
		}
	}
	m.top[s], m.marks[s] = 0, 0
	for _, e := range m.digests {
		e.marked &= bit
		var acc [32]byte
		if e.accepted >= 0 {
			acc = e.hashes[e.accepted].hash
		}
		for j := len(e.hashes) - 1; j >= 0; j-- {
			e.hashes[j].mask &= bit
			if e.hashes[j].mask == 0 && !(e.accepted >= 0 && e.hashes[j].hash == acc) {
				e.hashes = slices.Delete(e.hashes, j, j+1)
			}
		}
		if e.accepted >= 0 {
			e.accepted = e.find(acc)
		}
	}
	for k := range 2 {
		m.done[k][s], m.exp[k][s] = 0, 0
	}
}

func (m *tallyModel) relay(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	switch f.Type {
	case cert.Decision:
		return m.decision(c, f, sigs)
	case cert.RelayerStatus:
		return m.mirror.relayStatus(c, &m.base, &m.statusWin, f, sigs, m.free, nil)
	}
	throw("state", "type")
	return ""
}

// decision is TallyGate.receive: admitVersion, retireVersion and block, a majority, at once.
func (m *tallyModel) decision(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	mask := m.verify(c, f, sigs, 0)
	executedAt := int64(num(f, 5))
	if executedAt > c.now+skewMs {
		throw("time", "executedAt")
	}
	kind := num(f, 1)
	key, value, _ := strings.Cut(f.Payload, "|")
	sk := strconv.FormatUint(kind, 10) + ":" + key
	version := kind == 2 || kind == 3
	last, known := m.subjects[sk]
	if version && !known && executedAt <= c.now-retireMs {
		throw("done", "seq")
	}
	need(mask, m.copy.th().Majority)
	seq := num(f, 2)
	if known && seq <= last {
		throw("done", "decision seq not newer")
	}
	if !version && kind != kindBlock {
		throw("state", "decision key not held")
	}
	if version {
		m.versions.risk(uint8(kind), key, value)
	}
	if !known && len(m.subjects) >= 2*maxRegVersions+2 {
		throw("limit", "too many subjects")
	}
	m.subjects[sk] = seq
	if kind == kindBlock {
		m.blocked = true
	} else {
		m.versions.apply(uint8(kind), key, c.now)
	}
	m.countDecision(c, f)
	return "applied"
}

// countDecision counts an applied decision on the decisions channel, once per proposal id.
func (b *base) countDecision(c *callCtx, f cert.Fact) {
	pid := num(f, 0)
	if !b.decWin.first(pid) {
		b.late = append(b.late, pid)
		if len(b.late) > 16 {
			b.late = b.late[1:]
		}
		return
	}
	for _, e := range b.ends {
		if strings.HasPrefix(e.name, "decisions.") {
			e.add(f.Key(), f.StructHash(c.w.bridge))
		}
	}
}

// ---- getters ---------------------------------------------------------------------------------

func (m *tallyModel) certDone(_ *callCtx, t cert.Type, key string) string {
	switch t {
	case cert.RelayerStatus:
		return m.mirror.statusDone(&m.statusWin, key)
	case cert.Participation:
		a, b, ok := strings.Cut(key, ":")
		e, good := keyNum(a)
		_, have := m.closed[e]
		return yes(ok && good && b == "6" && have)
	}
	throw("state", "type")
	return ""
}

func (m *tallyModel) params() map[string]string {
	return map[string]string{"blocked": strconv.Itoa(boolInt(m.blocked)), "versions": strings.Join(sortedKeys(m.versions), ",")}
}

func (m *tallyModel) state() string {
	n, t := 0, 0
	if m.linked {
		n, t = len(m.copy.members), m.copy.th().T
	}
	voters := 0
	for _, v := range m.voters {
		voters += boolInt(v.used)
	}
	return bar(linkState(m.linked), m.nonce(), n, t, m.mirror.count(), voters, boolInt(m.blocked))
}
