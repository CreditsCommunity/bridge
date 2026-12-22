package credits_test

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

func TestGeneratedVariantHasBigDecimal(t *testing.T) {
	v := general.NewVariant()
	if v.IsSetVBigDecimal() {
		t.Fatal("a new Variant must not have VBigDecimal set")
	}
	bd := "1.5"
	v.VBigDecimal = &bd
	if !v.IsSetVBigDecimal() {
		t.Fatal("Variant with VBigDecimal set must report IsSetVBigDecimal")
	}
	if got := api.NewSmartContractInvocation().Version; got != 1 {
		t.Fatalf("SmartContractInvocation default Version = %d, want 1", got)
	}
}
