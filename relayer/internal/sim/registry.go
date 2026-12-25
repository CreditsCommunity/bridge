package sim

import (
	"bytes"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
)

// CsUsdcRegistry (contracts/credits/src/registry, spec 5.8, 5.14), its view in registryview.go: the relayer records,
// the keys, the signer sets (the source of `sets`), the status counter (the source of `statuses`), the bootstrap,
// the genesis, activation, the flags, the slashes and its decisions. The behaviour is that of spec 9.11: a full list of
// applications displaces the oldest stale one, and records show `listed`.

const (
	stateBootstrap = 1
	stateAwaiting  = 2
	stateNormal    = 3

	maxRelayers     = 64
	maxApplied      = 8
	maxRecordKeys   = 16
	maxSignerKeys   = 2048
	maxFloors       = 1024
	maxRelayerList  = 100
	bootLifeMs      = 30 * dayMs
	outcomeGraceMs  = 90 * dayMs
	applyLockMs     = 7 * dayMs
	rejectKeepMs    = 7 * dayMs
	exitedMs        = 30 * dayMs
	lostKeyMs       = 180 * dayMs
	divergentMs     = 7 * dayMs
	applicationMs   = 14 * dayMs
	displaceMs      = 3 * dayMs
	retireMs        = 14 * dayMs
	maxRegVersions  = 16
	maxRegSubjects  = 256
	reasonParticip  = 1
	reasonDiverge   = 4
	setsKept        = 64
	setHashesKept   = 256
	bootSigners     = 16
	permanent       = int64(1<<63 - 1)
	refreshesAtOnce = 16
)

var registryMethodStates = map[string]int{
	// bit 1 Bootstrap, 2 AwaitingVault, 4 Normal (RegistryGate)
	"applyRelayer": 1 | 4, "cancelApplication": 7, "setSignatureUrl": 7, "setRelayerReturn": 7, "rotateSigner": 4,
	"leave": 2 | 4, "relay": 7, "activate": 4, "activateBootstrap": 1, "updateStatus": 4, "post": 7,
}

type bindEntry struct {
	signer               common.Address
	cs                   [32]byte
	nonce                uint64
	walletSig, signerSig [65]byte
	hasSignerSig         bool
}

type relayerRec struct {
	id             uint64
	node, cs       [32]byte
	wallet         common.Address
	binds          []bindEntry
	nonce          uint64
	url, api, ver  string
	status         uint8
	seq            uint64
	appliedAt      int64
	exitAt         int64
	rejectedAt     int64
	voteStart      int64
	voteEnd        int64
	passedAt       int64
	outStart       int64
	fseq           [5]uint64
	retNonce       uint64
	retSig         *[65]byte
	inactiveSince  int64
	divergentSince int64
	exitNonce      int64
	slashID        int64
	reasons        uint64
	inSet, dirty   bool
	listed         bool
}

func (r *relayerRec) signer() common.Address { return r.binds[len(r.binds)-1].signer }

func (r *relayerRec) holds(k common.Address) bool {
	return slices.ContainsFunc(r.binds, func(b bindEntry) bool { return b.signer == k })
}

// floorRec is what a compacted record leaves.
type floorRec struct {
	nonce, seq, id     uint64
	status             uint8
	cs                 [32]byte
	voteStart, voteEnd int64
	reasons            uint64
	fseq               [5]uint64
}

type setRec struct {
	nonce   uint64
	freeze  bool
	hash    [32]byte
	at      int64
	members []cert.Member // by signer
}

type registryModel struct {
	base
	phase     int
	relayers  map[uint64]*relayerRec
	nextID    uint64
	statusSeq uint64
	history   map[common.Address]bool
	floors    map[[32]byte]*floorRec
	sets      []*setRec // the last 64 in full, then only nonce and hash
	versions  map[string]int64
	votes     map[uint64]map[uint64]map[uint64]string // day -> signer id -> subject id -> DTFB
	days      map[uint64][]uint64                     // ConditionsDay day -> ids
	dayWin    seqWin
	slashWin  seqWin
	flagWins  [5]seqWin
	subjects  map[string]uint64 // decision "kind:key" -> last seq
	blocked   bool
}

func newRegistry() *registryModel {
	return &registryModel{
		base: base{target: cert.TargetRegistry, ends: ends(">sets", "slashes", ">statuses", "flags.token",
			"flags.attest", "flags.tally", "flags.mint", "flags.rewards", "conditionsDays", "voteOutcomes",
			"decisions.registry")},
		phase: stateBootstrap, relayers: map[uint64]*relayerRec{}, history: map[common.Address]bool{},
		floors: map[[32]byte]*floorRec{}, versions: map[string]int64{},
		votes: map[uint64]map[uint64]map[uint64]string{}, days: map[uint64][]uint64{}, subjects: map[string]uint64{},
	}
}

// ---- records -------------------------------------------------------------------------------

func (m *registryModel) ids() []uint64 { return sortedIDs(m.relayers) }

func (m *registryModel) byNode(node [32]byte) *relayerRec {
	for _, r := range m.relayers {
		if r.node == node {
			return r
		}
	}
	return nil
}

func (m *registryModel) count(status uint8) (n int) {
	for _, r := range m.relayers {
		if r.status == status {
			n++
		}
	}
	return n
}

