package attest

import (
	"bytes"
	"cmp"
	"slices"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	maxPayees     = 16
	maxPayeeWhole = 1_000_000_000_000 // Rewards' bound of an amount
	csUnit        = 1_000_000
)

// Payees are the delegators of nodeWallet that count (the rule's term, not ended at nowSec, not itself), the 16
// largest, in whole CS, by amount descending then key (spec 5.9.4, plan Decision 13). The delegations of one donor are
// summed before the fraction is dropped; a donor below 1 CS is left out.
func Payees(ds []credits.Delegation, nodeWallet [32]byte, nowSec int64, r DelegationRule) []cert.Payee {
	sums := map[[32]byte]units.CS{}
	for _, d := range ds {
		if d.From == nodeWallet || d.Coeff != r.Coeff || d.ValidUntil <= nowSec || d.Sum <= 0 {
			continue
		}
		sums[d.From] = addSat(sums[d.From], d.Sum)
	}
	out := []cert.Payee{}
	for wallet, sum := range sums {
		if whole := int64(sum) / csUnit; whole >= 1 {
			out = append(out, cert.Payee{Wallet: wallet, WholeCS: min(whole, maxPayeeWhole)})
		}
	}
	slices.SortFunc(out, func(a, b cert.Payee) int {
		return cmp.Or(cmp.Compare(b.WholeCS, a.WholeCS), bytes.Compare(a.Wallet[:], b.Wallet[:]))
	})
	return out[:min(len(out), maxPayees)]
}
