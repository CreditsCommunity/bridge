package loops

import (
	"context"
	"errors"
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/period"
)

// checkHeldViews compares the VaultView Token, Mint and Bonds hold with the own vault at that view's hour. They decide
// on it, and T relayers can certify any: a difference is said, critically. It pauses nothing and is no failure, and a
// view or a vault that cannot be read is no difference.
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
	for _, x := range reads {
		held, hour, err := x.view(ctx)
		switch {
		case errors.Is(err, contracts.ErrNoRecord):
			continue
		case err != nil:
			errs = append(errs, fmt.Errorf("vault view of %s: %w", x.of, err))
			continue
		case hour == 0 || hour > period.Hour(e.View.NowMs):
			continue
		}
		v, ok := own[hour]
		if !ok {
			if v, err = e.vaultAt(ctx, hour); err != nil {
				e.log().Warn("watchdog: own vault", "hour", hour, "error", err)
				continue
			}
			own[hour] = v
		}
		if v != held {
			e.alarm(AlarmHeldViewDiffers, "critical", true, "contract", x.of, "hour", hour)
		}
	}
	return nil, errors.Join(errs...)
}