func (m *registryModel) setStatus(r *relayerRec, status uint8, now int64) {
	if r.status == status {
		return
	}
	switch {
	case status == contracts.RelayerInactive:
		r.inactiveSince = now
	case r.status == contracts.RelayerInactive:
		r.inactiveSince = 0
	}
	if status == contracts.RelayerRejected {
		r.rejectedAt = now
	}
	r.status, r.dirty = status, true
}

func (m *registryModel) isMember(r *relayerRec, now int64) bool {
	return r.status == contracts.RelayerActive ||
		r.status == contracts.RelayerInactive && r.reasons == reasonDiverge && now < r.divergentSince+divergentMs
}

func (m *registryModel) memberCount(now int64) (n int) {
	for _, r := range m.relayers {
		if m.isMember(r, now) {
			n++
		}
	}
	return n
}

func (m *registryModel) lastSet() *setRec {
	if len(m.sets) == 0 {
		return nil
	}
	return m.sets[len(m.sets)-1]
}

func (m *registryModel) setNonce() int64 {
	if s := m.lastSet(); s != nil {
		return int64(s.nonce)
	}
	return -1
}

func (m *registryModel) inLast(node [32]byte) bool {
	s := m.lastSet()
	return s != nil && slices.ContainsFunc(s.members, func(x cert.Member) bool { return x.NodeWallet == node })
}

// record records the next set from the members of now; nil with fewer than 2.
func (m *registryModel) record(c *callCtx) *setRec {
	var members []cert.Member
	in := map[uint64]bool{}
	for _, id := range m.ids() {
		if r := m.relayers[id]; m.isMember(r, c.now) {
			members = append(members, cert.Member{Signer: r.signer(), NodeWallet: r.node, EvmWallet: r.wallet})
			in[id] = true
		}
	}
	if len(members) < 2 {
		return nil
	}
	slices.SortFunc(members, func(a, b cert.Member) int { return bytes.Compare(a.Signer[:], b.Signer[:]) })
	nonce := uint64(m.setNonce() + 1)
	f := mustFact(cert.NewSignerSet(nonce, members, nonce != 0))
	s := &setRec{nonce: nonce, freeze: nonce != 0, hash: f.StructHash(c.w.bridge), at: c.now, members: members}
	m.sets = append(m.sets, s)
	if len(m.sets) > setsKept {
		m.sets[len(m.sets)-setsKept-1].members = nil
	}
	if len(m.sets) > setsKept+setHashesKept {
		m.sets = m.sets[1:]
	}
	m.copy = copySet{nonce: nonce, appliedAt: c.now, members: members}
	for _, id := range m.ids() {
		r := m.relayers[id]
		if in[id] {
			r.inSet, r.exitNonce = true, -1
		} else if r.inSet {
			r.inSet, r.exitNonce = false, int64(nonce)
		}
	}
	return s
}

func (m *registryModel) resetSets() {
	m.sets, m.copy = nil, copySet{}
	for _, r := range m.relayers {
		r.inSet, r.exitNonce = false, -1
	}
}

// refresh applies the status rules to r; true when its status changed.
func (m *registryModel) refresh(r *relayerRec, now int64) bool {
	if r.status != contracts.RelayerActive && r.status != contracts.RelayerInactive {
		return false
	}
	want := contracts.RelayerActive
	if r.reasons != 0 {
		want = contracts.RelayerInactive
	}
	n := 0
	if s := m.lastSet(); s != nil {
		n = len(s.members)
	}
	if want == contracts.RelayerInactive && r.status == contracts.RelayerActive && r.reasons == reasonParticip &&
		m.count(contracts.RelayerActive)-1 < max(3, cert.ThresholdsOf(n).T) {
		want = contracts.RelayerActive
	}
	if want == r.status {
		return false
	}
	m.setStatus(r, want, now)
	return true
}

// flush publishes every changed record as a RelayerStatus, in id order.
func (m *registryModel) flush(c *callCtx) {
	for _, id := range m.ids() {
		r := m.relayers[id]
		if !r.dirty {
			continue
		}
		r.dirty = false
		m.statusSeq++
		r.seq = m.statusSeq
		f := mustFact(cert.NewRelayerStatus(statusValues(r.seq, r.id, r.node, r.status, r.cs, r.voteStart, r.voteEnd)))
		m.end("statuses").add(f.Key(), f.StructHash(c.w.bridge))
	}
}

func statusValues(seq, id uint64, node [32]byte, status uint8, cs [32]byte, vs, ve int64) cert.StatusValues {
	return cert.StatusValues{Seq: seq, RelayerID: id, NodeWallet: node, Status: status, CsReturn: cs,
		VoteStart: uint64(vs), VoteEnd: uint64(ve)}
}

func (m *registryModel) status(node [32]byte) (cert.StatusValues, bool) {
	if r := m.byNode(node); r != nil {
		return statusValues(r.seq, r.id, node, r.status, r.cs, r.voteStart, r.voteEnd), true
	}
	if x := m.floors[node]; x != nil {
		return statusValues(x.seq, x.id, node, x.status, x.cs, x.voteStart, x.voteEnd), true
	}
	return cert.StatusValues{}, false
}

