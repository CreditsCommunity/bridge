package loops_test

import (
	"context"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// listedVault is the vault with a whitelist.
type listedVault struct {
	evm.VaultReader
	list []common.Address
}

func (v listedVault) Whitelist(context.Context, uint64) ([]common.Address, error) { return v.list, nil }

// A claim with the threshold of signatures waits a bounded time for a whitelist majority, and carries every signature
// found (G3 M-1).
func TestClaimWaitsForAWhitelistMajority(t *testing.T) {
	t.Parallel()
	for name, third := range map[string]bool{"the majority comes": true, "it never comes": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newWithdrawals(t, 3, 1000*usd)
			id := c.migrate(t)
			a := c.Envs[0]
			rec := &submits{Submitter: a.L.Submitter}
			a.L.Submitter = rec
			signer := func(i int) common.Address { return c.W.Identities[i].Signer.Address() }
			// both of the whitelisted keys make a majority; a key that is no signer does not count
			a.L.Vault = listedVault{a.L.Vault, []common.Address{signer(1), signer(2), {1}}}
			c.sign(t, a)
			c.sign(t, c.Envs[1])
			c.jump(t, 8*24*time.Hour)
			a.claims(t)
			c.jump(t, 121*time.Second)
			a.claims(t)
			if len(rec.sent) != 0 {
				t.Fatal("sent without a whitelist majority and without a wait")
			}
			want := 2
			if third {
				c.sign(t, c.Envs[2])
				want = 3
			} else {
				c.jump(t, 10*time.Minute)
			}
			a.claims(t)
			if len(rec.sent) != 1 || len(rec.sent[0].Sigs) != want {
				t.Fatalf("%+v %v", rec.sent, a.L.Alarms)
			}
			if !c.W.Paid(id) {
				t.Fatalf("not paid: %s", c.W.LastRefusal())
			}
		})
	}
}
