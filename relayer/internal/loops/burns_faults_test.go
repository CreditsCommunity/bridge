//go:build faults

package loops_test

import (
	"strconv"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// faulty switches faults on for relayer i; its pipeline and loop environment are made again.
func (c *wcluster) faulty(t *testing.T, i int, text string) *env {
	t.Helper()
	f, err := faults.Parse(text)
	must(t, err)
	e := c.Envs[i]
	e.Faults = f
	e.start(t)
	c.arch[i] = c.wire(e)
	return e
}

func TestFalseBurnFault(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 5, 100*usd)
	a, b := c.faulty(t, 0, "false-cert=Burn"), c.faulty(t, 1, "false-cert=Burn")
	id := c.burn(t, 10*usd)
	c.deep(t)
	c.burnStep(t)
	honest, ok := c.Envs[2].signed(t, cert.Burn, id)
	if !ok {
		t.Fatal("not signed")
	}
	for _, e := range []*env{a, b} {
		f, ok := e.signed(t, cert.Burn, id)
		if !ok || f.FieldsText() == honest.FieldsText() {
			t.Fatalf("faulty relayer signed %v", f.Fields)
		}
	}
	c.pipe(t)
	c.pipe(t)
	c.sameAsToken(t, id)
	for _, r := range c.W.Relays(cert.Burn) {
		if r.Outcome == "applied" && r.Key != strconv.FormatUint(id, 10) {
			t.Fatalf("%+v", r)
		}
	}
}

// 520 burns while no relayer certifies any: the first have left Token and come from the archive, and Custody records
// all of them in order.
func TestBurnFromArchiveAfterEviction(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 3000*usd)
	for i := range c.Envs {
		c.faulty(t, i, "withhold=Burn")
	}
	for i := range 520 {
		c.burn(t, 5*usd+50_000)
		if i%100 == 99 {
			c.deep(t)
			c.burnStep(t)
		}
	}
	c.deep(t)
	c.burnStep(t)
	c.pipe(t)
	if c.next(t) != 0 || c.Envs[0].cursor(t, store.CurNextBurnToCertify) != 0 {
		t.Fatalf("withheld, yet next %d", c.next(t))
	}
	if _, ok, err := c.W.Token(0).Burn(ctx, 0); err != nil || ok {
		t.Fatal("burn 0 is still in Token", err)
	}
	for i := range c.Envs {
		c.Envs[i].Faults = faults.Set{}
		c.Envs[i].start(t)
		c.arch[i] = c.wire(c.Envs[i])
	}
	c.burnStep(t)
	c.pipe(t)
	if c.next(t) != 520 {
		t.Fatalf("next %d %v", c.next(t), c.Envs[0].L.Alarms)
	}
	var want uint64
	for _, r := range c.W.Relays(cert.Burn) {
		if r.Outcome == "applied" {
			if r.Key != strconv.FormatUint(want, 10) {
				t.Fatalf("out of order: %s at %d", r.Key, want)
			}
			want++
		}
	}
	for _, id := range []uint64{0, 7, 8, 519} {
		f, ok := c.Envs[0].signed(t, cert.Burn, id)
		if !ok || f.Fields[4] != "5000000" {
			t.Fatalf("burn %d: %v", id, f.Fields)
		}
	}
}
