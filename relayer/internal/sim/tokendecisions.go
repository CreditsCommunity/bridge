package sim

import (
	"math"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Token's decision target: parameters, migration, voidShortfall and the block.

// ---- decisions -----------------------------------------------------------------------------

func decisionKey(s string) [32]byte {
	k, ok := base58Word(s)
	if !ok {
		throw("address", "not a Credits key")
	}
	return k
}

// decimalValue is a decision's value with at most 6 decimals, in units.
func decimalValue(s string) int64 {
	a, err := units.ParseCsUSDC(s)
	if err != nil || a < 0 {
		throw("mismatch", "value")
	}
	return int64(a)
}

func (t *tokenModel) param(key string) *int64 {
	switch key {
	case "bridgeFee":
		return &t.bridgeFee
	case "minWithdrawal":
		return &t.minWithdrawal
	case "swapFee":
		return &t.swapFeePpm
	case "bridgeFeeRate":
		return &t.bridgeFeeRate
	}
	return nil
}

func (t *tokenModel) fits(key string, v int64) bool {
	switch key {
	case "bridgeFee":
		return v <= oneUsd && t.minWithdrawal-v >= oneUsd
	case "swapFee":
		return v <= swapFeeCap
	case "bridgeFeeRate":
		return v <= bridgeRateCap && t.minWithdrawal-bridgeFee(t.minWithdrawal, t.bridgeFee, v) >= oneUsd
	}
	return v-bridgeFee(v, t.bridgeFee, t.bridgeFeeRate) >= oneUsd
}

func voidIDs(v string) []uint64 {
	p := strings.Split(v, ",")
	if len(p) > debitRange {
		throw("limit", "ids")
	}
	var out []uint64
	for _, s := range p {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil || n > math.MaxInt64 || s != strconv.FormatUint(n, 10) {
			throw("mismatch", "id")
		}
		out = append(out, n)
	}
	return out
}

// within are the ids of the refused range that starts at from.
func within(ids []uint64, from uint64) (out []uint64) {
	for _, x := range ids {
		if x >= from && x-from < debitRange {
			out = append(out, x)
		}
	}
	return out
}

func (t *tokenModel) risk(_ *callCtx, kind uint8, key, value string) int {
	switch kind {
	case kindParam:
		cur := t.param(key)
		if cur == nil {
			return -1
		}
		v := decimalValue(value)
		if !t.fits(key, v) {
			throw("cap", "%s", key)
		}
		if v > *cur {
			return riskRaise
		}
		return riskLower
	case kindMigration:
		if t.migrationAt > 0 {
			throw("state", "migration set")
		}
		if decisionKey(key) == ([32]byte{}) || common.HexToAddress(value) == (common.Address{}) {
			throw("address", "zero")
		}
		return riskNow
	case kindVoidShortfall:
		x := voidIDs(value)
		if t.sfFrom != int64(t.nextDebit) || len(within(x, uint64(t.sfFrom))) < len(x) {
			throw("state", "no refused range")
		}
		for k, v := range t.bound {
			if v != uint64(t.sfFrom) {
				delete(t.bound, k)
			}
		}
		if _, ok := t.bound[key]; !ok && len(t.bound) >= 16 {
			throw("limit", "pending")
		}
		t.bound[key] = uint64(t.sfFrom)
		return riskRaise
	case kindBlock:
		return riskNow
	}
	return -1
}

func (t *tokenModel) threshold(_ *callCtx, kind uint8, key string, n int) int {
	th := cert.ThresholdsOf(n)
	if kind == kindVoidShortfall || kind == kindParam && key == "minWithdrawal" {
		return th.TwoThirds
	}
	return th.Majority
}

func (t *tokenModel) apply(c *callCtx, kind uint8, key, value string, _ uint64, executedAt int64) {
	switch kind {
	case kindParam:
		if v := decimalValue(value); t.fits(key, v) {
			*t.param(key) = v
		}
	case kindVoidShortfall:
		from, ok := t.bound[key]
		delete(t.bound, key)
		t.voided = nil
		if ok && int64(from) == t.sfFrom && from == t.nextDebit {
			t.voided = within(voidIDs(value), from)
		}
	default:
		if !t.blocked {
			t.blocked, t.blockedAt = true, executedAt
		}
		if kind == kindMigration && t.migrationAt == 0 { // set once: a second one that waited is skipped
			t.migrationToken, t.migrationVault = decisionKey(key), common.HexToAddress(value)
			t.migrationAt = c.now
		}
	}
}
