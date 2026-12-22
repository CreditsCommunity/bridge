package contracts

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Methods of CsUsdcBonds.
const (
	mBond                = "getBond"
	mKey                 = "getKey"
	mSlash               = "getSlash"
	mReserve             = "getReserve"
	mBindBond            = "bindBond"
	mBindUpdate          = "bindUpdate"
	mLockBond            = "lockBond"
	mLeaveBond           = "leaveBond"
	mWithdrawBondDeposit = "withdrawBondDeposit"
	mWithdrawBond        = "withdrawBond"
	mReleaseExcessBond   = "releaseExcessBond"
	mSlashUnbound        = "slashUnbound"
	mPayReserve          = "payReserve"
	mAppeal              = "appeal"
	mReturnSlash         = "returnSlash"
)

var bondsParams = []string{"bondAmount", "MIN_BOND"}

// the user data of a bond payment
const bondData = "bond"

// Bond is getBond. Status, ExitNonce, ClearedExitNonce and SlashID are -1 when there is none.
type Bond struct {
	NodeWallet         [32]byte
	EvmWallet          common.Address
	CsReturn           [32]byte
	BindNonce          uint64
	BondCS             units.CS
	Status             int64
	StatusSeq          uint64
	Locked             bool
	ExitNonce          int64
	ExitAtMs           int64
	RemovedFromVaultAt int64
	ClearedExitNonce   int64
	ExcessReleaseAtMs  int64
	SlashID            int64
}

// KeyRec is getKey.
type KeyRec struct {
	NodeWallet  [32]byte
	From, Until int64
	LifeIndex   int
}

// SlashRec is a slash (the Slashed fields, then what is left of it). Once Upheld, AppealAt is the execution time of
// the uphold (Decision 35). FalseID is -1 for slashUnbound.
type SlashRec struct {
	SlashID      uint64
	NodeWallet   [32]byte
	Signer       common.Address
	SlashedAt    uint64
	Prover       [32]byte
	ReserveCS    units.CS
	ReserveLeft  units.CS
	ProverShare  units.CS
	ProverPaid   bool
	FalseID      int64
	AppealAt     int64
	EvidenceHash [32]byte
	Upheld       bool
}

// Fact is the Slashed certificate.
func (s SlashRec) Fact() cert.Fact {
	return must(cert.NewSlashed(cert.SlashValues{SlashID: s.SlashID, NodeWallet: s.NodeWallet, Signer: s.Signer,
		SlashedAt: s.SlashedAt, Prover: s.Prover, ReserveCS: s.ReserveCS}))
}

// ReservePayout is an executed reserve list.
type ReservePayout struct{ ProposalID, Paid, Entries uint64 }

// ReserveState is getReserve.
type ReserveState struct {
	Total, UnpaidProverShares units.CS
	Payouts                   []ReservePayout
}

// BondsHealth is what getState says of the members of Bonds' copy.
type BondsHealth struct{ Unbonded, UnboundKeys [][32]byte }

// BindArgs are the arguments of bindBond and bindUpdate. The Bind digest is computed by whoever signs (eip712, domain
// of the chain, contract Registry's key); Bonds has no digest getter. SignerSig may be nil in a bindUpdate of the
// current key, and EvmWallet is not sent by bindUpdate.
type BindArgs struct {
	NodeWallet [32]byte
	EvmWallet  common.Address
	EvmSigner  common.Address
	CsReturn   [32]byte
	Nonce      uint64
	WalletSig  [65]byte
	SignerSig  []byte
}

// Bonds is CsUsdcBonds.
type Bonds interface {
	Common
	Bond(ctx context.Context, nodeWallet [32]byte) (Bond, bool, error)
	Key(ctx context.Context, signer common.Address) (KeyRec, bool, error)
	Slash(ctx context.Context, slashID uint64) (SlashRec, bool, error)
	Reserve(ctx context.Context) (ReserveState, error)
	VaultView(ctx context.Context) (cert.VaultValues, uint64, error)
	Health(ctx context.Context) (BondsHealth, error)
	// KeyTable is the signerKeys entries held and the most the table takes (getBounds): bindUpdate and slashUnbound
	// are refused while it is full.
	KeyTable(ctx context.Context) (used, bound uint64, err error)
	// WalletRows are the rows of the wallet table and the most it takes (getBounds).
	WalletRows(ctx context.Context) (used, bound uint64, err error)
	// PayBond pays CS with the user data "bond". The node accepts a transfer before the contract runs: nil means the
	// payment was taken, not that the contract kept it (read getBondDeposit or getBond).
	PayBond(ctx context.Context, amount units.CS) error
	BindBond(ctx context.Context, b BindArgs) error
	BindUpdate(ctx context.Context, b BindArgs) error
	LockBond(ctx context.Context) error
	LeaveBond(ctx context.Context, nodeWallet [32]byte, nonce uint64, walletSig [65]byte) error
	WithdrawBondDeposit(ctx context.Context) error
	WithdrawBond(ctx context.Context) error
	ReleaseExcessBond(ctx context.Context, nodeWallet [32]byte) error
	SlashUnbound(ctx context.Context, nodeWallet [32]byte) (uint64, error)
	PayReserve(ctx context.Context, proposalID uint64, index int) error
	Appeal(ctx context.Context, slashID uint64, evidenceHash [32]byte) error
	ReturnSlash(ctx context.Context, slashID uint64) error
}

