package harness

import (
	"context"
	"errors"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// depositWorld is what Mint, Token and Exchange say about deposit 7 of the wallet key 1.
type depositWorld struct {
	minted     bool
	conversion units.CsUSDC
	credits    []contracts.CreditRecord
	applied    map[uint64]contracts.CreditApplied
	nextDebit  uint64
	broken     error
}

type fakeToken struct {
	contracts.Token
	w *depositWorld
}

func (f fakeToken) Applied(_ context.Context, id uint64, n int) ([]contracts.AppliedHash, error) {
	return []contracts.AppliedHash{{Held: f.w.minted && id == 7}}, f.w.broken
}

func (f fakeToken) NextCreditID(context.Context) (uint64, error) {
	next := uint64(100)
	for _, c := range f.w.credits {
		next = max(next, c.ID+1)
	}
	return next, nil
}

func (f fakeToken) CreditsFrom(_ context.Context, id uint64, n int) (out []contracts.CreditRecord, err error) {
	for _, c := range f.w.credits {
		if c.ID >= id && c.ID < id+uint64(n) {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f fakeToken) Debits(context.Context) (contracts.DebitsState, error) {
	return contracts.DebitsState{Next: f.w.nextDebit}, nil
}

type fakeMint struct {
	contracts.Mint
	w *depositWorld
}

func (f fakeMint) Order(_ context.Context, id uint64) (contracts.OrderRecord, bool, error) {
	return contracts.OrderRecord{DepositID: id, To: [32]byte{1}, Conversion: f.w.conversion, MaxCsPrice: 30_000},
		id == 7, nil
}

type fakeExchange struct {
	contracts.Exchange
	w *depositWorld
}

func (f fakeExchange) CreditApplied(_ context.Context, id uint64) (contracts.CreditApplied, error) {
	a, ok := f.w.applied[id]
	if !ok {
		return a, contracts.ErrNoRecord
	}
	return a, nil
}

// A deposit is over only when its conversion is: by the records of its own credit.
func TestDepositConversion(t *testing.T) {
	credit := func(id uint64, kind uint8, wallet byte, amount units.CsUSDC) contracts.CreditRecord {
		return contracts.CreditRecord{ID: id, Kind: kind, Wallet: [32]byte{wallet}, Amount: amount, Price: 30_000}
	}
	mine := credit(130, 1, 1, 999_000)
	unspent := contracts.CreditApplied{Amount: 999_000, FromDebit: 4, ToDebit: 4}
	// a buy, another wallet's conversion and an older one of the same amount: none is this deposit's
	others := []contracts.CreditRecord{credit(99, 1, 1, 999_000), credit(101, 0, 1, 999_000),
		credit(102, 1, 2, 999_000), credit(103, 1, 1, 500_000)}
	for name, c := range map[string]struct {
		w               depositWorld
		waiting         bool
		spent, returned units.CsUSDC
		credits         int
	}{
		"not minted yet":    {w: depositWorld{conversion: 999_000}, waiting: true},
		"no conversion due": {w: depositWorld{minted: true}},
		"skipped":           {w: depositWorld{minted: true, conversion: 999_000, credits: others}},
		"credit not applied": {w: depositWorld{minted: true, conversion: 999_000,
			credits: append([]contracts.CreditRecord{mine}, others...), nextDebit: 50}, waiting: true, credits: 1},
		"refund not paid": {w: depositWorld{minted: true, conversion: 999_000, credits: []contracts.CreditRecord{mine},
			applied: map[uint64]contracts.CreditApplied{130: unspent}, nextDebit: 4}, waiting: true, credits: 1},
		"all returned": {w: depositWorld{minted: true, conversion: 999_000, credits: []contracts.CreditRecord{mine},
			applied: map[uint64]contracts.CreditApplied{130: unspent}, nextDebit: 5}, returned: 999_000, credits: 1},
		"all spent": {w: depositWorld{minted: true, conversion: 999_000, credits: []contracts.CreditRecord{mine},
			applied:   map[uint64]contracts.CreditApplied{130: {Amount: 999_000, Spent: 999_000, FromDebit: 4, ToDebit: 4}},
			nextDebit: 4}, spent: 999_000, credits: 1},
		"one of two twins still open": {w: depositWorld{minted: true, conversion: 999_000,
			credits: []contracts.CreditRecord{mine, credit(131, 1, 1, 999_000)},
			applied: map[uint64]contracts.CreditApplied{130: unspent}, nextDebit: 5}, waiting: true, credits: 2},
	} {
		got, waiting, err := conversionOf(context.Background(), fakeToken{w: &c.w}, fakeMint{w: &c.w},
			fakeExchange{w: &c.w}, 7, [32]byte{1}, 100)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if (waiting != "") != c.waiting {
			t.Errorf("%s: waiting %q, want %v", name, waiting, c.waiting)
		}
		if !c.waiting && (got.Spent != c.spent || got.Returned != c.returned || got.Credits != c.credits) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	w := depositWorld{broken: errors.New("node down")}
	if _, _, err := conversionOf(context.Background(), fakeToken{w: &w}, fakeMint{w: &w}, fakeExchange{w: &w}, 7,
		[32]byte{1}, 100); err == nil {
		t.Error("a failed read passes")
	}
}
