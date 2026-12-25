package pipeline_test

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
)

// anyMint keeps the embedded field from hiding Mint's method of the same name.
type anyMint = contracts.Mint

// slowReads is Mint on a node that takes a while to say whether a certificate is there.
type slowReads struct {
	anyMint
	each time.Duration
}

func (s slowReads) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	select {
	case <-ctx.Done():
		return contracts.CertDone{}, ctx.Err()
	case <-time.After(s.each):
	}
	return s.anyMint.CertDone(ctx, t, key)
}

// Fault S3-3, looked for after stress-load n=300 (7 relayers, seed 1), where every relayer's submit step ran out of its
// time again and again. It is not what stopped the withdrawals there: none had been signed (fault S3-4).
// SubmitStep reads the chain for the whole queue before it sends the first certificate, and drops those already chosen
// when its deadline (60 s) ends the reading: a queue that takes longer to read is not sent, a withdrawal, first in the
// order, included, and every step begins at the front again. In a strict channel nothing is read past the one chosen.
func TestStressSubmitGetsOnWithALongQueue(t *testing.T) {
	t.Parallel()
	for name, limit := range map[string]time.Duration{
		"control: time for all":    20 * time.Second,
		"a third of what it needs": 200 * time.Millisecond,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, 3, 0)
			n := r.nodes[0]
			n.hook = func(ten contracts.Ten) contracts.Ten {
				ten.Mint = slowReads{ten.Mint, 10 * time.Millisecond}
				return ten
			}
			n.build()
			r.sign(burnItem(r.burns(1)[0]), 0, 1, 2)
			r.mints(60) // signs and collects; no other relayer sends
			for range 10 {
				short, cancel := context.WithTimeout(ctx, limit)
				_ = n.p.SubmitStep(short)
				cancel()
			}
			if b, m := r.relays(cert.Burn), r.relays(cert.Mint); b == 0 || m < 2 { // the rig made one mint itself
				t.Fatalf("ten steps: %d of 1 withdrawal and %d of 60 mints relayed", b, m)
			}
		})
	}
}

// slowBonds is Bonds on a node that takes a while to say whether a certificate is there.
type slowBonds struct {
	contracts.Bonds
	each time.Duration
}

func (s slowBonds) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	select {
	case <-ctx.Done():
		return contracts.CertDone{}, ctx.Err()
	case <-time.After(s.each):
	}
	return s.Bonds.CertDone(ctx, t, key)
}

// Review of the night's fixes, M-1: a front (statuses here) that takes longer to read than a step has neither starves
// the rest nor, behind its cut, its own end.
func TestSubmitWithAFrontLongerThanAStep(t *testing.T) {
	t.Parallel()
	for name, mints := range map[string]int{"with a rest": 3, "with nothing after it": 0} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			longFront(t, mints)
		})
	}
}

func longFront(t *testing.T, mints int) {
	t.Helper()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Bonds = slowBonds{ten.Bonds, 10 * time.Millisecond}
		return ten
	}
	n.build()
	status := func(seq, relayer uint64) pipeline.Item {
		f, err := cert.NewRelayerStatus(cert.StatusValues{Seq: seq, RelayerID: relayer, NodeWallet: r.w.Identities[2].NodeWallet,
			Status: 2, CsReturn: r.w.Identities[2].CsReturn})
		must(t, err)
		return pipeline.Item{Fact: f, Targets: []cert.Target{cert.TargetBonds}}
	}
	for seq := range uint64(60) {
		r.sign(status(seq+1, 2), 0) // short of signatures: read in every step, and never sent
	}
	r.sign(status(100, 1), 0, 1, 2) // the last of the front, and of a line of its own
	r.mints(mints)
	for range 20 {
		short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		_ = n.p.SubmitStep(short)
		cancel()
		r.w.Advance(61 * time.Second)
	}
	if r.relays(cert.Mint) < min(mints, 2) { // the rig made none itself
		t.Errorf("%d of %d mints relayed behind a slow front", r.relays(cert.Mint), mints)
	}
	if r.relays(cert.RelayerStatus) == 0 {
		t.Error("the end of the front is never read")
	}
	if !n.alarm(pipeline.AlarmSubmitBehind) {
		t.Error("no submit-behind", n.p.Alarms())
	}
}
