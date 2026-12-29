package loops_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// appliedOne reports the relayer of one node wallet as an applicant.
type appliedOne struct {
	contracts.Registry
	node [32]byte
}

func (a appliedOne) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	out, err := a.Registry.Relayers(ctx)
	for i := range out {
		if out[i].NodeWallet == a.node {
			out[i].Status = contracts.RelayerApplied
		}
	}
	return out, err
}

// otherWallet gives the bond of node another Polygon wallet than the applicant's in Registry.
func otherWallet(t *testing.T, bonds contracts.Bonds, node [32]byte) alteredBond {
	t.Helper()
	other := newKey(t).Address()
	return alteredBond{bonds, func(b *contracts.Bond) {
		if b.NodeWallet == node {
			b.EvmWallet = other
		}
	}}
}

// A key can never be rotated into a bond of another Polygon wallet than Registry's: such an applicant fails B.
func TestApplicantWithAnotherBondWalletFailsB(t *testing.T) {
	t.Parallel()
	t.Run("conditions", func(t *testing.T) {
		t.Parallel()
		c := attestCluster(t, 4)
		c.healthy()
		c.atDayTime(t, 30*time.Minute)
		e := c.Envs[0]
		applicant := c.W.Identities[1]
		e.L.Ten.Registry = appliedOne{e.L.Ten.Registry, applicant.NodeWallet}
		e.L.Ten.Bonds = otherWallet(t, e.L.Ten.Bonds, applicant.NodeWallet)
		e.conditions(t)
		_, payloads := c.attestCalls(t, 0, "conditions")
		if len(payloads) != 1 {
			t.Fatal(payloads)
		}
		got := entries(t, payloads[0])
		if v := got[strconv.FormatUint(applicant.RelayerID, 10)]; v != "1u10" {
			t.Fatal(payloads[0])
		}
		if v := got[strconv.FormatUint(c.W.Identities[2].RelayerID, 10)]; v != "1u11" {
			t.Fatal(payloads[0])
		}
	})
	t.Run("bootstrap", func(t *testing.T) {
		t.Parallel()
		c := bootWorld(t, 3)
		for _, e := range c.Envs {
			c.applyBoot(t, e.I)
		}
		for _, e := range c.Envs {
			e.L.Ten.Bonds = otherWallet(t, e.L.Ten.Bonds, c.W.Identities[1].NodeWallet)
		}
		c.bootstrap(t, 1, c.Envs...)
		got, err := c.W.Registry(0).Bootstrap(ctx, c.day())
		must(t, err)
		failed := 0
		for _, v := range got {
			if v.B != cert.True {
				failed++
			}
		}
		if len(got) != 3 || failed != 1 {
			t.Fatalf("%+v", got)
		}
	})
}
