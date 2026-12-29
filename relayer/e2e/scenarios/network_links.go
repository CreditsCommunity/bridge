package scenarios

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/links"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// walletLinks is the notice on linked wallets against real nodes, which keep their whole history: a wallet funds two
// donors and the applicant a third, they delegate, and the reader finds both links with the amounts. Both directions
// of a history are read: what a donor received and what a source sent.
func (m *measures) walletLinks(ctx context.Context) (string, error) {
	e := m.e
	funder, applicant := harness.TestWallet("links funder"), harness.TestWallet("links applicant")
	a, b, c := harness.TestWallet("links donor a"), harness.TestWallet("links donor b"), harness.TestWallet("links donor c")
	for _, t := range []struct {
		from harness.Wallet
		to   [32]byte
		cs   int
	}{{funder, a.Public(), 60}, {funder, b.Public(), 40}, {applicant, c.Public(), 20}} {
		if t.to == a.Public() {
			for _, w := range []harness.Wallet{funder, applicant} {
				if err := e.Credits.Transfer(ctx, e.Master, w.Public(), 150*cs); err != nil {
					return "", err
				}
			}
		}
		if err := e.Credits.Transfer(ctx, t.from, t.to, units.CS(t.cs)*cs); err != nil {
			return "", err
		}
	}
	year := e.Now().Add(366 * 24 * time.Hour)
	for _, d := range []struct {
		donor harness.Wallet
		cs    int
	}{{a, 50}, {b, 30}, {c, 10}} {
		if err := e.Credits.Delegate(ctx, d.donor, applicant.Public(), units.CS(d.cs)*cs, year); err != nil {
			return "", err
		}
	}
	var r links.Report
	deadline := time.Now().Add(3 * time.Minute)
	for {
		var err error
		r, err = links.Read(ctx, e.Credits.Node, links.Party{Wallet: applicant.Public()}, nil, links.DefaultLimits)
		if err == nil && r.Donors == 3 && len(r.Links) == 2 && len(r.Gaps) == 0 {
			break
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("links of the applicant: %+v, %v", r, err)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	name := func(w harness.Wallet) string { k := w.Public(); return base58.Encode(k[:]) }
	direct, common := r.Links[0], r.Links[1]
	switch {
	case r.Total != units.CS(90)*cs:
		return "", fmt.Errorf("counted %s CS", r.Total)
	case direct.Kind != links.Direct || direct.Source != name(applicant) || direct.CS != units.CS(20)*cs ||
		!slices.Equal(direct.Wallets, []string{name(c)}) || direct.ShareBps != 1111:
		return "", fmt.Errorf("the direct link: %+v", direct)
	case common.Kind != links.Common || common.Source != name(funder) || common.CS != units.CS(100)*cs ||
		!slices.Equal(common.Wallets, []string{name(a), name(b)}) || common.ShareBps != 8888 || common.ManyWallets ||
		common.ManyUnread:
		return "", fmt.Errorf("the common source: %+v", common)
	}
	h, err := e.Credits.Node.History(ctx, a.Public(), 0, 100)
	if err != nil {
		return "", err
	}
	var received, delegated bool
	for _, row := range h.Rows {
		received = received || row.Funds && row.Target == a.Public() && row.Source == funder.Public()
		delegated = delegated || !row.Funds && row.Source == a.Public() && row.Target == applicant.Public()
	}
	if !received || !delegated || h.Total != int64(len(h.Rows)) {
		return "", errors.New("the donor's history does not hold both what it received and what it delegated, or its " +
			"count differs from its rows")
	}
	e.Facts["wallet_links"] = r.Lines()
	return "a direct link and a common source found with their amounts, on the whole history", nil
}