// compact removes a record, keeping its wallet's floors and last status.
func (m *registryModel) compact(r *relayerRec) bool {
	if m.floors[r.node] == nil && len(m.floors) >= maxFloors {
		var best *[32]byte
		clean := false
		for _, k := range sortedWords(m.floors) {
			x := m.floors[k]
			if x.reasons != 0 || x.status == contracts.RelayerSlashed {
				continue
			}
			isClean := x.fseq == [5]uint64{}
			if best == nil || isClean && !clean || isClean == clean && x.seq < m.floors[*best].seq {
				best, clean = &k, isClean
			}
		}
		if best == nil {
			if r.reasons != 0 {
				return false
			}
			delete(m.relayers, r.id)
			return true
		}
		delete(m.floors, *best)
	}
	m.floors[r.node] = &floorRec{nonce: r.nonce, seq: r.seq, id: r.id, status: r.status, cs: r.cs,
		voteStart: r.voteStart, voteEnd: r.voteEnd, reasons: r.reasons, fseq: r.fseq}
	delete(m.relayers, r.id)
	return true
}

func (m *registryModel) compactDone() {
	for _, id := range m.ids() {
		if r := m.relayers[id]; r.status == contracts.RelayerCancelled || r.status == contracts.RelayerExited {
			m.compact(r)
		}
	}
}

func (m *registryModel) applyNonce(node [32]byte) uint64 {
	if x := m.floors[node]; x != nil {
		return x.nonce
	}
	return 0
}

// makeRoom frees a slot of a full table by compacting a Rejected record.
func (m *registryModel) makeRoom(now int64, keep [32]byte) {
	tried := map[uint64]bool{}
	for range maxRelayers {
		var aged, any *relayerRec
		for _, id := range m.ids() {
			r := m.relayers[id]
			if r.status != contracts.RelayerRejected || r.dirty || tried[id] {
				continue
			}
			if any == nil || r.rejectedAt < any.rejectedAt {
				any = r
			}
			if now >= r.rejectedAt+rejectKeepMs && (aged == nil || r.rejectedAt < aged.rejectedAt) {
				aged = r
			}
		}
		if aged == nil {
			aged = any
		}
		if aged == nil || aged.node != keep && m.compact(aged) {
			return
		}
		tried[aged.id] = true
	}
}

// ---- the lazy work ----------------------------------------------------------------------

// begin is the lazy work of every call: the snapshot, the exits, the lapsed applications, old votes and versions.
func (m *registryModel) begin(c *callCtx) {
	m.snapshot(c.now, m.setNonce(), int64(m.count(contracts.RelayerActive)))
	for _, id := range m.ids() {
		if r := m.relayers[id]; r.status == contracts.RelayerExiting && c.now >= r.exitAt+exitedMs {
			m.setStatus(r, contracts.RelayerExited, c.now)
		}
	}
	for _, id := range m.ids() {
		r := m.relayers[id]
		if r.status != contracts.RelayerApplied {
			continue
		}
		due := r.appliedAt + bootLifeMs
		switch {
		case r.passedAt != 0:
			due = r.passedAt + outcomeGraceMs
		case r.voteEnd != 0:
			due = r.voteEnd + outcomeGraceMs
		}
		if c.now >= due {
			m.setStatus(r, contracts.RelayerRejected, c.now)
		}
	}
	m.prune(uint64(c.now / dayMs))
	for _, v := range sortedKeys(m.versions) {
		if at := m.versions[v]; at != permanent && c.now >= at+skewMs {
			delete(m.subjects, "2:"+v)
			delete(m.subjects, "3:"+v)
			delete(m.versions, v)
		}
	}
}

func (m *registryModel) prune(today uint64) {
	for d := range m.votes {
		if d+1 < today {
			delete(m.votes, d)
		}
	}
	for d := range m.days {
		if d+1 < today {
			delete(m.days, d)
		}
	}
}

// open is the gate of a method (spec 5.12).
func (m *registryModel) gate(method string) {
	if registryMethodStates[method]>>(m.phase-1)&1 == 0 {
		throw("state", "closed")
	}
	if m.blocked && (method == "applyRelayer" || method == "activate") {
		throw("blocked", "closed")
	}
}

// fin ends every state-changing call: a new set when the membership changed, the statuses, the compaction.
func (m *registryModel) fin(c *callCtx, force bool) {
	if m.phase == stateNormal {
		diff := force
		for _, r := range m.relayers {
			diff = diff || r.inSet != m.isMember(r, c.now)
		}
		if diff {
			if s := m.record(c); s != nil && s.nonce != 0 {
				m.end("sets").add(strconv.FormatUint(s.nonce, 10), s.hash)
			}
		}
	}
	m.flush(c)
	m.compactDone()
}

// ---- the relayer's own calls ----------------------------------------------------------------

func (m *registryModel) caller(c *callCtx) *relayerRec {
	r := m.byNode(c.caller)
	if r == nil {
		throw("not relayer", "no record")
	}
	return r
}

func printable(s string, max int, what string) {
	ok := s != "" && len(s) <= max
	for i := 0; ok && i < len(s); i++ {
		ok = s[i] > 0x20 && s[i] < 0x7f
	}
	if !ok {
		throw("address", "%s", what)
	}
}

func checkURL(u string) {
	printable(u, 200, "signatureUrl")
	if !strings.HasPrefix(u, "https://") || len(u) == 8 {
		throw("address", "signatureUrl")
	}
}

// reserved is a csReturn that is zero, Registry's own or one of the genesis addresses.
func (m *registryModel) reserved(c *callCtx, r [32]byte) bool {
	bad := r == [32]byte{} || r == c.w.bridge
	if m.linked {
		bad = bad || r == m.genesis.bridge
		for _, a := range m.genesis.contracts {
			bad = bad || a == r
		}
	}
	return bad
}

