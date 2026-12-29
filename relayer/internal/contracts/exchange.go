package contracts

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Methods of CsUsdcExchange.
const (
	mDebit         = "getDebit"
	mDebitsFrom    = "getDebitsFrom"
	mNextDebit     = "getNextDebitId"
	mCreditApplied = "getCreditApplied"
	mCreditWindow  = "getCreditWindow"
	mClaims        = "getClaims"
	mBounds        = "getBounds"
	mCsClaimable   = "getCsClaimable"
	mDeliverCs     = "deliverCs"
	mPot           = "getPot"
	mMarket        = "getMarket"
	mHeldBand      = "getBand"
	mBandDay       = "getBandDay"
)

var exchangeParams = []string{"MAX_CREDIT", "SLICE_MAX", "CONVERSION_MAX_HARD", "BAND_DOWN_MAX", "BAND_UP_MAX"}

// DebitRecord is a debit of Exchange.
type DebitRecord struct {
	ID, CreditID uint64
	Kind         uint8
	Wallet       [32]byte
	Amount       units.CsUSDC
	TimeMs       int64
}

// Leaf is the debit's channel leaf (Decision 8): keccak256(pad32(debitId) || pad32(creditId) || pad32(kind) ||
// wallet32 || pad32(units)).
func (d DebitRecord) Leaf() [32]byte {
	var data []byte
	for _, v := range []uint64{d.ID, d.CreditID, uint64(d.Kind)} {
		data = append(data, pad32(v)...)
	}
	data = append(data, d.Wallet[:]...)
	data = append(data, pad32(uint64(d.Amount))...)
	return keccak(data)
}

// CreditApplied is an applied credit Exchange still keeps.
type CreditApplied struct {
	Amount, Spent      units.CsUSDC
	FromDebit, ToDebit uint64
}

// CreditWindow is the 24-hour window of kind 0 and 1 credits.
type CreditWindow struct{ Applied24h, Room units.CsUSDC }

// Claim is a CS claim.
type Claim struct {
	Wallet           [32]byte
	CS               units.CS
	UntouchedSinceMs int64
}

// Pot is a reward pot.
type Pot struct {
	Epoch     uint64
	Pot, Paid units.CS
	Parts     uint64
	Closed    bool
}

// Market is the held band; Day is -1 before the genesis.
type Market struct {
	Ref, Floor, Ceil units.Price
	Day              int64
	LastPrice, VWAP7 units.Price
}

// HeldBand is the band Exchange holds (getBand): Day is that of the last applied BandDay or of the genesis, -1 before
// the genesis. No block time is read: the range stands, whatever the day, until a newer BandDay is applied.
type HeldBand struct {
	Day              int64
	Ref, Floor, Ceil units.Price
}

// BandDaySums are the accumulators of a day at the four thresholds, with each one's last qualifying day (-1 none).
type BandDaySums struct {
	Day         uint64
	ByThreshold [4]struct {
		CS      units.CS
		Usdc    units.CsUSDC
		N       uint64
		LastDay int64
	}
}

// Exchange is CsUsdcExchange.
type Exchange interface {
	Common
	// RelayMany relays 1 to 16 ExchangeCredit certificates of type t in one call, one answer an entry (spec 5.4).
	RelayMany(ctx context.Context, t cert.Type, list []cert.Signed) ([]EntryAnswer, error)
	DebitsFrom(ctx context.Context, id uint64, n int) ([]DebitRecord, error)
	Debit(ctx context.Context, id uint64) (DebitRecord, bool, error)
	NextDebitID(ctx context.Context) (uint64, error)
	// CreditApplied is ErrNoRecord when the credit is not kept.
	CreditApplied(ctx context.Context, creditID uint64) (CreditApplied, error)
	// Applied is, for each of the ids id to id+n-1 (n 1 to 256), the record hash (the `credits` leaf) of the applied
	// credit, while Exchange holds it.
	Applied(ctx context.Context, id uint64, n int) ([]AppliedHash, error)
	// CreditWindow is the window at the hour of Exchange's last call: the room is the real one or less. BandDay is a
	// timed read.
	CreditWindow(ctx context.Context) (CreditWindow, error)
	Claims(ctx context.Context, from, count int) ([]Claim, error)
	// ClaimSlots are the CS claims held and the most the table takes (getBounds): a waiting Payout needs a free one.
	ClaimSlots(ctx context.Context) (used, bound uint64, err error)
	CsClaimable(ctx context.Context, wallet [32]byte) (units.CS, error)
	DeliverCs(ctx context.Context, wallet [32]byte) error
	// Register runs Exchange's lazy work (its hourly snapshot) and nothing else.
	Register(ctx context.Context) error
	Pot(ctx context.Context, epoch uint64) (Pot, error)
	Market(ctx context.Context) (Market, error)
	// HeldBand is Market's band without its display values.
	HeldBand(ctx context.Context) (HeldBand, error)
	// BandDay is ErrNoRecord for a day outside [today - 2, today].
	BandDay(ctx context.Context, day uint64) (BandDaySums, error)
}

