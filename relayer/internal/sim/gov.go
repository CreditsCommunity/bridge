package sim

import (
	"bytes"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// CsUsdcGov (contracts/credits/src/gov, spec 5.9.3), its view in govview.go: proposals and votes of the members of
// its copy, execution into a Decision per target, the slashes it receives, the per-slash reserve rules, the
// automatic pay-prover proposal and the reimburse key lock.

const (
	votingMs      = 14 * dayMs
	executeMs     = 21 * dayMs
	raiseMs       = 7 * dayMs
	maxOpenProps  = 32
	perCreator    = 3
	reservedProps = 4
	maxProps      = 48
	maxAuto       = 8
	maxGovSlashes = 64
	maxTombstones = 256
	autoMs        = 30 * dayMs
	poolReturned  = 30 * dayMs
	govPeakMs     = 90 * dayMs
	maxDeparted   = 64
	reimburseMs   = 21*dayMs + hourMs
	maxReimburse  = 64

	govOpen     = 0
	govPassed   = 1
	govExecuted = 2
	govFailed   = 3
	govExpired  = 4
)

var govKinds = []string{"", "param", "admitVersion", "retireVersion", "price", "cap", "gasParams", "minDeposit",
	"bond", "block", "migration", "conflict", "reserve", "voidShortfall", "bondRelease"}

const (
	kindAdmit  = 2
	kindRetire = 3
	kindPrice  = 4
	kindCap    = 5
	kindGas    = 6
)

// govTargetOrder is GovParams.TARGETS: the order of the decisions.<target> ends.
var govTargetOrder = []cert.Target{cert.TargetToken, cert.TargetCustody, cert.TargetRegistry, cert.TargetAttest,
	cert.TargetTally, cert.TargetBonds, cert.TargetMint, cert.TargetRewards}

var govParamNames = []string{"bridgeFee", "swapFee", "minWithdrawal", "conversionRate", "conversionMin",
	"conversionMax", "bandDown", "bandUp", "bandMinTrade", "bandIdleDays", "ownerShare", "delegationMin",
	"minDonors", "maxDonorShare", "creditsConfirmations", "bridgeFeeRate"}

const bandFirst = 6

func govTargets(kind int, key string) []cert.Target {
	switch kind {
	case kindParam:
		switch slices.Index(govParamNames, key) {
		case 0, 1, 15:
			return []cert.Target{cert.TargetToken, cert.TargetMint}
		case 2:
			return []cert.Target{cert.TargetToken}
		case 3, 4, 5:
			return []cert.Target{cert.TargetMint}
		case 10:
			return []cert.Target{cert.TargetRewards}
		case 11, 12, 13:
			return []cert.Target{cert.TargetAttest}
		case 14:
			return []cert.Target{cert.TargetCustody}
		}
	case kindAdmit, kindRetire:
		return []cert.Target{cert.TargetRegistry, cert.TargetAttest, cert.TargetTally, cert.TargetRewards}
	case kindMinDeposit, kindConflict:
		return []cert.Target{cert.TargetMint}
	case kindBond, kindReserve, kindBondRelease:
		return []cert.Target{cert.TargetBonds}
	case kindBlock:
		return []cert.Target{cert.TargetToken, cert.TargetRegistry, cert.TargetAttest, cert.TargetTally, cert.TargetBonds,
			cert.TargetMint, cert.TargetRewards}
	case kindMigration, kindVoidShortfall:
		return []cert.Target{cert.TargetToken}
	}
	return nil
}

func govVaultKind(kind int) bool {
	return kind == kindCap || kind == kindBlock || kind == kindMigration || kind == kindGas || kind == kindMinDeposit
}

type proposal struct {
	id                          uint64
	kind                        int
	key, value                  string
	list                        string
	creator                     [32]byte
	created, passedAt, executed int64
	seq, vseq                   uint64
	two, lower                  bool
	yes, no                     map[[32]byte]bool
}

func (p *proposal) votingEnd() int64 { return p.created + votingMs }
func (p *proposal) base() int64      { return max(p.passedAt, p.votingEnd()) }

func (p *proposal) full() string {
	if p.list == "" {
		return p.value
	}
	return p.value + "|" + p.list
}

func (p *proposal) reimburse() bool {
	return p.kind == kindReserve && strings.HasPrefix(p.value, "reimburse|")
}

func (p *proposal) status(now int64) int {
	switch {
	case p.executed > 0:
		return govExecuted
	case p.passedAt == 0:
		if now >= p.votingEnd() {
			return govFailed
		}
		return govOpen
	case now > p.base()+executeMs:
		return govExpired
	}
	return govPassed
}

type govSlash struct {
	id                                   uint64
	node, prover                         [32]byte
	signer                               common.Address
	slashedAt, cs, arrivedAt, appealSeen int64
	returned, proverPaid, autoMade       bool
	autoPid                              int64
}

type govModel struct {
	base
	props        map[uint64]*proposal
	slashes      map[uint64]*govSlash
	evicted      map[uint64]bool
	slashFloor   uint64
	reimbAt      map[string]int64
	departed     map[[32]byte]int64
	folded       int
	foldedAt     int64
	nextID       uint64
	blocked      bool
	migrated     bool
	versions     versionSet
	seqs         map[string]uint64
	seqAt        map[string]int64
	floor        uint64
	vseq         [15]uint64
	price        int64
	priceAt      int64
	raisedAt     int64
	cap, daily   int64
	band, bandAt [4]int64
	previous     []cert.Member // the copy before the SignerSet being applied
}

func newGov() *govModel {
	g := &govModel{
		base: base{target: cert.TargetGov}, props: map[uint64]*proposal{}, slashes: map[uint64]*govSlash{},
		evicted: map[uint64]bool{}, reimbAt: map[string]int64{}, departed: map[[32]byte]int64{}, versions: versionSet{},
		seqs: map[string]uint64{}, seqAt: map[string]int64{}, band: [4]int64{50_000, 200_000, 100_000_000, 3},
	}
	names := []string{"sets", "slashes"}
	for _, t := range govTargetOrder {
		names = append(names, ">decisions."+strings.ToLower(t.String()))
	}
	g.ends = ends(names...)
	return g
}

func (m *govModel) opened(c *callCtx, _ uint64) {
	for _, v := range c.w.versions {
		m.versions[v] = permanent
	}
	m.price, m.cap, m.daily = m.genesis.conservativePrice, m.genesis.cap, m.genesis.dailyCap
	m.previous = slices.Clone(m.copy.members)
}

// setApplied records the members that left the copy, who still count in a two-thirds vote for 90 days.
func (m *govModel) setApplied(c *callCtx) {
	for _, k := range sortedWords(m.departed) {
		if c.now >= m.departed[k]+govPeakMs {
			delete(m.departed, k)
		}
	}
	for _, x := range m.previous {
		if m.copy.indexOfNode(x.NodeWallet) < 0 {
			m.departed[x.NodeWallet] = c.now
		}
	}
	for len(m.departed) > maxDeparted {
		var oldest *[32]byte
		for _, k := range sortedWords(m.departed) {
			if oldest == nil || m.departed[k] < m.departed[*oldest] {
				oldest = &k
			}
		}
		if c.now < m.foldedAt+govPeakMs {
			m.folded++
		} else {
			m.folded = 1
		}
		m.foldedAt = max(m.foldedAt, m.departed[*oldest])
		delete(m.departed, *oldest)
	}
	m.previous = slices.Clone(m.copy.members)
}

func (m *govModel) begin(c *callCtx) {
	m.snapshot(c.now, m.nonce())
	if m.linked {
		m.versions.prune(c.now)
		m.lazy(c.now)
	}
}

func (m *govModel) member(c *callCtx) [32]byte {
	if m.copy.indexOfNode(c.caller) < 0 {
		throw("not relayer", "caller")
	}
	return c.caller
}

func (m *govModel) count(votes map[[32]byte]bool) (n int) {
	for _, x := range m.copy.members {
		if votes[x.NodeWallet] {
			n++
		}
	}
	return n
}

func (m *govModel) passes(p *proposal, now int64) bool {
	n := len(m.copy.members)
	if p.two {
		for k, at := range m.departed {
			if now < at+govPeakMs && m.copy.indexOfNode(k) < 0 {
				n++
			}
		}
		if now < m.foldedAt+govPeakMs {
			n += m.folded
		}
		return m.count(p.yes) >= (2*n+2)/3
	}
	return m.count(p.yes) >= n/2+1
}

// ---- format --------------------------------------------------------------------------------

func govText(s string, max int, what string) {
	if len(s) > max {
		throw("limit", "%s", what)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			throw("mismatch", "%s", what)
		}
	}
}

