package loops

// The contracts take amounts and prices as Java BigDecimals: any way of writing a number that Amt accepts, so trailing
// zeros and exponents too. units.ParseCsUSDC takes one form only.

import (
	"regexp"
	"strconv"
	"strings"
)

const (
	rwMaxDecimalText = 1 << 10
	// The contract's ranges in units of 10^-6: MintParams.MAX_DEPOSIT and Amt.MAX_PRICE.
	rwMaxDeposit = 1_000_000_000_000
	rwMaxPrice   = 1_000_000_000_000
)

// sign, integer digits, fraction, or a fraction alone, and the exponent.
var rwDecimal = regexp.MustCompile(`^([+-]?)(?:([0-9]+)(?:\.([0-9]*))?|\.([0-9]+))(?:[eE]([+-]?[0-9]{1,10}))?$`)

// decimalUnits is text in units of 10^-6, if it is a number from 0 to max with at most 6 decimals; positive refuses 0.
func decimalUnits(text string, max int64, positive bool) (int64, bool) {
	if len(text) > rwMaxDecimalText {
		return 0, false
	}
	m := rwDecimal.FindStringSubmatch(text)
	if m == nil {
		return 0, false
	}
	fraction := m[3] + m[4]
	digits := strings.TrimLeft(m[2]+fraction, "0")
	if digits == "" {
		return 0, !positive
	}
	var exp int64
	if m[5] != "" {
		var err error
		if exp, err = strconv.ParseInt(m[5], 10, 64); err != nil {
			return 0, false
		}
	}
	// units = digits * 10^shift
	shift := exp - int64(len(fraction)) + 6
	if shift < 0 {
		cut := int64(len(digits)) + shift
		if cut <= 0 || strings.Trim(digits[cut:], "0") != "" {
			return 0, false
		}
		digits, shift = digits[:cut], 0
	}
	if int64(len(digits))+shift > 19 {
		return 0, false
	}
	v, err := strconv.ParseInt(digits+strings.Repeat("0", int(shift)), 10, 64)
	if err != nil || v > max || m[1] == "-" {
		return 0, false
	}
	return v, true
}