type bonds struct{ conn }

// NewBonds is Bonds at addr, called by key; maxFee below 0.03 CS panics.
func NewBonds(n *credits.Node, key credits.Signer, addr [32]byte, maxFee uint16, opts ...Option) Bonds {
	return &bonds{newConn(n, key, addr, maxFee, cert.TargetBonds, bondsParams, opts)}
}

func (b *bonds) Bond(ctx context.Context, nodeWallet [32]byte) (Bond, bool, error) {
	s, err := b.text(ctx, mBond, credits.VString(b58(nodeWallet)))
	if err != nil || s == "" {
		return Bond{}, false, err
	}
	v, err := parseOne(s, 14, func(r *record, v *Bond) {
		v.NodeWallet, v.EvmWallet, v.CsReturn = r.key(), r.addr(), r.key()
		v.BindNonce, v.BondCS = r.u64(), r.cs()
		v.Status, v.StatusSeq, v.Locked = r.i64(), r.u64(), r.bit()
		v.ExitNonce, v.ExitAtMs, v.RemovedFromVaultAt = r.i64(), int64(r.u64()), int64(r.u64())
		v.ClearedExitNonce, v.ExcessReleaseAtMs, v.SlashID = r.i64(), int64(r.u64()), r.i64()
	})
	if err != nil {
		return Bond{}, false, err
	}
	if v.NodeWallet != nodeWallet {
		return Bond{}, false, badAnswer("getBond of another node wallet")
	}
	return v, true, nil
}

func (b *bonds) Key(ctx context.Context, signer common.Address) (KeyRec, bool, error) {
	s, err := b.text(ctx, mKey, credits.VString(hexutil.Encode(signer[:])))
	if err != nil || s == "" {
		return KeyRec{}, false, err
	}
	v, err := parseOne(s, 4, func(r *record, v *KeyRec) {
		v.NodeWallet, v.From, v.Until = r.key(), int64(r.u64()), int64(r.u64())
		v.LifeIndex = int(r.small(math.MaxInt32))
	})
	return v, err == nil, err
}

func (b *bonds) Slash(ctx context.Context, slashID uint64) (SlashRec, bool, error) {
	return optional(ctx, &b.conn, mSlash, slashID, 13, func(r *record, v *SlashRec) {
		v.SlashID, v.NodeWallet, v.Signer = r.u64(), r.key(), r.addr()
		v.SlashedAt, v.Prover, v.ReserveCS = r.u64(), r.key(), r.cs()
		v.ReserveLeft, v.ProverShare, v.ProverPaid = r.cs(), r.cs(), r.bit()
		v.FalseID, v.AppealAt = r.i64(), int64(r.u64())
		v.EvidenceHash, v.Upheld = r.wordOrEmpty(), r.bit()
	}, func(v SlashRec) uint64 { return v.SlashID })
}

func (b *bonds) Reserve(ctx context.Context) (ReserveState, error) {
	s, err := b.text(ctx, mReserve)
	if err != nil {
		return ReserveState{}, err
	}
	return parseOne(s, 3, func(r *record, v *ReserveState) {
		v.Total, v.UnpaidProverShares = r.cs(), r.cs()
		list := r.next()
		if list == "" {
			return
		}
		items := strings.Split(list, ",")
		if len(items) > maxList {
			r.fail("payouts", list)
			return
		}
		for _, it := range items {
			id, rest, ok1 := strings.Cut(it, ":")
			paid, n, ok2 := strings.Cut(rest, "/")
			p, pok := decimal(id)
			d, dok := decimal(paid)
			e, eok := decimal(n)
			if !ok1 || !ok2 || !pok || !dok || !eok || d > e || e > maxList {
				r.fail("payout", it)
				return
			}
			v.Payouts = append(v.Payouts, ReservePayout{p, d, e})
		}
	})
}

func (b *bonds) VaultView(ctx context.Context) (cert.VaultValues, uint64, error) {
	return b.vaultView(ctx)
}

func (b *bonds) Health(ctx context.Context) (BondsHealth, error) {
	s, err := b.text(ctx, "getState")
	if err != nil {
		return BondsHealth{}, err
	}
	return parseOne(s, 7, func(r *record, v *BondsHealth) {
		r.small(3)
		r.bit()
		r.i64()
		r.u64()
		r.u64()
		v.Unbonded = r.keys()
		v.UnboundKeys = r.keys()
	})
}

func (b *bonds) KeyTable(ctx context.Context) (uint64, uint64, error) { return b.table(ctx, 2, "keys") }

func (b *bonds) WalletRows(ctx context.Context) (uint64, uint64, error) {
	return b.table(ctx, 3, "wallets")
}

