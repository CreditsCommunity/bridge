package loops_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

type ownBond struct {
	contracts.Bonds
	b *contracts.Bond
}

func (o ownBond) Bond(context.Context, [32]byte) (contracts.Bond, bool, error) {
	return *o.b, true, nil
}

// A cleared bond that stays in Bonds can still be slashed by a majority: its relayer is told to withdraw it.
func TestBondWithdrawableAlarm(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	b := contracts.Bond{Locked: true, BondCS: 100_000 * 1_000_000, ExitNonce: 4, ClearedExitNonce: -1, SlashID: -1}
	e.L.Ten.Bonds = ownBond{e.L.Ten.Bonds, &b}
	log := e.logged()
	alarmed := func() bool {
		log.Reset()
		watch(t, e)
		return e.alarm(loops.AlarmBondWithdrawable)
	}
	if alarmed() {
		t.Fatal("before the BondClear")
	}
	b.ClearedExitNonce = 4
	if !alarmed() {
		t.Fatal(e.L.Alarms)
	}
	since := func() string {
		_, x, _ := strings.Cut(log.String(), "sinceMs=")
		x, _, _ = strings.Cut(x, " ")
		return x
	}
	first := since()
	for _, want := range []string{"alarm bond-withdrawable", "critical=true", "amountCS=100000", "relayer ctl leave, then relayer ctl withdraw-bond"} {
		if !strings.Contains(log.String(), want) {
			t.Fatal(want, "is not in", log.String())
		}
	}
	c.jump(t, 2*time.Hour)
	if !alarmed() || since() != first || first == "" {
		t.Fatal("since", first, since())
	}
	// a slashed bond is not offered
	b.SlashID = 1
	if alarmed() {
		t.Fatal("slashed")
	}
}
