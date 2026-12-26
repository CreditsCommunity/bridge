package sim

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// CsUsdcToken (contracts/credits/src/token), its view in tokenview.go: the ledger with the EXCHANGE account, applied mint orders, burn and
// credit records, ExchangeDebits and the shortfall counter, the pause, the vault view and the buyback slices.
// The parking of small balances, and a user's transfer, approve and unpark, are in parking.go; transferFrom is not
// modelled.

const (
	oneUsd           = 1_000_000
	dustBelow        = 10_000
	delayThreshold   = 1_000_000_000
	maxDeposit       = 1_000_000_000_000
	maxOrderFee      = 2_000_000
	conversionHard   = 100_000_000
	keptRecords      = 512
	maxOpenCredits   = 1024
	creditsPerWallet = 8
	reservedCredits  = 256
	minSwapFee       = 50_000
	sliceMax         = 1_000_000_000
	debitRange       = 64
	swapFeeCap       = 10_000
	bridgeRateCap    = 10_000
	slotsPerEpoch    = 168

	pauseCooldownMs = 7 * dayMs
	pauseUnfoundMs  = 30 * dayMs
	pauseFullMs     = 72 * hourMs
	pauseReason     = 16
)

// exchangeAccount holds the csUSDC in flight to and inside Exchange.
var exchangeAccount = [32]byte{}

type burnRec struct {
	kind      uint8
	from      [32]byte
	to        common.Address
	amount    int64
	creditsTo [32]byte
	fallback  common.Address
	time      int64
}

type creditRec struct {
	kind                    uint8
	wallet                  [32]byte
	amount, price, residual int64
	time                    int64
}

type pauseEpisode struct {
	on                            bool
	nonce                         uint64
	since, fullUntil              int64
	by, second                    [32]byte
	hasBy, hasSecond              bool
	pausers, approvers, unfounded map[[32]byte]bool
	until                         map[[32]byte]int64
	// flagged: the unfounded flags to raise and to lower: off at, raised
	flagged map[[32]byte]*flagWish
}

type flagWish struct {
	offAt  int64
	raised bool
}

type tokenModel struct {
	base
	view  heldView
	flags flagTable
	pause pauseEpisode

	balances map[[32]byte]int64
	// approved are the open allowances, by owner: such a row is never parked
	approved  map[[32]byte]map[[32]byte]bool
	holderCap int
	// the parked balances: a root a bucket, the rows of the last parkKept buckets and the sum not taken back
	parkRoots                            [][32]byte
	parkKept                             []parkedRow
	parked                               int64
	supply, dust, fund                   int64
	bridgeFee, minWithdrawal, swapFeePpm int64
	bridgeFeeRate                        int64 // parts per million
	done                                 doneSet
	hashes                               appliedRing
	above                                uint64
	blocked                              bool
	blockedAt                            int64

	burns      map[uint64]burnRec
	nextBurn   uint64
	credits    map[uint64]*creditRec
	nextCredit uint64
	open       int
	residuals  int64

	epoch, slot, slice int64

	nextDebit, voids, paid uint64
	shortfalls             int64
	sfFrom, sfDebit        int64
	writtenOff             int64
	voided                 []uint64
	bound                  map[string]uint64
	migrationToken         [32]byte
	migrationVault         common.Address
	migrationAt            int64
}

func newToken() *tokenModel {
	return &tokenModel{
		base: base{target: cert.TargetToken, ends: ends("mintOrders", ">burns", ">credits", "debits", "sets",
			">flags.token", "decisions.token")},
		flags: flagTable{source: cert.TargetToken}, balances: map[[32]byte]int64{},
		approved: map[[32]byte]map[[32]byte]bool{}, holderCap: defaultHolderCap,
		pause:     pauseEpisode{until: map[[32]byte]int64{}, flagged: map[[32]byte]*flagWish{}},
		bridgeFee: 50_000, bridgeFeeRate: 5_000, minWithdrawal: 5_000_000, swapFeePpm: 1_000, burns: map[uint64]burnRec{},
		credits: map[uint64]*creditRec{}, slot: -1, sfFrom: -1, sfDebit: -1, bound: map[string]uint64{},
	}
}

