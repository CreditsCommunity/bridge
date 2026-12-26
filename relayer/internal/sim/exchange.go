package sim

import (
	"bytes"
	"cmp"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// CsUsdcExchange (contracts/credits/src/exchange): the asks and their CS escrow, the held band with the day's
// accumulators, the credits from Token and the debit records back to it, BandDay, the reward pots and the CS claims.
// The band is in band.go, the pots in pots.go, the view and the users' calls in exchangeview.go.

const (
	maxCredit     = 200_000_000_000
	buyWindow     = maxCredit / 4 * 3 // buys (kind 0) spend only while the window holds less
	conversionCap = 100_000_000
	maxFills      = 50
	sliceFills    = 25
	maxDebits     = 512
	maxAsks       = 1000
	asksPerWallet = 20
	minAsk        = 10_000_000
	maxPrice      = 1_000_000_000_000
	oneCS         = 1_000_000
	minDelivery   = 1000
	maxClaims     = 1024
	reservedSlots = maxClaims / 4
	claimEvictMs  = 180 * dayMs
	maxEmitCS     = 100_000_000 * oneCS
)

type ask struct {
	price     int64
	id        uint64
	owner     [32]byte
	remaining int64
	at        int64
}

type csClaim struct {
	wallet [32]byte
	units  int64
	at     int64
}

type creditApplied struct {
	amount, spent      int64
	fromDebit, toDebit uint64
}

type exchangeModel struct {
	base
	asks    []ask // by price, then id
	escrow  int64
	nextAsk uint64
	band    bandState
	claims  []csClaim // by wallet
	dust    int64
	done    doneSet
	hashes  appliedRing
	win     [24]int64
	winHour int64
	debits  []contracts.DebitRecord
	nextDeb uint64
	applied map[uint64]creditApplied

	pots        map[uint64]*potState
	pending     map[uint64][]potPending // epoch * maxParts + part
	closedBelow uint64
	rolled      uint64
}

func newExchange() *exchangeModel {
	return &exchangeModel{
		base:    base{target: cert.TargetExchange, ends: ends("credits", ">debits", "sets", "payouts")},
		nextAsk: 1, band: newBand(), applied: map[uint64]creditApplied{}, pots: map[uint64]*potState{},
		pending: map[uint64][]potPending{},
	}
}

func (m *exchangeModel) opened(c *callCtx, _ uint64) {
	ref := max(1, min(m.genesis.conservativePrice, maxPrice))
	m.band.day = c.now / dayMs
	m.band.ref, m.band.floor, m.band.ceil = ref, (ref*95+99)/100, max(ref*120/100, ref+1)
}

func (m *exchangeModel) setApplied(*callCtx) {}

func (m *exchangeModel) claimSum() (s int64) {
	for _, c := range m.claims {
		s += c.units
	}
	return s
}

func (m *exchangeModel) begin(c *callCtx) {
	m.snapshot(c.now, int64(m.nextDeb), m.escrow, m.claimSum(), m.dust, m.potsHeld(), m.band.ref, m.nonce())
	if e := m.epoch(c.now); m.linked && e > m.rolled {
		m.roll(e)
		m.addPot(e, m.dust)
		m.dust = 0
	}
}

// ---- claims --------------------------------------------------------------------------------

func (m *exchangeModel) claimIndex(w [32]byte) (int, bool) {
	return slices.BinarySearchFunc(m.claims, w, func(c csClaim, w [32]byte) int { return bytes.Compare(c.wallet[:], w[:]) })
}

func (m *exchangeModel) claimOf(w [32]byte) int64 {
	if i, ok := m.claimIndex(w); ok {
		return m.claims[i].units
	}
	return 0
}

// victim is the claim that gives way to a new one in a table of maxClaims-reservedSlots claims or more.
func (m *exchangeModel) victim(now int64) int {
	small, old := -1, -1
	for i, c := range m.claims {
		if c.units < minDelivery && (small < 0 || c.units < m.claims[small].units) {
			small = i
		}
		if now-c.at >= claimEvictMs && (old < 0 || c.at < m.claims[old].at) {
			old = i
		}
	}
	if small >= 0 {
		return small
	}
	return old
}

func (m *exchangeModel) room(w [32]byte, now int64) bool {
	_, has := m.claimIndex(w)
	n := len(m.claims)
	return has || n < maxClaims-reservedSlots || m.victim(now) >= 0
}

func (m *exchangeModel) creditClaim(w [32]byte, u, now int64, exempt bool) bool {
	if u <= 0 {
		return u == 0
	}
	if i, ok := m.claimIndex(w); ok {
		m.claims[i].units += u
		m.claims[i].at = now
		return true
	}
	v := -1
	if len(m.claims) >= maxClaims-reservedSlots {
		v = m.victim(now)
	}
	if !exempt && u < oneCS || len(m.claims) >= maxClaims && v < 0 {
		return false
	}
	if v >= 0 {
		m.dust += m.claims[v].units
		m.claims = slices.Delete(m.claims, v, v+1)
	}
	i, _ := m.claimIndex(w)
	m.claims = slices.Insert(m.claims, i, csClaim{w, u, now})
	return true
}

// take is deliverCs: what one emitted transfer carries of the claim; at least 0.001 CS.
func (m *exchangeModel) take(w [32]byte, now int64) int64 {
	i, ok := m.claimIndex(w)
	var owed int64
	if ok {
		owed = m.claims[i].units
	}
	u := min(owed, maxEmitCS)
	if u < minDelivery {
		throw("amount", "below 0.001 CS")
	}
	if u == owed {
		m.claims = slices.Delete(m.claims, i, i+1)
	} else {
		m.claims[i] = csClaim{w, owed - u, now}
	}
	return u
}

// payOut returns CS to an owner: emitted when at least 0.001 CS, else to the dust.
func (m *exchangeModel) payOut(c *callCtx, owner [32]byte, u int64) {
	e := min(u, maxEmitCS)
	if e < minDelivery {
		m.dust += u
		return
	}
	m.dust += u - e
	c.emit(owner, e)
}

// ---- the book ------------------------------------------------------------------------------

func compareAsks(a, b ask) int {
	return cmp.Or(cmp.Compare(a.price, b.price), cmp.Compare(a.id, b.id))
}

// cost is ceil(q x p / 10^6).
func cost(q, p int64) int64 {
	d, r := new(big.Int).QuoRem(new(big.Int).Mul(big.NewInt(q), big.NewInt(p)), big.NewInt(1_000_000), new(big.Int))
	return d.Int64() + int64(boolInt(r.Sign() > 0))
}

type fill struct {
	price, qty, cost int64
	maker            [32]byte
}

// match takes asks from the lowest price in [lo, hi], spending at most budget; with apply false nothing changes.
func (m *exchangeModel) match(budget, lo, hi int64, most int, apply bool) (fills []fill, spent int64) {
	rem := budget
	for i := 0; i < len(m.asks) && len(fills) < most; {
		a := m.asks[i]
		if a.price < lo {
			i++
			continue
		}
		q := new(big.Int).Quo(new(big.Int).Mul(big.NewInt(rem), big.NewInt(1_000_000)), big.NewInt(a.price))
		qty := a.remaining
		if q.IsInt64() && q.Int64() < qty {
			qty = q.Int64()
		}
		if a.price > hi || qty <= 0 {
			break
		}
		x := cost(qty, a.price)
		fills = append(fills, fill{a.price, qty, x, a.owner})
		rem -= x
		if apply {
			m.escrow -= qty
			if qty == a.remaining {
				m.asks = slices.Delete(m.asks, i, i+1)
				continue
			}
			m.asks[i].remaining -= qty
		}
		i++
	}
	return fills, budget - rem
}

// addAsk is payable `ask|<price>`.
func (m *exchangeModel) addAsk(c *callCtx, units, price int64) uint64 {
	if price <= 0 || price > maxPrice {
		throw("amount", "price")
	}
	if price < m.band.floor || price > m.band.ceil {
		throw("limit", "price outside the band")
	}
	if units < minAsk {
		throw("amount", "ask below 10 CS")
	}
	n := 0
	for _, a := range m.asks {
		if a.owner == c.caller {
			n++
		}
	}
	if n >= asksPerWallet {
		throw("limit", "asks of the wallet")
	}
	if len(m.asks) >= maxAsks {
		worst := m.asks[len(m.asks)-1]
		if price >= worst.price {
			throw("limit", "asks")
		}
		m.asks = m.asks[:len(m.asks)-1]
		m.escrow -= worst.remaining
		// returned CS: emitted below 1 CS for a wallet without a claim, else to its claim
		if worst.remaining < oneCS && m.claimOf(worst.owner) == 0 {
			m.payOut(c, worst.owner, worst.remaining)
		} else if !m.creditClaim(worst.owner, worst.remaining, c.now, true) {
			throw("limit", "claims")
		}
	}
	a := ask{price, m.nextAsk, c.caller, units, c.now}
	m.nextAsk++
	i, _ := slices.BinarySearchFunc(m.asks, a, compareAsks)
	m.asks = slices.Insert(m.asks, i, a)
	m.escrow += units
	return a.id
}

// ---- credits -------------------------------------------------------------------------------

func (m *exchangeModel) windowRoom(now int64) int64 {
	h := now / hourMs
	if d := min(24, h-m.winHour); d > 0 {
		copy(m.win[d:], m.win[:24-d])
		clear(m.win[:d])
		m.winHour = h
	}
	var s int64
	for _, v := range m.win {
		s += v
	}
	return maxCredit - s
}

func (m *exchangeModel) applied24h(h int64) (s int64) {
	for i, v := range m.win {
		if int64(i)+h-m.winHour < 24 {
			s += v
		}
	}
	return s
}

func (m *exchangeModel) debit(c *callCtx, credit uint64, kind uint8, wallet [32]byte, u int64) {
	d := contracts.DebitRecord{ID: m.nextDeb, CreditID: credit, Kind: kind, Wallet: wallet, Amount: units.CsUSDC(u),
		TimeMs: c.now}
	m.nextDeb++
	m.debits = append(m.debits, d)
	if len(m.debits) > maxDebits {
		m.debits = m.debits[1:]
	}
	m.end("debits").add(strconv.FormatUint(d.ID, 10), d.Leaf())
}

// applyCredit is spec 5.7.2: kind 0 buy, 1 conversion, 2 buyback slice.
func (m *exchangeModel) applyCredit(c *callCtx, id uint64, kind uint8, wallet [32]byte, amount, price int64) int {
	limit := int64(maxCredit)
	switch kind {
	case 1:
		limit = conversionCap
	case 2:
		limit = sliceMax
	}
	budget := amount
	if amount > limit || kind < 2 && !m.room(wallet, c.now) {
		budget = 0
	}
	if kind < 2 {
		room := m.windowRoom(c.now)
		if kind == 0 { // buys spend only below buyWindow: the rest of the window is for conversions (F1-3)
			room = max(0, room-(maxCredit-buyWindow))
		}
		budget = min(budget, room)
	}
	lo, hi := m.band.floor, m.band.ceil
	if kind < 2 && price > 0 {
		hi = min(hi, price)
	}
	most := maxFills
	if kind == 2 {
		most = sliceFills
	}
	if kind == 0 && m.claimOf(wallet) == 0 && budget > 0 {
		preview, _ := m.match(budget, lo, hi, most, false)
		var cs int64
		for _, f := range preview {
			cs += f.qty
		}
		if cs < oneCS {
			budget = 0
		}
	}
	fills, spent := m.match(budget, lo, hi, most, true)
	day := c.now / dayMs
	taker := wallet
	if kind == 2 {
		taker = [32]byte{}
	}
	var cs int64
	var payees [][32]byte
	var sums []int64
	for _, f := range fills {
		m.band.addFill(day, taker, f.maker, f.qty, f.cost)
		cs += f.qty
		j := slices.Index(payees, f.maker)
		if j < 0 {
			j = len(payees)
			payees, sums = append(payees, f.maker), append(sums, 0)
		}
		sums[j] += f.cost
	}
	if kind == 2 {
		m.addPot(m.epoch(c.now), cs)
	} else {
		if !m.creditClaim(wallet, cs, c.now, true) {
			throw("state", "claim")
		}
		m.win[0] += spent
	}
	from := m.nextDeb
	for j, p := range payees {
		m.debit(c, id, 1, p, sums[j])
	}
	if amount > spent {
		k := uint8(0)
		if kind == 2 {
			k = 2
		}
		m.debit(c, id, k, wallet, amount-spent)
	}
	m.applied[id] = creditApplied{amount, spent, from, m.nextDeb - 1}
	for len(m.applied) > winSize {
		delete(m.applied, sortedIDs(m.applied)[0])
	}
	return len(fills)
}

// exchangeCredit applies an ExchangeCredit certificate and its `credits` target end: the one way to apply it. It
// returns the fills it made.
func (m *exchangeModel) exchangeCredit(c *callCtx, f cert.Fact) int {
	id := num(f, 0)
	m.done.add(id)
	fills := m.applyCredit(c, id, uint8(num(f, 1)), word(f, 2), amt(f, 3), amt(f, 4))
	h := f.StructHash(c.w.bridge)
	m.end("credits").add(f.Key(), h)
	m.hashes.keep(id, h)
	return fills
}

// ---- relay ---------------------------------------------------------------------------------

func (m *exchangeModel) relay(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	mask := m.verify(c, f, sigs, 0)
	th := m.copy.th()
	switch f.Type {
	case cert.ExchangeCredit:
		need(mask, th.Majority)
		id := num(f, 0)
		if m.done.has(id) {
			throw("done", "credit")
		}
		if num(f, 1) > 2 {
			throw("mismatch", "kind")
		}
		m.exchangeCredit(c, f)
		return "applied"
	case cert.BandDay:
		need(mask, th.Majority)
		m.band.certify(amt(f, 0), c.now/dayMs, amt(f, 1), amt(f, 2), amt(f, 3))
		return "applied"
	case cert.Payout:
		need(mask, th.T)
		epoch, part := num(f, 0), min(num(f, 1), maxParts)
		first := part >= maxParts || !m.received(epoch, part)
		r := m.payout(c, epoch, part, f.Payload)
		if first {
			m.end("payouts").add(f.Key(), f.StructHash(c.w.bridge))
		}
		return r
	}
	throw("state", "type")
	return ""
}

func (m *exchangeModel) certDone(c *callCtx, t cert.Type, key string) string {
	n, ok := keyNum(key)
	switch t {
	case cert.ExchangeCredit:
		return yes(ok && m.done.has(n))
	case cert.BandDay:
		if !ok {
			return "none"
		}
		return m.band.done(int64(n), c.now/dayMs)
	case cert.Payout:
		a, b, found := strings.Cut(key, ":")
		epoch, ok1 := keyNum(a)
		part, ok2 := keyNum(b)
		if !found || !ok1 || !ok2 {
			return "none"
		}
		return m.potDone(epoch, part)
	}
	throw("state", "type")
	return ""
}

func (m *exchangeModel) params() map[string]string {
	return map[string]string{"MAX_CREDIT": units.CsUSDC(maxCredit).String(), "SLICE_MAX": units.CsUSDC(sliceMax).String(),
		"CONVERSION_MAX_HARD": units.CsUSDC(conversionCap).String(), "BAND_DOWN_MAX": strconv.Itoa(bandDownMax),
		"BAND_UP_MAX": strconv.Itoa(bandUpMax)}
}

func (m *exchangeModel) state() string {
	return bar(linkState(m.linked), m.nonce(), len(m.asks), len(m.claims), m.nextDeb, m.band.day)
}