type exchange struct{ conn }

// NewExchange is Exchange at addr, called by key; maxFee below 0.03 CS panics.
func NewExchange(n *credits.Node, key credits.Signer, addr [32]byte, maxFee uint16, opts ...Option) Exchange {
	return &exchange{newConn(n, key, addr, maxFee, cert.TargetExchange, exchangeParams, opts)}
}

// RelayMany implements Exchange.
func (e *exchange) RelayMany(ctx context.Context, t cert.Type, list []cert.Signed) ([]EntryAnswer, error) {
	return e.relayMany(ctx, t, list)
}

// CertDone answers BandDay from getState (bandDay >= day: applied), so that no timed read is made (Decision 31).
func (e *exchange) CertDone(ctx context.Context, t cert.Type, key string) (CertDone, error) {
	if t != cert.BandDay {
		return e.conn.CertDone(ctx, t, key)
	}
	day, ok := decimal(key)
	if !ok || day > math.MaxInt64 {
		return CertDone{}, fmt.Errorf("contracts: BandDay key %q", key)
	}
	s, err := e.text(ctx, "getState")
	if err != nil {
		return CertDone{}, err
	}
	held, err := parseOne(s, 6, func(r *record, v *int64) {
		r.small(3)
		r.i64()
		r.u64()
		r.u64()
		r.u64()
		*v = r.i64()
	})
	if err != nil {
		return CertDone{}, err
	}
	if held >= int64(day) {
		return CertDone{State: "applied"}, nil
	}
	return CertDone{State: "none"}, nil
}

func fillDebit(r *record, d *DebitRecord) {
	d.ID, d.CreditID, d.Kind = r.u64(), r.u64(), uint8(r.small(2))
	d.Wallet, d.Amount, d.TimeMs = r.key(), r.usdc(), int64(r.u64())
}

func (e *exchange) Debit(ctx context.Context, id uint64) (DebitRecord, bool, error) {
	return optional(ctx, &e.conn, mDebit, id, 6, fillDebit, func(d DebitRecord) uint64 { return d.ID })
}

func (e *exchange) DebitsFrom(ctx context.Context, id uint64, n int) ([]DebitRecord, error) {
	return from(ctx, &e.conn, mDebitsFrom, id, n, 6, fillDebit)
}

func (e *exchange) NextDebitID(ctx context.Context) (uint64, error) { return e.long(ctx, mNextDebit) }

func (e *exchange) CreditApplied(ctx context.Context, creditID uint64) (CreditApplied, error) {
	v, ok, err := optional(ctx, &e.conn, mCreditApplied, creditID, 4, func(r *record, v *CreditApplied) {
		v.Amount, v.Spent, v.FromDebit, v.ToDebit = r.usdc(), r.usdc(), r.u64(), r.u64()
	}, nil)
	if err == nil && !ok {
		err = ErrNoRecord
	}
	return v, err
}

func (e *exchange) Applied(ctx context.Context, id uint64, n int) ([]AppliedHash, error) {
	return e.applied(ctx, id, n)
}

func (e *exchange) CreditWindow(ctx context.Context) (CreditWindow, error) {
	s, err := e.text(ctx, mCreditWindow)
	if err != nil {
		return CreditWindow{}, err
	}
	return parseOne(s, 2, func(r *record, v *CreditWindow) { v.Applied24h, v.Room = r.usdc(), r.usdc() })
}

