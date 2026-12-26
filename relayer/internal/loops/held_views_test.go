package loops_test

import (
	"context"
	"errors"
	"fmt"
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
		wrap("", false, nil) // the honest view clears it
		c.judged(t, e)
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

func TestHeldViewCompared(t *testing.T) {
	t.Parallel()
	const old = 10 * time.Hour
	gone := fmt.Errorf("call: %w", evm.ErrNoState)
	for _, x := range []struct {
		name                string
		age                 time.Duration
		hour                func(uint64) uint64
		more                bool
		vault               error
		differs, unreadable bool
		preDeploy           bool // the held hour began before the vault was deployed
	}{
		{name: "no view yet", hour: func(uint64) uint64 { return 0 }, more: true},
		{name: "hour in the future", hour: func(h uint64) uint64 { return h + 2 }, differs: true},
		{name: "far future", hour: func(uint64) uint64 { return 1 << 62 }, differs: true},
		{name: "recent, agrees"},
		{name: "recent, differs", more: true, differs: true},
		{name: "old, agrees", age: old},
		{name: "old, differs", age: old, more: true, differs: true},
		{name: "old state gone", age: old, more: true, vault: gone},
		// said once as vault-hour-unread, not every cycle
		{name: "recent state gone", more: true, vault: gone},
		{name: "recent, other failure", more: true, vault: errors.New("unreachable"), unreadable: true},
		{name: "old, other failure", age: old, vault: errors.New("unreachable"), unreadable: true},
		{name: "not final", vault: evm.ErrNotFinal},
		// no honest relayer signs a view of such an hour: whatever it holds was certified falsely
		{name: "hour before the deploy", more: true, preDeploy: true, differs: true},
	} {
		t.Run(x.name, func(t *testing.T) {
			t.Parallel()
			c := funded(t, 5)
			hour := c.atOffset(t, time.Minute)
			for _, e := range c.Envs {
				e.vaultView(t)
			}
			c.pipe(t)
			c.deep(t)
			if x.age > 0 {
				c.jump(t, x.age)
			}
			e := c.Envs[4]
			c.judged(t, e)
			e.healthyWatch(t)
			token, vault := e.L.Ten.Token, e.L.Vault
			held, got, err := token.VaultView(ctx)
			must(t, err)
			if got != hour {
				t.Fatal("held hour", got, hour)
			}
			if x.hour != nil {
				got = x.hour(got)
			}
			if x.more {
				held.UserUsdc++
			}
			e.L.Ten.Token = viewToken{token, func(context.Context) (cert.VaultValues, uint64, error) { return held, got, nil }}
			if x.vault != nil {
				h, err := e.L.Polygon.HeaderAtOrBefore(ctx, uint64(period.HourStartMs(hour)/1000), e.L.Finalized)
				must(t, err)
				e.L.Vault = vaultFailsAt{vault, h.Number.Uint64(), x.vault}
				// as a relayer that did not keep the hour
				must(t, e.Store.DeleteReport("vault-hours"))
			}
			if x.preDeploy {
				h, err := e.L.Polygon.HeaderAtOrBefore(ctx, uint64(period.HourStartMs(hour)/1000), e.L.Finalized)
				must(t, err)
				e.L.Cfg.Polygon.VaultDeployBlock = h.Number.Uint64() + 1
			}
			check := func(differs, unreadable bool) {
				t.Helper()
				c.judged(t, e)
				if e.alarm(loops.AlarmHeldViewDiffers) != differs || e.alarm(loops.AlarmWatchdogUnreadable) != unreadable ||
					e.alarm(loops.AlarmVaultHourUnread) || !e.L.WatchdogOK || c.pauseKind() != 0 {
					t.Fatal(e.L.Alarms, checksOf(t, e))
				}
			}
			check(x.differs, x.unreadable)
			if x.unreadable && x.age == 0 {
				c.jump(t, time.Hour)
				c.judged(t, e)
				if !e.alarm(loops.AlarmWatchdogBlind) || !e.L.WatchdogOK {
					t.Fatal(e.L.Alarms)
				}
			}
			if !x.differs || x.preDeploy { // Mint and Bonds hold views of that hour too: none can come to agree

				return
			}
			// found once, it stays while the contract's view cannot be read, and until another view agrees
			differing := e.L.Ten.Token
			e.L.Ten.Token = viewToken{token, read(token.VaultView, false, contracts.ErrNoRecord)}
			check(true, false)
			e.L.Ten.Token = differing
			check(true, false)
			e.L.Ten.Token = token
			check(false, false)
			e.L.Ten.Token = viewToken{token, read(token.VaultView, false, contracts.ErrNoRecord)}
			check(false, false)
		})
	}
}
