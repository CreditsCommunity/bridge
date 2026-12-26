package contracts

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Helpers shared by the adapters.

func b58(k [32]byte) string { return base58.Encode(k[:]) }

// long is an id as a long parameter.
func long(v uint64) (*general.Variant, error) {
	if v > math.MaxInt64 {
		return nil, fmt.Errorf("contracts: id %d above the range of a long", v)
	}
	return credits.VLong(int64(v)), nil
}

// optional reads the record of id, false when the getter answers "". The record must carry that id.
func optional[T any](ctx context.Context, c *conn, method string, id uint64, n int, fill func(*record, *T),
	idOf func(T) uint64) (v T, ok bool, err error) {
	p, err := long(id)
	if err != nil {
		return v, false, err
	}
	s, err := c.text(ctx, method, p)
	if err != nil || s == "" {
		return v, false, err
	}
	out, err := parseOne(s, n, fill)
	if err != nil {
		return v, false, err
	}
	if idOf != nil && idOf(out) != id {
		return v, false, badAnswer("%s of %d answered %d", method, id, idOf(out))
	}
	return out, true, nil
}

// from reads at most n (1 to 100) records from id.
func from[T any](ctx context.Context, c *conn, method string, id uint64, n, fields int,
	fill func(*record, *T)) ([]T, error) {
	p, err := long(id)
	if err != nil {
		return nil, err
	}
	if n < 1 || n > maxList {
		return nil, fmt.Errorf("contracts: %d records asked, 1 to %d", n, maxList)
	}
	s, err := c.text(ctx, method, p, credits.VInt(int32(n)))
	if err != nil {
		return nil, err
	}
	return parseList(s, n, fields, fill)
}

// AppliedHash is one id's line of getApplied: the record hash of the applied record, when the contract still holds it
// (it keeps the last 256). Held false: the id was never applied, or a later one took its slot.
type AppliedHash struct {
	Hash [32]byte
	Held bool
}

// maxApplied is the most lines getApplied gives.
const maxApplied = 256

// applied reads getApplied of the ids id to id+n-1.
func (c *conn) applied(ctx context.Context, id uint64, n int) ([]AppliedHash, error) {
	p, err := long(id)
	if err != nil {
		return nil, err
	}
	if n < 1 || n > maxApplied {
		return nil, fmt.Errorf("contracts: %d hashes asked, 1 to %d", n, maxApplied)
	}
	s, err := c.text(ctx, mApplied, p, credits.VInt(int32(n)))
	if err != nil {
		return nil, err
	}
	lines := strings.Split(s, "\n")
	if len(lines) != n {
		return nil, badAnswer("%d lines, %d asked", len(lines), n)
	}
	out := make([]AppliedHash, n)
	for i, l := range lines {
		if l == "-" {
			continue
		}
		w, ok := hexWord(l)
		if !ok {
			return nil, badAnswer("line %d is not 32 bytes: %q", i, l)
		}
		out[i] = AppliedHash{Hash: w, Held: true}
	}
	return out, nil
}

// vaultView reads hour|userUsdc|nextDepositId|cap|dailyCap|signerNonce|withdrawOnly|blockedDepositId|at; a contract
// that holds no view yet (hour -1) is an ErrNoRecord.
func (c *conn) vaultView(ctx context.Context) (cert.VaultValues, uint64, error) {
	s, err := c.text(ctx, mVaultView)
	if err != nil {
		return cert.VaultValues{}, 0, err
	}
	type view struct {
		values cert.VaultValues
		hour   int64
	}
	v, err := parseOne(s, 9, func(r *record, v *view) {
		v.hour = r.i64()
		v.values.UserUsdc, v.values.NextDepositID = r.units(), r.u64()
		v.values.Cap, v.values.DailyCap = units.CsUSDC(r.u64()), units.CsUSDC(r.u64())
		v.values.SignerNonce, v.values.WithdrawOnly = r.u64(), r.bit()
		v.values.BlockedDepositID = r.u64()
		r.u64() // when the view was applied
	})
	if err != nil {
		return cert.VaultValues{}, 0, err
	}
	if v.hour < 0 {
		return cert.VaultValues{}, 0, fmt.Errorf("%w: no vault view yet", ErrNoRecord)
	}
	return v.values, uint64(v.hour), nil
}

func hexWordText(w [32]byte) string { return hexutil.Encode(w[:]) }

// int64Text is a canonical decimal long.
func int64Text(s string) (int64, bool) {
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil && s == strconv.FormatInt(v, 10)
}

func pad32(v uint64) []byte {
	var w [32]byte
	binary.BigEndian.PutUint64(w[24:], v)
	return w[:]
}

func keccak(b []byte) [32]byte { return crypto.Keccak256Hash(b) }
