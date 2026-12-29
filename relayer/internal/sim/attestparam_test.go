package sim

import (
	"fmt"
	"strings"
	"testing"
)

// The defaults, caps and risk classes of the delegation parameters, as Attest's Policy has them (spec 9.32).
func TestAttestDelegationParams(t *testing.T) {
	m := newAttest()
	if m.minDonors != 1 || m.donorMax != 1_000_000 {
		t.Fatalf("defaults: %d donors, share %d", m.minDonors, m.donorMax)
	}
	risk := func(key, value string) (r int, refused string) {
		defer func() {
			if p := recover(); p != nil {
				refused = fmt.Sprint(p)
			}
		}()
		return m.risk(nil, kindParam, key, value), ""
	}
	for _, c := range [][2]string{{"minDonors", "0"}, {"minDonors", "65"}, {"maxDonorShare", "0"}, {"maxDonorShare", "1.000001"}} {
		if _, refused := risk(c[0], c[1]); !strings.Contains(refused, "cap") {
			t.Errorf("%s %s: %q", c[0], c[1], refused)
		}
	}
	check := func(key, value string, want int) {
		t.Helper()
		if r, refused := risk(key, value); refused != "" || r != want {
			t.Errorf("%s %s: %d %q, want %d", key, value, r, refused, want)
		}
	}
	check("minDonors", "2", riskLower)
	check("minDonors", "64", riskLower)
	check("maxDonorShare", "0.700000", riskLower)
	m.minDonors, m.donorMax = 2, 700_000
	check("minDonors", "1", riskRaise)
	check("maxDonorShare", "1", riskRaise)
}
