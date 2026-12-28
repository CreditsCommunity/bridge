package contracts

import (
	"context"
	"math"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Methods of CsUsdcToken.
const (
	mBalanceOf      = "balanceOf"
	mTotalSupply    = "totalSupply"
	mOrdersApplied  = "getOrdersApplied"
	mApplied        = "getApplied" // Token's and Exchange's
	mBurn           = "getBurn"
	mBurnsFrom      = "getBurnsFrom"
	mNextWithdrawal = "getNextWithdrawalId"
	mNextCredit     = "getNextCreditId"
	mCredit         = "getCredit"
	mCreditsFrom    = "getCreditsFrom"
	mOpenCredits    = "getOpenCredits"
	mDebits         = "getDebits"
	mShortfalls     = "getShortfalls"
	mTokenEpoch     = "getEpoch"
	mFlag           = "getFlag"
	mPause          = "getPause"
	mVaultView      = "getVaultView"
	mAccounts       = "getAccounts"
	mParkedInfo     = "getParkedInfo"
	mParked         = "getParked"
	mPauseCall      = "pause"
	mApproveUnpause = "approveUnpause"
	mRegister       = "register"
)

var tokenParams = []string{"bridgeFee", "minWithdrawal", "swapFee", "delayThreshold", "bridgeFeeRate"}

// Window is getOrdersApplied.
type Window struct{ MintedBelow, MintedAbove uint64 }

// BurnRecord is a burn request (the Burn fields and the time).
type BurnRecord struct {
	ID        uint64
	Kind      uint8
	From      [32]byte
	To        common.Address
	Amount    units.CsUSDC
	CreditsTo [32]byte
	Fallback  common.Address
	TimeMs    int64
}

// Fact is the Burn certificate. The record must come from a getter (or hold values a certificate takes).
func (b BurnRecord) Fact() cert.Fact {
	return must(cert.NewBurn(b.ID, b.Kind, b.From, b.To, b.Amount, b.CreditsTo, b.Fallback))
}

// Leaf is the channel leaf of the burn: hashStruct(Burn) of the bridge (Decision 8).
func (b BurnRecord) Leaf(bridge [32]byte) [32]byte { return b.Fact().StructHash(bridge) }

// CreditRecord is an exchange credit (the ExchangeCredit fields, the time and what is left of it).
type CreditRecord struct {
	ID       uint64
	Kind     uint8
	Wallet   [32]byte
	Amount   units.CsUSDC
	Price    units.Price
	TimeMs   int64
	Residual units.CsUSDC
}

// Fact is the ExchangeCredit certificate.
func (c CreditRecord) Fact() cert.Fact {
	return must(cert.NewExchangeCredit(c.ID, c.Kind, c.Wallet, c.Amount, c.Price))
}

// Leaf is the channel leaf of the credit as created: the residual is not in it (Decision 8).
func (c CreditRecord) Leaf(bridge [32]byte) [32]byte { return c.Fact().StructHash(bridge) }

func must(f cert.Fact, err error) cert.Fact {
	if err != nil {
		panic(err)
	}
	return f
}

// OpenCredits is getOpenCredits.
type OpenCredits struct{ Open, ReservedFree, PerWallet uint64 }

// DebitsState is getDebits.
type DebitsState struct{ Next, Void, Paid uint64 }

// Shortfalls is getShortfalls; FromID and DebitID are -1 when there was none.
type Shortfalls struct {
	Count, FromID, DebitID int64
	Voided                 []uint64
	WrittenOff             units.CsUSDC
}

// TokenEpoch is getEpoch; Slot is -1 before the first.
type TokenEpoch struct {
	Epoch             uint64
	Slot              int64
	SliceBudget, Fund units.CsUSDC
}

// Flag is getFlag: all zero for a flag never set.
type Flag struct {
	Seq  uint64
	On   bool
	AtMs int64
}

// PauseState is getPause. By and Second are node wallets, zero when there is none; SinceMs and FullUntilMs are -1 when
// there is none.
type PauseState struct {
	Kind        uint8 // 0 none, 1 single, 2 full
	Nonce       uint64
	By, Second  [32]byte
	HasBy       bool
	HasSecond   bool
	SinceMs     int64
	FullUntilMs int64
}

// Accounts is getAccounts, one consistent reading of Token's ledgers.
type Accounts struct{ Supply, Exchange, Dust, Fund, Residuals, Parked units.CsUSDC }

// ParkedInfo is getParkedInfo (spec 5.5.2 "Parking"): the buckets made, the most there can be, the lowest bucket whose
// rows are still shown, and the sum still parked.
type ParkedInfo struct {
	Buckets, Max, FirstKept uint64
	Parked                  units.CsUSDC
}

// ParkedRow is one leaf of a bucket; a taken one has no wallet and no amount.
type ParkedRow struct {
	Wallet [32]byte
	Amount units.CsUSDC
	Taken  bool
}

// ParkedList is getParked of a bucket: its root as it is now and, for the last 4 buckets, its 256 rows by index (Rows
// is nil when Token no longer shows them).
type ParkedList struct {
	Root [32]byte
	Rows []ParkedRow
}

// parkedRows are the leaves of a bucket.
const parkedRows = 256

// Token is CsUsdcToken.
type Token interface {
	Common
	// RelayMany relays 1 to 16 MintOrder certificates of type t in one call, one answer an entry (spec 5.4).
	RelayMany(ctx context.Context, t cert.Type, list []cert.Signed) ([]EntryAnswer, error)
	OrdersApplied(ctx context.Context) (Window, error)
	// Applied is, for each of the ids id to id+n-1 (n 1 to 256), the record hash (the `mintOrders` leaf) of the applied
	// mint order, while Token holds it.
	Applied(ctx context.Context, id uint64, n int) ([]AppliedHash, error)
	Burn(ctx context.Context, id uint64) (BurnRecord, bool, error)
	BurnsFrom(ctx context.Context, id uint64, n int) ([]BurnRecord, error)
	NextWithdrawalID(ctx context.Context) (uint64, error)
	Credit(ctx context.Context, id uint64) (CreditRecord, bool, error)
	CreditsFrom(ctx context.Context, id uint64, n int) ([]CreditRecord, error)
	// NextCreditID is the id the next credit takes: the list getters show only the kept ones below it.
	NextCreditID(ctx context.Context) (uint64, error)
	OpenCredits(ctx context.Context) (OpenCredits, error)
	Debits(ctx context.Context) (DebitsState, error)
	Shortfalls(ctx context.Context) (Shortfalls, error)
	Epoch(ctx context.Context) (TokenEpoch, error)
	Flag(ctx context.Context, nodeWallet [32]byte, reason uint8) (Flag, error)
	// Pause is the pause state: one timed read at start, then one only after a member of Token's copy has made a
	// successful pause or approveUnpause call; in between the full level's end is computed (Decision 31).
	Pause(ctx context.Context) (PauseState, error)
	PauseCall(ctx context.Context, reason string) error
	ApproveUnpause(ctx context.Context, nonce uint64, unfounded bool) error
	VaultView(ctx context.Context) (cert.VaultValues, uint64, error)
	Register(ctx context.Context) error
	TotalSupply(ctx context.Context) (units.CsUSDC, error)
	Accounts(ctx context.Context) (Accounts, error)
	BalanceOf(ctx context.Context, wallet [32]byte) (units.CsUSDC, error)
	ParkedInfo(ctx context.Context) (ParkedInfo, error)
	// Parked is false for a bucket there is not.
	Parked(ctx context.Context, bucket uint64) (ParkedList, bool, error)
}

type token struct {
	conn
	watch PauseWatch
}

// NewToken is Token at addr, called by key; maxFee below 0.03 CS panics.
func NewToken(n *credits.Node, key credits.Signer, addr [32]byte, maxFee uint16, opts ...Option) Token {
	return &token{conn: newConn(n, key, addr, maxFee, cert.TargetToken, tokenParams, opts)}
}

func (t *token) OrdersApplied(ctx context.Context) (Window, error) {
	s, err := t.text(ctx, mOrdersApplied)
	if err != nil {
		return Window{}, err
	}
	return parseOne(s, 2, func(r *record, w *Window) { w.MintedBelow, w.MintedAbove = r.u64(), r.u64() })
}

func (t *token) Applied(ctx context.Context, id uint64, n int) ([]AppliedHash, error) {
	return t.applied(ctx, id, n)
}

func fillBurn(r *record, b *BurnRecord) {
	b.ID, b.Kind, b.From, b.To = r.u64(), uint8(r.small(1)), r.word(), r.addr()
	b.Amount, b.CreditsTo, b.Fallback, b.TimeMs = r.units(), r.word(), r.addr(), int64(r.u64())
}

func (t *token) Burn(ctx context.Context, id uint64) (BurnRecord, bool, error) {
	return optional(ctx, &t.conn, mBurn, id, 8, fillBurn, func(b BurnRecord) uint64 { return b.ID })
}

func (t *token) BurnsFrom(ctx context.Context, id uint64, n int) ([]BurnRecord, error) {
	return from(ctx, &t.conn, mBurnsFrom, id, n, 8, fillBurn)
}

func (t *token) NextWithdrawalID(ctx context.Context) (uint64, error) {
	return t.long(ctx, mNextWithdrawal)
}

func (t *token) NextCreditID(ctx context.Context) (uint64, error) { return t.long(ctx, mNextCredit) }

func fillCredit(r *record, c *CreditRecord) {
	c.ID, c.Kind, c.Wallet = r.u64(), uint8(r.small(2)), r.word()
	c.Amount, c.Price, c.TimeMs, c.Residual = r.units(), r.units(), int64(r.u64()), r.units()
}

func (t *token) Credit(ctx context.Context, id uint64) (CreditRecord, bool, error) {
	return optional(ctx, &t.conn, mCredit, id, 7, fillCredit, func(c CreditRecord) uint64 { return c.ID })
}

func (t *token) CreditsFrom(ctx context.Context, id uint64, n int) ([]CreditRecord, error) {
	return from(ctx, &t.conn, mCreditsFrom, id, n, 7, fillCredit)
}

func (t *token) OpenCredits(ctx context.Context) (OpenCredits, error) {
	s, err := t.text(ctx, mOpenCredits)
	if err != nil {
		return OpenCredits{}, err
	}
	return parseOne(s, 3, func(r *record, o *OpenCredits) { o.Open, o.ReservedFree, o.PerWallet = r.u64(), r.u64(), r.u64() })
}

func (t *token) Debits(ctx context.Context) (DebitsState, error) {
	s, err := t.text(ctx, mDebits)
	if err != nil {
		return DebitsState{}, err
	}
	return parseOne(s, 3, func(r *record, d *DebitsState) { d.Next, d.Void, d.Paid = r.u64(), r.u64(), r.u64() })
}

func (t *token) Shortfalls(ctx context.Context) (Shortfalls, error) {
	s, err := t.text(ctx, mShortfalls)
	if err != nil {
		return Shortfalls{}, err
	}
	return parseOne(s, 5, func(r *record, v *Shortfalls) {
		v.Count, v.FromID, v.DebitID = int64(r.u64()), r.i64(), r.i64()
		if list := r.next(); list != "" {
			ids := strings.Split(list, ",")
			if len(ids) > 64 {
				r.fail("voided ids", list)
				return
			}
			for _, id := range ids {
				n, ok := decimal(id)
				if !ok || n > math.MaxInt64 {
					r.fail("voided id", id)
					return
				}
				v.Voided = append(v.Voided, n)
			}
		}
		v.WrittenOff = r.usdc()
	})
}

func (t *token) Epoch(ctx context.Context) (TokenEpoch, error) {
	s, err := t.text(ctx, mTokenEpoch)
	if err != nil {
		return TokenEpoch{}, err
	}
	return parseOne(s, 4, func(r *record, e *TokenEpoch) {
		e.Epoch, e.Slot, e.SliceBudget, e.Fund = r.u64(), r.i64(), r.usdc(), r.usdc()
	})
}

func (c *conn) flag(ctx context.Context, nodeWallet [32]byte, reason uint8) (Flag, error) {
	s, err := c.text(ctx, mFlag, credits.VString(b58(nodeWallet)), credits.VInt(int32(reason)))
	if err != nil {
		return Flag{}, err
	}
	return parseOne(s, 3, func(r *record, f *Flag) { f.Seq, f.On, f.AtMs = r.u64(), r.bit(), int64(r.u64()) })
}

func (t *token) Flag(ctx context.Context, nodeWallet [32]byte, reason uint8) (Flag, error) {
	return t.flag(ctx, nodeWallet, reason)
}

func (t *token) PauseCall(ctx context.Context, reason string) error {
	return t.call(ctx, mPauseCall, credits.VString(reason))
}

func (t *token) ApproveUnpause(ctx context.Context, nonce uint64, unfounded bool) error {
	n, err := long(nonce)
	if err != nil {
		return err
	}
	return t.call(ctx, mApproveUnpause, n, credits.VBool(unfounded))
}

func (t *token) Register(ctx context.Context) error { return t.call(ctx, mRegister) }

func (t *token) TotalSupply(ctx context.Context) (units.CsUSDC, error) {
	v, err := t.amount(ctx, mTotalSupply)
	return units.CsUSDC(v), err
}

func (t *token) BalanceOf(ctx context.Context, wallet [32]byte) (units.CsUSDC, error) {
	v, err := t.amount(ctx, mBalanceOf, credits.VString(b58(wallet)))
	return units.CsUSDC(v), err
}

func (t *token) Accounts(ctx context.Context) (Accounts, error) {
	s, err := t.text(ctx, mAccounts)
	if err != nil {
		return Accounts{}, err
	}
	return parseOne(s, 6, func(r *record, a *Accounts) {
		a.Supply, a.Exchange, a.Dust, a.Fund = r.usdc(), r.usdc(), r.usdc(), r.usdc()
		a.Residuals, a.Parked = r.usdc(), r.usdc()
	})
}

// RelayMany implements Token.
func (x *token) RelayMany(ctx context.Context, t cert.Type, list []cert.Signed) ([]EntryAnswer, error) {
	return x.relayMany(ctx, t, list)
}

func (t *token) ParkedInfo(ctx context.Context) (ParkedInfo, error) {
	s, err := t.text(ctx, mParkedInfo)
	if err != nil {
		return ParkedInfo{}, err
	}
	return ParseParkedInfo(s)
}

// ParseParkedInfo reads the answer of getParkedInfo.
func ParseParkedInfo(s string) (ParkedInfo, error) {
	return parseOne(s, 4, func(r *record, v *ParkedInfo) {
		v.Buckets, v.Max, v.FirstKept, v.Parked = r.u64(), r.u64(), r.u64(), r.usdc()
		if v.Buckets > v.Max || v.FirstKept > v.Buckets {
			r.fail("buckets", s)
		}
	})
}

func (t *token) Parked(ctx context.Context, bucket uint64) (ParkedList, bool, error) {
	p, err := long(bucket)
	if err != nil {
		return ParkedList{}, false, err
	}
	s, err := t.text(ctx, mParked, p)
	if err != nil || s == "" {
		return ParkedList{}, false, err
	}
	l, err := ParseParked(s)
	return l, err == nil, err
}

// ParseParked reads the answer of getParked for a bucket there is: the root and, when they are shown, the rows
// wallet|amount or -.
func ParseParked(s string) (ParkedList, error) {
	l, err := lines(s, parkedRows+1)
	if err != nil {
		return ParkedList{}, err
	}
	root, ok := hexWord(l[0])
	if !ok || len(l) != 1 && len(l) != parkedRows+1 {
		return ParkedList{}, badAnswer("getParked: root %q and %d rows", clip(l[0]), len(l)-1)
	}
	out := ParkedList{Root: root}
	for _, line := range l[1:] {
		if line == "-" {
			out.Rows = append(out.Rows, ParkedRow{Taken: true})
			continue
		}
		row, err := parseOne(line, 2, func(r *record, v *ParkedRow) {
			v.Wallet, v.Amount = r.key(), r.usdc()
			// only balances above nothing and below 1 csUSDC are parked
			if v.Amount <= 0 || v.Amount >= 1_000_000 {
				r.fail("parked amount", line)
			}
		})
		if err != nil {
			return ParkedList{}, err
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

func (t *token) VaultView(ctx context.Context) (cert.VaultValues, uint64, error) {
	return t.vaultView(ctx)
}

func pauseState(s string) (PauseState, error) {
	return parseOne(s, 6, func(r *record, p *PauseState) {
		p.Kind, p.Nonce = uint8(r.small(2)), r.u64()
		p.By, p.HasBy = r.optionalWord()
		p.Second, p.HasSecond = r.optionalWord()
		p.SinceMs, p.FullUntilMs = r.i64(), r.i64()
	})
}

// optionalWord is 0x + 64 hex, or -1 for none.
func (r *record) optionalWord() ([32]byte, bool) {
	if r.f[r.i] == "-1" {
		r.i++
		return [32]byte{}, false
	}
	return r.word(), true
}

// at is the state at now: the full level ends by itself at FullUntilMs.
func (p PauseState) at(now int64) PauseState {
	if p.Kind == 2 && p.FullUntilMs >= 0 && now >= p.FullUntilMs {
		p.Kind = 1
	}
	return p
}

func (t *token) Pause(ctx context.Context) (PauseState, error) {
	return t.watch.State(ctx, t.pauseSource())
}

// WarmPause reads the pause if this reader has read none (PauseWatch.Warm).
func (t *token) WarmPause(ctx context.Context) error { return t.watch.Warm(ctx, t.pauseSource()) }

func (t *token) pauseSource() PauseSource {
	return PauseSource{
		Log:     t.log,
		Address: t.addr,
		History: t.node,
		Members: func(ctx context.Context) ([][32]byte, error) {
			set, err := t.CopySet(ctx, -1)
			var out [][32]byte
			for _, m := range set.Members {
				out = append(out, m.NodeWallet)
			}
			return out, err
		},
		Read: func(ctx context.Context) (PauseState, error) {
			s, err := t.text(ctx, mPause)
			if err != nil {
				return PauseState{}, err
			}
			return pauseState(s)
		},
		Head: func(ctx context.Context) (int64, error) {
			s, err := t.node.Sync(ctx)
			return s.LastBlock, err
		},
		Now: t.Time,
	}
}
