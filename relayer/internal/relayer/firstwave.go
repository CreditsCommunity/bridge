// The first wave (spec 5.14): Registry and Bonds are deployed and the eight contracts of the second wave are not, since
// they take set 0, which the bootstrap of Registry makes. A relayer configured so runs the bootstrap steps and nothing
// else: no other step is scheduled, and the watchdog does not run, so its verdict stays unknown.
package relayer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
)

// ErrFirstWaveAfterGenesis is the refusal of a first-wave configuration on a linked bridge.
var ErrFirstWaveAfterGenesis = errors.New("relayer: not started")

const phaseFirstWave = "first wave"

// firstWaveSteps are the only steps of the first wave.
var firstWaveSteps = []string{"Bootstrap"}

// secondWave are the settings a first-wave configuration leaves empty, all eight (config.Validate refuses a part).
const secondWave = "contracts.token, contracts.mint, contracts.custody, contracts.exchange, contracts.attest, " +
	"contracts.tally, contracts.rewards and contracts.gov"

func isFirstWave(c config.ContractsCfg) bool {
	return strings.Join([]string{c.Token, c.Mint, c.Custody, c.Exchange, c.Attest, c.Tally, c.Rewards, c.Gov}, "") == ""
}

// refuseGenesis stops a first-wave relayer once Bonds has a genesis: the bridge is linked, and addresses were left out
// of the configuration. read is false while Bonds cannot be read: nothing is done then.
func (r *Relayer) refuseGenesis(ctx context.Context) (read bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, guardWait)
	defer cancel()
	_, linked, err := r.d.Ten.Bonds.Genesis(ctx)
	switch {
	case err != nil:
		r.log.Error("first wave: Bonds' genesis could not be read, nothing is done", "error", err)
		return false, nil
	case linked:
		return false, fmt.Errorf("%w: Bonds already has a genesis, but this configuration is of the first wave: fill in "+
			"%s and start again", ErrFirstWaveAfterGenesis, secondWave)
	}
	return true, nil
}

// keepFirstWaveSteps drops every other step.
func (r *Relayer) keepFirstWaveSteps() {
	r.steps = slices.DeleteFunc(r.steps, func(t *task) bool { return !slices.Contains(firstWaveSteps, t.name) })
}