var (
	govCapValue = regexp.MustCompile(`^[0-9.]{1,13}\|[0-9.]{1,13}$`)
	govGasValue = regexp.MustCompile(`^(0|[1-9][0-9]{0,29})(\|(0|[1-9][0-9]{0,29})){4}$`)
	govVoidID   = regexp.MustCompile(`^(0|[1-9][0-9]{0,18})$`)
	govHash     = regexp.MustCompile(`^0x[0-9a-f]{64}$`)
	govDigits   = regexp.MustCompile(`^[0-9]{1,18}$`)
)

func must2(ok bool, what string) {
	if !ok {
		throw("mismatch", "%s", what)
	}
}

func micro(v string) int64 {
	must2(decimal6(v), "decimal")
	x, _ := new(big.Rat).SetString(v)
	return x.Mul(x, big.NewRat(1_000_000, 1)).Num().Int64()
}

func within2(v, lo, hi int64, what string) {
	if v < lo || v > hi {
		throw("cap", "%s", what)
	}
}

func bandValue(i int, value string) int64 {
	name := govParamNames[i]
	if i == bandFirst+3 {
		must2(len(value) <= 2 && govDigits.MatchString(value), "decimal")
		v, _ := strconv.ParseInt(value, 10, 64)
		within2(v, 1, 30, name)
		return v
	}
	v := micro(value)
	switch i {
	case bandFirst:
		within2(v, 10_000, 200_000, name)
	case bandFirst + 1:
		within2(v, 50_000, 1_000_000, name)
	default:
		if v != 10_000_000 && v != 100_000_000 && v != 1_000_000_000 && v != 10_000_000_000 {
			throw("cap", "%s", name)
		}
	}
	return v
}

