package credits_test

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// config cannot import credits; its floor for max_fee_cs is checked against the node's encoding here.
func TestConfigMaxFeeFloorEncodesAtLeast003(t *testing.T) {
	decode := func(bits uint16) float64 { return float64(bits&0x3FF) / 1024 * math.Pow10(int(bits>>10&0x1F)-18) }
	accepted := func(s string) bool {
		c := config.Config{Credits: config.CreditsCfg{MaxFeeCS: s}}
		err := c.Validate() // other keys are unset: only the fee's violation matters
		return err == nil || !strings.Contains(err.Error(), "credits.max_fee_cs")
	}
	if accepted("0.03") {
		t.Fatalf("0.03 accepted, it encodes as %v", decode(credits.EncodeMaxFee(0.03)))
	}
	if !accepted("0.03003") || !accepted("0.1") {
		t.Fatal("a usable fee is refused")
	}
	// every millionth around the floor
	for i := 29_000; i <= 32_000; i++ {
		s := "0." + strconv.Itoa(1_000_000 + i)[1:]
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			t.Fatal(err)
		}
		if accepted(s) && decode(credits.EncodeMaxFee(v)) < 0.03 {
			t.Fatalf("%s accepted, it encodes as %v", s, decode(credits.EncodeMaxFee(v)))
		}
	}
}
