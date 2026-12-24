package pipeline_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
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
// time again and again and no withdrawal was relayed in 41 minutes. That this alone explains that run is not shown.
// SubmitStep reads the chain for the whole queue before it sends the first certificate, and drops those already chosen
// when its deadline (60 s) ends the reading: a queue that takes longer to read is not sent, a withdrawal, first in the
// order, included, and every step begins at the front again. In a strict channel nothing is read past the one chosen.
func TestStressSubmitGetsOnWithALongQueue(t *testing.T) {
	if os.Getenv("STRESS_FAULTS") == "" {
		t.Skip("fault S3-3 is open: STRESS_FAULTS=1 runs it")
	}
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
