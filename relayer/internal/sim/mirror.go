package sim

import (
	"math/bits"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// The mirror of Registry's relayer records that Attest, Tally and Rewards keep (shared/Mirror.java, spec 5.9.1, 7.11):
// one record per node wallet in a fixed slot, applied by the seq of Registry's status counter.

const (
	mirrorSize   = 64
	mirrorHoldMs = 7 * dayMs
	mirrorTombs  = 256
)

type mirrorRec struct {
	id                 int64 // -1 when a newer record took it
	node               [32]byte
	status             uint8
	seq                uint64
	at                 int64
	csReturn           [32]byte
	voteStart, voteEnd int64
}

type mirrorT struct {
	recs  [mirrorSize]*mirrorRec
	tombs map[[32]byte]uint64
	floor uint64
}

func (m *mirrorT) slot(node [32]byte) int {
	for i, r := range m.recs {
		if r != nil && r.node == node {
			return i
		}
	}
	return -1
}

func (m *mirrorT) slotOfID(id uint64) int {
	for i, r := range m.recs {
		if r != nil && r.id >= 0 && uint64(r.id) == id {
			return i
		}
	}
	return -1
}

// subject reports that slot s holds an Applied, Active or Inactive record.
func (m *mirrorT) subject(s int) bool {
	return m.recs[s] != nil && m.recs[s].status <= contracts.RelayerInactive
}

func (m *mirrorT) barrier(node [32]byte) uint64 { return max(m.floor, m.tombs[node]) }

func (m *mirrorT) seqOf(node [32]byte) uint64 {
	if s := m.slot(node); s >= 0 {
		return m.recs[s].seq
	}
	return 0
}

func (m *mirrorT) appliable(node [32]byte, seq uint64) bool {
	if m.slot(node) < 0 {
		return seq > m.barrier(node)
	}
	return seq > m.seqOf(node)
}

func (m *mirrorT) count() (n int) {
	for _, r := range m.recs {
		if r != nil {
			n++
		}
	}
	return n
}

// apply applies a RelayerStatus at now: whether it did, the slots freed by an eviction and the slots whose subject
// state restarts.
func (m *mirrorT) apply(f cert.Fact, now int64) (ok bool, freed, renewed uint64) {
	seq, id, node := num(f, 0), int64(num(f, 1)), word(f, 2)
	status := num(f, 3)
	if status > uint64(contracts.RelayerCancelled) {
		throw("mismatch", "status")
	}
	s := m.slot(node)
	if s >= 0 {
		if seq <= m.recs[s].seq {
			return false, 0, 0
		}
		if m.recs[s].id != id {
			renewed = 1 << s
		}
	} else {
		if seq <= m.barrier(node) {
			return false, 0, 0
		}
		s = m.room(now)
		if old := m.recs[s]; old != nil {
			if m.tombs == nil {
				m.tombs = map[[32]byte]uint64{}
			}
			m.tombs[old.node] = old.seq
			if len(m.tombs) > mirrorTombs {
				var low *[32]byte
				for _, k := range sortedWords(m.tombs) {
					if low == nil || m.tombs[k] < m.tombs[*low] {
						low = &k
					}
				}
				m.floor = max(m.floor, m.tombs[*low])
				delete(m.tombs, *low)
			}
			freed = 1 << s
		}
		delete(m.tombs, node)
		m.recs[s] = &mirrorRec{node: node}
		renewed = 1 << s
	}
	for j, r := range m.recs {
		if j != s && r != nil && r.id == id {
			r.id = -1
			renewed |= 1 << j
		}
	}
	*m.recs[s] = mirrorRec{id: id, node: node, status: uint8(status), seq: seq, at: now, csReturn: word(f, 4),
		voteStart: int64(num(f, 5)), voteEnd: int64(num(f, 6))}
	return true, freed, renewed
}

func (m *mirrorT) room(now int64) int {
	victim := -1
	for i, r := range m.recs {
		if r == nil {
			return i
		}
		if r.status > contracts.RelayerExiting && now >= r.at+mirrorHoldMs && (victim < 0 || r.seq < m.recs[victim].seq) {
			victim = i
		}
	}
	if victim < 0 {
		throw("limit", "mirror")
	}
	return victim
}

// attesters are the slots of the members of the copy that the mirror knows.
func (m *mirrorT) attesters(c copySet) (mask uint64) {
	for _, x := range c.members {
		if s := m.slot(x.NodeWallet); s >= 0 {
			mask |= 1 << s
		}
	}
	return mask
}

// relayStatus is the RelayerStatus branch of Attest, Tally and Rewards: a majority of the copy; onFree and onReset
// run for each slot that needs it, between the mirror and the channel count.
func (m *mirrorT) relayStatus(c *callCtx, b *base, win *seqWin, f cert.Fact, sigs [][65]byte, onFree,
	onReset func(s int)) string {
	need(b.verify(c, f, sigs, 0), b.copy.th().Majority)
	ok, freed, renewed := m.apply(f, c.now)
	first := win.first(num(f, 0))
	for v := freed | renewed; v != 0; v &= v - 1 {
		s := bits.TrailingZeros64(v)
		switch {
		case freed>>s&1 != 0:
			if onFree != nil {
				onFree(s)
			}
		case onReset != nil:
			onReset(s)
		}
	}
	if first {
		b.end("statuses").add(f.Key(), f.StructHash(c.w.bridge))
	} else if !ok {
		throw("done", "status")
	}
	if ok {
		return "applied"
	}
	return "received"
}

// statusDone is getCertDone of a RelayerStatus, key nodeWallet:seq.
func (m *mirrorT) statusDone(win *seqWin, key string) string {
	node, seq, ok := walletNum(key)
	if !ok {
		return "none"
	}
	return win.receipt(seq, seq == m.seqOf(node), m.appliable(node, seq))
}
