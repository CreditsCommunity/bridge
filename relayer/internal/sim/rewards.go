package sim

import (
	"math/big"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// CsUsdcRewards (contracts/credits/src/rewards, spec 5.9.2, 5.9.4), its view in rewardsview.go: the Participation of
// the three sources and the Payees of the last ended epoch, closeAccounting under its budget, the Payout parts, the
// participation flag and ownerShare. An entry's done is clamped to its expected (spec 9.11).

const (
	rewardsWaitMs  = 2 * dayMs
	ppbTotal       = 1_000_000_000
	minPayeePpb    = 1_000_000
	payoutWallets  = 64
	epochsKept     = 4
	lazyBudget     = 50
	rewardsReason  = 1
	rewardsActive  = 1
	minOwnerShare  = 500_000
	maxOwnerShare  = 800_000
	allSourcesMask = 7
)

type payee struct {
	wallet [32]byte
	amount int64
}

type epochIn struct {
	sources int
	part    map[[32]byte]*[2]int64
	payees  map[[32]byte][]payee
}

type rewardsModel struct {
	base
	mirror    mirrorT
	statusWin seqWin
	flags     flagTable

	eps    map[uint64]*epochIn
	closed map[uint64]bool
	joined map[[32]byte]int64

	// the close in progress
	closing      int64
	phase, idx   int
	elig         uint64
	owner        int64
	members      [][32]byte
	curD, curE   [mirrorSize]int64
	prevD, prevE [mirrorSize]int64
	prevEpoch    int64
	wantLow      uint64
	plan         map[[32]byte]uint64
	planEpoch    int64
	eligibleN    int
	emitted      int
	versions     versionSet
	blocked      bool
	ownerPpm     int64
	// shareBefore is ownerShare before the first change of epoch shareEpoch (-1: never changed).
	shareBefore, shareEpoch int64
}

func newRewards() *rewardsModel {
	return &rewardsModel{
		base: base{target: cert.TargetRewards, ends: ends("sets", "statuses", ">flags.rewards", "participation.attest",
			"participation.mint", "participation.tally", ">payouts", "decisions.rewards")},
		flags: flagTable{source: cert.TargetRewards}, eps: map[uint64]*epochIn{}, closed: map[uint64]bool{},
		joined: map[[32]byte]int64{}, closing: -1, prevEpoch: -1, planEpoch: -1, plan: map[[32]byte]uint64{},
		versions: versionSet{}, ownerPpm: minOwnerShare, shareEpoch: -1,
	}
}

func (m *rewardsModel) join(now int64, genesis bool) {
	keep := map[[32]byte]bool{}
	for _, x := range m.copy.members {
		keep[x.NodeWallet] = true
		if _, ok := m.joined[x.NodeWallet]; !ok {
			m.joined[x.NodeWallet] = now
			if genesis {
				m.joined[x.NodeWallet] = 0
			}
		}
	}
	for k := range m.joined {
		if !keep[k] {
			delete(m.joined, k)
		}
	}
}

func (m *rewardsModel) opened(c *callCtx, _ uint64) {
	for _, v := range c.w.versions {
		m.versions[v] = permanent
	}
	m.join(c.now, true)
}

func (m *rewardsModel) setApplied(c *callCtx) { m.join(c.now, false) }

func (m *rewardsModel) epochOf(now int64) int64 {
	if now <= m.genesis.t0 {
		return 0
	}
	return (now - m.genesis.t0) / weekMs
}

// begin is the lazy work; budget is what is left of the call's 50 updates after it.
func (m *rewardsModel) beginBudget(c *callCtx) (budget int) {
	budget = lazyBudget
	if n := len(m.snaps); n == 0 || uint64(c.now/hourMs) > m.snaps[n-1].Period {
		budget--
	}
	m.snapshot(c.now, m.nonce())
	if !m.linked {
		return budget
	}
	m.versions.prune(c.now)
	old, at := m.ownerPpm, c.now
	for _, p := range m.dec.pending {
		if p.kind == kindParam && p.due <= c.now {
			at = p.due // a raise is in force from its due time
		}
	}
	m.dec.runDue(c, false, m)
	m.shareChanged(old, at)
	cur := m.epochOf(c.now)
	for _, e := range sortedIDs(m.eps) {
		if int64(e) < cur-1 && int64(e) != m.closing {
			delete(m.eps, e)
		}
	}
	for e := range m.closed {
		if int64(e) < cur-epochsKept {
			delete(m.closed, e)
		}
	}
	m.flagWork(c, &budget)
	return budget
}

func (m *rewardsModel) begin(c *callCtx) { m.beginBudget(c) }

func (m *rewardsModel) window(e uint64, cur int64) {
	if int64(e) != cur-1 {
		throw("time", "only the last ended epoch")
	}
	if m.closed[e] {
		throw("done", "epoch closed")
	}
	if m.closing >= 0 {
		throw("state", "closing")
	}
}

func (m *rewardsModel) epoch(e uint64) *epochIn {
	x := m.eps[e]
	if x == nil {
		x = &epochIn{part: map[[32]byte]*[2]int64{}, payees: map[[32]byte][]payee{}}
		m.eps[e] = x
	}
	return x
}

func sourceBit(src cert.Target) int {
	switch src {
	case cert.TargetAttest:
		return 1
	case cert.TargetMint:
		return 2
	case cert.TargetTally:
		return 4
	}
	return 0
}

func (m *rewardsModel) participate(c *callCtx, f cert.Fact) {
	src := cert.Target(num(f, 1))
	bit := sourceBit(src)
	if bit == 0 {
		throw("state", "source")
	}
	e := num(f, 0)
	m.window(e, m.epochOf(c.now))
	if old := m.eps[e]; old != nil && old.sources&bit != 0 {
		throw("done", "participation")
	}
	rows := strings.Split(f.Payload, ",")
	if len(rows) > payoutWallets {
		throw("limit", "wallets")
	}
	ep := m.epoch(e)
	ep.sources |= bit
	for _, row := range rows {
		p := strings.Split(row, ":")
		k := key58(p[0])
		done, _ := strconv.ParseInt(p[1], 10, 64)
		expected, _ := strconv.ParseInt(p[2], 10, 64)
		if m.copy.indexOfNode(k) < 0 {
			continue
		}
		w := ep.part[k]
		if w == nil {
			w = &[2]int64{}
			ep.part[k] = w
		}
		w[0] += min(done, expected)
		w[1] += expected
	}
}

func (m *rewardsModel) payees(c *callCtx, f cert.Fact) {
	e := num(f, 0)
	m.window(e, m.epochOf(c.now))
	node := word(f, 1)
	if m.copy.indexOfNode(node) < 0 {
		throw("not relayer", "payees")
	}
	if old := m.eps[e]; old != nil {
		if _, ok := old.payees[node]; ok {
			throw("done", "payees")
		}
	}
	list := []payee{}
	if f.Payload != "" {
		for _, row := range strings.Split(f.Payload, ",") {
			w, a, _ := strings.Cut(row, ":")
			n, _ := strconv.ParseInt(a, 10, 64)
			list = append(list, payee{key58(w), n})
		}
	}
	m.epoch(e).payees[node] = list
}

// eligible is the rule of phase A for one member.
func (m *rewardsModel) eligible(node [32]byte, d, e int64, epoch uint64) bool {
	s := m.mirror.slot(node)
	j, ok := m.joined[node]
	return s >= 0 && m.mirror.recs[s].status == rewardsActive && ok && j <= m.genesis.t0+int64(epoch)*weekMs && 5*d >= 4*e
}

func (m *rewardsModel) awaitsPayees(ep *epochIn, epoch uint64) bool {
	for _, x := range m.copy.members {
		var d, e int64
		if p := ep.part[x.NodeWallet]; p != nil {
			d, e = p[0], p[1]
		}
		if _, sent := ep.payees[x.NodeWallet]; !sent && m.eligible(x.NodeWallet, d, e, epoch) {
			return true
		}
	}
	return false
}

// splitShare is Accounting.split: what csReturn gets (the owner's share and the rounding), then each payee's part; a
// part below the floor is nobody's, and so is the whole rest of a member without a list.
func splitShare(share uint64, ownerPpm int64, amounts []payee, listed bool) (own uint64, parts []uint64) {
	rest := share - share*uint64(ownerPpm)/1_000_000
	own = share - rest
	sum := big.NewInt(0)
	for _, a := range amounts {
		sum.Add(sum, big.NewInt(a.amount))
	}
	exact := uint64(0)
	if !listed {
		exact = rest
	}
	for _, a := range amounts {
		p := new(big.Int).Mul(new(big.Int).SetUint64(rest), big.NewInt(a.amount))
		v := p.Div(p, sum).Uint64()
		exact += v
		if v < minPayeePpb {
			v = 0
		}
		parts = append(parts, v)
	}
	return own + rest - exact, parts
}

// close is closeAccounting under budget b: false ("more") when it ran out.
func (m *rewardsModel) close(c *callCtx, epoch uint64, b int) bool {
	cur := m.epochOf(c.now)
	if m.closed[epoch] {
		throw("done", "epoch closed")
	}
	if int64(epoch) >= cur {
		throw("time", "the epoch has not ended")
	}
	take := func() bool {
		if b <= 0 {
			return false
		}
		b--
		return true
	}
	if m.closing != int64(epoch) {
		ep := m.eps[epoch]
		src := 0
		if ep != nil {
			src = ep.sources
		}
		if int64(epoch) != cur-1 || src == 0 || c.now < m.genesis.t0+int64(epoch+1)*weekMs+rewardsWaitMs &&
			(src != allSourcesMask || m.awaitsPayees(ep, epoch)) {
			throw("time", "not ready")
		}
		if m.closing >= 0 {
			throw("state", "closing")
		}
		if !take() {
			return false
		}
		m.closing, m.phase, m.idx = int64(epoch), 0, 0
		m.members = nil
		for _, x := range m.copy.members {
			m.members = append(m.members, x.NodeWallet)
		}
		m.owner, m.elig, m.eligibleN, m.emitted = m.ownerPpm, 0, 0, 0
		if m.shareEpoch > int64(epoch) {
			m.owner = m.shareBefore // the share in force when the epoch ended
		}
		m.plan, m.planEpoch = map[[32]byte]uint64{}, int64(epoch)
		m.curD, m.curE = [mirrorSize]int64{}, [mirrorSize]int64{}
	}
	ep := m.eps[epoch]
	n := len(m.members)
	if m.phase == 0 {
		for ; m.idx < n; m.idx++ {
			if !take() {
				return false
			}
			node := m.members[m.idx]
			var d, e int64
			if p := ep.part[node]; p != nil {
				d, e = p[0], p[1]
			}
			if s := m.mirror.slot(node); s >= 0 {
				m.curD[s], m.curE[s] = d, e
			}
			if m.eligible(node, d, e, epoch) {
				m.elig |= 1 << m.idx
			}
		}
		m.eligibleN, m.phase, m.idx = bits.OnesCount64(m.elig), 1, 0
	}
	if m.phase == 1 {
		var share uint64
		if m.eligibleN > 0 {
			share = ppbTotal / uint64(m.eligibleN)
		}
		for ; m.idx < n; m.idx++ {
			if m.elig>>m.idx&1 == 0 {
				continue
			}
			if !take() {
				return false
			}
			s := m.mirror.slot(m.members[m.idx])
			if s < 0 {
				continue
			}
			list, listed := ep.payees[m.members[m.idx]]
			own, parts := splitShare(share, m.owner, list, listed)
			if own > 0 {
				m.plan[m.mirror.recs[s].csReturn] += own
			}
			for j, p := range parts {
				if p > 0 {
					m.plan[list[j].wallet] += p
				}
			}
		}
		m.phase = 2
	}
	if m.phase == 2 {
		for ; m.emitted*payoutWallets < len(m.plan); m.emitted++ {
			if !take() {
				return false
			}
			f := m.payoutFact(m.emitted)
			m.end("payouts").add(f.Key(), f.StructHash(c.w.bridge))
		}
		m.phase = 3
	}
	if !take() {
		return false
	}
	m.wish(epoch, cert.ThresholdsOf(len(m.copy.members)).T)
	m.prevD, m.prevE, m.prevEpoch = m.curD, m.curE, int64(epoch)
	m.closed[epoch] = true
	for len(m.closed) > epochsKept {
		delete(m.closed, sortedIDs(m.closed)[0])
	}
	delete(m.eps, epoch)
	m.closing, m.members = -1, nil
	return true
}

func (m *rewardsModel) payoutFact(part int) cert.Fact {
	keys := sortedWords(m.plan)
	var shares []cert.Share
	for _, k := range keys[part*payoutWallets : min(len(keys), (part+1)*payoutWallets)] {
		shares = append(shares, cert.Share{Wallet: k, Ppb: m.plan[k]})
	}
	return mustFact(cert.NewPayout(uint64(m.planEpoch), uint32(part), shares))
}

// wish sets the slots wanted flagged: done below 50 % over this and the previous closed epoch, lowest first,
// keeping max(3, t) Active.
func (m *rewardsModel) wish(epoch uint64, t int) {
	active := 0
	for _, r := range m.mirror.recs {
		active += boolInt(r != nil && r.status == rewardsActive)
	}
	room := active - max(3, t)
	m.wantLow = 0
	two := m.prevEpoch == int64(epoch)-1
	var d, e [mirrorSize]int64
	for s := range mirrorSize {
		d[s], e[s] = m.curD[s], m.curE[s]
		if two {
			d[s], e[s] = d[s]+m.prevD[s], e[s]+m.prevE[s]
		}
		if m.mirror.recs[s] != nil && e[s] > 0 && 2*d[s] < e[s] {
			m.wantLow |= 1 << s
		}
	}
	lower := func(a, b int) bool {
		x := new(big.Int).Mul(big.NewInt(d[a]), big.NewInt(e[b]))
		return x.Cmp(new(big.Int).Mul(big.NewInt(d[b]), big.NewInt(e[a]))) < 0
	}
	cand := m.wantLow
	for s := range mirrorSize {
		if cand>>s&1 == 0 || m.mirror.recs[s].status != rewardsActive {
			continue
		}
		below := 0
		for o := range mirrorSize {
			if cand>>o&1 != 0 {
				below += boolInt(m.mirror.recs[o].status == rewardsActive && (lower(o, s) || !lower(s, o) && o < s))
			}
		}
		if below >= room {
			m.wantLow &^= 1 << s
		}
	}
}

func (m *rewardsModel) flagWork(c *callCtx, budget *int) {
	want := func(s int) bool { return m.wantLow>>s&1 != 0 && m.mirror.recs[s] != nil }
	for s := range mirrorSize {
		if !want(s) {
			continue
		}
		node := m.mirror.recs[s].node
		if e := m.flags.entries[flagKey{node, rewardsReason}]; (e == nil || !e.on) &&
			m.flags.room(node, rewardsReason, c.now) && *budget > 0 {
			*budget--
			m.flags.set(m.end("flags.rewards"), c.w.bridge, node, rewardsReason, true, c.now)
		}
	}
	m.lowerFlags(c, &m.flags, rewardsReason, "flags.rewards", func(node [32]byte) bool {
		s := m.mirror.slot(node)
		return s >= 0 && want(s)
	})
}

// ---- relay ---------------------------------------------------------------------------------

func (m *rewardsModel) free(s int) {
	m.curD[s], m.curE[s], m.prevD[s], m.prevE[s] = 0, 0, 0, 0
	m.wantLow &^= 1 << s
}

func (m *rewardsModel) relay(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	switch f.Type {
	case cert.Decision:
		old := m.ownerPpm
		r := m.receiveDecision(c, f, m.verify(c, f, sigs, 0), false, m)
		m.shareChanged(old, c.now)
		return r
	case cert.Payees:
		need(m.verify(c, f, sigs, 0), m.copy.th().T)
		m.payees(c, f)
		return "applied"
	case cert.Participation:
		need(m.verify(c, f, sigs, 0), m.copy.th().Majority)
		m.participate(c, f)
		m.end("participation."+strings.ToLower(cert.Target(num(f, 1)).String())).add(f.Key(), f.StructHash(c.w.bridge))
		return "applied"
	case cert.RelayerStatus:
		return m.mirror.relayStatus(c, &m.base, &m.statusWin, f, sigs, m.free, m.free)
	}
	throw("state", "type")
	return ""
}

// shareChanged is Accounting.shareChanged: ownerShare was old until at.
func (m *rewardsModel) shareChanged(old, at int64) {
	if m.ownerPpm == old {
		return
	}
	if e := m.epochOf(at); e != m.shareEpoch {
		m.shareBefore, m.shareEpoch = old, e
	}
}

// ---- decisions -----------------------------------------------------------------------------

func shareValue(v string) int64 {
	if !decimal6(v) {
		throw("mismatch", "value")
	}
	return decimalValue(v)
}

func (m *rewardsModel) risk(_ *callCtx, kind uint8, key, value string) int {
	switch kind {
	case kindBlock:
		return riskNow
	case 2, 3:
		return m.versions.risk(kind, key, value)
	}
	if kind != kindParam || key != "ownerShare" {
		return -1
	}
	v := shareValue(value)
	if v < minOwnerShare || v > maxOwnerShare {
		throw("cap", "%s", key)
	}
	if v > m.ownerPpm {
		return riskRaise
	}
	return riskLower
}

func (m *rewardsModel) threshold(_ *callCtx, _ uint8, _ string, n int) int {
	return cert.ThresholdsOf(n).Majority
}

func (m *rewardsModel) apply(c *callCtx, kind uint8, key, value string, _ uint64, _ int64) {
	switch kind {
	case kindBlock:
		m.blocked = true
	case kindParam:
		if v := shareValue(value); v >= minOwnerShare && v <= maxOwnerShare {
			m.ownerPpm = v
		}
	default:
		m.versions.apply(kind, key, c.now)
	}
}

// ---- getters -------------------------------------------------------------------------------

func (m *rewardsModel) certDone(_ *callCtx, t cert.Type, key string) string {
	switch t {
	case cert.RelayerStatus:
		return m.mirror.statusDone(&m.statusWin, key)
	case cert.Participation, cert.Payees:
		a, k, ok := strings.Cut(key, ":")
		e, good := keyNum(a)
		if !ok || !good {
			return "none"
		}
		ep := m.eps[e]
		var held, named bool
		if t == cert.Payees {
			node, isKey := base58Word(k)
			named = isKey
			if ep != nil && isKey {
				_, held = ep.payees[node]
			}
		} else {
			src := slices.Index([]string{"5", "9", "6"}, k)
			named = src >= 0
			held = ep != nil && named && ep.sources>>src&1 != 0
		}
		switch {
		case held:
			return "applied"
		case m.closed[e] && named:
			return "late"
		}
		return "none"
	}
	throw("state", "type")
	return ""
}

func (m *rewardsModel) params() map[string]string {
	v := sortedKeys(m.versions)
	for i := range v {
		v[i] = strconv.Quote(v[i])
	}
	return map[string]string{"ownerShare": units.CS(m.ownerPpm).String(), "blocked": strconv.FormatBool(m.blocked),
		"versions": "[" + strings.Join(v, ",") + "]", "pending": strconv.Itoa(len(m.dec.pending))}
}

func (m *rewardsModel) state() string {
	n, t := 0, 0
	if m.linked {
		n, t = len(m.copy.members), m.copy.th().T
	}
	return `{"state":` + strconv.Itoa(linkState(m.linked)) + `,"copyNonce":` + strconv.FormatInt(m.nonce(), 10) +
		`,"n":` + strconv.Itoa(n) + `,"t":` + strconv.Itoa(t) + `,"relayers":` + strconv.Itoa(m.mirror.count()) +
		`,"blocked":` + strconv.FormatBool(m.blocked) + `}`
}
