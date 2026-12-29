// Package units holds the fixed-point amounts the relayers sign: csUSDC and CS, both in units of 10^-6.
// Everything is integer arithmetic, so that every relayer computes the same value.
package units

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
)

var (
	ErrPrecision = errors.New("units: more than 6 decimals")
	ErrNegative  = errors.New("units: negative amount")
	ErrFormat    = errors.New("units: not a decimal amount")
	ErrOverflow  = errors.New("units: amount out of range")
)

const (
	decimals = 6
	scale    = 1_000_000
	// the node's Amount fraction is in units of 10^-18
	fractionOne      = int64(1_000_000_000_000_000_000)
	fractionPerMicro = fractionOne / scale
)

// CsUSDC is a csUSDC amount in units of 10^-6, the unit of USDC on Polygon (D23).
type CsUSDC int64

// Price is a CS price in csUSDC per CS.
type Price = CsUSDC

// ParseCsUSDC parses a non-negative decimal: digits, then optionally a dot and 1 to 6 digits.
func ParseCsUSDC(s string) (CsUSDC, error) {
	v, err := parse(s)
	return CsUSDC(v), err
}

// String formats the amount with exactly 6 decimals.
func (a CsUSDC) String() string { return format(int64(a)) }

// Units is the amount in USDC units on Polygon.
func (a CsUSDC) Units() *big.Int { return big.NewInt(int64(a)) }

// CsUSDCFromUnits converts an amount in USDC units, refusing what does not fit.
func CsUSDCFromUnits(u *big.Int) (CsUSDC, error) {
	switch {
	case u == nil:
		return 0, ErrFormat
	case u.Sign() < 0:
		return 0, ErrNegative
	case !u.IsInt64():
		return 0, ErrOverflow
	}
	return CsUSDC(u.Int64()), nil
}

// CS is a CS amount in units of 10^-6.
type CS int64

// ParseCS parses like ParseCsUSDC.
func ParseCS(s string) (CS, error) {
	v, err := parse(s)
	return CS(v), err
}

// String formats the amount with exactly 6 decimals.
func (c CS) String() string { return format(int64(c)) }

// CSFromAmount converts the node's Amount (value = integral + fraction/10^18, 0 <= fraction < 10^18).
// Digits below 10^-6 are dropped towards minus infinity (floor). A fraction outside its range panics.
func CSFromAmount(integral int32, fraction int64) CS {
	if fraction < 0 || fraction >= fractionOne {
		panic(fmt.Sprintf("units: amount fraction %d out of range", fraction))
	}
	// cannot overflow: |integral| < 2^31, so the result is below 2^52
	return CS(int64(integral)*scale + fraction/fractionPerMicro)
}

// Amount is the inverse of CSFromAmount. It panics if the integral part does not fit in int32.
func (c CS) Amount() (int32, int64) {
	whole := c.WholeCS()
	if whole < math.MinInt32 || whole > math.MaxInt32 {
		panic(fmt.Sprintf("units: %s CS does not fit in the node's Amount", c))
	}
	return int32(whole), (int64(c) - whole*scale) * fractionPerMicro
}

// WholeCS is the number of whole CS, rounded towards minus infinity.
func (c CS) WholeCS() int64 {
	q := int64(c) / scale
	if int64(c)%scale < 0 {
		q--
	}
	return q
}

func parse(s string) (int64, error) {
	negative := strings.HasPrefix(s, "-")
	if negative {
		s = s[1:]
	}
	whole, frac, dot := strings.Cut(s, ".")
	if !digits(whole) || dot && !digits(frac) {
		return 0, ErrFormat
	}
	if negative {
		return 0, ErrNegative
	}
	if len(frac) > decimals {
		return 0, ErrPrecision
	}
	var v int64
	for _, c := range whole + frac + strings.Repeat("0", decimals-len(frac)) {
		d := int64(c - '0')
		if v > (math.MaxInt64-d)/10 {
			return 0, ErrOverflow
		}
		v = v*10 + d
	}
	return v, nil
}

// digits reports whether s is one or more ASCII digits.
func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func format(v int64) string {
	sign, m := "", uint64(v)
	if v < 0 {
		sign, m = "-", -m // two's complement: also right for math.MinInt64
	}
	return fmt.Sprintf("%s%d.%06d", sign, m/scale, m%scale)
}

// EssentialReads marks, in the number of a day, the count of the essential timed reads (Decision 31): they are counted
// apart from the others.
const EssentialReads = uint64(1) << 63
