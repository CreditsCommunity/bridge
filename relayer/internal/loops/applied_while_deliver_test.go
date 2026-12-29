package loops_test

import (
	"context"
	"errors"
	"testing"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// appliedAfterClaims runs after once the claims are read; stale changes what was read, and down fails the reading of
// one claim.
type appliedAfterClaims struct {
	contracts.Exchange
	after func()
	stale func([]contracts.Claim) []contracts.Claim
	down  error
}

func (h *appliedAfterClaims) Claims(ctx context.Context, off, n int) ([]contracts.Claim, error) {
	l, err := h.Exchange.Claims(ctx, off, n)
	if h.stale != nil {
		l = h.stale(l)
	}
	if f := h.after; f != nil {
		h.after = nil
		f()
	}
	return l, err
}

func (h *appliedAfterClaims) CsClaimable(ctx context.Context, wallet [32]byte) (units.CS, error) {
	// of the second depositor alone: the first one's claim is read as usual
	if h.down != nil && wallet == user(2) {
		return 0, h.down
	}
	return h.Exchange.CsClaimable(ctx, wallet)
}

// The credit is applied between Deliver's reading of the claims and its reading of the credit's state: the depositor
// does not leave the book on the older of the two (review night N-1).
func TestAppliedWhileDeliverRuns(t *testing.T) {
	u := user(2)
	key := base58.Encode(u[:])
	// the claims read hold, for this depositor, only an earlier claim too small to deliver
	small := func(l []contracts.Claim) []contracts.Claim {
		found := false
		for i := range l {
			if l[i].Wallet == u {
				l[i].CS, found = 1, true
			}
		}
		if !found {
			l = append(l, contracts.Claim{Wallet: u, CS: 1})
		}
		return l
	}
	for name, c := range map[string]struct {
		stale func([]contracts.Claim) []contracts.Claim
		down  error
	}{
		"no claim yet":                     {},
		"a small claim":                    {stale: small},
		"the second reading fails as well": {down: errors.New("down")},
	} {
		t.Run(name, func(t *testing.T) {
			x, e := twoDepositors(t)
			must(t, loops.CreditStep(ctx, e.L))
			for _, o := range x.Envs[1:] {
				o.refresh(t)
				must(t, loops.CreditStep(ctx, o.L))
			}
			if _, ok := depositors(t, e)[key]; !ok {
				t.Fatal("not queued")
			}
			aside := *e.L
			aside.Ten.Exchange = &appliedAfterClaims{Exchange: e.L.Ten.Exchange, after: func() { x.pipe(t) },
				stale: c.stale, down: c.down}
			err := loops.DeliverStep(ctx, &aside)
			if c.down == nil {
				must(t, err)
			} else if !errors.Is(err, c.down) {
				t.Error("the failed reading is not said:", err)
			}
			claim, err := x.W.Exchange(0).CsClaimable(ctx, u)
			must(t, err)
			if claim == 0 {
				t.Fatal("the credit was not applied")
			}
			if _, ok := depositors(t, e)[key]; !ok {
				t.Error("a depositor with a claim left the book")
			}
		})
	}
}