func govWallet(s string) [32]byte {
	k := decisionKey(s)
	if k == ([32]byte{}) {
		throw("address", "zero")
	}
	return k
}

func evmAddr(s string) {
	if !common.IsHexAddress(s) || !strings.HasPrefix(s, "0x") || common.HexToAddress(s) == (common.Address{}) {
		throw("address", "not an EVM address")
	}
}

func govFormat(kind int, key, value string) {
	switch kind {
	case kindParam:
		i := slices.Index(govParamNames, key)
		must2(i >= 0, "param")
		switch {
		case i >= bandFirst && i < bandFirst+4:
			bandValue(i, value)
		case i == 12 || i == 14:
			must2(len(value) <= 5 && govDigits.MatchString(value), "integer")
		default:
			micro(value)
		}
	case kindAdmit, kindRetire:
		must2(value == "", "value")
		ok := key != "" && len(key) <= 80
		for i := 0; ok && i < len(key); i++ {
			ok = key[i] > 0x20 && key[i] < 0x7f
		}
		must2(ok, "version")
	case kindPrice:
		must2(key == "", "key")
		within2(micro(value), 1, math.MaxInt64, "price")
	case kindCap:
		must2(key == "" && govCapValue.MatchString(value), "cap|dailyCap")
		a, b, _ := strings.Cut(value, "|")
		micro(a)
		micro(b)
	case kindGas:
		must2(key == "" && govGasValue.MatchString(value), "gasParams")
	case kindMinDeposit:
		must2(key == "", "key")
		micro(value)
	case kindBond:
		must2(key == "" && bondValue.MatchString(value), "bond")
	case kindBlock:
		must2(key == "" && value == "", "block")
	case kindMigration:
		govWallet(key)
		evmAddr(value)
	case kindConflict:
		must2(govDigits.MatchString(key) && govHash.MatchString(value), "conflict")
	case kindReserve:
		switch {
		case value == "uphold" || value == "cancel":
			must2(govDigits.MatchString(key), "reserve")
		case strings.HasPrefix(value, "reimburse|"):
			must2(govHash.MatchString(value[len("reimburse|"):]), "reserve")
			if key != "pool" {
				govWallet(key)
			}
		default:
			must2(value == "return" || value == "prover", "reserve")
			id, c, two := strings.Cut(key, ":")
			must2(two && govDigits.MatchString(id) && c == value[:1], "reserve")
		}
	case kindVoidShortfall:
		ids := strings.Split(value, ",")
		must2(key == "" && len(ids) <= 64 && !slices.ContainsFunc(ids, func(x string) bool { return !govVoidID.MatchString(x) }), "ids")
	default:
		if key != "final" {
			govWallet(key)
		}
		must2(value == "", "value")
	}
}

