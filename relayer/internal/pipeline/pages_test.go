package pipeline_test

// getCertsDone for the queue (spec 9.19): a page the node does not answer sends nothing of its keys, and the next step
// reads them again; one that is not whole, or does not decode, leaves each key to be read by itself.

import (
	"context"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// noPage is a Custody whose page of getCertsDone does not come, comes one answer short, or does not decode, while on.
type noPage struct {
	contracts.Custody
	on      *bool
	fault   string
	asked   *int
	singles *int
}

func (n noPage) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	list, err := n.Custody.CertsDone(ctx, t, keys)
	if !*n.on || err != nil {
		return list, err
	}
	*n.asked++
	switch n.fault {
	case "short":
		return list[:len(list)-1], nil
	case "not decoded":
		return nil, contracts.ErrAnswer
	}
	return nil, credits.ErrUnreachable
}

func (n noPage) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	if *n.on {
		*n.singles++
	}
	return n.Custody.CertDone(ctx, t, key)
}

func TestPageThatIsNoAnswer(t *testing.T) {
	t.Parallel()
	for _, fault := range []string{"unreachable", "short", "not decoded"} {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, 3, 0)
			n := r.nodes[0]
			on, asked, singles := true, 0, 0
			n.hook = func(ten contracts.Ten) contracts.Ten {
				ten.Custody = noPage{ten.Custody, &on, fault, &asked, &singles}
				return ten
			}
			n.build()
			for _, f := range r.burns(3) {
				r.sign(burnItem(f), 0, 1, 2)
			}
			n.collect()
			for range 3 {
				_ = n.p.SubmitStep(ctx)
				r.w.Advance(61e9)
			}
			if fault == "unreachable" {
				if asked == 0 || singles != 0 || r.relays(cert.Burn) != 0 {
					t.Fatal(asked, singles, r.relays(cert.Burn))
				}
				on = false
				for range 3 {
					n.run()
				}
			}
			if got := r.relays(cert.Burn); got != 3 || fault != "unreachable" && singles == 0 {
				t.Fatal("relayed", got, singles)
			}
		})
	}
}
