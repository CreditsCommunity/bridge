package units

import (
	"errors"
	"math"
	"math/big"
	"testing"
)

func TestParseCsUSDC(t *testing.T) {
	ok := map[string]CsUSDC{
		"99.95": 99950000, "0.000001": 1, "0": 0, "1": 1000000, "007.5": 7500000,
		"9223372036854.775807": math.MaxInt64,
	}
	for s, want := range ok {
		got, err := ParseCsUSDC(s)
		if err != nil || got != want {
			t.Errorf("ParseCsUSDC(%q) = %d, %v; want %d", s, got, err, want)
		}
	}
	bad := map[string]error{
		"1.0000001": ErrPrecision, "1.0000000": ErrPrecision,
		"-1": ErrNegative, "-0.5": ErrNegative,
		"1e3": ErrFormat, "": ErrFormat, " 1": ErrFormat, "1 ": ErrFormat, "+1": ErrFormat,
		"1.": ErrFormat, ".5": ErrFormat, "1.2.3": ErrFormat, "-": ErrFormat, "-x": ErrFormat,
		"1,5": ErrFormat, "0x10": ErrFormat,
		"9223372036854.775808": ErrOverflow, "9223372036855": ErrOverflow,
		"99999999999999999999": ErrOverflow,
	}
	for s, want := range bad {
		if _, err := ParseCsUSDC(s); !errors.Is(err, want) {
			t.Errorf("ParseCsUSDC(%q) error = %v; want %v", s, err, want)
		}
		if _, err := ParseCS(s); !errors.Is(err, want) {
			t.Errorf("ParseCS(%q) error = %v; want %v", s, err, want)
		}
	}
}

func TestString(t *testing.T) {
	cases := map[int64]string{
		0: "0.000000", 1: "0.000001", 99950000: "99.950000", -1: "-0.000001", -1500000: "-1.500000",
		math.MaxInt64: "9223372036854.775807", math.MinInt64: "-9223372036854.775808",
	}
	for v, want := range cases {
		if got := CsUSDC(v).String(); got != want {
			t.Errorf("CsUSDC(%d).String() = %q; want %q", v, got, want)
		}
		if got := CS(v).String(); got != want {
			t.Errorf("CS(%d).String() = %q; want %q", v, got, want)
		}
	}
}

func TestUnitsRoundTrip(t *testing.T) {
	for _, v := range []CsUSDC{0, 99950000, math.MaxInt64} {
		got, err := CsUSDCFromUnits(v.Units())
		if err != nil || got != v {
			t.Errorf("round trip %d = %d, %v", v, got, err)
		}
	}
	var p Price = 99950000
	if p.Units().String() != "99950000" {
		t.Errorf("Units = %s", p.Units())
	}
	if _, err := CsUSDCFromUnits(big.NewInt(-1)); !errors.Is(err, ErrNegative) {
		t.Errorf("-1: %v", err)
	}
	two63 := new(big.Int).Lsh(big.NewInt(1), 63)
	if _, err := CsUSDCFromUnits(two63); !errors.Is(err, ErrOverflow) {
		t.Errorf("2^63: %v", err)
	}
	if _, err := CsUSDCFromUnits(nil); !errors.Is(err, ErrFormat) {
		t.Errorf("nil: %v", err)
	}
}

func TestCSAmount(t *testing.T) {
	cases := []struct {
		i    int32
		f    int64
		want CS
	}{
		{3, 5e17, 3500000},
		{0, 0, 0},
		{0, 999999999999, 0},         // below 10^-6: floor
		{1, 1999999999999, 1000001},  // floor, never rounded up
		{-1, 5e17, -500000},          // the node's form of -0.5
		{-1, 999999999999999999, -1}, // floor of a negative amount
		{math.MaxInt32, 999999999999999999, 2147483647999999},
		{math.MinInt32, 0, -2147483648000000},
	}
	for _, c := range cases {
		if got := CSFromAmount(c.i, c.f); got != c.want {
			t.Errorf("CSFromAmount(%d, %d) = %d; want %d", c.i, c.f, got, c.want)
		}
	}
	for _, v := range []CS{0, 1, 3500000, -500000, -1, 2147483647999999, -2147483648000000} {
		i, f := v.Amount()
		if f < 0 || f >= 1e18 || CSFromAmount(i, f) != v {
			t.Errorf("CS(%d).Amount() = %d, %d", v, i, f)
		}
	}
	if i, f := CS(3500000).Amount(); i != 3 || f != 5e17 {
		t.Errorf("Amount = %d, %d", i, f)
	}
	for v, want := range map[CS]int64{0: 0, 999999: 0, 1000000: 1, 3500000: 3, -1: -1, -1000000: -1, -1000001: -2} {
		if got := v.WholeCS(); got != want {
			t.Errorf("CS(%d).WholeCS() = %d; want %d", v, got, want)
		}
	}
}

func TestOutOfRangePanics(t *testing.T) {
	for name, f := range map[string]func(){
		"fraction negative": func() { CSFromAmount(0, -1) },
		"fraction 1e18":     func() { CSFromAmount(0, 1e18) },
		"amount above i32":  func() { CS(2147483648000000).Amount() },
		"amount below i32":  func() { CS(-2147483648000001).Amount() },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			f()
		}()
	}
}
