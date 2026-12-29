package loops_test

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// unopenedBand is an Exchange that shows no band (held 0, day -1), with or without a genesis.
type unopenedBand struct {
	contracts.Exchange
	genesis bool
}

func (u unopenedBand) Genesis(context.Context) ([32]byte, bool, error) {
	return [32]byte{1}, u.genesis, nil
}

func (u unopenedBand) Market(context.Context) (contracts.Market, error) {
	return contracts.Market{Day: -1}, nil
}

// Before Exchange has the genesis there is no band to compare with: no alarm. The genesis opens the band (Band.open),
// so an Exchange that has one and shows none is wrong: alarm.
func TestNoBandRatchetAlarmBeforeTheGenesis(t *testing.T) {
	t.Parallel()
	for _, genesis := range []bool{false, true} {
		b := newBand(t)
		b.to(t, 2, time.Hour)
		e := b.Envs[0]
		e.L.Ten.Exchange = unopenedBand{e.L.Ten.Exchange, genesis}
		b.step(t, 0)
		if got := e.alarm(loops.AlarmBandRatchet); got != genesis {
			t.Errorf("genesis %v: alarm %v", genesis, got)
		}
	}
}