// classify is the format and state rules of a proposal now; true when it only lowers risk.
func (m *govModel) classify(kind int, key, value string, now int64) bool {
	govFormat(kind, key, value)
	at, have := m.versions[key]
	switch kind {
	case kindAdmit:
		if have && at == permanent {
			throw("state", "version admitted")
		}
		if !have && len(m.versions) >= maxRegVersions {
			throw("limit", "versions")
		}
	case kindRetire:
		if !have || at != permanent {
			throw("state", "not admitted")
		}
		return true
	case kindBlock:
		if m.blocked {
			throw("state", "blocked")
		}
		return true
	case kindMigration, kindBondRelease:
		if !m.blocked || m.migrated && kind == kindMigration {
			throw("state", "not blocked")
		}
	case kindPrice:
		v := micro(value)
		if v > 2*m.price || v > m.price && m.raisedAt > 0 && now < m.raisedAt+raiseMs {
			throw("cap", "price")
		}
		return v < m.price
	case kindCap:
		a, b, _ := strings.Cut(value, "|")
		return micro(a) <= m.cap && micro(b) <= m.daily
	case kindReserve:
		m.reserveRules(key, value, now)
	}
	return false
}

func (m *govModel) reserveRules(key, value string, now int64) {
	if value == "uphold" || value == "cancel" {
		return
	}
	if key == "pool" {
		for _, s := range m.slashes {
			if m.pooled(s, now) {
				return
			}
		}
		throw("state", "nothing pooled")
	}
	if strings.HasPrefix(value, "reimburse|") {
		return
	}
	id, _, _ := strings.Cut(key, ":")
	n, _ := strconv.ParseUint(id, 10, 64)
	s := m.slashes[n]
	if s != nil && m.pooled(s, now) || s == nil && m.slashApplied(n) {
		throw("state", "pooled")
	}
}

// ---- slashes -------------------------------------------------------------------------------

func (m *govModel) pooled(s *govSlash, now int64) bool {
	return now >= max(s.slashedAt, s.appealSeen)+poolMs ||
		s.returned && (s.proverPaid || s.prover == s.node) && now >= s.arrivedAt+poolReturned
}

func (m *govModel) slashApplied(id uint64) bool {
	return id < m.slashFloor || m.slashes[id] != nil || m.evicted[id]
}

func (m *govModel) compactSlashes() {
	for {
		for m.evicted[m.slashFloor] || m.slashes[m.slashFloor] != nil {
			delete(m.evicted, m.slashFloor)
			m.slashFloor++
		}
		if len(m.evicted) <= maxTombstones {
			return
		}
		m.slashFloor = sortedIDs(m.evicted)[0]
	}
}

func (m *govModel) slashed(f cert.Fact, now int64) {
	id := num(f, 0)
	if m.slashApplied(id) {
		throw("done", "slash")
	}
	if len(m.slashes) >= maxGovSlashes {
		var old *govSlash
		for _, k := range sortedIDs(m.slashes) {
			if s := m.slashes[k]; m.pooled(s, now) && (old == nil || s.arrivedAt < old.arrivedAt) {
				old = s
			}
		}
		if old == nil {
			throw("limit", "slashes")
		}
		delete(m.slashes, old.id)
		if old.id >= m.slashFloor {
			m.evicted[old.id] = true
		}
	}
	m.slashes[id] = &govSlash{id: id, node: word(f, 1), signer: addr(f, 2), slashedAt: int64(num(f, 3)),
		prover: word(f, 4), cs: amt(f, 5), arrivedAt: now}
	m.compactSlashes()
}

