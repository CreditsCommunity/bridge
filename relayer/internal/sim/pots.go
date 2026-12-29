package sim

import (
	"bytes"
	"math/big"
	"strconv"
	"strings"
)

// Exchange's reward pots and their Payout parts (exchange/Pots.java).

const (
	epochMs       = 7 * dayMs
	potsOpen      = 4
	maxParts      = 64
	maxPotEntries = 64
	maxPotPending = 256
	ppbOne        = 1_000_000_000
)

type potState struct {
	pot, paid, sumPpb int64
	parts             uint64
	closed            bool
}

type potPending struct {
	wallet [32]byte
	units  int64
}

func (m *exchangeModel) epoch(now int64) uint64 {
	if !m.linked || now < m.genesis.t0 {
		return 0
	}
	return uint64((now - m.genesis.t0) / epochMs)
}

func (m *exchangeModel) potsHeld() (s int64) {
	for _, p := range m.pots {
		if !p.closed {
			s += p.pot - p.paid
		}
	}
	return s
}

func (m *exchangeModel) pot(e uint64) *potState {
	p := m.pots[e]
	if p == nil {
		p = &potState{}
		m.pots[e] = p
	}
	return p
}

func (m *exchangeModel) addPot(e uint64, cs int64) {
	if cs > 0 {
		m.pot(e).pot += cs
	}
}

// closePot closes epoch k: what it did not credit joins the pot of into.
func (m *exchangeModel) closePot(k, into uint64) {
	p := m.pots[k]
	if p == nil || p.closed {
		return
	}
	p.closed = true
	for part := range uint64(maxParts) {
		delete(m.pending, k*maxParts+part)
	}
	m.addPot(into, p.pot-p.paid)
}

func (m *exchangeModel) roll(e uint64) {
	m.rolled = e
	if e < potsOpen-1 {
		return
	}
	lo := e - (potsOpen - 1)
	for _, k := range sortedIDs(m.pots) {
		if k < lo {
			m.closePot(k, e)
			delete(m.pots, k)
		}
	}
	m.closedBelow = max(m.closedBelow, lo)
}

func (m *exchangeModel) potClosed(e uint64) bool {
	p := m.pots[e]
	return e < m.closedBelow || p != nil && p.closed
}

func (m *exchangeModel) received(e, part uint64) bool {
	p := m.pots[e]
	return p != nil && p.parts>>part&1 != 0
}

func (m *exchangeModel) payShare(c *callCtx, p *potState, key uint64, wallet [32]byte, u int64) {
	if u <= 0 {
		return
	}
	if m.creditClaim(wallet, u, c.now, true) {
		p.paid += u
		return
	}
	m.pending[key] = append(m.pending[key], potPending{wallet, u})
}

func (m *exchangeModel) payout(c *callCtx, epoch, part uint64, payload string) string {
	cur := m.epoch(c.now)
	if epoch >= cur {
		throw("time", "epoch not ended")
	}
	if part >= maxParts {
		throw("limit", "part")
	}
	if m.potClosed(epoch) {
		throw("done", "epoch closed")
	}
	key := epoch*maxParts + part
	p := m.pot(epoch)
	if m.received(epoch, part) {
		list, ok := m.pending[key]
		if !ok {
			throw("done", "part paid")
		}
		delete(m.pending, key)
		for _, e := range list {
			m.payShare(c, p, key, e.wallet, e.units)
		}
	} else {
		m.firstPayout(c, p, key, part, payload)
	}
	waiting := false
	for k := range uint64(maxParts) {
		_, ok := m.pending[epoch*maxParts+k]
		waiting = waiting || ok
	}
	if p.sumPpb == ppbOne && !waiting {
		m.closePot(epoch, cur)
	}
	if _, ok := m.pending[key]; ok {
		return "pending"
	}
	return "applied"
}

func (m *exchangeModel) firstPayout(c *callCtx, p *potState, key, part uint64, payload string) {
	es := strings.Split(payload, ",")
	if len(es) > maxPotEntries {
		throw("limit", "entries")
	}
	n := len(es)
	for _, l := range m.pending {
		n += len(l)
	}
	if n > maxPotPending {
		throw("limit", "pending")
	}
	type share struct {
		wallet [32]byte
		ppb    int64
	}
	var shares []share
	var sum int64
	for _, e := range es {
		w, v, _ := strings.Cut(e, ":")
		k, ok := base58Word(w)
		ppb, err := strconv.ParseInt(v, 10, 64)
		if !ok || err != nil || ppb < 1 || v != strconv.FormatInt(ppb, 10) || len(v) > 10 ||
			len(shares) > 0 && bytes.Compare(shares[len(shares)-1].wallet[:], k[:]) >= 0 {
			throw("mismatch", "payout entry")
		}
		shares = append(shares, share{k, ppb})
		sum += ppb
	}
	if p.sumPpb+sum > ppbOne {
		throw("cap", "parts above 10^9")
	}
	p.sumPpb += sum
	p.parts |= 1 << part
	for _, s := range shares {
		u := new(big.Int).Mul(big.NewInt(p.pot), big.NewInt(s.ppb))
		m.payShare(c, p, key, s.wallet, u.Quo(u, big.NewInt(ppbOne)).Int64())
	}
}

func (m *exchangeModel) potDone(epoch, part uint64) string {
	switch {
	case part >= maxParts:
		return "none"
	case m.potClosed(epoch):
		return "stale"
	case !m.received(epoch, part):
		return "none"
	case m.pending[epoch*maxParts+part] != nil:
		return "pending"
	}
	return "applied"
}
