package loops_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// emptyVault answers the values as an address with no code does: nothing that decodes.
type emptyVault struct{ evm.VaultReader }

func (emptyVault) Values(context.Context, uint64) (cert.VaultValues, error) {
	return cert.VaultValues{}, fmt.Errorf("%w: vault userUsdc: result does not decode", evm.ErrBadData)
}

// An hour that began before the vault was deployed has no vault to read: not yet, and no disagreement. From the deploy
// block on an answer that does not decode is one.
func TestHourAndTheVaultDeployBlock(t *testing.T) {
	t.Parallel()
	for _, x := range []struct {
		name   string
		deploy int64 // blocks after the block at the start of the hour
		before bool
	}{{"hour before the deploy", 1, true}, {"hour at the deploy", 0, false}, {"hour after the deploy", -1, false}} {
		t.Run(x.name, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t, 3)
			c.atOffset(t, time.Minute)
			h := c.atOffset(t, time.Minute)
			e := c.Envs[0]
			e.digestEnv(t)
			// the block the vault is read at, for the digest of the hour before h and for the view of h
			at := func(hour uint64) uint64 {
				head, err := e.L.Polygon.HeaderAtOrBefore(ctx, hour*3600, e.L.Finalized)
				must(t, err)
				return uint64(int64(head.Number.Uint64()) + x.deploy)
			}
			vault := e.L.Vault
			for _, step := range []struct {
				name   string
				hour   uint64
				run    func(context.Context, *loops.Env) error
				signed func() bool
			}{
				{"digest", h - 1, loops.DigestStep, func() bool { _, ok, err := e.Pub.GetDigest(h - 1); must(t, err); return ok }},
				{"vault view", h, loops.VaultViewStep, func() bool { _, ok := e.signed(t, cert.VaultView, h); return ok }},
			} {
				e.digestEnv(t)
				e.L.Cfg.Polygon.VaultDeployBlock = at(step.hour)
				e.L.Vault = emptyVault{vault}
				err := step.run(ctx, e.L)
				if x.before && (err != nil || len(e.L.Alarms) != 0) {
					t.Fatalf("%s: %v %v", step.name, err, e.L.Alarms)
				}
				if !x.before && (!errors.Is(err, evm.ErrDisagree) || !e.alarm(loops.AlarmEvmDisagree)) {
					t.Fatalf("%s: %v %v", step.name, err, e.L.Alarms)
				}
				if step.signed() {
					t.Fatal(step.name, "signed without the vault")
				}
				e.digestEnv(t)
				e.L.Vault = vault
				must(t, step.run(ctx, e.L))
				if step.signed() == x.before {
					t.Fatal(step.name, "signed:", !x.before)
				}
			}
		})
	}
}

// A vault that answers before polygon.vault_deploy_block says that the number is too high: nothing is signed for those
// hours, and one warning says why (review G7 M-4).
func TestWarningOfADeployBlockTooHigh(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.atOffset(t, time.Minute)
	c.atOffset(t, time.Minute)
	e := c.Envs[0]
	e.digestEnv(t)
	var out bytes.Buffer
	e.L.Log = slog.New(slog.NewTextHandler(&out, nil))
	warnings := func() int { return strings.Count(out.String(), "level=WARN msg=\"the vault answers") }
	vault := e.L.Vault
	e.L.Cfg.Polygon.VaultDeployBlock = e.L.Finalized.Number.Uint64() + 1000
	// a vault that does not answer there is one not yet deployed
	e.L.Vault = emptyVault{vault}
	must(t, loops.VaultViewStep(ctx, e.L))
	if warnings() != 0 {
		t.Fatal(out.String())
	}
	e.L.Vault = vault
	for range 2 {
		must(t, loops.VaultViewStep(ctx, e.L))
		must(t, loops.DigestStep(ctx, e.L))
	}
	if warnings() != 1 {
		t.Fatal(warnings(), out.String())
	}
}
