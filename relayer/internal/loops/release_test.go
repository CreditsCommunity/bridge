package loops_test

// Nothing that lets USDC leave the vault is signed or submitted while the watchdog has a suspicion open.

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

func TestOpenSuspicionSignsNoWithdrawal(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.burn(t, 10*usd)
	c.record(t, id)
	e := c.Envs[0]
	run := func(open bool) {
		t.Helper()
		e.refresh(t)
		e.L.SetOpenSuspicion(open)
		must(t, loops.WithdrawalStep(ctx, e.L))
		c.W.AdvanceCreditsBlocks(10)
	}
	for range 3 {
		run(true)
	}
	if e.claimed(t, id) {
		t.Fatal("signed with a suspicion open")
	}
	for range 3 {
		run(false)
	}
	if !e.claimed(t, id) {
		t.Fatal("not signed", e.L.Alarms)
	}
}

func TestOpenSuspicionSubmitsNoClaim(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.migrate(t)
	a := c.Envs[0]
	rec := &submits{Submitter: a.L.Submitter}
	a.L.Submitter = rec
	c.sign(t, a)
	c.sign(t, c.Envs[1])
	c.sign(t, c.Envs[2])
	c.jump(t, 8*24*time.Hour)
	run := func(open bool) {
		t.Helper()
		for range 3 {
			a.refresh(t)
			a.L.SetOpenSuspicion(open)
			must(t, loops.MigrationClaimsStep(ctx, a.L))
			c.jump(t, 121*time.Second)
		}
	}
	run(true)
	if len(rec.sent) != 0 {
		t.Fatal("submitted with a suspicion open")
	}
	run(false)
	if len(rec.sent) != 1 || !c.W.Paid(id) {
		t.Fatalf("%d sent: %s", len(rec.sent), c.W.LastRefusal())
	}
}

// A cap raise and a migration let USDC leave the vault; a lower cap does not.
func TestOpenSuspicionSignsNoLooseningOfTheVault(t *testing.T) {
	t.Parallel()
	open := func(t *testing.T, c *cluster, on bool) {
		t.Helper()
		for _, e := range c.Envs {
			e.refresh(t)
			e.L.SetOpenSuspicion(on)
			must(t, loops.UpdatesStep(ctx, e.L))
		}
	}
	t.Run("cap", func(t *testing.T) {
		c := lowCapCluster(t)
		v := c.vaultValues(t)
		c.govern(t, "cap", "", capValue(v.Cap+10*usd, v.DailyCap+usd))
		next := c.vaultNonce(t, evm.KindCap) + 1
		open(t, c, true)
		if signedVault(t, c.Envs[0], "cap", next) {
			t.Fatal("a raise signed with a suspicion open")
		}
		open(t, c, false)
		if !signedVault(t, c.Envs[0], "cap", next) {
			t.Fatal("not signed", c.Envs[0].L.Alarms)
		}
	})
	t.Run("lower cap", func(t *testing.T) {
		c := newCluster(t, 3)
		c.fund()
		v := c.vaultValues(t)
		c.govern(t, "cap", "", capValue(v.Cap/2, v.DailyCap/2))
		next := c.vaultNonce(t, evm.KindCap) + 1
		open(t, c, true)
		if !signedVault(t, c.Envs[0], "cap", next) {
			t.Fatal("a lower cap not signed", c.Envs[0].L.Alarms)
		}
	})
	t.Run("migration", func(t *testing.T) {
		c := newCluster(t, 3)
		c.fund()
		c.govern(t, "block", "", "")
		c.decide(t)
		c.jump(t, time.Minute)
		c.applyActions(t)
		target := common.HexToAddress("0xaa")
		c.W.SetCode(target, true)
		key := [32]byte{31: 5}
		c.govern(t, "migration", base58.Encode(key[:]), target.Hex())
		open(t, c, true)
		if signedVault(t, c.Envs[0], "migration", 1) {
			t.Fatal("a migration signed with a suspicion open")
		}
		open(t, c, false)
		if !signedVault(t, c.Envs[0], "migration", 1) {
			t.Fatal("not signed", c.Envs[0].L.Alarms)
		}
	})
}