func (m *registryModel) checkVersion(v string, now int64) {
	ok := v != "" && len(v) <= 80
	for i := 0; ok && i < len(v); i++ {
		ok = v[i] > 0x20 && v[i] < 0x7f
	}
	if !ok {
		throw("version", "1-80 printable characters")
	}
	if at, have := m.versions[v]; m.phase != stateBootstrap && (!have || now >= at) {
		throw("version", "not admitted")
	}
}

func (m *registryModel) bindDigest(c *callCtx, node [32]byte, evm, signer common.Address, cs [32]byte,
	nonce uint64) [32]byte {
	id := new(big.Int).SetUint64(c.w.chainID)
	return eip712.Digest(eip712.BindDomain(id), eip712.Bind{NodeWallet: node, EvmWallet: evm, EvmSigner: signer,
		CsReturn: cs, ChainID: id, CreditsContract: c.w.bridge, Nonce: nonce})
}

func signedBy(d [32]byte, sig [65]byte, who common.Address) {
	if a, err := eip712.Recover(d, sig); err != nil || a != who {
		throw("signature", "bind")
	}
}

// checkSigner is a key that may be registered now (M1).
func (m *registryModel) checkSigner(signer, wallet common.Address) {
	if signer == wallet {
		throw("address", "evmSigner is evmWallet")
	}
	if m.history[signer] || m.liveKey(signer) {
		throw("address", "signer key registered before")
	}
	for _, r := range m.relayers {
		if r.wallet == signer {
			throw("address", "signer key is a relayer's evmWallet")
		}
	}
}

func (m *registryModel) liveKey(k common.Address) bool {
	for _, r := range m.relayers {
		if r.holds(k) {
			return true
		}
	}
	return false
}

// enter adds a key that joins a set to the history.
func (m *registryModel) enter(k common.Address) {
	if !m.history[k] {
		if len(m.history) >= maxSignerKeys {
			throw("limit", "signer-set keys")
		}
		m.history[k] = true
	}
}

// checkNew checks an application but its signatures; it returns the application it displaces, nil for none.
func (m *registryModel) checkNew(node [32]byte, wallet, signer common.Address, now int64) (out *relayerRec) {
	if m.byNode(node) != nil {
		throw("state", "already a relayer")
	}
	if x := m.floors[node]; x != nil && x.status == contracts.RelayerSlashed {
		throw("state", "slashed")
	}
	for _, r := range m.relayers {
		if r.wallet == wallet {
			throw("address", "evmWallet bound to another relayer")
		}
	}
	if m.history[wallet] || m.liveKey(wallet) {
		throw("address", "evmWallet is a registered signer key")
	}
	m.checkSigner(signer, wallet)
	if m.count(contracts.RelayerApplied) >= maxApplied {
		// the oldest voteStart (then id) 3 days into its vote window, never listed and with no passed outcome
		for _, id := range m.ids() {
			r := m.relayers[id]
			if r.status == contracts.RelayerApplied && !r.listed && r.passedAt == 0 && r.voteStart > 0 &&
				now >= r.voteStart+displaceMs && (out == nil || r.voteStart < out.voteStart) {
				out = r
			}
		}
		if out == nil {
			throw("limit", "applications")
		}
	}
	if out == nil && len(m.relayers) >= maxRelayers {
		throw("limit", "records")
	}
	return out
}

func (m *registryModel) applyRelayer(c *callCtx, a contracts.Application) uint64 {
	m.checkVersion(a.Version, c.now)
	if m.reserved(c, a.CsReturn) {
		throw("address", "csReturn")
	}
	checkURL(a.SignatureURL)
	printable(a.NodeAPI, 128, "nodeApi")
	node := c.caller
	if own := m.byNode(node); own != nil && own.status == contracts.RelayerRejected && c.now >= own.rejectedAt+rejectKeepMs {
		m.compact(own)
	}
	if len(m.relayers) >= maxRelayers {
		m.flush(c)
		m.compactDone()
	}
	if len(m.relayers) >= maxRelayers {
		m.makeRoom(c.now, node)
	}
	out := m.checkNew(node, a.EvmWallet, a.EvmSigner, c.now)
	nonce := m.applyNonce(node)
	d := m.bindDigest(c, node, a.EvmWallet, a.EvmSigner, a.CsReturn, nonce)
	signedBy(d, a.WalletSig, a.EvmWallet)
	signedBy(d, a.SignerSig, a.EvmSigner)
	r := &relayerRec{id: m.nextID, node: node, wallet: a.EvmWallet, cs: a.CsReturn, nonce: nonce + 1, url: a.SignatureURL,
		api: a.NodeAPI, ver: a.Version, status: contracts.RelayerApplied, appliedAt: c.now, exitNonce: -1, slashID: -1,
		dirty: true, binds: []bindEntry{{a.EvmSigner, a.CsReturn, nonce, a.WalletSig, a.SignerSig, true}}}
	m.nextID++
	if x := m.floors[node]; x != nil {
		r.reasons, r.fseq = x.reasons, x.fseq
		if r.reasons&reasonDiverge != 0 {
			r.divergentSince = c.now
		}
		delete(m.floors, node)
	}
	m.relayers[r.id] = r
	if m.phase == stateNormal {
		r.voteStart, r.voteEnd = c.now, c.now+applicationMs
	}
	if out != nil {
		m.setStatus(out, contracts.RelayerCancelled, c.now)
	}
	m.fin(c, false)
	if len(m.relayers) > maxRelayers {
		throw("limit", "records")
	}
	return r.id
}

