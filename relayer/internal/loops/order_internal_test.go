package loops

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

func TestOrderDiffers(t *testing.T) {
	t.Parallel()
	to := [32]byte{1}
	d := deposit{CreditsTo: to, Amount: "100000000", MaxCsPrice: "1000000000001"}
	good := contracts.OrderRecord{To: to, Net: 97_951_000, Fee: 51_999, Conversion: 1_997_001, MaxCsPrice: 1_000_000_000_000}
	if why := orderDiffers(good, d); why != "" {
		t.Fatal(why)
	}
	for name, change := range map[string]func(o *contracts.OrderRecord){
		"sum":        func(o *contracts.OrderRecord) { o.Net++ },
		"fee cap":    func(o *contracts.OrderRecord) { o.Net, o.Fee = o.Net-maxOrderFee, o.Fee+maxOrderFee },
		"negative":   func(o *contracts.OrderRecord) { o.Net, o.Fee = o.Net+o.Fee+1, -1 },
		"recipient":  func(o *contracts.OrderRecord) { o.To = [32]byte{2} },
		"price":      func(o *contracts.OrderRecord) { o.MaxCsPrice-- },
		"overflowed": func(o *contracts.OrderRecord) { o.Net, o.Fee = 1<<62, 1<<62 },
	} {
		o := good
		change(&o)
		if orderDiffers(o, d) == "" {
			t.Error(name)
		}
	}
	// the conversion's cap, with parts that add up
	big := deposit{CreditsTo: to, Amount: "200000000", MaxCsPrice: "0"}
	over := contracts.OrderRecord{To: to, Net: 99_999_999, Conversion: maxConversion + 1}
	if orderDiffers(over, big) == "" {
		t.Error("conv cap")
	}
	for _, amount := range []string{"0", "1000000000001", "18446744073709551616"} {
		if orderDiffers(good, deposit{CreditsTo: to, Amount: amount, MaxCsPrice: "0"}) == "" {
			t.Error(amount)
		}
	}
}
