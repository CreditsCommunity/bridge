package pipeline_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// Fault S3-3, found by stress-load (n=300, 7 relayers, seed 1): SubmitStep reads the chain for every queued
// certificate before it sends the first, and drops those already chosen when its deadline (60 s) ends the reading. Once
// the queue takes longer to read than the deadline, the relayer sends nothing, the queue never shrinks, and every step
// begins at the front again: 300 withdrawals were queued and none was relayed in 41 minutes.
func TestStressSubmitGetsOnWithALongQueue(t *testing.T) {
	if os.Getenv("STRESS_FAULTS") == "" {
		t.Skip("fault S3-3 is open: STRESS_FAULTS=1 runs it")
	}
	t.Parallel()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	n.hook = func(ten contracts.Ten) contracts.Ten {
		inner := ten.Custody
		ten.Custody = custodyHook{inner, hooks{certDone: func(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
			select {
			case <-ctx.Done():
				return contracts.CertDone{}, ctx.Err()
			case <-time.After(10 * time.Millisecond):
			}
			return inner.CertDone(ctx, t, key)
		}}}
		return ten
	}
	n.build()
	for _, f := range r.burns(60) {
		r.sign(burnItem(f), 0, 1, 2)
	}
	n.collect()
	for range 10 {
		// a third of what reading the queue takes; nobody else relays
		short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		_ = n.p.SubmitStep(short)
		cancel()
	}
	if got := r.relays(cert.Burn); got == 0 {
		t.Fatal("ten steps, and not one of 60 withdrawals was relayed")
	}
}
