package control_test

import (
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

// Gov checks only the format of a param: the range is the target's, which refuses the decision after the vote. The
// plan says so before the proposal is sent or voted.
func TestProposeWarnsOfAParamItsTargetRefuses(t *testing.T) {
	t.Parallel()
	g := three(t)
	for _, c := range []struct {
		key, value, want string
	}{
		{"ownerShare", "0.3", "Rewards takes ownerShare from 0.5 to 0.8"},
		{"ownerShare", "0.81", "Rewards takes ownerShare from 0.5 to 0.8"},
		{"bridgeFeeRate", "0.5", "Token and Mint take bridgeFeeRate from 0 to 0.01"},
		{"bridgeFee", "1.000001", "Token and Mint take bridgeFee from 0 to 1"},
		{"swapFee", "0.02", "Token and Mint take swapFee from 0 to 0.01"},
		{"conversionRate", "0.2", "Mint takes conversionRate from 0 to 0.1"},
		{"conversionMax", "101", "Mint takes conversionMax from 0 to 100"},
		{"minDonors", "0", "Attest takes minDonors from 1 to 64"},
		{"minDonors", "65", "Attest takes minDonors from 1 to 64"},
		{"maxDonorShare", "0", "Attest takes maxDonorShare from 0.000001 to 1"},
		{"maxDonorShare", "1.000001", "Attest takes maxDonorShare from 0.000001 to 1"},
		{"delegationMin", "1000", "Attest takes delegationMin from 500000 to 100000000"},
		{"creditsConfirmations", "5", "Custody takes creditsConfirmations from 10 to 10000"},
	} {
		p := g.prepare(t, control.Op{Kind: "propose", ProposalKind: "param", Key: c.key, Value: c.value})
		if !warned(p, c.want) || !warned(p, "would refuse") {
			t.Fatalf("%s %s: %q", c.key, c.value, p.Warnings)
		}
	}
	for _, c := range [][2]string{{"ownerShare", "0.5"}, {"ownerShare", "0.8"}, {"bridgeFeeRate", "0.01"},
		{"bridgeFeeRate", "0"}, {"bridgeFee", "0.05"}, {"minDonors", "64"}, {"creditsConfirmations", "10"},
		{"minDonors", "1"}, {"maxDonorShare", "1.0"},
		{"bandDown", "9"}, {"minWithdrawal", "0"}, {"ownerShare", "not a number"}} {
		p := g.prepare(t, control.Op{Kind: "propose", ProposalKind: "param", Key: c[0], Value: c[1]})
		for _, w := range p.Warnings {
			if strings.Contains(w, "would refuse") {
				t.Fatalf("%s %s: %q", c[0], c[1], p.Warnings)
			}
		}
	}
	// another kind with the same key and value is not a param
	if p := g.prepare(t, control.Op{Kind: "propose", ProposalKind: "block", Key: "ownerShare", Value: "0.3"}); warned(p, "would refuse") {
		t.Fatal(p.Warnings)
	}
	// the vote on a proposal that is already open is warned too
	id := g.propose(t, "param", "ownerShare", "0.3")
	if p := g.prepare(t, control.Op{Kind: "vote-proposal", ID: id, Yes: true}); !warned(p, "Rewards takes ownerShare from 0.5 to 0.8") {
		t.Fatal(p.Warnings)
	}
}
