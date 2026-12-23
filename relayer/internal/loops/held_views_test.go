package loops_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/period"
)

type heldBy func(context.Context) (cert.VaultValues, uint64, error)

// read is the view of held with its amount changed, or err.
func read(held heldBy, more bool, err error) heldBy {
	return func(ctx context.Context) (cert.VaultValues, uint64, error) {
		if err != nil {
			return cert.VaultValues{}, 0, err
		}
		v, hour, got := held(ctx)
		if more {
			v.UserUsdc++
		}
		return v, hour, got
	}
}

type viewToken struct {
	contracts.Token
	view heldBy
}
type mintAPI = contracts.Mint

type viewMint struct {
	mintAPI
	view heldBy
}
type viewBonds struct {
	contracts.Bonds
	view heldBy
}

func (v viewToken) VaultView(ctx context.Context) (cert.VaultValues, uint64, error) {
	return v.view(ctx)
}
func (v viewMint) VaultView(ctx context.Context) (cert.VaultValues, uint64, error) {
	return v.view(ctx)
}
func (v viewBonds) VaultView(ctx context.Context) (cert.VaultValues, uint64, error) {
	return v.view(ctx)
}

// A view the coalition certified shows on each contract what the own vault did not have at that hour: said, no pause.
func TestHeldViewThatDiffersFromTheVaultIsSaid(t *testing.T) {
	t.Parallel()
	c := funded(t, 5)
	c.atOffset(t, time.Minute)
	for _, e := range c.Envs {
		e.vaultView(t)
	}
	c.pipe(t)
	c.deep(t)
	e := c.Envs[4]
	l := e.L
	token, mint, bonds := l.Ten.Token, l.Ten.Mint, l.Ten.Bonds
	wrap := func(of string, more bool, err error) {
		l.Ten.Token, l.Ten.Mint, l.Ten.Bonds = token, mint, bonds
		switch of {
		case "token":
			l.Ten.Token = viewToken{token, read(token.VaultView, more, err)}
		case "mint":
			l.Ten.Mint = viewMint{mint, read(mint.VaultView, more, err)}
		case "bonds":
			l.Ten.Bonds = viewBonds{bonds, read(bonds.VaultView, more, err)}
		}
	}
	for _, of := range []string{"token", "mint", "bonds"} {
		wrap("", false, nil)
		c.judged(t, e)
		e.healthyWatch(t)
		if e.alarm(loops.AlarmHeldViewDiffers) {
			t.Fatal("honest views", of, l.Alarms)
		}
		wrap(of, true, nil)
		c.judged(t, e)
		if !e.alarm(loops.AlarmHeldViewDiffers) || !l.WatchdogOK || c.pauseKind() != 0 {
			t.Fatal(of, l.Alarms, checksOf(t, e))
		}
		for _, err := range []error{contracts.ErrNoRecord, errors.New("unreachable")} {
			wrap(of, false, err)
			c.judged(t, e)
			if e.alarm(loops.AlarmHeldViewDiffers) || !l.WatchdogOK {
				t.Fatal(of, err, l.Alarms)
			}
		}
	}
}

// vaultFailsAt is a vault that cannot be read at one block.
type vaultFailsAt struct {
	evm.VaultReader
	block uint64
	err   error
}

func (v vaultFailsAt) Values(ctx context.Context, block uint64) (cert.VaultValues, error) {
	if block == v.block {
		return cert.VaultValues{}, v.err
	}
	return v.VaultReader.Values(ctx, block)
}

func TestHeldViewWithTheOwnVaultUnreadableIsBlind(t *testing.T) {
	t.Parallel()
	for name, failure := range map[string]error{"unreadable": errors.New("state not served"), "not final": evm.ErrNotFinal} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := funded(t, 5)
			hour := c.atOffset(t, time.Minute)
			for _, e := range c.Envs {
				e.vaultView(t)
			}
			c.pipe(t)
			c.deep(t)
			e := c.Envs[4]
			c.judged(t, e)
			e.healthyWatch(t)
			h, err := e.L.Polygon.HeaderAtOrBefore(ctx, uint64(period.HourStartMs(hour)/1000), e.L.Finalized)
			must(t, err)
			e.L.Vault = vaultFailsAt{e.L.Vault, h.Number.Uint64(), failure}
			c.judged(t, e)
			if e.alarm(loops.AlarmWatchdogUnreadable) != (name == "unreadable") || e.alarm(loops.AlarmWatchdogBlind) ||
				!e.L.WatchdogOK {
				t.Fatal(e.L.Alarms)
			}
			c.jump(t, time.Hour)
			c.judged(t, e)
			if !e.alarm(loops.AlarmWatchdogBlind) || !e.L.WatchdogOK || c.pauseKind() != 0 {
				t.Fatal(e.L.Alarms, checksOf(t, e))
			}
			// a view older than a few hours is no longer compared: an RPC that dropped its state is not blind for ever
			c.jump(t, 3*time.Hour)
			c.judged(t, e)
			if e.alarm(loops.AlarmWatchdogBlind) || e.alarm(loops.AlarmWatchdogUnreadable) || !e.L.WatchdogOK {
				t.Fatal(e.L.Alarms)
			}
		})
	}
}