func (m *registryModel) cancel(c *callCtx) {
	r := m.caller(c)
	if r.status != contracts.RelayerApplied {
		throw("state", "status")
	}
	if c.now < r.appliedAt+applyLockMs {
		throw("time", "7 days")
	}
	m.setStatus(r, contracts.RelayerCancelled, c.now)
}

func (m *registryModel) setReturn(c *callCtx, cs [32]byte, sig [65]byte) {
	r := m.caller(c)
	if m.reserved(c, cs) {
		throw("address", "csReturn")
	}
	signedBy(m.bindDigest(c, r.node, r.wallet, r.signer(), cs, r.nonce), sig, r.wallet)
	r.retNonce, r.retSig, r.cs, r.dirty = r.nonce, &sig, cs, true
	r.nonce++
}

// rotate reports whether the caller is a member, whose new set must be recorded.
func (m *registryModel) rotate(c *callCtx, signer common.Address, walletSig, signerSig [65]byte) bool {
	r := m.caller(c)
	if r.status != contracts.RelayerActive && r.status != contracts.RelayerInactive {
		throw("state", "status")
	}
	if m.inLast(r.node) && m.memberCount(c.now) < 2 {
		throw("state", "no set of 2 members")
	}
	m.checkSigner(signer, r.wallet)
	if len(r.binds) >= maxRecordKeys {
		throw("limit", "keys of one record")
	}
	if len(m.history) >= maxSignerKeys {
		throw("limit", "signer-set keys")
	}
	d := m.bindDigest(c, r.node, r.wallet, signer, r.cs, r.nonce)
	signedBy(d, walletSig, r.wallet)
	signedBy(d, signerSig, signer)
	member := m.inLast(r.node)
	r.binds = append(r.binds, bindEntry{signer, r.cs, r.nonce, walletSig, signerSig, true})
	r.nonce++
	r.retSig = nil
	m.enter(signer)
	return member
}

func (m *registryModel) verifyLeave(c *callCtx, r *relayerRec, sig []byte) {
	if len(sig) != 65 {
		throw("signature", "leave")
	}
	id := new(big.Int).SetUint64(c.w.chainID)
	d := eip712.Digest(eip712.BindDomain(id), eip712.Leave{NodeWallet: r.node, ChainID: id, CreditsContract: c.w.bridge,
		Nonce: r.nonce})
	signedBy(d, [65]byte(sig), r.wallet)
}

func (m *registryModel) leave(c *callCtx, sig []byte) {
	r := m.caller(c)
	if m.phase == stateAwaiting {
		m.leaveAwaiting(c, r, sig)
		return
	}
	if r.status != contracts.RelayerActive && r.status != contracts.RelayerInactive {
		throw("state", "status")
	}
	if m.isMember(r, c.now) && m.memberCount(c.now) < 3 {
		throw("state", "set below 2")
	}
	lost := r.status == contracts.RelayerInactive && r.inactiveSince > 0 && c.now >= r.inactiveSince+lostKeyMs
	if len(sig) != 0 || !lost {
		m.verifyLeave(c, r, sig)
	}
	r.nonce++
	r.exitAt = c.now
	m.setStatus(r, contracts.RelayerExiting, c.now)
}

func (m *registryModel) leaveAwaiting(c *callCtx, r *relayerRec, sig []byte) {
	if r.status != contracts.RelayerActive {
		throw("state", "status")
	}
	m.verifyLeave(c, r, sig)
	r.nonce++
	r.exitAt = c.now
	m.setStatus(r, contracts.RelayerExiting, c.now)
	m.resetSets()
	if m.count(contracts.RelayerActive) >= 3 && m.record(c) != nil {
		return
	}
	for _, id := range m.ids() {
		if x := m.relayers[id]; x.status == contracts.RelayerActive || x.status == contracts.RelayerInactive {
			m.setStatus(x, contracts.RelayerApplied, c.now)
		}
	}
	m.phase = stateBootstrap
	clear(m.versions)
	clear(m.votes)
	clear(m.days)
}

// ---- bootstrap and activation ---------------------------------------------------------------

func (m *registryModel) applicants() (out []*relayerRec) {
	for _, id := range m.ids() {
		if r := m.relayers[id]; r.status == contracts.RelayerApplied {
			out = append(out, r)
		}
	}
	return out
}

// values are the accepted DTFB of a subject on a day, from the rows of the applicants of now.
func (m *registryModel) values(day, subject uint64) string {
	a, d := m.applicants(), m.votes[day]
	out := []byte("uuuu")
	if len(a) < 3 || d == nil {
		return string(out)
	}
	for k := range out {
		others, yes, no := 0, 0, 0
		for _, o := range a {
			if o.id == subject {
				continue
			}
			others++
			if v := d[o.id][subject]; v != "" {
				yes += boolInt(v[k] == '1')
				no += boolInt(v[k] == '0')
			}
		}
		if yes >= 2 && 2*yes > others {
			out[k] = '1'
		} else if no >= 2 && 2*no > others {
			out[k] = '0'
		}
	}
	return string(out)
}

