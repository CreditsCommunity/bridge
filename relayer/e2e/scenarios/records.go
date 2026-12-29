// Custody keeps the last withdrawals it recorded, not all: a wave of more than that reads the older ones by their id.

package scenarios

import (
	"context"
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// withdrawn is Custody's withdrawal id: recorded, and its record while Custody keeps it. Ids are recorded in order, so
// every id below the next one is recorded.
func (s *stress) withdrawn(ctx context.Context, id uint64) (w contracts.Withdrawal, kept, recorded bool, err error) {
	if w, kept, err = s.e.Ten.Custody.Withdrawal(ctx, id); err != nil || kept {
		return w, kept, kept, err
	}
	next, err := s.e.Ten.Custody.NextWithdrawalID(ctx)
	return w, false, err == nil && id < next, err
}

// paidWithoutRecord checks the claim of a withdrawal whose record is gone against what the user burnt. What a queued
// and unpaid one is owed is read from Token, which keeps twice as many requests as Custody records, and for one older still from the vault's
// queue, which keeps every entry.
func (s *stress) paidWithoutRecord(ctx context.Context, c *customer) error {
	got, err := s.e.USDCBalance(ctx, c.polygon.Address)
	if err != nil {
		return err
	}
	if got == 0 && c.outcome == "queued" {
		b, ok, err := s.e.Ten.Token.Burn(ctx, c.burn)
		if err != nil {
			return err
		}
		if !ok {
			to, amount, found, err := s.e.QueuedInVault(ctx, c.burn)
			if err != nil {
				return err
			}
			if !found || !amount.IsInt64() {
				return fmt.Errorf("withdrawal %d is queued, but the vault's queue has no amount for it (%v)", c.burn, amount)
			}
			b.To, b.Amount = to, units.CsUSDC(amount.Int64())
		}
		if b.To != c.polygon.Address || b.Amount <= 0 || b.Amount > c.burnt {
			return fmt.Errorf("withdrawal %d: the request is %s to %s, the user burnt %s for %s", c.burn, b.Amount, b.To,
				c.burnt, c.polygon.Address)
		}
		s.owed += b.Amount
		return nil
	}
	if got == 0 {
		if err := s.e.WaitPaid(ctx, c.burn); err != nil {
			return err
		}
		if got, err = s.e.USDCBalance(ctx, c.polygon.Address); err != nil {
			return err
		}
	}
	if got == 0 || got > uint64(c.burnt) {
		return fmt.Errorf("withdrawal %d paid %d units, the user burnt %s", c.burn, got, c.burnt)
	}
	return nil
}

// finalError is a failure that waiting does not mend.
type finalError struct{ error }

// conversionBack is a finalError when the conversion of c's deposit came back to the wallet in csUSDC: Exchange bought
// no CS with it, so none will be delivered. A read that fails is an error that is not final.
func (s *stress) conversionBack(ctx context.Context, c *customer) error {
	order, ok, err := s.e.Ten.Mint.Order(ctx, c.deposit.ID)
	if err != nil || !ok || order.Conversion <= 0 {
		return err
	}
	held, err := s.e.Ten.Token.BalanceOf(ctx, c.wallet.Public())
	if err != nil || held < order.Net+order.Conversion {
		return err
	}
	used, bound, err := s.e.Ten.Exchange.ClaimSlots(ctx)
	if err != nil {
		return err
	}
	return finalError{fmt.Errorf("the conversion of deposit %d brought no CS: the wallet of %s holds %s csUSDC, its net "+
		"%s and its conversion %s come back; Exchange's claims %d of %d", c.deposit.ID, c.name, held, order.Net,
		order.Conversion, used, bound)}
}