// lazy makes the automatic pay-prover proposals.
func (m *govModel) lazy(now int64) {
	auto, open := 0, 0
	for _, p := range m.props {
		if p.status(now) < govExecuted {
			open++
			auto += boolInt(p.creator == [32]byte{})
		}
	}
	for _, id := range sortedIDs(m.slashes) {
		s := m.slashes[id]
		if s.autoMade && !s.proverPaid && s.autoPid >= 0 {
			a := m.props[uint64(s.autoPid)]
			s.autoMade = a != nil && a.status(now) < govFailed
		}
		if s.autoMade || now < max(s.arrivedAt, s.appealSeen)+autoMs {
			continue
		}
		key := strconv.FormatUint(s.id, 10) + ":p"
		dup := false
		for _, p := range m.props {
			dup = dup || p.kind == kindReserve && p.value == "prover" && p.key == key && p.status(now) < govExecuted
		}
		if dup {
			continue
		}
		if s.proverPaid || m.pooled(s, now) || s.prover == s.node {
			s.autoMade, s.autoPid = true, -1
		} else if _, room := m.victim(now); auto < maxAuto && open < maxOpenProps-reservedProps &&
			(len(m.props) < maxProps || room) {
			s.autoPid = int64(m.create(kindReserve, key, "prover", [32]byte{}, now, false))
			s.autoMade = true
			auto++
			open++
		}
	}
}

// ---- propose, attach, vote, execute ----------------------------------------------------------

// victim is the closed record a new proposal evicts.
func (m *govModel) victim(now int64) (uint64, bool) {
	var latest [15]uint64
	for _, p := range m.props {
		if p.executed > 0 && govVaultKind(p.kind) {
			latest[p.kind] = max(latest[p.kind], p.vseq)
		}
	}
	var expired, executed *uint64
	for _, id := range sortedIDs(m.props) {
		p := m.props[id]
		switch p.status(now) {
		case govFailed:
			return id, true
		case govExpired:
			if expired == nil {
				expired = &p.id
			}
		case govExecuted:
			if executed == nil && !(govVaultKind(p.kind) && latest[p.kind] == p.vseq) {
				executed = &p.id
			}
		}
	}
	for _, v := range []*uint64{expired, executed} {
		if v != nil {
			return *v, true
		}
	}
	return 0, false
}

func (m *govModel) create(kind int, key, value string, creator [32]byte, now int64, lower bool) uint64 {
	if len(m.props) >= maxProps {
		v, ok := m.victim(now)
		if !ok {
			throw("limit", "records")
		}
		delete(m.props, v)
	}
	p := &proposal{id: m.nextID, kind: kind, key: key, value: value, creator: creator, created: now, lower: lower,
		two: kind == kindCap || kind == kindBond || kind == kindReserve || kind == kindMinDeposit ||
			kind == kindVoidShortfall || kind == kindParam && key == "minWithdrawal",
		yes: map[[32]byte]bool{}, no: map[[32]byte]bool{}}
	m.nextID++
	m.props[p.id] = p
	return p.id
}

func (m *govModel) propose(c *callCtx, kindName, key, value string) uint64 {
	node := m.member(c)
	kind := slices.Index(govKinds, kindName)
	if kind < 1 {
		throw("mismatch", "kind")
	}
	govText(key, 80, "key")
	max := 120
	if kind == kindVoidShortfall {
		max = 1279
	}
	govText(value, max, "value")
	lower := m.classify(kind, key, value, c.now)
	re := kind == kindReserve && strings.HasPrefix(value, "reimburse|")
	open, mine, reOpen := 0, 0, 0
	for _, p := range m.props {
		if p.status(c.now) < govExecuted {
			reOpen += boolInt(re && p.reimburse())
			open++
			mine += boolInt(p.creator == node)
		}
	}
	if mine >= perCreator {
		throw("limit", "per creator")
	}
	if open >= maxOpenProps || open >= maxOpenProps-reservedProps && !(lower || kind == kindBlock || kind == kindConflict) {
		throw("limit", "open proposals")
	}
	if re {
		for k, at := range m.reimbAt {
			if at+reimburseMs <= c.now {
				delete(m.reimbAt, k)
			}
		}
		if _, ok := m.reimbAt[key]; ok {
			throw("state", "reimburse in flight")
		}
		if len(m.reimbAt)+reOpen >= maxReimburse {
			throw("limit", "reimburse keys")
		}
	}
	return m.create(kind, key, value, node, c.now, lower)
}