func (m *registryModel) bootstrapConditions(c *callCtx, f cert.Fact, sigs [][65]byte) {
	day, today := num(f, 0), uint64(c.now/dayMs)
	if day != today && day+1 != today {
		throw("time", "day")
	}
	a := m.applicants()
	if len(a) < 2 {
		throw("state", "applicants")
	}
	var members []cert.Member
	for _, r := range a {
		members = append(members, cert.Member{Signer: r.signer(), NodeWallet: r.node, EvmWallet: r.wallet})
	}
	mask := signersOf(c.w.digest(f), sigs, members, 0)
	need(mask, 1)
	rows := map[uint64]string{}
	for _, e := range strings.Split(f.Payload, ",") {
		id, v, _ := strings.Cut(e, ":")
		n, _ := strconv.ParseUint(id, 10, 64)
		rows[n] = v
	}
	single := mask&(mask-1) == 0
	for i, s := range a {
		if mask>>i&1 == 0 {
			continue
		}
		row := map[uint64]string{}
		for id, v := range rows {
			if o := m.relayers[id]; o != nil && o.status == contracts.RelayerApplied && o.id != s.id {
				row[id] = v
			}
		}
		if m.votes[day] == nil {
			m.votes[day] = map[uint64]map[uint64]string{}
		}
		old, had := m.votes[day][s.id]
		switch {
		case had:
			same := len(old) == len(row)
			for k, v := range row {
				same = same && old[k] == v
			}
			if !same && single {
				throw("done", "day")
			}
		case len(m.votes[day]) >= bootSigners:
			throw("limit", "signers of a day")
		default:
			m.votes[day][s.id] = row
		}
	}
}

func (m *registryModel) activateBootstrap(c *callCtx) {
	me := m.byNode(c.caller)
	if me == nil || me.status != contracts.RelayerApplied {
		throw("not relayer", "only an applicant activates")
	}
	today := uint64(c.now / dayMs)
	var founders []*relayerRec
	for _, r := range m.applicants() {
		if (m.values(today, r.id) == "1111" || m.values(today-1, r.id) == "1111") && r.reasons == 0 {
			founders = append(founders, r)
		}
	}
	if len(founders) < 3 {
		throw("state", "%d qualified", len(founders))
	}
	declared := map[string]int64{}
	for _, r := range founders {
		declared[r.ver] = permanent
	}
	if len(declared) > maxRegVersions {
		throw("limit", "at most 16 versions")
	}
	m.versions = declared
	for _, r := range founders {
		m.enter(r.signer())
	}
	for _, r := range founders {
		m.setStatus(r, contracts.RelayerActive, c.now)
	}
	m.resetSets()
	if m.record(c) == nil {
		throw("state", "no set 0")
	}
	clear(m.votes)
	clear(m.days)
	m.phase = stateAwaiting
}

func (m *registryModel) activate(c *callCtx, id uint64) string {
	r := m.relayers[id]
	if r == nil {
		throw("not relayer", "no record")
	}
	switch {
	case r.status == contracts.RelayerRejected:
		return "Rejected"
	case r.status != contracts.RelayerApplied:
		throw("state", "status")
	case r.passedAt == 0:
		return "voting"
	}
	today := uint64(c.now / dayMs)
	if !slices.Contains(m.days[today], id) && !slices.Contains(m.days[today-1], id) ||
		m.memberCount(c.now) >= maxRelayers {
		return "passed"
	}
	m.enter(r.signer())
	m.setStatus(r, contracts.RelayerActive, c.now)
	m.refresh(r, c.now)
	return "Active"
}

func (m *registryModel) updateStatus(c *callCtx, id uint64) string {
	r := m.relayers[id]
	if r == nil {
		throw("not relayer", "no record")
	}
	if r.status != contracts.RelayerActive && r.status != contracts.RelayerInactive {
		throw("state", "status")
	}
	n := boolInt(m.refresh(r, c.now))
	for _, i := range m.ids() {
		if x := m.relayers[i]; x != r && n < refreshesAtOnce && m.refresh(x, c.now) {
			n++
		}
	}
	if r.status == contracts.RelayerActive {
		return "Active"
	}
	return "Inactive"
}

func (m *registryModel) post(typ, key string) {
	// any type name: post serves every certificate, also those Registry does not carry
	letter := func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }
	if typ == "" || len(typ) > 32 || strings.IndexFunc(typ, func(r rune) bool { return !letter(r) }) >= 0 {
		throw("state", "type")
	}
	printable(key, 128, "key")
}

// ---- relay ----------------------------------------------------------------------------------

// relayAll replaces relayOn: what Registry takes follows its state (spec 5.4, 5.12).
func (m *registryModel) relayAll(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	m.begin(c)
	m.gate("relay")
	if _, err := cert.Parse(f.Type, f.FieldsText(), f.Payload); err != nil {
		throw("mismatch", "not canonical")
	}
	answer := "applied"
	switch {
	case f.Type == cert.Genesis:
		if m.linked {
			throw("done", "genesis")
		}
		if m.phase != stateAwaiting {
			throw("state", "genesis")
		}
		m.genesisRelay(c, f, sigs)
	case f.Type == cert.BootstrapConditions:
		if m.phase != stateBootstrap {
			throw("state", "type")
		}
		m.bootstrapConditions(c, f, sigs)
	case m.phase != stateNormal:
		throw("state", "genesis")
	case f.Type == cert.ConditionsDay:
		m.conditionsDay(c, f, sigs)
	case f.Type == cert.VoteOutcome:
		m.voteOutcome(c, f, sigs)
	case f.Type == cert.RelayerFlag:
		answer = m.flag(c, f, sigs)
	case f.Type == cert.Slashed:
		answer = m.slashedCert(c, f, sigs)
	case f.Type == cert.Decision:
		m.decision(c, f, sigs)
	default:
		throw("state", "type")
	}
	m.fin(c, false)
	return answer
}