// table is entry i of getBounds, "bonds|deposits|keys|wallets|slashes|payouts|pending|subjects|releases", each
// n/bound.
func (b *bonds) table(ctx context.Context, i int, what string) (uint64, uint64, error) {
	s, err := b.text(ctx, mBounds)
	if err != nil {
		return 0, 0, err
	}
	entry, err := parseOne(s, 9, func(r *record, v *string) {
		for n := range 9 {
			if x := r.next(); n == i {
				*v = x
			}
		}
	})
	if err != nil {
		return 0, 0, err
	}
	n, of, ok := strings.Cut(entry, "/")
	used, ok1 := decimal(n)
	bound, ok2 := decimal(of)
	if !ok || !ok1 || !ok2 || used > bound {
		return 0, 0, badAnswer("getBounds %s %q", what, clip(entry))
	}
	return used, bound, nil
}

// keys is a comma-joined list of at most 64 node wallets.
func (r *record) keys() [][32]byte {
	s := r.next()
	if s == "" {
		return nil
	}
	items := strings.Split(s, ",")
	if len(items) > maxMembers {
		r.fail("wallets", s)
		return nil
	}
	out := make([][32]byte, 0, len(items))
	for _, it := range items {
		k, ok := base58Key(it)
		if !ok {
			r.fail("wallet", it)
			return nil
		}
		out = append(out, k)
	}
	return out
}

func (b *bonds) PayBond(ctx context.Context, amount units.CS) error {
	if amount <= 0 {
		return fmt.Errorf("contracts: payment of %s CS", amount)
	}
	res, err := b.node.Send(ctx, b.key, func(id uint64) (*api.Transaction, error) {
		return credits.NewTextTransfer(b.key, id, b.addr, amount, []byte(bondData), b.maxFee, time.Now())
	})
	if err != nil {
		return err
	}
	if res.Code != 0 {
		return refused(res.Code, res.Message)
	}
	return nil
}

func (b *bonds) BindBond(ctx context.Context, a BindArgs) error {
	n, err := long(a.Nonce)
	if err != nil {
		return err
	}
	return b.call(ctx, mBindBond, credits.VString(b58(a.NodeWallet)), credits.VString(hexutil.Encode(a.EvmWallet[:])),
		credits.VString(hexutil.Encode(a.EvmSigner[:])), credits.VString(b58(a.CsReturn)), n,
		credits.VString(hexutil.Encode(a.WalletSig[:])), credits.VString(sigOrEmpty(a.SignerSig)))
}

func (b *bonds) BindUpdate(ctx context.Context, a BindArgs) error {
	n, err := long(a.Nonce)
	if err != nil {
		return err
	}
	return b.call(ctx, mBindUpdate, credits.VString(b58(a.NodeWallet)),
		credits.VString(hexutil.Encode(a.EvmSigner[:])), credits.VString(b58(a.CsReturn)), n,
		credits.VString(hexutil.Encode(a.WalletSig[:])), credits.VString(sigOrEmpty(a.SignerSig)))
}

func sigOrEmpty(s []byte) string {
	if len(s) == 0 {
		return ""
	}
	return hexutil.Encode(s)
}

func (b *bonds) LockBond(ctx context.Context) error { return b.call(ctx, mLockBond) }

func (b *bonds) LeaveBond(ctx context.Context, nodeWallet [32]byte, nonce uint64, walletSig [65]byte) error {
	n, err := long(nonce)
	if err != nil {
		return err
	}
	return b.call(ctx, mLeaveBond, credits.VString(b58(nodeWallet)), n, credits.VString(hexutil.Encode(walletSig[:])))
}

func (b *bonds) WithdrawBondDeposit(ctx context.Context) error {
	return b.call(ctx, mWithdrawBondDeposit)
}
func (b *bonds) WithdrawBond(ctx context.Context) error { return b.call(ctx, mWithdrawBond) }

func (b *bonds) ReleaseExcessBond(ctx context.Context, nodeWallet [32]byte) error {
	return b.call(ctx, mReleaseExcessBond, credits.VString(b58(nodeWallet)))
}

func (b *bonds) SlashUnbound(ctx context.Context, nodeWallet [32]byte) (uint64, error) {
	return b.sendLong(ctx, mSlashUnbound, credits.VString(b58(nodeWallet)))
}

func (b *bonds) PayReserve(ctx context.Context, proposalID uint64, index int) error {
	p, err := long(proposalID)
	if err != nil {
		return err
	}
	if index < 0 || index > math.MaxInt32 {
		return fmt.Errorf("contracts: entry %d", index)
	}
	return b.call(ctx, mPayReserve, p, credits.VInt(int32(index)))
}

func (b *bonds) Appeal(ctx context.Context, slashID uint64, evidenceHash [32]byte) error {
	p, err := long(slashID)
	if err != nil {
		return err
	}
	return b.call(ctx, mAppeal, p, credits.VString(hexWordText(evidenceHash)))
}

func (b *bonds) ReturnSlash(ctx context.Context, slashID uint64) error {
	p, err := long(slashID)
	if err != nil {
		return err
	}
	return b.call(ctx, mReturnSlash, p)
}
