// Custody keeps the last withdrawals it recorded, not all: a wave of more than that reads the older ones by their id.

package scenarios

import (
	"context"
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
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
// and unpaid one is owed cannot be known from Custody: that fails.
func (s *stress) paidWithoutRecord(ctx context.Context, c *customer) error {
	got, err := s.e.USDCBalance(ctx, c.polygon.Address)
	if err != nil {
		return err
	}
	if got == 0 && c.outcome == "queued" {
		return fmt.Errorf("withdrawal %d is queued and its record is gone: what it is owed is not known", c.burn)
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
