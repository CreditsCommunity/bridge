package scenarios

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// An epoch is paid when every member that stayed is eligible, Rewards had Attest's and Mint's participation, and a pot
// that is not empty was credited but for the floors.
func TestPaidOut(t *testing.T) {
	ok := contracts.Accounting{Closed: true, Eligible: 6}
	pot := contracts.Pot{Pot: 30_000_000, Paid: 29_999_990}
	if err := paidOut(ok, 3, pot, 6); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"one eligible of six": paidOut(contracts.Accounting{Closed: true, Eligible: 1}, 3, pot, 6),
		"not closed":          paidOut(contracts.Accounting{Eligible: 6}, 3, pot, 6),
		"no Mint":             paidOut(ok, 1, pot, 6),
		"an empty pot":        paidOut(ok, 3, contracts.Pot{}, 6),
		"a share not paid":    paidOut(ok, 3, contracts.Pot{Pot: 30_000_000, Paid: 25_000_000}, 6),
		"more than the pot":   paidOut(ok, 3, contracts.Pot{Pot: 30, Paid: 31}, 6),
	} {
		if err == nil {
			t.Error(name, "passes")
		}
	}
}

// A bond is given back whole: what the member had before it left, which is Bonds' bondAmount, still held at BondClear.
// The amount is the variant's (1,000 CS here, 100,000 in the release), so no constant is written.
func TestWholeBond(t *testing.T) {
	const amount = 1_000_000_000
	if err := wholeBond(amount, amount, amount); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"nothing read before the leave": wholeBond(0, 0, amount),
		"not bondAmount":                wholeBond(amount/2, amount/2, amount),
		"less at BondClear":             wholeBond(amount, amount-1, amount),
	} {
		if err == nil {
			t.Error(name, "passes")
		}
	}
}
