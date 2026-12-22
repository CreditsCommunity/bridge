package sim

import (
	"errors"
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// ErrNotSimulated is the answer for the contracts of part 2 (Registry, Attest, Tally, Rewards, Gov): their models
// come with Task 23.
var ErrNotSimulated = errors.New("sim: contract not simulated yet")

// Ten is the adapters as identity i calls them. The five contracts of part 2 are nil (contracts.Ten.Target answers
// nil for them, as for a contract that is not configured).
func (w *World) Ten(i int) contracts.Ten {
	return contracts.Ten{Token: w.Token(i), Mint: w.Mint(i), Custody: w.Custody(i), Bonds: w.Bonds(i),
		Exchange: w.Exchange(i)}
}

func notSimulated(name string) error { return fmt.Errorf("%w: %s", ErrNotSimulated, name) }

// Registry, Attest, Tally, Rewards and Gov are not simulated yet.
func (w *World) Registry(int) (contracts.Registry, error) { return nil, notSimulated("Registry") }

// Attest is not simulated yet.
func (w *World) Attest(int) (contracts.Attest, error) { return nil, notSimulated("Attest") }

// Tally is not simulated yet.
func (w *World) Tally(int) (contracts.Tally, error) { return nil, notSimulated("Tally") }

// Rewards is not simulated yet.
func (w *World) Rewards(int) (contracts.Rewards, error) { return nil, notSimulated("Rewards") }

// Gov is not simulated yet.
func (w *World) Gov(int) (contracts.Gov, error) { return nil, notSimulated("Gov") }

// Restart forgets what identity i's adapters remember (Token's pause as read), as a restarted relayer does.
func (w *World) Restart(i int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.tokenViews, i)
}
