package attest

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"strconv"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	anni        = 4 // coeff of a delegation of at least about 364 days
	expiringSec = 30 * 86400
	bpsWhole    = 10_000
)

// DelegationRule is the D condition of a relayer and the eligibility of a voter.
type DelegationRule struct {
	MinTotal               units.CS
	MinDonors, MaxShareBps int
	Coeff                  int8
}

// DefaultRule is the rule of the genesis: 500,000 CS of one-year delegations; one donor is enough (spec 9.32). A vote
// can ask for more donors and a smaller largest share.
var DefaultRule = DelegationRule{MinTotal: 500_000 * 1_000_000, MinDonors: 1, MaxShareBps: bpsWhole, Coeff: anni}

// RuleFromParams is the rule of Attest's getParams: delegationMin (CS), minDonors and maxDonorShare (a fraction).
func RuleFromParams(p map[string]string) (DelegationRule, error) {
	total, err1 := units.ParseCS(p["delegationMin"])
	donors, err2 := strconv.Atoi(p["minDonors"])
	share, err3 := units.ParseCS(p["maxDonorShare"]) // six decimals
	if err := errors.Join(err1, err2, err3); err != nil {
		return DelegationRule{}, fmt.Errorf("attest: delegation parameters: %w", err)
	}
	bps := int64(share) / 100
	if total < 0 || donors < 0 || donors > 64 || bps <= 0 || bps > bpsWhole {
		return DelegationRule{}, fmt.Errorf("attest: delegation parameters out of range: %s, %d, %d bps", total, donors, bps)
	}
	return DelegationRule{MinTotal: total, MinDonors: donors, MaxShareBps: int(bps), Coeff: anni}, nil
}

// DelegationVerdict is what the counted delegations of a wallet amount to.
type DelegationVerdict struct {
	Total             units.CS
	Donors            int
	MaxShareBps       int // of the largest donor, rounded down
	OK                bool
	ExpiringWithin30d []credits.Delegation // counted ones that end within 30 days
}

// addSat is a+b, at most MaxInt64.
func addSat(a, b units.CS) units.CS {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

// CountDelegations counts the delegations to self that are of the rule's term, not ended at nowSec and not its own.
func CountDelegations(ds []credits.Delegation, self [32]byte, nowSec int64, r DelegationRule) DelegationVerdict {
	var v DelegationVerdict
	donors := map[[32]byte]units.CS{}
	for _, d := range ds {
		if d.From == self || d.Coeff != r.Coeff || d.ValidUntil <= nowSec || d.Sum <= 0 {
			continue
		}
		donors[d.From] = addSat(donors[d.From], d.Sum)
		v.Total = addSat(v.Total, d.Sum)
		if d.ValidUntil-nowSec < expiringSec {
			v.ExpiringWithin30d = append(v.ExpiringWithin30d, d)
		}
	}
	var largest units.CS
	for _, sum := range donors {
		largest = max(largest, sum)
	}
	v.Donors = len(donors)
	if v.Total > 0 {
		hi, lo := bits.Mul64(uint64(largest), bpsWhole)
		share, _ := bits.Div64(hi, lo, uint64(v.Total)) // largest <= total, so hi < total
		v.MaxShareBps = int(share)
	}
	// the share compared exactly: largest * 10,000 <= share * total
	lh, ll := bits.Mul64(uint64(largest), bpsWhole)
	rh, rl := bits.Mul64(uint64(r.MaxShareBps), uint64(v.Total))
	v.OK = v.Total >= r.MinTotal && v.Donors >= r.MinDonors && (lh < rh || lh == rh && ll <= rl)
	return v
}
