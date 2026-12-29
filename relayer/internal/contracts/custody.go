package contracts

import (
	"context"
	"fmt"
	"math"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Methods of CsUsdcCustody.
const (
	mWithdrawal          = "getWithdrawal"
	mWithdrawalsFrom     = "getWithdrawalsFrom"
	mWithdrawalRoot      = "getWithdrawalRoot"
	mWithdrawalFoldRoot  = "getWithdrawalFoldRoot"
	mFalseClaim          = "getFalseClaim"
	mFalseClaimOf        = "getFalseClaimOf"
	mSignerHistory       = "getSignerHistory"
	mProveFalseSignature = "proveFalseSignature"
)

var custodyParams = []string{"creditsConfirmations", "proofDepthMs"}

// Withdrawal is a withdrawal record of Custody. CreditsTo and Fallback are zero for kind 0.
type Withdrawal struct {
	ID        uint64
	Kind      uint8
	From      [32]byte
	To        common.Address
	CreditsTo [32]byte
	Fallback  common.Address
	Amount    units.CsUSDC
	TimeMs    int64
	Hash      [32]byte // hashStruct of the claim, the record's leaf
}

// Claim is the vault's Claim of the record.
func (w Withdrawal) Claim() eip712.Claim {
	return eip712.Claim{WithdrawalID: w.ID, Kind: w.Kind, To: w.To, Amount: big.NewInt(int64(w.Amount)),
		CreditsTo: w.CreditsTo, Fallback: w.Fallback}
}

// FalseClaimRec is a false claim Custody recorded.
type FalseClaimRec struct {
	FalseID      uint64
	Signer       common.Address
	WithdrawalID uint64
	ClaimHash    [32]byte
	Prover       [32]byte
	ProvedAt     uint64
}

// Fact is the FalseClaim certificate.
func (c FalseClaimRec) Fact() cert.Fact {
	return must(cert.NewFalseClaim(c.FalseID, c.Signer, c.WithdrawalID, c.ClaimHash, c.Prover, c.ProvedAt))
}

// HistoryRec is a key of the signer history; Marked has a false claim.
type HistoryRec struct {
	Signer     common.Address
	NodeWallet [32]byte
	Marked     bool
}

// Proof is the arguments of proveFalseSignature. MerklePath is the leaf and its siblings, empty for a kept record.
type Proof struct {
	ID         uint64
	Kind       uint8
	To         common.Address
	Amount     units.CsUSDC
	CreditsTo  [32]byte
	Fallback   common.Address
	Sig        [65]byte
	MerklePath []byte
}

// Custody is CsUsdcCustody.
type Custody interface {
	Common
	// RelayMany relays 1 to 16 Burn certificates of type t in one call, one answer an entry (spec 5.4).
	RelayMany(ctx context.Context, t cert.Type, list []cert.Signed) ([]EntryAnswer, error)
	Withdrawal(ctx context.Context, id uint64) (Withdrawal, bool, error)
	WithdrawalsFrom(ctx context.Context, id uint64, n int) ([]Withdrawal, error)
	WithdrawalRoot(ctx context.Context, bucket uint64) ([32]byte, bool, error)
	WithdrawalFoldRoot(ctx context.Context, fold uint64) ([32]byte, bool, error)
	NextWithdrawalID(ctx context.Context) (uint64, error)
	FalseClaim(ctx context.Context, id uint64) (FalseClaimRec, bool, error)
	FalseClaimOf(ctx context.Context, signer common.Address) (uint64, bool, error)
	SignerHistory(ctx context.Context, from, count int) ([]HistoryRec, error)
	ProveFalseSignature(ctx context.Context, p Proof) (uint64, error)
}

type custody struct{ conn }

// NewCustody is Custody at addr, called by key; maxFee below 0.03 CS panics.
func NewCustody(n *credits.Node, key credits.Signer, addr [32]byte, maxFee uint16, opts ...Option) Custody {
	return &custody{newConn(n, key, addr, maxFee, cert.TargetCustody, custodyParams, opts)}
}

// RelayMany implements Custody.
func (c *custody) RelayMany(ctx context.Context, t cert.Type, list []cert.Signed) ([]EntryAnswer, error) {
	return c.relayMany(ctx, t, list)
}

func fillWithdrawal(r *record, w *Withdrawal) {
	w.ID, w.Kind, w.From, w.To = r.u64(), uint8(r.small(1)), r.key(), r.addr()
	if w.Kind == 1 {
		w.CreditsTo, w.Fallback = r.key(), r.addr()
	} else {
		r.empty()
		r.empty()
	}
	w.Amount, w.TimeMs, w.Hash = r.usdc(), int64(r.u64()), r.word()
}

func (r *record) empty() {
	if s := r.next(); s != "" {
		r.fail("empty field", s)
	}
}

func (c *custody) Withdrawal(ctx context.Context, id uint64) (Withdrawal, bool, error) {
	return optional(ctx, &c.conn, mWithdrawal, id, 9, fillWithdrawal, func(w Withdrawal) uint64 { return w.ID })
}

func (c *custody) WithdrawalsFrom(ctx context.Context, id uint64, n int) ([]Withdrawal, error) {
	return from(ctx, &c.conn, mWithdrawalsFrom, id, n, 9, fillWithdrawal)
}

func (c *custody) root(ctx context.Context, method string, i uint64) ([32]byte, bool, error) {
	p, err := long(i)
	if err != nil {
		return [32]byte{}, false, err
	}
	return c.optionalWord(ctx, method, p)
}

func (c *custody) WithdrawalRoot(ctx context.Context, bucket uint64) ([32]byte, bool, error) {
	return c.root(ctx, mWithdrawalRoot, bucket)
}

func (c *custody) WithdrawalFoldRoot(ctx context.Context, fold uint64) ([32]byte, bool, error) {
	return c.root(ctx, mWithdrawalFoldRoot, fold)
}

func (c *custody) NextWithdrawalID(ctx context.Context) (uint64, error) {
	return c.long(ctx, mNextWithdrawal)
}

func (c *custody) FalseClaim(ctx context.Context, id uint64) (FalseClaimRec, bool, error) {
	return optional(ctx, &c.conn, mFalseClaim, id, 6, fillFalseClaim, func(v FalseClaimRec) uint64 { return v.FalseID })
}

func fillFalseClaim(r *record, v *FalseClaimRec) {
	v.FalseID, v.Signer, v.WithdrawalID = r.u64(), r.addr(), r.wide()
	v.ClaimHash, v.Prover, v.ProvedAt = r.word(), r.word(), r.u64()
}

func (c *custody) FalseClaimOf(ctx context.Context, signer common.Address) (uint64, bool, error) {
	s, err := c.text(ctx, mFalseClaimOf, credits.VString(hexutil.Encode(signer[:])))
	if err != nil || s == "" {
		return 0, false, err
	}
	v, ok := decimal(s)
	if !ok || v > math.MaxInt64 {
		return 0, false, badAnswer("falseId %q", clip(s))
	}
	return v, true, nil
}

func (c *custody) SignerHistory(ctx context.Context, fromIndex, count int) ([]HistoryRec, error) {
	if fromIndex < 0 || fromIndex > math.MaxInt32 || count < 1 || count > maxList {
		return nil, fmt.Errorf("contracts: history from %d, %d keys", fromIndex, count)
	}
	s, err := c.text(ctx, mSignerHistory, credits.VInt(int32(fromIndex)), credits.VInt(int32(count)))
	if err != nil {
		return nil, err
	}
	return parseList(s, count, 3, func(r *record, v *HistoryRec) {
		v.Signer, v.NodeWallet, v.Marked = r.addr(), r.key(), r.bit()
	})
}

func (c *custody) ProveFalseSignature(ctx context.Context, p Proof) (uint64, error) {
	if p.Kind > 1 || p.Amount < 0 {
		return 0, fmt.Errorf("contracts: proof of kind %d, amount %d", p.Kind, int64(p.Amount))
	}
	// the withdrawal id of a claim is any uint64: the contract takes it as the long of the same bits
	creditsTo, fallback := "", ""
	if p.Kind == 1 {
		creditsTo, fallback = b58(p.CreditsTo), hexutil.Encode(p.Fallback[:])
	}
	path := ""
	if len(p.MerklePath) > 0 {
		path = hexutil.Encode(p.MerklePath)
	}
	return c.sendLong(ctx, mProveFalseSignature, credits.VLong(int64(p.ID)), credits.VInt(int32(p.Kind)),
		credits.VString(hexutil.Encode(p.To[:])), credits.VDecimal(p.Amount.String()), credits.VString(creditsTo),
		credits.VString(fallback), credits.VString(hexutil.Encode(p.Sig[:])), credits.VString(path))
}