var govEntry = regexp.MustCompile(`^[0-9]{1,9}\.[0-9]{6}$`)

func (m *govModel) attach(c *callCtx, id uint64, payload string) {
	p := m.props[id]
	if p == nil || !p.reimburse() || p.list != "" || p.status(c.now) != govOpen {
		throw("state", "no list to attach")
	}
	es := strings.Split(payload, ",")
	must2(len(payload) <= 1203 && len(es) <= 16, "list")
	var prev []byte
	for _, e := range es {
		w, a, ok := strings.Cut(e, ":")
		must2(ok && govEntry.MatchString(a), "list")
		u, _ := strconv.ParseInt(strings.Replace(a, ".", "", 1), 10, 64)
		must2(u >= 1000, "list")
		k := govWallet(w)
		must2(prev == nil || bytes.Compare(prev, k[:]) < 0, "list")
		prev = k[:]
	}
	if p.value[len("reimburse|"):] != hexWord(crypto.Keccak256Hash([]byte(payload))) {
		throw("mismatch", "list hash")
	}
	lists := 0
	for _, q := range m.props {
		lists += boolInt(q.list != "" && q.status(c.now) < govExecuted)
	}
	if lists >= maxLists {
		throw("limit", "reserve lists")
	}
	p.list = payload
}

func (m *govModel) vote(c *callCtx, id uint64, yes bool) string {
	node := m.member(c)
	p := m.props[id]
	if p == nil || p.executed > 0 {
		throw("state", "no open proposal")
	}
	if c.now >= p.votingEnd() {
		throw("time", "voting ended")
	}
	if p.reimburse() && p.list == "" {
		throw("state", "list not attached")
	}
	for _, set := range []map[[32]byte]bool{p.yes, p.no} {
		delete(set, node)
		for k := range set {
			if m.copy.indexOfNode(k) < 0 {
				delete(set, k)
			}
		}
	}
	if yes {
		p.yes[node] = true
	} else {
		p.no[node] = true
	}
	if p.passedAt == 0 && m.passes(p, c.now) {
		p.passedAt = c.now
	}
	if p.passedAt > 0 {
		return "passed"
	}
	return "pending " + strconv.Itoa(m.count(p.yes))
}

func (m *govModel) start(p *proposal, lower bool) int64 {
	immediate := p.kind == kindAdmit || p.kind == kindRetire || p.kind == kindBlock || p.kind == kindBond ||
		p.kind == kindMinDeposit || p.kind == kindConflict ||
		p.kind == kindReserve && (p.value == "uphold" || p.value == "cancel")
	if immediate || p.lower && lower {
		return p.passedAt
	}
	return p.base()
}

func (m *govModel) subjectSeq(sk string, now int64) uint64 {
	last, known := m.seqs[sk]
	if !known && len(m.seqs) >= maxRegSubjects {
		v, low := "", int64(0)
		for _, k := range sortedKeys(m.seqs) {
			if a := m.seqAt[k]; a <= now-(decisionExpireMs+skewMs) && (v == "" || a < low) {
				v, low = k, a
			}
		}
		if v == "" {
			throw("limit", "subjects")
		}
		m.floor = max(m.floor, m.seqs[v])
		delete(m.seqs, v)
		delete(m.seqAt, v)
	}
	s := m.floor + 1
	if known {
		s = last + 1
	}
	m.seqs[sk], m.seqAt[sk] = s, now
	return s
}

func (m *govModel) decision(p *proposal) cert.Fact {
	targets := govTargets(p.kind, p.key)
	return mustFact(cert.NewDecision(cert.DecisionValues{ProposalID: p.id, Kind: uint8(p.kind), Seq: p.seq,
		ExecutedAt: uint64(p.executed), Targets: targets}, p.key, p.full()))
}

