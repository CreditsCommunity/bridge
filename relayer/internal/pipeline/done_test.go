package pipeline_test

// Review G3, I-1: a relay recorded done from head state is provisional until it is read again at depth.

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// shown is a Custody that answers state for burn 0 while on, whatever it holds: the state of a block that is
// replaced afterwards.
type shown struct {
	contracts.Custody
	state *string
	reads *int
}

func (c shown) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	if t == cert.Burn && key == "0" {
		if c.reads != nil {
			*c.reads++
		}
		if *c.state != "" {
			return contracts.CertDone{State: *c.state}, nil
		}
	}
	return c.Custody.CertDone(ctx, t, key)
}

func (r *rig) show(state *string, reads *int) {
	for _, n := range r.nodes {
		n.hook = func(ten contracts.Ten) contracts.Ten {
			ten.Custody = shown{ten.Custody, state, reads}
			return ten
		}
	}
}

// Every relayer reads burn 0 as applied from the head, then the block that applied it is replaced.
func TestDoneThenLostIsSentAgain(t *testing.T) {
	r := newRig(t, 5, 0)
	facts := r.burns(2)
	state := "applied"
	r.show(&state, nil)
	r.sign(burnItem(facts[0]), 0, 1, 2, 3, 4)
	for _, n := range r.nodes {
		n.collect()
	}
	for _, n := range r.nodes {
		n.submit() // burn 0 is read as applied at once
	}
	state = "" // replaced: Custody does not have it
	for d := range 5 {
		for _, n := range r.nodes {
			if d == 2 {
				n.open() // restart
				must(t, n.p.Restore(ctx))
			}
			must(t, n.p.Sign(ctx, burnItem(facts[0])))
			must(t, n.p.Sign(ctx, burnItem(facts[1])))
			n.collect()
			n.run()
		}
		r.w.Advance(25 * time.Hour)
	}
	_, one := r.w.Record(0)
	_, two := r.w.Record(1)
	if !one || !two {
		t.Fatalf("the strict channel stands still: %v %v, %+v", one, two, r.nodes[0].state(cert.Burn, "0", cert.TargetCustody))
	}
}

// done0 is one relayer whose burn 0 is recorded done from a head that showed state.
func done0(t *testing.T, state *string, reads *int) (*rig, *node, cert.Fact) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	r.show(state, reads)
	r.sign(burnItem(f), 0, 1, 2)
	n := r.nodes[0]
	n.collect()
	n.submit()
	if rec := n.state(cert.Burn, "0", cert.TargetCustody); rec.State != store.RelayDone || rec.Deep {
		t.Fatalf("%+v", rec)
	}
	if len(n.p.Pending()) != 0 {
		t.Fatalf("delivered, still shown pending: %+v", n.p.Pending())
	}
	return r, n, f
}

func TestDoneReadAgainOnlyAtDepthAndThenNoMore(t *testing.T) {
	state, reads := "applied", 0
	r, n, f := done0(t, &state, &reads)
	before := reads
	n.submit()
	if reads != before {
		t.Fatalf("read before it is deep: %d reads", reads-before)
	}
	r.w.AdvanceCreditsBlocks(10)
	n.submit()
	if rec := n.state(cert.Burn, "0", cert.TargetCustody); !rec.Deep || reads != before+1 {
		t.Fatalf("%d reads, %+v", reads-before, rec)
	}
	n.submit()
	n.open() // a restart: a confirmed one is not queued again
	must(t, n.p.Restore(ctx))
	must(t, n.p.Sign(ctx, burnItem(f)))
	n.submit()
	if reads != before+1 || len(n.p.Pending()) != 0 {
		t.Fatalf("%d reads", reads-before)
	}
}

// A block replaced at or after the head of the reading: it is read again at once, before any depth.
func TestDoneBeforeAnUncertainBlockReadAgain(t *testing.T) {
	state := "applied"
	r, n, _ := done0(t, &state, nil)
	r.uncertain, _ = r.head(ctx)
	state = ""
	n.submit()
	if rec := n.state(cert.Burn, "0", cert.TargetCustody); rec.Moves != 1 {
		t.Fatalf("%+v", rec)
	}
	n.run()
	if _, ok := r.w.Record(0); !ok || r.relays(cert.Burn) != 1 {
		t.Fatalf("not sent again: %d relays", r.relays(cert.Burn))
	}
}

// The relayer's own relay was answered applied in a block that is replaced.
func TestOwnRelayLostIsSentAgain(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	calls := 0
	r.nodes[0].hook = func(ten contracts.Ten) contracts.Ten {
		ten.Custody = custodyHook{ten.Custody, hooks{relay: func(c context.Context, s cert.Signed) (contracts.RelayResult, error) {
			if calls++; calls == 1 {
				return contracts.RelayResult{Answer: "applied"}, nil // and then the block is gone
			}
			return r.w.Custody(0).Relay(c, s)
		}}}
		return ten
	}
	r.sign(burnItem(f), 0, 1, 2)
	n := r.nodes[0]
	n.collect()
	n.submit()
	if calls != 1 || n.state(cert.Burn, "0", cert.TargetCustody).State != store.RelayDone {
		t.Fatalf("%d calls", calls)
	}
	r.w.AdvanceCreditsBlocks(10)
	n.run()
	if _, ok := r.w.Record(0); !ok || calls != 2 {
		t.Fatalf("%d calls, %+v", calls, n.state(cert.Burn, "0", cert.TargetCustody))
	}
}

// stale read at the head is as provisional as done; confirmed at depth it is final.
func TestStaleReadAtHeadIsProvisional(t *testing.T) {
	state := "stale"
	r, n, _ := done0(t, &state, nil)
	r.w.AdvanceCreditsBlocks(10)
	n.submit()
	if rec := n.state(cert.Burn, "0", cert.TargetCustody); rec.State != store.RelayFinal || rec.Answer != "stale" {
		t.Fatalf("%+v", rec)
	}
}

// A step reads at most maxRechecks certificates again; the rest wait for the next.
func TestRechecksPerStepBounded(t *testing.T) {
	r := newRig(t, 5, 0)
	facts := r.burns(70)
	r.nodes[0].hook = func(ten contracts.Ten) contracts.Ten {
		ten.Custody = custodyHook{ten.Custody, hooks{certDone: func(context.Context, cert.Type, string) (contracts.CertDone, error) {
			return contracts.CertDone{State: "applied"}, nil
		}}}
		return ten
	}
	n := r.nodes[0]
	for _, f := range facts {
		r.sign(burnItem(f), 0)
	}
	n.submit()
	r.w.AdvanceCreditsBlocks(10)
	// one page reads the keys of the queue: what is bounded is what the step settles by reading again
	deep := func() (k int) {
		for _, f := range facts {
			if n.state(cert.Burn, f.Key(), cert.TargetCustody).Deep {
				k++
			}
		}
		return k
	}
	n.submit()
	if d := deep(); d != 64 {
		t.Fatalf("%d read again", d)
	}
	n.submit()
	if d := deep(); d != 70 {
		t.Fatalf("%d read again", d)
	}
}
