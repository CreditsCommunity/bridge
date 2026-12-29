package scenarios

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// votesSuite applies every certificate type but those of provedElsewhere, each with the suite that does: what takes 30
// days after an exit, a lived epoch, or a fault.
const votesSuite = "votes"

var provedElsewhere = map[cert.Type]string{
	cert.BondClear:     "release",
	cert.Participation: "epoch",
	// signed at genesis, they wait for the first epoch's close to be relayed
	cert.Payees:      "epoch",
	cert.Payout:      "epoch",
	cert.RelayerFlag: "faults-chain",
}

// provenBy is the suite whose certificate-types scenario wants an applied certificate of t.
func provenBy(t cert.Type) string {
	if s, ok := provedElsewhere[t]; ok {
		return s
	}
	return votesSuite
}

// typesOf are the types the suite has to apply.
func typesOf(suite string) (out []cert.Type) {
	for t := cert.SignerSet; t <= cert.MintOrder; t++ {
		if provenBy(t) == suite {
			out = append(out, t)
		}
	}
	return out
}

// types wants an applied certificate of each type the suite has to apply, read with getCertDone on the contracts for
// the keys the relayers published, and names the others with their suite.
func types(ctx context.Context, e *harness.Env, suite string) (string, error) {
	asked := typesOf(suite)
	if err := waitApplied(ctx, e, 8*time.Minute, asked...); err != nil {
		return "", err
	}
	var others []string
	for t := cert.SignerSet; t <= cert.MintOrder; t++ {
		if !slices.Contains(asked, t) {
			others = append(others, fmt.Sprintf("%s (%s)", t.Name(), provenBy(t)))
		}
	}
	text := fmt.Sprintf("applied: %s; proven by other suites: %s", strings.Join(names(asked), " "),
		strings.Join(others, ", "))
	if slices.Contains(asked, cert.BootstrapConditions) {
		text += ". BootstrapConditions is never published: taken from the calls Registry took from the founders' own " +
			"relayers (on a network the harness writes the rows, and this suite does not run there)"
	}
	return text, nil
}
