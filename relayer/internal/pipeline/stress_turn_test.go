package pipeline_test

import (
	"os"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
)

// Fault S3-1, found by stress-load (n=100, 7 relayers: 179 of 319 Burn relays refused as done, each of them paid).
// In a strict channel the turns of a certificate run from when it is signed, not from when the one before it applied:
// after a queue all turns are over, and every relayer sends each of its certificates at the same moment.
func TestStressTurnsHoldInAQueuedStrictChannel(t *testing.T) {
	if os.Getenv("STRESS_FAULTS") == "" {
		t.Skip("fault S3-1 is open: STRESS_FAULTS=1 runs it")
	}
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
