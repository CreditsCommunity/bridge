package loops

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/period"
)

// heldViewHours is how old a held view may be before a state the source no longer serves is left unsaid.
const heldViewHours = 3

const heldViewsReport = "watchdog/held-views"

// heldDiffers is a view found not to be the own vault: it is said until the contract holds another that agrees.
type heldDiffers struct {
	Hour   uint64           `json:"hour"`
	Values cert.VaultValues `json:"values"`
}

// checkHeldViews compares the VaultView Token, Mint and Bonds hold with the own vault at that view's hour. They decide
// on it, and T relayers can certify any: a difference is said, critically, and kept. It pauses nothing and is no
// failure. A view or a vault that cannot be read is no difference, but the check does not end as good: lasting, it is
// blind. Only an old state the source no longer serves is left out, as relay-lag says that no newer view arrives.
func (r *wdRun) checkHeldViews(ctx context.Context) ([]Failure, error) {
	e := r.e
	if e.Vault == nil || e.Finalized == nil {
		return nil, nil
	}
	kept := map[string]heldDiffers{}
	if err := e.loadReport(heldViewsReport, &kept); err != nil {
		return nil, err
	}
	before := maps.Clone(kept)
	own := map[uint64]cert.VaultValues{}
	var errs []error
	var notYet error
	// compare says whether held is the own vault at its hour; known is false when that cannot be said.
	compare := func(held heldDiffers) (agrees, known bool) {
		// more than an hour past what the own node has finalized, no vault can have shown it
		if held.Hour > (e.Finalized.Time+3600)/3600 {
			return false, true
		}
		v, ok := own[held.Hour]
		if !ok {
			var err error
			v, err = e.vaultAt(ctx, held.Hour)
			cur := period.Hour(e.View.NowMs)
			switch {
			case errors.Is(err, errNoVaultYet):
				// no vault to have shown it, and no honest relayer signs a view of that hour
				return false, true
			case errors.Is(err, evm.ErrNotFinal):
				notYet = fmt.Errorf("%w: own vault at hour %d: %w", errNotYet, held.Hour, err)
				return false, false
			case errors.Is(err, evm.ErrNoState) && cur > held.Hour+heldViewHours:
				return false, false
			case err != nil:
				errs = append(errs, fmt.Errorf("own vault at hour %d: %w", held.Hour, err))
				return false, false
			}
			own[held.Hour] = v
		}
		return v == held.Values, true
	}
	one := func(of string, view func(context.Context) (cert.VaultValues, uint64, error)) {
		values, hour, err := view(ctx)
		if err != nil && !errors.Is(err, contracts.ErrNoRecord) {
			errs = append(errs, fmt.Errorf("vault view of %s: %w", of, err))
		}
		last, found := kept[of]
		if held := (heldDiffers{hour, values}); err == nil && hour != 0 && (!found || held != last) {
			switch agrees, known := compare(held); {
			case known && agrees:
				delete(kept, of)
				return
			case known:
				kept[of], last, found = held, held, true
			}
		}
		if found {
			e.alarm(AlarmHeldViewDiffers, "critical", true, "contract", of, "hour", last.Hour)
		}
	}
	if e.Ten.Token != nil {
		one("Token", e.Ten.Token.VaultView)
	}
	if e.Ten.Mint != nil {
		one("Mint", e.Ten.Mint.VaultView)
	}
	if e.Ten.Bonds != nil {
		one("Bonds", e.Ten.Bonds.VaultView)
	}
	if !maps.Equal(before, kept) {
		errs = append(errs, e.saveReport(heldViewsReport, kept))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err // the not-yet joined with a failure would hide it
	}
	return nil, notYet
}
