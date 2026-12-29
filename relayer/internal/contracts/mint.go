package contracts

import (
	"context"
	"math"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Methods of CsUsdcMint.
const (
	mMint           = "mint"
	mReportMintSigs = "reportMintSigs"
	mMintRecord     = "getMint"
	mMintsFrom      = "getMintsFrom"
	mMintedBelow    = "getMintedBelow"
	mOrder          = "getOrder"
	mOrdersFrom     = "getOrdersFrom"
	mMismatch       = "getMismatch"
	mParticipation  = "getParticipation"
)

var mintParams = []string{"bridgeFee", "minDeposit", "conversionRate", "conversionMin", "conversionMax", "swapFee",
	"bridgeFeeRate"}

// MintRecord is getMint. Status 0 is not minted, 1 minted, 2 minted and evicted.
type MintRecord struct {
	ID        uint64
	Status    uint8
	Hash      [32]byte // zero when not minted
	Mask      uint64
	TimeMs    int64
	Other     [32]byte // zero when there is none
	OtherMask uint64
}

// OrderRecord is a mint order (the MintOrder fields).
type OrderRecord struct {
	DepositID            uint64
	To                   [32]byte
	Net, Fee, Conversion units.CsUSDC
	MaxCsPrice           units.Price
}

// Fact is the MintOrder certificate, signed exactly as Mint shows it.
func (o OrderRecord) Fact() cert.Fact {
	return must(cert.NewMintOrder(o.DepositID, o.To, o.Net, o.Fee, o.Conversion, o.MaxCsPrice))
}

// Mismatch is the open conflict of a mint.
type Mismatch struct {
	DepositID    uint64
	HashA, HashB [32]byte
	SinceMs      int64
}

// Mint is CsUsdcMint.
type Mint interface {
	Common
	// Mint applies the Mint certificate f; sigs sorted by signer. A nil error is a landed call.
	Mint(ctx context.Context, f cert.Fact, sigs [][65]byte) error
	ReportMintSigs(ctx context.Context, f cert.Fact, sigs [][65]byte) (string, error)
	// MintMany is Mint of 1 to 16 Mint certificates in one call, ReportMany the same for ReportMintSigs: one answer
	// an entry, in their order (spec 5.4).
	MintMany(ctx context.Context, list []cert.Signed) ([]EntryAnswer, error)
	ReportMany(ctx context.Context, list []cert.Signed) ([]EntryAnswer, error)
	MintRecord(ctx context.Context, id uint64) (MintRecord, error)
	// MintsFrom is MintRecord of every id from id on, at most n (1 to 100) of them and none above the highest id
	// minted, in one read: an id at or above the first one not shown, when fewer than n came, is not minted.
	MintsFrom(ctx context.Context, id uint64, n int) ([]MintRecord, error)
	MintedBelow(ctx context.Context) (uint64, error)
	// Window is mintedBelow and above, one past the highest id minted: no id from above on has a record.
	Window(ctx context.Context) (Window, error)
	Order(ctx context.Context, id uint64) (OrderRecord, bool, error)
	OrdersFrom(ctx context.Context, id uint64, n int) ([]OrderRecord, error)
	Mismatch(ctx context.Context) (Mismatch, bool, error)
	Flag(ctx context.Context, nodeWallet [32]byte, reason uint8) (Flag, error)
	Participation(ctx context.Context, epoch uint64) (string, error)
	VaultView(ctx context.Context) (cert.VaultValues, uint64, error)
}

type mint struct{ conn }

// NewMint is Mint at addr, called by key; maxFee below 0.03 CS panics.
func NewMint(n *credits.Node, key credits.Signer, addr [32]byte, maxFee uint16, opts ...Option) Mint {
	return &mint{newConn(n, key, addr, maxFee, cert.TargetMint, mintParams, opts)}
}

// mintArgs are the parameters of mint and reportMintSigs: depositId, to, amount, maxCsPrice, evmTxHash, sigs.
func mintArgs(f cert.Fact, sigs [][65]byte) ([]*general.Variant, error) {
	if f.Type != cert.Mint {
		return nil, badAnswer("mint of a %s", f.Type.Name())
	}
	text, err := sigsText(sigs)
	if err != nil {
		return nil, err
	}
	// the fields are those Parse accepts; a hand-made fact is refused here rather than sent
	p, err := cert.Parse(cert.Mint, f.FieldsText(), f.Payload)
	if err != nil {
		return nil, err
	}
	r, err := parseRecord(p.FieldsText(), 5)
	if err != nil {
		return nil, err
	}
	id, to, amount, price, tx := r.u64(), r.word(), r.units(), r.units(), r.word()
	if err := r.done(); err != nil {
		return nil, err
	}
	idParam, err := long(id)
	if err != nil {
		return nil, err
	}
	return []*general.Variant{idParam, credits.VString(b58(to)), credits.VDecimal(amount.String()),
		credits.VDecimal(price.String()), credits.VString(hexWordText(tx)), credits.VString(text)}, nil
}

func (m *mint) Mint(ctx context.Context, f cert.Fact, sigs [][65]byte) error {
	args, err := mintArgs(f, sigs)
	if err != nil {
		return err
	}
	return m.call(ctx, mMint, args...)
}

func (m *mint) ReportMintSigs(ctx context.Context, f cert.Fact, sigs [][65]byte) (string, error) {
	args, err := mintArgs(f, sigs)
	if err != nil {
		return "", err
	}
	s, err := m.sendString(ctx, mReportMintSigs, args...)
	if err != nil {
		return "", err
	}
	if s != "mismatch" && !reportAnswer(s) {
		return "", unreadable(badAnswer("reportMintSigs answered %q", clip(s)))
	}
	return s, nil
}

// reportAnswer is "ok <joined> <orphans>", each at most the members of a copy.
func reportAnswer(s string) bool {
	rest, ok := strings.CutPrefix(s, "ok ")
	joined, orphans, two := strings.Cut(rest, " ")
	if !ok || !two {
		return false
	}
	j, jok := decimal(joined)
	o, ook := decimal(orphans)
	return jok && ook && j <= maxMembers && o <= maxMembers
}

func (m *mint) MintMany(ctx context.Context, list []cert.Signed) ([]EntryAnswer, error) {
	return m.mintBatch(ctx, mMintMany, list)
}

func (m *mint) ReportMany(ctx context.Context, list []cert.Signed) ([]EntryAnswer, error) {
	return m.mintBatch(ctx, mReportMany, list)
}

func (m *mint) MintRecord(ctx context.Context, id uint64) (MintRecord, error) {
	p, err := long(id)
	if err != nil {
		return MintRecord{}, err
	}
	s, err := m.text(ctx, mMintRecord, p)
	if err != nil {
		return MintRecord{}, err
	}
	rec, err := parseOne(s, 7, fillMint)
	if err != nil {
		return MintRecord{}, err
	}
	if rec.ID != id {
		return MintRecord{}, badAnswer("getMint of %d answered %d", id, rec.ID)
	}
	return rec, nil
}

func fillMint(r *record, v *MintRecord) {
	v.ID, v.Status = r.u64(), uint8(r.small(2))
	v.Hash = r.wordOrEmpty()
	v.Mask = r.maskOrEmpty()
	v.TimeMs = int64(r.u64())
	v.Other = r.wordOrEmpty()
	v.OtherMask = r.maskOrEmpty()
	if v.Status == 1 && v.Hash == ([32]byte{}) {
		r.fail("hash of a minted id", "")
	}
}

func (m *mint) MintsFrom(ctx context.Context, id uint64, n int) ([]MintRecord, error) {
	out, err := from(ctx, &m.conn, mMintsFrom, id, n, 7, fillMint)
	if err != nil {
		return nil, err
	}
	// every id from id on: one left out or out of order would be taken for another's record
	for i, rec := range out {
		if rec.ID != id+uint64(i) {
			return nil, badAnswer("getMintsFrom %d: record %d is of %d", id, i, rec.ID)
		}
	}
	return out, nil
}

func (r *record) wordOrEmpty() [32]byte {
	if r.f[r.i] == "" {
		r.i++
		return [32]byte{}
	}
	return r.word()
}

// maskOrEmpty is a bit mask of 64 members: any long, two's complement for bit 63.
func (r *record) maskOrEmpty() uint64 {
	s := r.next()
	if s == "" {
		return 0
	}
	v, ok := int64Text(s)
	if !ok {
		r.fail("mask", s)
	}
	return uint64(v)
}

func (m *mint) MintedBelow(ctx context.Context) (uint64, error) {
	w, err := m.Window(ctx)
	return w.MintedBelow, err
}

func (m *mint) Window(ctx context.Context) (Window, error) {
	s, err := m.text(ctx, mMintedBelow)
	if err != nil {
		return Window{}, err
	}
	return parseOne(s, 2, func(r *record, w *Window) { w.MintedBelow, w.MintedAbove = r.u64(), r.u64() })
}

func fillOrder(r *record, o *OrderRecord) {
	o.DepositID, o.To = r.u64(), r.word()
	o.Net, o.Fee, o.Conversion, o.MaxCsPrice = r.units(), r.units(), r.units(), r.units()
}

func (m *mint) Order(ctx context.Context, id uint64) (OrderRecord, bool, error) {
	return optional(ctx, &m.conn, mOrder, id, 6, fillOrder, func(o OrderRecord) uint64 { return o.DepositID })
}

func (m *mint) OrdersFrom(ctx context.Context, id uint64, n int) ([]OrderRecord, error) {
	return from(ctx, &m.conn, mOrdersFrom, id, n, 6, fillOrder)
}

func (m *mint) Mismatch(ctx context.Context) (Mismatch, bool, error) {
	s, err := m.text(ctx, mMismatch)
	if err != nil || s == "" {
		return Mismatch{}, false, err
	}
	v, err := parseOne(s, 4, func(r *record, v *Mismatch) {
		v.DepositID, v.HashA, v.HashB, v.SinceMs = r.u64(), r.word(), r.word(), int64(r.u64())
	})
	return v, err == nil, err
}

func (m *mint) Flag(ctx context.Context, nodeWallet [32]byte, reason uint8) (Flag, error) {
	return m.flag(ctx, nodeWallet, reason)
}

func (c *conn) participation(ctx context.Context, epoch uint64) (string, error) {
	if epoch > math.MaxInt64 {
		return "", badAnswer("epoch %d", epoch)
	}
	return c.text(ctx, mParticipation, credits.VLong(int64(epoch)))
}

func (m *mint) Participation(ctx context.Context, epoch uint64) (string, error) {
	return m.participation(ctx, epoch)
}

func (m *mint) VaultView(ctx context.Context) (cert.VaultValues, uint64, error) {
	return m.vaultView(ctx)
}