func (e *exchange) Claims(ctx context.Context, fromIndex, count int) ([]Claim, error) {
	if fromIndex < 0 || fromIndex > math.MaxInt32 || count < 1 || count > maxList {
		return nil, fmt.Errorf("contracts: claims from %s, %d", strconv.Itoa(fromIndex), count)
	}
	s, err := e.text(ctx, mClaims, credits.VInt(int32(fromIndex)), credits.VInt(int32(count)))
	if err != nil {
		return nil, err
	}
	return parseList(s, count, 3, func(r *record, v *Claim) {
		v.Wallet, v.CS, v.UntouchedSinceMs = r.key(), r.cs(), int64(r.u64())
	})
}

func (e *exchange) ClaimSlots(ctx context.Context) (used, bound uint64, err error) {
	s, err := e.text(ctx, mBounds)
	if err != nil {
		return 0, 0, err
	}
	// asks|claims|debits|credits|pots|pending entries, each n/bound
	claims, err := parseOne(s, 6, func(r *record, v *string) {
		r.next()
		*v = r.next()
		for range 4 {
			r.next()
		}
	})
	if err != nil {
		return 0, 0, err
	}
	n, of, ok := strings.Cut(claims, "/")
	used, ok1 := decimal(n)
	bound, ok2 := decimal(of)
	if !ok || !ok1 || !ok2 || used > bound {
		return 0, 0, badAnswer("getBounds claims %q", clip(claims))
	}
	return used, bound, nil
}

func (e *exchange) CsClaimable(ctx context.Context, wallet [32]byte) (units.CS, error) {
	v, err := e.amount(ctx, mCsClaimable, credits.VString(b58(wallet)))
	return units.CS(v), err
}

func (e *exchange) Register(ctx context.Context) error { return e.call(ctx, "register") }

func (e *exchange) DeliverCs(ctx context.Context, wallet [32]byte) error {
	return e.call(ctx, mDeliverCs, credits.VString(b58(wallet)))
}

func (e *exchange) Pot(ctx context.Context, epoch uint64) (Pot, error) {
	v, ok, err := optional(ctx, &e.conn, mPot, epoch, 5, func(r *record, v *Pot) {
		v.Epoch, v.Pot, v.Paid, v.Parts, v.Closed = r.u64(), r.cs(), r.cs(), r.u64(), r.bit()
	}, func(p Pot) uint64 { return p.Epoch })
	if err == nil && !ok {
		err = ErrNoRecord
	}
	return v, err
}

func (e *exchange) Market(ctx context.Context) (Market, error) {
	s, err := e.text(ctx, mMarket)
	if err != nil {
		return Market{}, err
	}
	return parseOne(s, 6, func(r *record, v *Market) {
		v.Ref, v.Floor, v.Ceil = r.usdc(), r.usdc(), r.usdc()
		v.Day = r.i64()
		v.LastPrice, v.VWAP7 = r.usdc(), r.usdc()
	})
}

func (e *exchange) HeldBand(ctx context.Context) (HeldBand, error) {
	s, err := e.text(ctx, mHeldBand)
	if err != nil {
		return HeldBand{}, err
	}
	return parseOne(s, 4, func(r *record, v *HeldBand) {
		v.Day = r.i64()
		v.Ref, v.Floor, v.Ceil = r.usdc(), r.usdc(), r.usdc()
	})
}

func (e *exchange) BandDay(ctx context.Context, day uint64) (BandDaySums, error) {
	p, err := long(day)
	if err != nil {
		return BandDaySums{}, err
	}
	s, err := e.timed(ctx, mBandDay, false, p)
	if err != nil {
		return BandDaySums{}, err
	}
	if s == "" {
		return BandDaySums{}, ErrNoRecord
	}
	v, err := parseOne(s, 17, func(r *record, v *BandDaySums) {
		v.Day = r.u64()
		for i := range v.ByThreshold {
			t := &v.ByThreshold[i]
			t.CS, t.Usdc, t.N, t.LastDay = r.cs(), r.usdc(), r.u64(), r.i64()
		}
	})
	if err == nil && v.Day != day {
		return BandDaySums{}, badAnswer("getBandDay of %d answered %d", day, v.Day)
	}
	return v, err
}
