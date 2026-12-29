package control

import (
	"math/big"
	"regexp"
)

// paramRange is the fixed range that the targets of a `param` decision take (spec §11), both ends included. Gov checks
// only the format of the value: a value outside the range is voted, executed, and then refused `cap` by its target
// on every relay, until the decision expires.
type paramRange struct {
	targets  string // who holds the parameter, as the subject of "take(s)"
	min, max string
}

// paramRanges holds the ranges that do not depend on another value. What does (bridgeFee below minDeposit, the fee
// that must leave 1 csUSDC of the smallest withdrawal, conversionMin at most conversionMax) is the target's to say.
var paramRanges = map[string]paramRange{
	"bridgeFee":            {"Token and Mint take", "0", "1"},
	"bridgeFeeRate":        {"Token and Mint take", "0", "0.01"},
	"swapFee":              {"Token and Mint take", "0", "0.01"},
	"conversionRate":       {"Mint takes", "0", "0.1"},
	"conversionMax":        {"Mint takes", "0", "100"},
	"ownerShare":           {"Rewards takes", "0.5", "0.8"},
	"delegationMin":        {"Attest takes", "500000", "100000000"},
	"minDonors":            {"Attest takes", "2", "64"},
	"maxDonorShare":        {"Attest takes", "0.000001", "0.9"},
	"creditsConfirmations": {"Custody takes", "10", "10000"},
}

// a decimal as the targets read it
var paramValue = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,6})?$`)

// paramWarning warns of a param value outside the fixed range of its target. A key with no fixed range, and a value
// that is no decimal (Gov refuses it), get no warning.
func (p *prepared) paramWarning(kind, key, value string) {
	r, ok := paramRanges[key]
	if kind != "param" || !ok || !paramValue.MatchString(value) {
		return
	}
	v, _ := new(big.Rat).SetString(value)
	lo, _ := new(big.Rat).SetString(r.min)
	hi, _ := new(big.Rat).SetString(r.max)
	if v.Cmp(lo) < 0 || v.Cmp(hi) > 0 {
		p.warn("%s %s from %s to %s: Gov accepts %s, and the target would refuse the decision after the vote (cap). "+
			"A rate or a share is a fraction, not a percentage", r.targets, key, r.min, r.max, value)
	}
}
