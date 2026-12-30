package harness

import (
	"context"
	"errors"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Conversion is what the conversion of a deposit did. Due is what its mint order sets aside for it; Credits is how
// many credits of Exchange it is: 0 when none is due or Token skipped it (then the wallet got Due as csUSDC).
type Conversion struct {
	Due, Spent, Returned units.CsUSDC
	Credits              int
}

// kindConversion is the kind of the credit a mint order opens.
const kindConversion = 1

// The reads that decide it, of Token, Mint and Exchange.
type (
	conversionToken interface {
		Applied(ctx context.Context, id uint64, n int) ([]contracts.AppliedHash, error)
		NextCreditID(ctx context.Context) (uint64, error)
		CreditsFrom(ctx context.Context, id uint64, n int) ([]contracts.CreditRecord, error)
		Debits(ctx context.Context) (contracts.DebitsState, error)
	}
	conversionMint interface {
		Order(ctx context.Context, id uint64) (contracts.OrderRecord, bool, error)
	}
	conversionExchange interface {
		CreditApplied(ctx context.Context, creditID uint64) (contracts.CreditApplied, error)
	}
)

// DepositConversion is the conversion of deposit, to the wallet key, whose credits have ids from fromCredit on (Token's
// next credit id before the deposit). waiting says what it still waits for, "" when it is over.
func (e *Env) DepositConversion(ctx context.Context, deposit uint64, key [32]byte, fromCredit uint64) (Conversion,
	string, error) {
	return conversionOf(ctx, e.Ten.Token, e.Ten.Mint, e.Ten.Exchange, deposit, key, fromCredit)
}

// conversionOf decides it from the records: Token applied the mint order; the credit it opened then (kind 1, to the
// wallet, of the order's amount and price) is applied in Exchange; and what that did not spend is paid back by Token.
// A record holds no deposit id, so of two deposits alike that are in flight both credits are waited for.
func conversionOf(ctx context.Context, token conversionToken, mint conversionMint, exchange conversionExchange,
	deposit uint64, key [32]byte, fromCredit uint64) (Conversion, string, error) {
	var v Conversion
	applied, err := token.Applied(ctx, deposit, 1)
	if err != nil {
		return v, "", err
	}
	if len(applied) != 1 || !applied[0].Held {
		return v, "Token to apply the mint order", nil
	}
	order, ok, err := mint.Order(ctx, deposit)
	if err != nil {
		return v, "", err
	}
	if !ok {
		return v, "Mint to show the order", nil
	}
	v.Due = order.Conversion
	if v.Due == 0 {
		return v, "", nil
	}
	// the credit was opened by the call that applied the order, so it is there now or never
	next, err := token.NextCreditID(ctx)
	if err != nil {
		return v, "", err
	}
	var mine []uint64
	for from := fromCredit; from < next; from += 100 {
		page, err := token.CreditsFrom(ctx, from, 100)
		if err != nil {
			return v, "", err
		}
		for _, c := range page {
			if c.Kind == kindConversion && c.Wallet == key && c.Amount == v.Due && c.Price == order.MaxCsPrice {
				mine = append(mine, c.ID)
			}
		}
	}
	v.Credits = len(mine)
	for i, id := range mine {
		a, err := exchange.CreditApplied(ctx, id)
		if errors.Is(err, contracts.ErrNoRecord) {
			return v, "Exchange to apply the conversion's credit", nil
		}
		if err != nil {
			return v, "", err
		}
		if a.Spent < a.Amount { // the rest goes back with the last debit
			paid, err := token.Debits(ctx)
			if err != nil {
				return v, "", err
			}
			if paid.Next <= a.ToDebit {
				return v, "the unspent csUSDC to come back", nil
			}
		}
		if i == 0 {
			v.Spent, v.Returned = a.Spent, a.Amount-a.Spent
		}
	}
	return v, "", nil
}
