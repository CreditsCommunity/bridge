package pipeline

import (
	"cmp"
	"slices"
	"strconv"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// Order sorts items for submission (spec 7.10): signer sets by nonce, then the strict channels by key, then the
// superseding ones (statuses, flags, decisions) by their seq, every change of a subject included, then the rest in
// the order given (the pipeline gives them as first seen). items is not changed.
func Order(items []Item) []Item {
	out := slices.Clone(items)
	slices.SortStableFunc(out, func(a, b Item) int {
		ga, na := rank(a)
		gb, nb := rank(b)
		return cmp.Or(cmp.Compare(ga, gb), cmp.Compare(na, nb))
	})
	return out
}

// rank is an item's group and its place in it.
func rank(it Item) (group int, n uint64) {
	field := func(i int) uint64 {
		v, _ := strconv.ParseUint(it.Fact.Fields[i], 10, 64) // cert.Parse accepted it
		return v
	}
	switch {
	case it.Fact.Type == cert.SignerSet:
		return 0, field(0)
	case it.Strict:
		return 1, field(0)
	case it.Fact.Type == cert.RelayerStatus:
		return 2, field(0)
	case it.Fact.Type == cert.RelayerFlag:
		return 2, field(1)
	case it.Fact.Type == cert.Decision:
		return 2, field(2)
	}
	return 3, 0
}
