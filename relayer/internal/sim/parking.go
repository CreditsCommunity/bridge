package sim

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"slices"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Parking of small balances (spec 5.5.2; Ledger.java "parked balances") and the users' calls it touches: unpark,
// transfer and approve.

const (
	defaultHolderCap = 22_000
	parkRows         = 256
	parkKept         = 4
	maxBuckets       = 8192
)

type parkedRow struct {
	wallet [32]byte
	amount int64 // 0 once taken back
}

func leafOf(k [32]byte, u int64) [32]byte {
	var a [8]byte
	binary.BigEndian.PutUint64(a[:], uint64(u))
	return crypto.Keccak256Hash(k[:], a[:])
}

// park is the parking at the start of relay, relayMany, register and unpark: once linked, after the lazy work, when the ledger
// holds at least HOLDER_CAP - 256 rows. It is charged as one lazy update in the contract; the model has no budget.
func (t *tokenModel) park() {
	if t.linked && t.holders() >= t.holderCap-parkRows {
		t.parkNow()
	}
}

// parkNow moves the 256 smallest rows below 1 csUSDC, not EXCHANGE and with no open allowance, by amount and then by
// key, into one bucket whose leaves are in the order of the keys. Nothing with fewer of them or with 8,192 buckets.
func (t *tokenModel) parkNow() {
	if len(t.parkRoots) >= maxBuckets {
		return
	}
	var may []parkedRow
	for _, k := range sortedWords(t.balances) {
		if u := t.balances[k]; u < oneUsd && k != exchangeAccount && len(t.approved[k]) == 0 {
			may = append(may, parkedRow{k, u})
		}
	}
	if len(may) < parkRows {
		return
	}
	slices.SortStableFunc(may, func(a, b parkedRow) int { return cmp.Compare(a.amount, b.amount) })
	rows := slices.Clone(may[:parkRows])
	slices.SortFunc(rows, func(a, b parkedRow) int { return bytes.Compare(a.wallet[:], b.wallet[:]) })
	leaves := make([][32]byte, parkRows)
	for i, r := range rows {
		delete(t.balances, r.wallet)
		t.parked += r.amount
		leaves[i] = leafOf(r.wallet, r.amount)
	}
	t.parkRoots = append(t.parkRoots, merkle(leaves))
	t.parkKept = append(t.parkKept, rows...)
	if len(t.parkKept) > parkKept*parkRows {
		t.parkKept = slices.Clone(t.parkKept[parkRows:])
	}
}

// firstKept is the lowest bucket whose rows are kept.
func (t *tokenModel) firstKept() int { return len(t.parkRoots) - len(t.parkKept)/parkRows }

// bridgeRecipient refuses a recipient that is the bridge or one of its contracts (Outer to()); EXCHANGE is refused by
// the ledger itself.
func (t *tokenModel) bridgeRecipient(k [32]byte) {
	if k != exchangeAccount && t.bridgeKey(k) {
		throw("address", "bridge")
	}
}

// userArg refuses EXCHANGE as an argument of a user's call.
func userArg(k [32]byte) {
	if k == exchangeAccount {
		throw("address", "EXCHANGE")
	}
}

// unpark gives leaf index of bucket back, to the owner or, for the owner alone, to another recipient.
func (t *tokenModel) unpark(c *callCtx, owner [32]byte, bucket uint64, index int, u int64, path [][32]byte,
	to *[32]byte) {
	t.park()
	t.gate(false, false)
	if u <= 0 {
		throw("amount", "not positive")
	}
	dest := owner
	if to != nil {
		dest = *to
		t.bridgeRecipient(dest)
		if dest != owner && c.caller != owner {
			throw("address", "to")
		}
	}
	if len(path) != 8 {
		throw("proof", "path")
	}
	userArg(dest)
	if bucket >= uint64(len(t.parkRoots)) || index < 0 || index >= parkRows {
		throw("proof", "bucket")
	}
	was, now := leafOf(owner, u), [32]byte{}
	for d, s := range path {
		if index>>d&1 == 0 {
			was, now = crypto.Keccak256Hash(was[:], s[:]), crypto.Keccak256Hash(now[:], s[:])
		} else {
			was, now = crypto.Keccak256Hash(s[:], was[:]), crypto.Keccak256Hash(s[:], now[:])
		}
	}
	if was != t.parkRoots[bucket] {
		throw("proof", "parked")
	}
	t.parkRoots[bucket] = now
	if first := t.firstKept(); int(bucket) >= first {
		t.parkKept[(int(bucket)-first)*parkRows+index].amount = 0
	}
	t.parked -= u
	t.pay(dest, u)
}