func (t *tokenModel) opened(c *callCtx, _ uint64) {
	if t.genesis.cap > vaultFounderCap || t.genesis.dailyCap > t.genesis.cap/5 {
		throw("cap", "genesis")
	}
	t.view = heldView{cap: t.genesis.cap, dailyCap: t.genesis.dailyCap, at: c.now}
}

func (t *tokenModel) setApplied(*callCtx) {}

func (t *tokenModel) begin(c *callCtx) {
	t.snapshot(c.now, t.supply, int64(t.nextBurn), int64(t.done.below), int64(t.nextCredit), int64(t.nextDebit),
		max(0, t.of(exchangeAccount)), t.nonce())
	if !t.linked {
		return
	}
	if s := floorDiv(c.now-t.genesis.t0, hourMs); s > t.slot && !t.pause.on {
		if u := t.takeSlot(s); u > 0 {
			t.fund -= u
			t.pay(exchangeAccount, u)
			t.record(c, 2, exchangeAccount, u, 0)
		}
	}
	t.dec.runDue(c, t.pause.on, t)
	t.flagWork(c)
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

func (t *tokenModel) takeSlot(s int64) int64 {
	if s/slotsPerEpoch > t.epoch {
		t.epoch, t.slice = s/slotsPerEpoch, t.fund/slotsPerEpoch
	}
	t.slot = s
	if t.open >= maxOpenCredits {
		return 0
	}
	return min(t.slice, t.fund, sliceMax)
}

func (t *tokenModel) of(k [32]byte) int64 {
	if v, ok := t.balances[k]; ok {
		return v
	}
	return -1
}

// put writes u units for k; below 0.01 they go to the dust and the entry goes, except for EXCHANGE.
func (t *tokenModel) put(k [32]byte, u int64) {
	if u < dustBelow && (u == 0 || k != exchangeAccount) {
		t.dust += u
		delete(t.balances, k)
		delete(t.approved, k) // the owner's allowances go with its row
		return
	}
	t.balances[k] = u
}

func (t *tokenModel) pay(k [32]byte, u int64) { t.put(k, max(0, t.of(k))+u) }

func (t *tokenModel) credit(k [32]byte, u int64) {
	t.supply += u
	t.pay(k, u)
}

func (t *tokenModel) toFund(u int64) {
	t.supply += u
	t.fund += u
}

// bridgeFee is Amt.bridgeFee: max(minimum, floor(a × ratePpm / 10^6)), never above a; exact, without overflow.
func bridgeFee(a, minimum, ratePpm int64) int64 {
	return min(a, max(minimum, a/ppm*ratePpm+a%ppm*ratePpm/ppm))
}

// orderOverCaps is the cap check of Token.order: the fee at most 2 csUSDC plus 1 % of the order.
func orderOverCaps(net, fee, conv int64) bool {
	return fee > maxDeposit || conv > conversionHard || net > maxDeposit || net+fee+conv > maxDeposit ||
		net+fee+conv == 0 || fee > maxOrderFee+(net+fee+conv)/100
}

// burn takes u from f, fee of them to the buybackFund, the rest out of the supply.
func (t *tokenModel) burn(f [32]byte, u, fee int64) {
	if f == exchangeAccount {
		throw("address", "EXCHANGE")
	}
	b := max(0, t.of(f))
	if b < u {
		throw("amount", "balance")
	}
	t.put(f, b-u)
	t.fund += fee
	t.supply -= u - fee
}

// record opens a credit record and adds it to the credits source end.
func (t *tokenModel) record(c *callCtx, kind uint8, wallet [32]byte, u, price int64) uint64 {
	id := t.nextCredit
	t.nextCredit++
	t.credits[id] = &creditRec{kind, wallet, u, price, u, c.now}
	t.open++
	t.residuals += u
	for _, k := range sortedIDs(t.credits) {
		if k+keptRecords < t.nextCredit && t.credits[k].residual == 0 {
			delete(t.credits, k)
		}
	}
	t.end("credits").add(strconv.FormatUint(id, 10), t.creditRecord(id).Fact().StructHash(c.w.bridge))
	return id
}

func (t *tokenModel) creditRecord(id uint64) contracts.CreditRecord {
	r := t.credits[id]
	return contracts.CreditRecord{ID: id, Kind: r.kind, Wallet: r.wallet, Amount: units.CsUSDC(r.amount),
		Price: units.Price(r.price), TimeMs: r.time, Residual: units.CsUSDC(r.residual)}
}

func (t *tokenModel) burnRecord(id uint64) (contracts.BurnRecord, bool) {
	r, ok := t.burns[id]
	if !ok {
		return contracts.BurnRecord{}, false
	}
	return contracts.BurnRecord{ID: id, Kind: r.kind, From: r.from, To: r.to, Amount: units.CsUSDC(r.amount),
		CreditsTo: r.creditsTo, Fallback: r.fallback, TimeMs: r.time}, true
}

func (t *tokenModel) addBurn(c *callCtx, r burnRec) uint64 {
	id := t.nextBurn
	t.nextBurn++
	t.burns[id] = r
	if id >= keptRecords {
		delete(t.burns, id-keptRecords)
	}
	b, _ := t.burnRecord(id)
	t.end("burns").add(strconv.FormatUint(id, 10), b.Fact().StructHash(c.w.bridge))
	return id
}

// ---- user calls ----------------------------------------------------------------------------

// gate is Token's row of the state matrix for the user calls.
func (t *tokenModel) gate(notPaused, notBlocked bool) {
	if !t.linked {
		throw("state", "closed")
	}
	if t.pause.on && notPaused {
		throw("paused", "closed")
	}
	if t.blocked && notBlocked {
		throw("blocked", "closed")
	}
}

func (t *tokenModel) full(now int64) bool { return t.pause.on && now < t.pause.fullUntil }

func (t *tokenModel) burnForEvm(c *callCtx, a int64, to common.Address) uint64 {
	t.gate(false, false)
	fee := bridgeFee(a, t.bridgeFee, t.bridgeFeeRate)
	if t.blocked {
		fee = 0
	}
	if a < t.minWithdrawal || a <= fee {
		throw("amount", "minimum")
	}
	if t.pause.on && (t.full(c.now) || a-fee >= delayThreshold) {
		throw("paused", "burn")
	}
	if a-fee > t.view.dailyCap {
		throw("cap", "daily cap")
	}
	if to == (common.Address{}) || to == t.genesis.vault {
		throw("address", "vault")
	}
	t.burn(c.caller, a, fee)
	return t.addBurn(c, burnRec{from: c.caller, to: to, amount: a - fee, time: c.now})
}

// bridgeKey reports one of the bridge's own keys, never a recipient.
func (t *tokenModel) bridgeKey(k [32]byte) bool {
	if k == t.genesis.bridge || k == exchangeAccount {
		return true
	}
	for _, x := range t.genesis.contracts {
		if x == k {
			return true
		}
	}
	return false
}

func (t *tokenModel) migrate(c *callCtx, a int64, ct [32]byte, fb common.Address) uint64 {
	t.gate(true, false)
	if !t.blocked || t.migrationAt == 0 {
		throw("state", "migration")
	}
	if c.now < t.migrationAt+decisionDelayMs {
		throw("time", "migrate")
	}
	if t.bridgeKey(ct) || ct == t.migrationToken || fb == (common.Address{}) || fb == t.genesis.vault ||
		fb == t.migrationVault {
		throw("address", "migrate")
	}
	if a < t.minWithdrawal {
		throw("amount", "minimum")
	}
	if a > t.view.dailyCap {
		throw("cap", "daily cap")
	}
	t.burn(c.caller, a, 0)
	return t.addBurn(c, burnRec{1, c.caller, t.migrationVault, a, ct, fb, c.now})
}

func (t *tokenModel) toExchange(c *callCtx, a, maxPrice int64) uint64 {
	t.gate(true, true)
	if a < oneUsd || a > t.view.dailyCap {
		throw("amount", "bounds")
	}
	if maxPrice < 0 || maxPrice > vaultMaxCsPrice {
		throw("amount", "price")
	}
	mine := 0
	for _, r := range t.credits {
		if r.residual > 0 && r.wallet == c.caller {
			mine++
		}
	}
	if mine >= creditsPerWallet || t.open >= maxOpenCredits || mine > 0 && t.open >= maxOpenCredits-reservedCredits {
		throw("limit", "open credits")
	}
	fee := max(minSwapFee, a/oneUsd*t.swapFeePpm+(a%oneUsd*t.swapFeePpm+oneUsd-1)/oneUsd)
	t.burn(c.caller, a, fee)
	t.credit(exchangeAccount, a-fee)
	return t.record(c, 0, c.caller, a-fee, maxPrice)
}

// ---- relay ---------------------------------------------------------------------------------

func (t *tokenModel) relay(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	switch f.Type {
	case cert.VaultView:
		t.relayVaultView(c, f, sigs, 0, &t.view)
		return "applied"
	case cert.MintOrder:
		return t.order(c, f, sigs)
	case cert.ExchangeDebits:
		need(t.verify(c, f, sigs, 0), t.copy.th().T)
		if t.full(c.now) {
			throw("paused", "debits")
		}
		return t.relayDebits(c, f)
	case cert.Decision:
		mask := t.verify(c, f, sigs, 0)
		if uint8(num(f, 1)) == kindMigration {
			if !t.view.withdrawOnly {
				throw("state", "withdrawOnly")
			}
			key, value, _ := strings.Cut(f.Payload, "|")
			if t.bridgeKey(decisionKey(key)) || common.HexToAddress(value) == t.genesis.vault {
				throw("address", "migration")
			}
		}
		return t.receiveDecision(c, f, mask, t.pause.on, t)
	}
	throw("state", "type")
	return ""
}

func (t *tokenModel) order(c *callCtx, f cert.Fact, sigs [][65]byte) string {
	need(t.verify(c, f, sigs, 0), t.copy.th().T)
	if t.pause.on {
		throw("paused", "mint order")
	}
	t.mintOrder(c, f)
	return "applied"
}

// mintOrder applies a MintOrder certified at T; the window, the caps and `to` refuse it before any change.
func (t *tokenModel) mintOrder(c *callCtx, f cert.Fact) {
	id, to := num(f, 0), word(f, 1)
	net, fee, conv := amt(f, 2), amt(f, 3), amt(f, 4)
	if t.done.has(id) {
		throw("done", "order")
	}
	if id-t.done.below >= winSize {
		throw("limit", "window")
	}
	if orderOverCaps(net, fee, conv) {
		throw("cap", "order")
	}
	if to == exchangeAccount {
		throw("address", "EXCHANGE")
	}
	t.done.add(id)
	t.above = max(t.above, id+1)
	if t.blocked {
		net, fee, conv = net+fee+conv, 0, 0
	} else if t.open >= maxOpenCredits {
		net, conv = net+conv, 0
	}
	t.credit(to, net)
	t.toFund(fee)
	if conv > 0 {
		t.credit(exchangeAccount, conv)
		t.record(c, 1, to, conv, amt(f, 5))
	}
	h := f.StructHash(c.w.bridge)
	t.end("mintOrders").add(f.Key(), h)
	t.hashes.keep(id, h)
}

type debitRow struct {
	id, credit uint64
	kind       uint8
	wallet     [32]byte
	amount     int64
}

func (t *tokenModel) relayDebits(c *callCtx, f cert.Fact) string {
	from, n := num(f, 0), num(f, 1)-num(f, 0)+1
	if from != t.nextDebit {
		if from < t.nextDebit {
			throw("done", "fromId")
		}
		throw("state", "fromId")
	}
	if n > debitRange {
		throw("limit", "range")
	}
	rows := strings.Split(f.Payload, ",")
	if n < 1 || uint64(len(rows)) != n {
		throw("mismatch", "payload")
	}
	d := make([]debitRow, n)
	for i, row := range rows {
		e := strings.Split(row, ":")
		if len(e) != 5 {
			throw("mismatch", "debit")
		}
		id, err1 := strconv.ParseUint(e[0], 10, 64)
		credit, err2 := strconv.ParseUint(e[1], 10, 64)
		kind, err3 := strconv.ParseUint(e[2], 10, 8)
		a, err4 := units.ParseCsUSDC(e[4])
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil || a.String() != e[4] || a < 0 || id != from+uint64(i) ||
			kind > 2 || e[0]+":"+e[1]+":"+e[2] != fmt.Sprintf("%d:%d:%d", id, credit, kind) {
			throw("mismatch", "debit")
		}
		wallet, ok := base58Word(e[3])
		if !ok {
			throw("mismatch", "wallet")
		}
		d[i] = debitRow{id, credit, uint8(kind), wallet, int64(a)}
	}
	if s, short := t.debits(d, false); short {
		if int64(from) != t.sfFrom || int64(s) != t.sfDebit {
			t.shortfalls++
			t.sfFrom, t.sfDebit = int64(from), int64(s)
		}
		return "limit: shortfall " + strconv.FormatUint(s, 10)
	}
	t.debits(d, true)
	for _, x := range d {
		rec := contracts.DebitRecord{ID: x.id, CreditID: x.credit, Kind: x.kind, Wallet: x.wallet,
			Amount: units.CsUSDC(x.amount)}
		t.end("debits").add(strconv.FormatUint(x.id, 10), rec.Leaf())
	}
	return "applied"
}

// debits runs a range over the residuals as each earlier debit leaves them (lib Ledger.debits): the first valid
// debit, not voided by name, that its credit's backing does not cover is a shortfall.
func (t *tokenModel) debits(d []debitRow, apply bool) (uint64, bool) {
	left := map[uint64]int64{}
	ex, rs := max(0, t.of(exchangeAccount)), t.residuals
	for _, x := range d {
		r := t.credits[x.credit]
		l, seen := left[x.credit]
		if !seen && r != nil {
			l = r.residual
		}
		ok := l > 0 && x.amount > 0 && x.amount <= l
		if ok {
			switch x.kind {
			case 0:
				ok = r.kind < 2 && r.wallet == x.wallet
			case 1:
				ok = x.wallet != exchangeAccount
			default:
				ok = r.kind == 2
			}
		}
		named := slices.Contains(t.voided, x.id)
		backing := ex - (rs - l)
		if ok && !named && backing < x.amount {
			return x.id, true
		}
		var p int64
		if ok {
			p = max(0, min(x.amount, backing))
			left[x.credit] = l - x.amount
			rs -= x.amount
			ex -= p
		}
		if !apply {
			continue
		}
		if ok {
			r.residual -= x.amount
			t.residuals -= x.amount
			if r.residual == 0 {
				t.open--
			}
			t.writtenOff += x.amount - p
		}
		if p > 0 {
			t.put(exchangeAccount, ex)
			if x.kind == 2 {
				t.fund += p
			} else {
				t.pay(x.wallet, p)
			}
			t.paid++
		} else {
			t.voids++
		}
	}
	if apply {
		t.nextDebit = d[len(d)-1].id + 1
		t.voided = nil
	}
	return 0, false
}

// ---- getters -------------------------------------------------------------------------------

func (t *tokenModel) certDone(_ *callCtx, ty cert.Type, key string) string {
	n, ok := keyNum(key)
	switch ty {
	case cert.VaultView:
		return t.view.done(key)
	case cert.MintOrder:
		return yes(ok && t.done.has(n))
	case cert.ExchangeDebits:
		return yes(ok && n < t.nextDebit)
	}
	throw("state", "type")
	return ""
}

func (t *tokenModel) params() map[string]string {
	return map[string]string{"bridgeFee": units.CsUSDC(t.bridgeFee).String(),
		"minWithdrawal": units.CsUSDC(t.minWithdrawal).String(), "swapFee": units.CsUSDC(t.swapFeePpm).String(),
		"delayThreshold": units.CsUSDC(delayThreshold).String(),
		"bridgeFeeRate":  units.CsUSDC(t.bridgeFeeRate).String()}
}

func (t *tokenModel) holders() int {
	n := len(t.balances)
	if t.of(exchangeAccount) >= 0 {
		n--
	}
	return n
}

func (t *tokenModel) state() string {
	t0 := int64(-1)
	if t.linked {
		t0 = t.genesis.t0
	}
	return bar(linkState(t.linked), boolInt(t.blocked), t.blockedAt, t.nonce(), t.holders(), t0, t.migrationAt)
}

// linkState is Core.ST_NORMAL or ST_UNLINKED.
func linkState(linked bool) int {
	if linked {
		return 3
	}
	return 0
}
