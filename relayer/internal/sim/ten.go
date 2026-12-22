package sim

import "github.com/CreditsCommunity/bridge/relayer/internal/contracts"

// Ten is the adapters as identity i calls them.
func (w *World) Ten(i int) contracts.Ten {
	return contracts.Ten{Token: w.Token(i), Mint: w.Mint(i), Custody: w.Custody(i), Bonds: w.Bonds(i),
		Exchange: w.Exchange(i), Registry: w.Registry(i), Attest: w.Attest(i), Tally: w.Tally(i), Rewards: w.Rewards(i),
		Gov: w.Gov(i)}
}

// Restart forgets what identity i's adapters remember (Token's pause as read), as a restarted relayer does.
func (w *World) Restart(i int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.tokenViews, i)
}
