package scenarios

import (
	"slices"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// Between them the suites want every certificate type applied: each type has one suite, and that suite has the scenario
// that wants it.
func TestEveryCertificateTypeHasASuiteThatWantsIt(t *testing.T) {
	wanted := map[cert.Type]bool{}
	suites := []string{votesSuite}
	for _, s := range provedElsewhere {
		suites = append(suites, s)
	}
	for _, suite := range suites {
		list, err := Suite(suite, &harness.Env{Relayers: make([]*harness.Proc, 7)})
		if err != nil {
			t.Fatal(suite, err)
		}
		if !slices.ContainsFunc(list, func(s Scenario) bool { return s.Name == "certificate-types" }) {
			t.Errorf("%s has no certificate-types scenario", suite)
		}
		for _, ty := range typesOf(suite) {
			wanted[ty] = true
		}
	}
	for ty := cert.SignerSet; ty <= cert.MintOrder; ty++ {
		if !wanted[ty] {
			t.Errorf("no suite wants an applied %s", ty.Name())
		}
	}
}