func (m *registryModel) relay(*callCtx, cert.Fact, [][65]byte) string {
	panic("sim: Registry takes relayAll")
}

func (m *registryModel) genesisRelay(c *callCtx, f cert.Fact, sigs [][65]byte) {
	s := m.lastSet()
	if s == nil || s.nonce != 0 {
		throw("state", "no set 0")
	}
	if s.hash != mustFact(cert.NewSignerSet(0, c.w.set0, false)).StructHash(c.w.bridge) ||
		len(m.versions) != len(c.w.versions) {
		throw("mismatch", "genesis")
	}
	for _, v := range c.w.versions {
		if _, ok := m.versions[v]; !ok {
			throw("mismatch", "genesis")
		}
	}
	m.applyGenesisCert(c, f, sigs)
	m.copy = copySet{appliedAt: c.now, members: s.members}
	m.phase = stateNormal
	for _, r := range m.applicants() {
		if r.voteEnd == 0 {
			r.voteStart, r.voteEnd, r.dirty = c.now, c.now+applicationMs, true
		}
	}
}

func (m *registryModel) conditionsDay(c *callCtx, f cert.Fact, sigs [][65]byte) {
	need(m.verify(c, f, sigs, 0), m.copy.th().T)
	day := num(f, 0)
	if day > uint64(c.now/dayMs) {
		throw("time", "day")
	}
	var ids []uint64
	for _, s := range strings.Split(f.Payload, ",") {
		n, _ := strconv.ParseUint(s, 10, 64)
		ids = append(ids, n)
	}
	if !m.dayWin.first(day) {
		throw("done", "day")
	}
	m.end("conditionsDays").add(f.Key(), f.StructHash(c.w.bridge))
	for _, id := range ids {
		if r := m.relayers[id]; r != nil {
			r.listed = true
		}
	}
	if day+1 >= uint64(c.now/dayMs) {
		m.days[day] = ids
	}
}

func (m *registryModel) voteOutcome(c *callCtx, f cert.Fact, sigs [][65]byte) {
	need(m.verify(c, f, sigs, 0), m.copy.th().Majority)
	r := m.relayers[num(f, 0)]
	if r == nil || r.status != contracts.RelayerApplied {
		throw("state", "no application")
	}
	if uint64(r.voteStart) != num(f, 1) {
		throw("mismatch", "voteStart")
	}
	if r.outStart == r.voteStart {
		throw("done", "outcome")
	}
	passed, at := f.Fields[2] == "1", int64(num(f, 3))
	if passed && (at < r.voteStart || at > c.now) {
		throw("time", "passedAt")
	}
	r.outStart = r.voteStart
	m.end("voteOutcomes").add(f.Key(), f.StructHash(c.w.bridge))
	if passed {
		r.passedAt = at
	} else {
		m.setStatus(r, contracts.RelayerRejected, c.now)
	}
}

// flagPair is the index of an allowed (source, reason) pair and of the source's window, -1 for any other.
func flagPair(source cert.Target, reason uint64) (pair, window int) {
	switch {
	case source == cert.TargetToken && reason == 16:
		return 0, 0
	case source == cert.TargetMint && reason == 8:
		return 1, 3
	case source == cert.TargetAttest && reason == 2:
		return 2, 1
	case source == cert.TargetRewards && reason == 1:
		return 3, 4
	case source == cert.TargetTally && reason == 4:
		return 4, 2
	}
	return -1, -1
}

func (m *registryModel) flag(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	source, reason := cert.Target(num(f, 0)), num(f, 3)
	p, win := flagPair(source, reason)
	if p < 0 {
		throw("state", "flag pair")
	}
	need(m.verify(c, f, sigs, 0), m.copy.th().Majority)
	seq, node := num(f, 1), word(f, 2)
	r := m.byNode(node)
	first := m.flagWins[win].first(seq)
	if first {
		m.end("flags."+strings.ToLower(source.String())).add(f.Key(), f.StructHash(c.w.bridge))
	}
	on := f.Fields[4] == "1"
	if r != nil && r.status != contracts.RelayerSlashed {
		if seq > r.fseq[p] {
			r.fseq[p] = seq
			was := r.reasons&reason != 0
			if on {
				r.reasons |= reason
			} else {
				r.reasons &^= reason
			}
			if reason == reasonDiverge && on != was {
				r.divergentSince = 0
				if on {
					r.divergentSince = c.now
				}
			}
			m.refresh(r, c.now)
			return "applied"
		}
	} else if x := m.floors[node]; r == nil && x != nil && seq > x.fseq[p] {
		x.fseq[p] = seq
		if on {
			x.reasons |= reason
		} else {
			x.reasons &^= reason
		}
		return "applied"
	}
	if !first {
		throw("done", "flag")
	}
	return "received"
}

