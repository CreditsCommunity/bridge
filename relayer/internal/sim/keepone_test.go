package sim

// Token's "keep 1 csUSDC or nothing" from 40,000 holders on (S1-4), at its edges. The contract's own test is in
// LedgerTest.

import "testing"

// tokenWith is a Token of n holders with 2 csUSDC each.
func tokenWith(n int) *tokenModel {
	t := NewWorld(Options{}).token()
	for i := range n {
		t.balances[word32("holder", i)] = 2 * oneUsd
	}
	t.supply = int64(n) * 2 * oneUsd
	return t
}

func (t *tokenModel) i5(tb testing.TB) {
	tb.Helper()
	sum := t.dust + t.fund
	for _, v := range t.balances {
		sum += v
	}
	if sum != t.supply {
		tb.Fatal("supply", t.supply, "balances + dust + fund", sum)
	}
}

func refuses(fn func()) (word string) {
	defer func() {
		if r, ok := recover().(revert); ok {
			word = r.reason
		}
	}()
	fn()
	return ""
}

func TestKeepOneCsUsdcFrom40000Holders(t *testing.T) {
	fresh := word32("fresh", 0)
	for _, n := range []int{keepFrom - 1, keepFrom, keepFrom + 1} {
		on := n >= keepFrom
		want := func(tk *tokenModel, holders int, fund int64) {
			t.Helper()
			if tk.holders() != holders || tk.fund != fund {
				t.Fatal(n, "holders", tk.holders(), "fund", tk.fund)
			}
			tk.i5(t)
		}
		after := func(rule, normal int) int {
			if on {
				return rule
			}
			return normal
		}
		// a mint order below 1 csUSDC to a new wallet; of 1 csUSDC
		tk := tokenWith(n)
		tk.credit(fresh, oneUsd/2)
		want(tk, after(n, n+1), int64(after(oneUsd/2, 0)))
		tk = tokenWith(n)
		tk.credit(fresh, oneUsd)
		want(tk, n+1, 0)
		// a debit's payment below 1 csUSDC to a new wallet (supply stands in for the EXCHANGE side)
		tk = tokenWith(n)
		tk.pay(fresh, oneUsd-1)
		tk.supply += oneUsd - 1
		want(tk, after(n, n+1), int64(after(oneUsd-1, 0)))
		// a burn that leaves a rest below 1 csUSDC; one that leaves 1; one of everything
		tk = tokenWith(n)
		got := refuses(func() { tk.burn(word32("holder", 0), 3*oneUsd/2, 50_000) })
		if on != (got == "amount: send everything or keep 1 csUSDC") {
			t.Fatal(n, "burn with a rest:", got)
		}
		tk.burn(word32("holder", 1), oneUsd, 50_000)
		tk.burn(word32("holder", 2), 2*oneUsd, 50_000)
		tk.i5(t)
	}
}
