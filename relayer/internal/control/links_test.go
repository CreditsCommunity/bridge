package control_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/links"
)

// chainOfOne is a chain of one donor to wallet, paid by source before it delegated.
type chainOfOne struct {
	wallet, source [32]byte
}

var oneDonor = [32]byte{7: 7}

func (f chainOfOne) Sync(context.Context) (credits.SyncInfo, error) { return credits.SyncInfo{}, nil }

func (f chainOfOne) Delegations(_ context.Context, w [32]byte) ([]credits.Delegation, error) {
	if w != f.wallet {
		return nil, nil
	}
	return []credits.Delegation{{From: oneDonor, Sum: 100, Coeff: 4, FromTime: 1_700_000_000, ValidUntil: 1 << 40}}, nil
}

func (f chainOfOne) History(_ context.Context, w [32]byte, offset, _ int64) (credits.WalletHistory, error) {
	if w != oneDonor || offset > 0 {
		return credits.WalletHistory{}, nil
	}
	return credits.WalletHistory{Total: 1, Rows: []credits.Movement{{Source: f.source, Target: oneDonor, Amount: 100,
		TimeMs: 1_600_000_000_000, Funds: true}}}, nil
}

// An application shows what may link its donors, read in the background, and ctl links asks for it.
func TestApplicationLinks(t *testing.T) {
	t.Parallel()
	g, id := voting(t)
	applicant := g.W.Identities[4]
	cache := links.NewCache(chainOfOne{applicant.NodeWallet, applicant.CsReturn}, links.DefaultLimits)
	s := control.NewService(g.Nodes[0].r, control.Options{Links: cache})
	line := func() string {
		t.Helper()
		p, err := s.Pending(ctx)
		must(t, err)
		for _, a := range p.Applications {
			if a.ID == id {
				return a.Links
			}
		}
		t.Fatalf("no application %d in %+v", id, p)
		return ""
	}
	if got := line(); !strings.Contains(got, "being read") {
		t.Errorf("%q", got)
	}
	cache.Wait()
	if got := line(); got != "possible links: 1" {
		t.Errorf("%q", got)
	}
	for _, target := range []string{strconv.FormatUint(id, 10), base58.Encode(applicant.NodeWallet[:])} {
		r, err := s.Links(ctx, target)
		must(t, err)
		if r.Relayer != id || len(r.Links) != 1 || r.Links[0].Kind != links.Direct {
			t.Errorf("%s: %+v", target, r)
		}
	}
	for _, target := range []string{"", "999", "0OIl", "abc"} {
		if _, err := s.Links(ctx, target); err == nil {
			t.Errorf("%q was read", target)
		}
	}
	without := control.NewService(g.Nodes[0].r, control.Options{})
	if _, err := without.Links(ctx, "1"); err == nil {
		t.Error("read without a history")
	}
}
