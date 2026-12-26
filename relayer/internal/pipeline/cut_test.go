package pipeline_test

// The bounds of one batch call (spec 7.10): 16 entries, 64 signatures, 19,000 characters, below 20 KiB a transaction.

import (
	"slices"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// longest are n mints whose fields are as long as fields get.
func longest(t *testing.T, n int) (out []cert.Fact) {
	t.Helper()
	to := [32]byte{}
	for i := range to {
		to[i] = 0xff
	}
	const most = 1<<62 - 1
	for i := range n {
		f, err := cert.NewMint(uint64(most-1000+i), to, units.CsUSDC(most), cert.ClampMaxPrice(most), to)
		must(t, err)
		out = append(out, f)
	}
	return out
}

func times(n, v int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func sizes(c [][]cert.Signed) (out [][]int) {
	for _, call := range c {
		var n []int
		for _, s := range call {
			n = append(n, len(s.Sigs))
		}
		out = append(out, n)
	}
	return out
}

func TestBoundsOfABatch(t *testing.T) {
	t.Parallel()
	eq := func(got [][]cert.Signed, want ...[]int) {
		t.Helper()
		if !slices.EqualFunc(sizes(got), want, slices.Equal[[]int]) {
			t.Fatal(sizes(got), "want", want)
		}
	}
	// 16 entries
	eq(pipeline.Cut(longest(t, 20), times(20, 2), times(20, 2), 19_000), times(16, 2), times(4, 2))
	// 64 signatures
	eq(pipeline.Cut(longest(t, 5), times(5, 20), times(5, 20), 19_000), times(3, 20), times(2, 20))
	// what is left of the 64 goes to the mints, one more an entry in turn, as far as they have them
	eq(pipeline.Cut(longest(t, 3), times(3, 7), []int{8, 30, 30}, 19_000), []int{8, 28, 28})
	eq(pipeline.Cut(longest(t, 9), times(9, 7), times(9, 20), 19_000), []int{8, 7, 7, 7, 7, 7, 7, 7, 7})
	// characters: each entry of 2 signatures is under 600 of them
	got := pipeline.Cut(longest(t, 16), times(16, 2), times(16, 40), 2_000)
	if len(got) < 4 {
		t.Fatal(sizes(got))
	}
	for _, call := range got {
		text, err := contracts.BatchEntries(cert.Mint, call)
		must(t, err)
		if len(text) > 2_000 {
			t.Fatal(len(text))
		}
	}
}

// No transaction reaches 20 KiB: the largest call that is built, with the longest fields.
func TestLargestTransaction(t *testing.T) {
	t.Parallel()
	calls := pipeline.Cut(longest(t, 16), times(16, 4), times(16, 64), 19_000)
	if len(calls) != 1 {
		t.Fatal(sizes(calls))
	}
	text, err := contracts.BatchEntries(cert.Mint, calls[0])
	must(t, err)
	data, err := credits.SerializeInvocation(&api.SmartContractInvocation{Method: "reportMany",
		Params: []*general.Variant{credits.VString(text)}})
	must(t, err)
	// the rest of a transaction (ids, addresses, amount, fee, signature) is below 200 bytes; a kilobyte is allowed
	if len(data)+1024 >= 20*1024 {
		t.Fatal(len(data))
	}
}
