package sim

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// feeRows are the numbers of the rows of a kind of testvectors/fees.txt, the vectors the Java contracts share.
func feeRows(t *testing.T, kind string) (out [][]int64) {
	t.Helper()
	raw, err := os.ReadFile("../../../testvectors/fees.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != kind {
			continue
		}
		var row []int64
		for _, s := range f[1:] {
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			row = append(row, n)
		}
		out = append(out, row)
	}
	if len(out) == 0 {
		t.Fatalf("no %s vectors", kind)
	}
	return out
}

func TestBridgeFeeVectors(t *testing.T) {
	for _, v := range feeRows(t, "fee") {
		if got := bridgeFee(v[0], v[1], v[2]); got != v[3] {
			t.Errorf("bridgeFee(%d, %d, %d) = %d, want %d", v[0], v[1], v[2], got, v[3])
		}
	}
	for _, v := range feeRows(t, "split") {
		m := newMint()
		m.p.bridgeFee, m.p.bridgeFeeRate, m.blocked = v[1], v[2], v[3] != 0
		net, fee, conv := m.split(v[0], false)
		if net != v[4] || fee != v[5] || conv != v[6] {
			t.Errorf("split%v: %d %d %d", v, net, fee, conv)
		}
	}
}

func TestBridgeFeeRateParameter(t *testing.T) {
	tok := newToken()
	if got := tok.params()["bridgeFeeRate"]; got != "0.005000" {
		t.Fatal(got)
	}
	mint := newMint()
	i := paramIndex(kindParam, "bridgeFeeRate")
	if i < 0 || *mint.paramAt(i) != 5_000 {
		t.Fatal("Mint's rate")
	}
	for v, want := range map[int64]bool{0: true, 5_000: true, 10_000: true, 10_001: false} {
		if tok.fits("bridgeFeeRate", v) != want || mint.fits(i, v) != want {
			t.Errorf("rate %d", v)
		}
	}
	// at least 1 csUSDC is left of the minimum withdrawal after the fee
	tok.bridgeFee, tok.bridgeFeeRate, tok.minWithdrawal = 0, 0, oneUsd
	if tok.fits("bridgeFeeRate", 1) {
		t.Error("rate on a minimum of 1")
	}
	tok.minWithdrawal = 1_010_101
	if !tok.fits("bridgeFeeRate", 10_000) {
		t.Error("1.010101 leaves 1")
	}
	tok.bridgeFeeRate = 10_000
	if tok.fits("minWithdrawal", 1_010_000) || !tok.fits("minWithdrawal", 1_010_101) {
		t.Error("minWithdrawal at rate 0.01")
	}
}

func TestOrderFeeBound(t *testing.T) {
	for _, total := range []int64{2_000_000, 2_000_099, 100 * oneUsd, maxDeposit} {
		most := min(total, maxOrderFee+total/100)
		if orderOverCaps(total-most, most, 0) {
			t.Errorf("%d: %d refused", total, most)
		}
		if most < total && !orderOverCaps(total-most-1, most+1, 0) {
			t.Errorf("%d: %d passes", total, most+1)
		}
	}
	for _, x := range [][3]int64{{1, 1 << 62, 0}, {1 << 62, 1 << 62, 0}, {0, 0, 0}, {1, 0, conversionHard + 1},
		{maxDeposit, 1, 0}} {
		if !orderOverCaps(x[0], x[1], x[2]) {
			t.Errorf("%v passes", x)
		}
	}
}