func (m *registryModel) slashedCert(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	need(m.verify(c, f, sigs, 0), m.copy.th().Majority)
	id, node := num(f, 0), word(f, 1)
	if !m.slashWin.first(id) {
		throw("done", "slash")
	}
	hit := false
	if r := m.byNode(node); r != nil {
		// an application is a new life of the wallet: the keys of its slashed life are gone
		applicant := r.status == contracts.RelayerApplied || r.status > contracts.RelayerSlashed
		if (applicant || r.holds(addr(f, 2))) && r.status != contracts.RelayerSlashed {
			r.slashID, hit = int64(id), true
			m.setStatus(r, contracts.RelayerSlashed, c.now)
		}
	} else if x := m.floors[node]; x != nil {
		x.status, hit = contracts.RelayerSlashed, true
	}
	m.end("slashes").add(f.Key(), f.StructHash(c.w.bridge))
	if hit {
		return "applied"
	}
	return "received"
}

// decision is admitVersion, retireVersion and block, a majority of the latest set, at once.
func (m *registryModel) decision(c *callCtx, f cert.Fact, sigs [][65]byte) {
	executedAt := int64(num(f, 5))
	if executedAt > c.now+skewMs {
		throw("time", "executedAt")
	}
	need(m.verify(c, f, sigs, 0), m.copy.th().Majority)
	key, value, _ := strings.Cut(f.Payload, "|")
	kind := num(f, 1)
	sk := strconv.FormatUint(kind, 10) + ":" + key
	last, known := m.subjects[sk]
	if known && num(f, 2) <= last || !known && kind != kindBlock && executedAt <= c.now-retireMs {
		throw("done", "decision seq not newer")
	}
	at, have := m.versions[key]
	if kind != kindBlock {
		if kind != 2 && kind != 3 {
			throw("state", "decision kind")
		}
		if value != "" {
			throw("mismatch", "value")
		}
		if kind == 2 && have && at == permanent || kind == 3 && (!have || at != permanent) {
			throw("state", "version")
		}
		if kind == 2 && !have && len(m.versions) >= maxRegVersions {
			throw("limit", "versions")
		}
	}
	if !known && len(m.subjects) >= maxRegSubjects {
		throw("limit", "decision subjects")
	}
	if m.decWin.first(num(f, 0)) {
		m.end("decisions.registry").add(f.Key(), f.StructHash(c.w.bridge))
	}
	m.subjects[sk] = num(f, 2)
	switch kind {
	case kindBlock:
		m.blocked = true
	case 2:
		m.versions[key] = permanent
	default:
		m.versions[key] = c.now + retireMs
	}
}

// ---- model ----------------------------------------------------------------------------------

func (m *registryModel) opened(*callCtx, uint64)   {}
func (m *registryModel) setApplied(*callCtx)       {}
func (m *registryModel) params() map[string]string { return nil }

// ownCertDone answers every type: Registry has no SignerSet key.
func (m *registryModel) ownCertDone(t cert.Type, key string) string {
	n, ok := keyNum(key)
	switch t {
	case cert.Genesis:
		return yes(m.linked)
	case cert.BootstrapConditions:
		return yes(ok && len(m.votes[n]) > 0)
	case cert.ConditionsDay:
		if !ok {
			return "none"
		}
		return m.dayWin.receipt(n, true, true)
	case cert.VoteOutcome:
		a, b, two := strings.Cut(key, ":")
		id, ok1 := keyNum(a)
		start, ok2 := keyNum(b)
		r := m.relayers[id]
		return yes(two && ok1 && ok2 && r != nil && r.outStart != 0 && uint64(r.outStart) == start)
	case cert.RelayerFlag:
		return m.flagDone(key)
	case cert.Slashed:
		return yes(ok && m.slashWin.receipt(n, true, true) != "none")
	case cert.Decision:
		if !ok {
			return "none"
		}
		return m.decWin.receipt(n, true, true)
	}
	throw("state", "type")
	return ""
}

// flagDone is getCertDone of a RelayerFlag, key source:nodeWallet:reason:seq.
func (m *registryModel) flagDone(key string) string {
	k := strings.Split(key, ":")
	if len(k) != 4 {
		return "none"
	}
	source, ok1 := keyNum(k[0])
	node, ok2 := base58Word(k[1])
	reason, ok3 := keyNum(k[2])
	seq, ok4 := keyNum(k[3])
	p, win := flagPair(cert.Target(source), reason)
	if !ok1 || !ok2 || !ok3 || !ok4 || p < 0 {
		return "none"
	}
	r := m.byNode(node)
	return m.flagWins[win].receipt(seq, r != nil && r.fseq[p] >= seq,
		r != nil && (r.status == contracts.RelayerActive || r.status == contracts.RelayerInactive))
}

// snapshot words and getState.
func (m *registryModel) state() string {
	return `{"state":` + strconv.Itoa(m.phase) + `,"blocked":` + strconv.FormatBool(m.blocked) + `,"statusSeq":` +
		strconv.FormatUint(m.statusSeq, 10) + `,"setNonce":` + strconv.FormatInt(m.setNonce(), 10) + `,"relayers":` +
		strconv.Itoa(len(m.relayers)) + `,"active":` + strconv.Itoa(m.count(contracts.RelayerActive)) +
		`,"signerKeys":` + strconv.Itoa(len(m.history)) + `}`
}

func (m *registryModel) certDone(_ *callCtx, t cert.Type, key string) string {
	return m.ownCertDone(t, key)
}
