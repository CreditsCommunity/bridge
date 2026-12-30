package loops_test

// The claims of the withdrawals with members that answer slowly (spec 7.10). The times are a tenth of the real ones:
// 1.5 s of waiting for peers, for 15 s.

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// slowClaims answers each request for a claim file after wait.
type slowClaims struct {
	publish.PeerFetcher
	wait time.Duration
}

func (p slowClaims) Claim(ctx context.Context, base string, n uint64) (publish.ClaimFile, error) {
	select {
	case <-ctx.Done():
		return publish.ClaimFile{}, ctx.Err()
	case <-time.After(p.wait):
	}
	return p.PeerFetcher.Claim(ctx, base, n)
}

func TestClaimPaySendsWithSlowPeers(t *testing.T) {
	for name, x := range map[string]struct {
		n, least int
		wait     time.Duration
	}{
		"40 at 1 s": {40, 30, 100 * time.Millisecond},
		"8 at 3 s":  {8, 8, 300 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newClaimCluster(t)
			for range x.n {
				c.withdrawal(t, 20*usd, evmUser)
			}
			a := c.Envs[0]
			a.L.Peers = slowClaims{a.L.Peers, x.wait}
			a.L.SetClaimBudget(1500 * time.Millisecond)
			c.runFor(t, 8*2*time.Minute, 2*time.Minute, a)
			if sent := len(c.W.ClaimPays()); sent < x.least {
				t.Fatalf("%d claims sent of %d in 8 runs, want %d", sent, x.n, x.least)
			}
		})
	}
}

// A run that has no time left to ask the members keeps what it knew: the claim waits, and after an hour the alarm says
// so.
func TestClaimPayAlarmsWhenClaimsStayBehindSlowPeers(t *testing.T) {
	t.Parallel()
	c := newClaimCluster(t)
	c.withdrawal(t, 20*usd, evmUser)
	c.withdrawal(t, 20*usd, evmUser)
	a := c.Envs[0]
	sent := 0
	a.L.Submitter = stubPayer{a.L.Submitter, &sent, evm.ErrTooExpensive}
	c.step(t, a) // both are found with their signatures
	a.L.Peers = slowClaims{a.L.Peers, 100 * time.Millisecond}
	a.L.SetClaimBudget(20 * time.Millisecond)
	c.jump(t, 5*time.Minute)
	c.runFor(t, 70*time.Minute, 5*time.Minute, a)
	if c.alarmed == 0 {
		t.Fatal("no claim-waiting")
	}
}
