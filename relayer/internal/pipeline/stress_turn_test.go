package pipeline_test

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
)

// Fault S3-1, found by stress-load (n=100, 7 relayers: 179 of 319 Burn relays refused as done, each of them paid).
// In a strict channel the turns of a certificate run from when it is signed, not from when the one before it applied:
// after a queue all turns are over, and every relayer sends each of its certificates at the same moment.
func TestStressTurnsHoldInAQueuedStrictChannel(t *testing.T) {
	t.Parallel()
	r := newRig(t, 5, 0)
	for _, x := range r.nodes {
		x.turn = 15 * time.Second
		x.build()
	}
	facts := r.burns(2)
	for _, f := range facts {
		r.sign(burnItem(f), seq(5)...)
	}
	var members []cert.Member
	for _, id := range r.w.Identities {
		members = append(members, cert.Member{Signer: id.Signer.Address()})
	}
	var third *node
	for i, m := range members {
		if pipeline.Distance(members, m.Signer, cert.Burn, facts[1].Key(), cert.TargetCustody, 0) == 3 {
			third = r.nodes[i]
		}
	}
	third.collect()
	third.submit()               // both turns are drawn
	r.w.Advance(2 * time.Minute) // the queue before them is long
	if r.relays(cert.Burn) == 0 {
		if _, err := r.w.Custody(0).Relay(ctx, r.w.Sign(facts[0], 0, 1, 2)); err != nil {
			t.Fatal(err)
		}
	}
	before := r.relays(cert.Burn)
	r.w.Advance(time.Second)
	third.submit()
	if r.relays(cert.Burn) != before {
		t.Fatal("the fourth in turn sent at once what had become relayable only now")
	}
}

// Found by stress-load on the first fix of S3-1 (run 51710529389: 35 of 120 withdrawals recorded in 22 minutes): with
// a turn order of its own for every id, a strict channel moved one id a cycle, since the relayer whose turn came
// learnt only in its next cycle that the id before was applied. Consecutive ids share their turns (runs of 16), and
// the one whose turn it is sends them one after the other in a single step.
func TestStressAStrictChannelMovesMoreThanOneIDAStep(t *testing.T) {
	t.Parallel()
	r := newRig(t, 5, 0)
	for _, x := range r.nodes {
		x.turn = 15 * time.Second
		x.build()
	}
	facts := r.burns(6)
	for _, f := range facts {
		r.sign(burnItem(f), seq(5)...)
	}
	var members []cert.Member
	for _, id := range r.w.Identities {
		members = append(members, cert.Member{Signer: id.Signer.Address()})
	}
	var first *node
	for i, m := range members {
		if pipeline.Distance(members, m.Signer, cert.Burn, facts[0].Key(), cert.TargetCustody, 0) == 0 {
			first = r.nodes[i]
		}
		for _, f := range facts[1:] {
			if a, b := pipeline.Distance(members, m.Signer, cert.Burn, facts[0].Key(), cert.TargetCustody, 0),
				pipeline.Distance(members, m.Signer, cert.Burn, f.Key(), cert.TargetCustody, 0); a != b {
				t.Fatalf("burn %s has another turn order than burn %s", f.Key(), facts[0].Key())
			}
		}
	}
	first.collect()
	first.submit()
	if got := r.relays(cert.Burn); got != len(facts) {
		t.Fatalf("one step of the relayer whose turn it is recorded %d of %d withdrawals", got, len(facts))
	}
}
