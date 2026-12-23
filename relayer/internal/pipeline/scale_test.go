package pipeline_test

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

type readCounter struct {
	pipeline.Store
	all *atomic.Int64
}

func (c readCounter) CertsSince(ms int64) ([]store.CertRecord, error) {
	c.all.Add(1)
	return c.Store.CertsSince(ms)
}

// The signed Decisions are read once, not every certificate at every Decision.
func TestDecisionsDoNotReadEveryCertificateEachTime(t *testing.T) {
	r := newRig(t, 5, 0)
	n := r.nodes[0]
	var all atomic.Int64
	n.wrapStore = func(s *store.Store) pipeline.Store { return readCounter{s, &all} }
	n.build()
	for i := range 3 {
		d := decision(t, uint64(3+i), uint64(3+i), 1, "swapFee", "0.000100", r.w.NowMs(), cert.TargetToken, cert.TargetMint)
		r.sign(pipeline.Item{Fact: d, Targets: []cert.Target{cert.TargetToken}}, 0, 1, 2)
	}
	r.w.Advance(14 * 24 * time.Hour)
	n.collect()
	for range 4 {
		n.run()
		r.w.Advance(time.Hour)
	}
	if got := all.Load(); got > 1 {
		t.Fatalf("every certificate read %d times", got)
	}
}
