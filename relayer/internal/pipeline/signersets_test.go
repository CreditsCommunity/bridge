package pipeline_test

import (
	"errors"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
)

// A full queue never keeps out a signer set: nothing else can be applied by a copy behind until it is there.
func TestSignerSetSignedWhenTheQueueIsFull(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	facts := r.burns(2)
	n.p.SetQueueLimit(1)
	must(t, n.p.Sign(ctx, burnItem(facts[0])))
	if err := n.p.Sign(ctx, burnItem(facts[1])); !errors.Is(err, pipeline.ErrQueueFull) {
		t.Fatal(err)
	}
	must(t, n.p.Sign(ctx, pipeline.Item{Fact: r.w.SignerSetFact(1, seq(3), true)}))
	if got := n.p.Pending(); len(got) != 2 || got[1].Type != cert.SignerSet {
		t.Fatalf("%+v", got)
	}
}

// Signatures counts what is held for a queued certificate, against the members asked about.
func TestSignaturesHeldForMembers(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	set := r.w.SignerSetFact(1, seq(3), true)
	rec, _, err := r.w.Registry(0).SignerSetRecord(ctx, 0)
	must(t, err)
	all := rec.Members
	n := r.nodes[0]
	if n.p.Signatures(cert.SignerSet, "1", all) != 0 {
		t.Fatal("not queued")
	}
	for _, x := range r.nodes[:2] {
		must(t, x.p.Sign(ctx, pipeline.Item{Fact: set}))
	}
	if n.p.Signatures(cert.SignerSet, "1", all) != 1 {
		t.Fatal("own")
	}
	must(t, n.p.Collect(ctx))
	if n.p.Signatures(cert.SignerSet, "1", all) != 2 || n.p.Signatures(cert.SignerSet, "1", all[2:]) > 1 ||
		n.p.Signatures(cert.SignerSet, "1", nil) != 0 {
		t.Fatal(n.p.Signatures(cert.SignerSet, "1", all))
	}
}
