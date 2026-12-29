package attest

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	maxPayees     = 16
	maxPayeeWhole = 1_000_000_000_000 // Rewards' bound of an amount
	csUnit        = 1_000_000
)

// Payees are the delegators of nodeWallet that count, the 16 largest, in whole CS, by amount descending then key (spec
// 5.9.4, plan Decision 13 as amended by review G5). The list is of the epoch, not of the time it is read: a delegation
// counts when it is of the rule's term, not from the node itself, was made wholly before startMs (FromTime is its
// block's time in whole seconds) and ends after endsAfterMs, past the last reading of any relayer (the node deletes an
// ended delegation). The delegations of one donor are summed before the fraction is dropped; a donor below 1 CS is
// left out. A delegation of the rule's term without a start is an error.
func Payees(ds []credits.Delegation, nodeWallet [32]byte, startMs, endsAfterMs int64,
	r DelegationRule) ([]cert.Payee, error) {
	sums := map[[32]byte]units.CS{}
	for _, d := range ds {
		if d.Coeff != r.Coeff {
			continue
		}
		if d.FromTime <= 0 {
			return nil, fmt.Errorf("attest: a delegation from %s without a start", base58.Encode(d.From[:]))
		}
		// in whole seconds, so that nothing from the node is multiplied
		if d.From == nodeWallet || d.Sum <= 0 || d.FromTime >= startMs/1000 || d.ValidUntil <= endsAfterMs/1000 {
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
	return out[:min(len(out), maxPayees)], nil
}
