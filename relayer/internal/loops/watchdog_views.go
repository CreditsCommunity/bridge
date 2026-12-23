package loops

import (
	"context"
	"errors"
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/period"
)

// heldViewHours is how old a held view may be and still be compared with the own vault.
const heldViewHours = 3

// checkHeldViews compares the VaultView Token, Mint and Bonds hold with the own vault at that view's hour. They decide
// on it, and T relayers can certify any: a difference is said, critically. It pauses nothing and is no failure. A view
// or a vault that cannot be read is no difference, but the check does not end as good: lasting, it is blind. Only the
// views of the last hours are compared: a contract takes none older than an hour, and an RPC may serve no older state.
func (r *wdRun) checkHeldViews(ctx context.Context) ([]Failure, error) {
	e := r.e
	if e.Vault == nil || e.Finalized == nil {
		return nil, nil
	}
	var reads []struct {
		of   string
		view func(context.Context) (cert.VaultValues, uint64, error)
	}
	add := func(of string, view func(context.Context) (cert.VaultValues, uint64, error)) {
		reads = append(reads, struct {
			of   string
			view func(context.Context) (cert.VaultValues, uint64, error)
		}{of, view})
	}
	if e.Ten.Token != nil {
		add("Token", e.Ten.Token.VaultView)
	}
	if e.Ten.Mint != nil {
		add("Mint", e.Ten.Mint.VaultView)
	}
	if e.Ten.Bonds != nil {
		add("Bonds", e.Ten.Bonds.VaultView)
	}
	own := map[uint64]cert.VaultValues{}
	var errs []error
	var notYet error
	cur := period.Hour(e.View.NowMs)
	for _, x := range reads {
		held, hour, err := x.view(ctx)
		switch {
		case errors.Is(err, contracts.ErrNoRecord):
			continue
		case err != nil:
			errs = append(errs, fmt.Errorf("vault view of %s: %w", x.of, err))
			continue
		case hour == 0 || hour > cur || cur-hour > heldViewHours:
			continue
		}
		v, ok := own[hour]
		if !ok {
			v, err = e.vaultAt(ctx, hour)
			switch {
			case errors.Is(err, evm.ErrNotFinal):
				notYet = fmt.Errorf("%w: own vault at hour %d: %w", errNotYet, hour, err)
				continue
			case err != nil:
				errs = append(errs, fmt.Errorf("own vault at hour %d: %w", hour, err))
				continue
			}
			own[hour] = v
		}
		if v != held {
			e.alarm(AlarmHeldViewDiffers, "critical", true, "contract", x.of, "hour", hour)
		}
	}
	if len(errs) == 0 {
		return nil, notYet // joined with a failure it would hide it
	}
	return nil, errors.Join(errs...)
}