// transfer is the ledger's transfer (Ledger.java): a new holder needs 1 csUSDC and a row below HOLDER_CAP.
func (t *tokenModel) transfer(c *callCtx, to [32]byte, u int64) {
	t.gate(false, false)
	t.bridgeRecipient(to)
	if u <= 0 {
		throw("amount", "not positive")
	}
	from := c.caller
	userArg(from)
	userArg(to)
	have := max(0, t.of(from))
	if have < u {
		throw("amount", "balance")
	}
	rest := have - u
	if from == to {
		return
	}
	b := t.of(to)
	if b < 0 {
		if u < oneUsd {
			throw("amount", "new holder")
		}
		holders := t.holders()
		if rest < dustBelow {
			holders--
		}
		if holders >= t.holderCap {
			throw("limit", "holders")
		}
	}
	t.put(from, rest)
	t.put(to, max(0, b)+u)
}

// approve sets whether the caller has an open allowance to spender; a new one needs a row. transferFrom and the bounds
// of the allowances are not modelled: the model needs only which rows may be parked.
func (t *tokenModel) approve(c *callCtx, spender [32]byte, u int64) {
	t.gate(false, false)
	userArg(c.caller)
	userArg(spender)
	if u <= 0 {
		delete(t.approved[c.caller], spender)
		return
	}
	if t.of(c.caller) < 0 {
		throw("state", "no balance")
	}
	if t.approved[c.caller] == nil {
		t.approved[c.caller] = map[[32]byte]bool{}
	}
	t.approved[c.caller][spender] = true
}

// ---- getters -------------------------------------------------------------------------------

func (v *tokenView) ParkedInfo(context.Context) (out contracts.ParkedInfo, err error) {
	v.read(func(t *tokenModel) {
		out = contracts.ParkedInfo{Buckets: uint64(len(t.parkRoots)), Max: maxBuckets, FirstKept: uint64(t.firstKept()),
			Parked: units.CsUSDC(t.parked)}
	})
	return out, nil
}

func (v *tokenView) Parked(_ context.Context, bucket uint64) (out contracts.ParkedList, found bool, err error) {
	if _, err := longArg(bucket); err != nil {
		return out, false, err
	}
	v.read(func(t *tokenModel) {
		if bucket >= uint64(len(t.parkRoots)) {
			return
		}
		out, found = contracts.ParkedList{Root: t.parkRoots[bucket]}, true
		if first := t.firstKept(); int(bucket) >= first {
			from := (int(bucket) - first) * parkRows
			for _, r := range t.parkKept[from : from+parkRows] {
				if r.amount == 0 {
					out.Rows = append(out.Rows, contracts.ParkedRow{Taken: true})
				} else {
					out.Rows = append(out.Rows, contracts.ParkedRow{Wallet: r.wallet, Amount: units.CsUSDC(r.amount)})
				}
			}
		}
	})
	return out, found, nil
}

// RelayMany implements contracts.Token.
func (v *tokenView) RelayMany(ctx context.Context, ty cert.Type, list []cert.Signed) ([]contracts.EntryAnswer, error) {
	return v.relayMany(ctx, ty, list)
}

// ---- user actions --------------------------------------------------------------------------

func (w *World) tokenCall(from [32]byte, method string, params []*general.Variant,
	fn func(c *callCtx, t *tokenModel)) error {
	return w.userCall(cert.TargetToken, from, txInfo{method: method, params: params}, func(c *callCtx, m model) {
		m.begin(c)
		fn(c, m.(*tokenModel))
	})
}

// Transfer is a user's transfer of csUSDC.
func (w *World) Transfer(from, to [32]byte, a units.CsUSDC) error {
	params := []*general.Variant{credits.VString(b58(to)), credits.VDecimal(a.String())}
	return w.tokenCall(from, "transfer", params, func(c *callCtx, t *tokenModel) { t.transfer(c, to, int64(a)) })
}

// Approve is a user's approve.
func (w *World) Approve(owner, spender [32]byte, a units.CsUSDC) error {
	params := []*general.Variant{credits.VString(b58(spender)), credits.VDecimal(a.String())}
	return w.tokenCall(owner, "approve", params, func(c *callCtx, t *tokenModel) { t.approve(c, spender, int64(a)) })
}

// Unpark is a call of caller that takes back the balance parked for owner as leaf index of bucket; a nil `to` is the
// empty argument.
func (w *World) Unpark(caller, owner [32]byte, bucket uint64, index int, a units.CsUSDC, path [][32]byte,
	to *[32]byte) error {
	b, err := longArg(bucket)
	if err != nil {
		return err
	}
	var flat []byte
	for _, s := range path {
		flat = append(flat, s[:]...)
	}
	dest := ""
	if to != nil {
		dest = b58(*to)
	}
	params := []*general.Variant{credits.VString(b58(owner)), b, credits.VInt(int32(index)),
		credits.VDecimal(a.String()), credits.VString(hexutil.Encode(flat)), credits.VString(dest)}
	return w.tokenCall(caller, "unpark", params, func(c *callCtx, t *tokenModel) {
		t.unpark(c, owner, bucket, index, int64(a), path, to)
	})
}
