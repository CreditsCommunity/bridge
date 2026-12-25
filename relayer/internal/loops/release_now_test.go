package loops_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// newer are the verdicts that came while a step ran on the one it began with: each passes, and holds USDC back.
var newer = map[string]func(*loops.Env){
	"suspicion":     func(x *loops.Env) { x.SetOpenSuspicion(true) },
	"full pause":    func(x *loops.Env) { x.View.TokenPause = contracts.PauseState{Kind: 2} },
	"mint mismatch": func(x *loops.Env) { x.View.MintMismatch = &contracts.Mismatch{} },
	"none":          nil, // too old, revoked, or never made
}

// current makes e's verdict in force the values e has now, changed by change; nil: there is none.
func current(e *env, change func(*loops.Env)) {
	e.L.Current = func() (*loops.Env, bool) {
		if change == nil {
			return nil, false
		}
		x := &loops.Env{}
		x.Adopt(e.L)
		change(x)
		return x, true
	}
}

// A queue payment asks the release conditions of the verdict in force right before it is sent.
func TestQueuePaymentAsksTheVerdictInForce(t *testing.T) {
	t.Parallel()
	for name, change := range newer {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newQueueCluster(t)
			c.waiting(t)
			c.jump(t, 25*time.Hour)
			run := func() {
				for range 12 {
					for _, e := range c.Envs {
						c.step(t, e)
					}
					c.jump(t, 30*time.Second)
				}
			}
			for _, e := range c.Envs {
				current(e, change)
			}
			run()
			c.pays(t, 0)
			for _, e := range c.Envs {
				current(e, func(*loops.Env) {})
			}
			run()
			c.pays(t, 1)
		})
	}
}

// A migration claim asks them too, before its intent is recorded as sent.
func TestMigrationClaimAsksTheVerdictInForce(t *testing.T) {
	t.Parallel()
	for name, change := range newer {
		t.Run(name, func(t *testing.T) {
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
			run := func() {
				for range 3 {
					a.refresh(t)
					must(t, loops.MigrationClaimsStep(ctx, a.L))
					c.jump(t, 121*time.Second)
				}
			}
			current(a, change)
			run()
			state, known, err := a.Store.IntentState("claim/" + strconv.FormatUint(id, 10))
			must(t, err)
			if len(rec.sent) != 0 || known && state == store.IntentSent {
				t.Fatal("sent", len(rec.sent), state)
			}
			current(a, func(*loops.Env) {})
			run()
			if len(rec.sent) != 1 || !c.W.Paid(id) {
				t.Fatalf("%d sent: %s", len(rec.sent), c.W.LastRefusal())
			}
		})
	}
}
