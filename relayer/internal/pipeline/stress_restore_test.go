package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// stateCounter counts the relay states Restore asks the store for: one for each target of a certificate it works on.
type stateCounter struct {
	pipeline.Store
	n *atomic.Int64
}

func (c stateCounter) RelayState(t cert.Type, key string, target cert.Target) (store.RelayRec, bool, error) {
	c.n.Add(1)
	return c.Store.RelayState(t, key, target)
}

// Fault S2-3 (stress store, 300,000 records): at every start Restore worked again on every certificate ever signed,
// which no time limit of the restart checks could hold. What a start found settled and published is marked in the
// store, and the next start passes over it; a file that has gone is still written again, and what was not settled is
// still queued.
func TestStressRestoreDoesNotWorkAgainOnWhatIsSettled(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	var reads atomic.Int64
	n.wrapStore = func(s *store.Store) pipeline.Store { return stateCounter{s, &reads} }
	n.build()
	facts := r.mints(20)
	n.run()
	if got := r.relays(cert.Mint); got != 20 {
		t.Fatal("mints relayed:", got)
	}
	r.w.AdvanceCreditsBlocks(10) // and seen deep: settled
	n.run()
	open := burnItem(r.burns(1)[0]) // signed by this relayer alone: it stays queued
	r.sign(open, 0)

	restart := func() int64 {
		t.Helper()
		n.open()
		reads.Store(0)
		must(t, n.p.Restore(ctx))
		return reads.Load()
	}
	first := restart()
	if first < 20 {
		t.Fatal("the first start looked at", first, "relay states of 21 certificates")
	}
	if p := n.p.Pending(); len(p) != 1 || p[0].Type != cert.Burn {
		t.Fatalf("queued after the first start: %+v", p)
	}
	// the settled ones are passed over; the open one is looked at and queued again
	second := restart()
	if second >= 20 {
		t.Fatalf("the second start looked at %d relay states again (the first at %d)", second, first)
	}
	if p := n.p.Pending(); len(p) != 1 || p[0].Type != cert.Burn {
		t.Fatalf("queued after the second start: %+v", p)
	}
	// a file that has gone is written again, also of a certificate marked as settled
	gone := filepath.Join(n.dir, "pub")
	var path string
	must(t, filepath.WalkDir(gone, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Base(p) == facts[3].Key()+".json" &&
			filepath.Base(filepath.Dir(p)) == cert.Mint.Name() {
			path = p
		}
		return err
	}))
	if path == "" {
		t.Fatal("no file of the mint")
	}
	must(t, os.Remove(path))
	restart()
	if _, ok, err := n.pub.GetCert(cert.Mint, facts[3].Key()); err != nil || !ok {
		t.Fatal("the deleted file was not written again:", err)
	}
	// a Restore that is cut says so, and the next one makes good
	n.open()
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if err := n.p.Restore(stopped); err == nil {
		t.Fatal("a cut Restore reported nothing")
	}
	must(t, n.p.Restore(ctx))
	if p := n.p.Pending(); len(p) != 1 {
		t.Fatalf("queued after a cut start: %+v", p)
	}
}