func (m *govModel) execute(c *callCtx, id uint64) {
	p := m.props[id]
	if p == nil || p.executed > 0 {
		throw("state", "no proposal to execute")
	}
	if p.status(c.now) == govFailed || !m.passes(p, c.now) {
		throw("vote", "not passed")
	}
	if p.passedAt == 0 {
		p.passedAt = c.now
	}
	lower := m.classify(p.kind, p.key, p.value, c.now)
	if c.now < m.start(p, lower) || c.now > p.base()+executeMs {
		throw("time", "window")
	}
	if p.reimburse() {
		if p.list == "" {
			throw("state", "list not attached")
		}
		last, ok := m.reimbAt[p.key]
		locked := ok && c.now < last+reimburseMs
		for _, q := range m.props {
			locked = locked || q.id < p.id && q.reimburse() && q.key == p.key && q.status(c.now) == govPassed
		}
		if locked {
			throw("state", "reimburse key locked")
		}
	}
	targets := govTargets(p.kind, p.key)
	if len(targets) != 0 {
		p.seq = m.subjectSeq(strconv.Itoa(p.kind)+":"+p.key, c.now)
	}
	m.effect(p, c.now)
	p.executed = c.now
	if len(targets) != 0 {
		h := m.decision(p).StructHash(c.w.bridge)
		for _, t := range targets {
			m.end("decisions."+strings.ToLower(t.String())).add(strconv.FormatUint(id, 10), h)
		}
	}
	if govVaultKind(p.kind) {
		m.vseq[p.kind]++
		p.vseq = m.vseq[p.kind]
	}
}

// effect is Gov's own effect of an executed proposal.
func (m *govModel) effect(p *proposal, now int64) {
	switch p.kind {
	case kindBlock:
		m.blocked = true
	case kindAdmit, kindRetire:
		m.versions.apply(uint8(p.kind), p.key, now)
	case kindMigration:
		m.migrated = true
	case kindPrice:
		v := micro(p.value)
		if v > m.price {
			m.raisedAt = now
		}
		m.price, m.priceAt = v, now
	case kindCap:
		a, b, _ := strings.Cut(p.value, "|")
		m.cap, m.daily = micro(a), micro(b)
	case kindParam:
		if i := slices.Index(govParamNames, p.key) - bandFirst; i >= 0 && i < 4 {
			m.band[i], m.bandAt[i] = bandValue(i+bandFirst, p.value), now
		}
	case kindReserve:
		if p.reimburse() {
			m.reimbAt[p.key] = now
		}
		id, _, _ := strings.Cut(p.key, ":")
		n, err := strconv.ParseUint(id, 10, 64)
		s := m.slashes[n]
		if err != nil || s == nil {
			return
		}
		switch p.value {
		case "return", "prover":
			if !m.pooled(s, now) {
				s.returned = s.returned || p.value == "return"
				s.proverPaid = s.proverPaid || p.value == "prover"
			}
		case "uphold":
			s.appealSeen, s.autoMade, s.returned, s.proverPaid = now, false, false, false
		}
	}
}

// ---- relay ---------------------------------------------------------------------------------

func (m *govModel) relay(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	if f.Type != cert.Slashed {
		throw("state", "type")
	}
	need(m.verify(c, f, sigs, 0), m.copy.th().Majority)
	m.slashed(f, c.now)
	m.end("slashes").add(f.Key(), f.StructHash(c.w.bridge))
	return "applied"
}

func (m *govModel) certDone(_ *callCtx, t cert.Type, key string) string {
	n, ok := keyNum(key)
	if t == cert.Slashed {
		return yes(ok && m.slashApplied(n))
	}
	throw("state", "type")
	return ""
}

// ownCertDone: Gov receives no Decision.
func (m *govModel) ownCertDone(t cert.Type, key string) string {
	if t == cert.Decision {
		throw("state", "type")
	}
	if s, ok := m.base.certDone(t, key); ok {
		return s
	}
	return m.certDone(nil, t, key)
}

func (m *govModel) params() map[string]string { return nil }

func (m *govModel) state() string {
	n, t := 0, 0
	if m.linked {
		n, t = len(m.copy.members), m.copy.th().T
	}
	return `{"state":` + strconv.Itoa(linkState(m.linked)) + `,"copyNonce":` + strconv.FormatInt(m.nonce(), 10) +
		`,"n":` + strconv.Itoa(n) + `,"t":` + strconv.Itoa(t) + `,"blocked":` + strconv.FormatBool(m.blocked) +
		`,"records":` + strconv.Itoa(len(m.props)) + `,"nextId":` + strconv.FormatUint(m.nextID, 10) + `}`
}
