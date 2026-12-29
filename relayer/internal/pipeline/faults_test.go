//go:build faults

package pipeline_test

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
)

func (n *node) with(t *testing.T, s string) {
	t.Helper()
	f, err := faults.Parse(s)
	must(t, err)
	n.faults = f
	n.build()
}

// Relayers that publish nothing over HTTP post their signatures.
func TestNoHTTPSSignaturesArrivePosted(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	r.nodes[1].with(t, "no-https")
	r.nodes[2].with(t, "no-https")
	r.sign(burnItem(f), 0, 1, 2)
	n := r.nodes[0]
	n.collect()
	if _, ok, _ := r.nodes[1].pub.GetCert(cert.Burn, "0"); ok {
		t.Fatal("published")
	}
	r.w.Advance(2 * time.Minute)
	for _, i := range []int{1, 2} {
		must(t, r.nodes[i].p.PostStep(ctx))
	}
	r.w.AdvanceCreditsBlocks(1) // the posts' state rows
	n.collect()
	n.run()
	if _, ok := r.w.Record(0); !ok || r.posts() != 2 {
		t.Fatalf("not submitted, %d posts", r.posts())
	}
}

func TestWithholdSignsAndSendsNothing(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	n.with(t, "withhold=Burn")
	r.sign(burnItem(f), 0)
	if n.signer.n != 0 || len(n.p.Pending()) != 0 {
		t.Fatal("signed")
	}
}

func TestDropCopy(t *testing.T) {
	r := newRig(t, 5, 0)
	set := r.w.SignerSetFact(1, seq(5), false)
	n := r.nodes[0]
	n.with(t, "drop-copy=Token")
	r.sign(pipeline.Item{Fact: set, Targets: []cert.Target{cert.TargetToken, cert.TargetBonds}}, 0, 1, 2)
	n.collect()
	n.run()
	if r.w.CopyNonce(cert.TargetToken) != 0 || r.w.CopyNonce(cert.TargetBonds) != 1 {
		t.Fatal("copies")
	}
}

func TestCrashAfterStoreSignsTheSameAgain(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	n.with(t, "crash-after-store=sign-Burn")
	for range 2 { // the step tries again: still dead
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("no crash")
				}
			}()
			n.p.Sign(ctx, burnItem(f))
		}()
	}
	if _, ok, _ := n.pub.GetCert(cert.Burn, "0"); ok || n.signer.n != 0 {
		t.Fatal("went past the store")
	}
	n.open() // a new process with the same fault takes up the older fact
	if err := n.p.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	n.faults = faults.Set{}
	n.open()
	r.sign(burnItem(f), 0)
	if _, ok, _ := n.pub.GetCert(cert.Burn, "0"); !ok {
		t.Fatal("no file")
	}
}
