package pipeline_test

// getCertsDone for the queue (spec 9.19): a page that fails or is not whole sends nothing of its keys, and the next
// step reads them again.

import (
	"context"
	"errors"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// noPage is a Custody whose page of getCertsDone does not come, or comes one answer short, while on.
type noPage struct {
	contracts.Custody
	on    *bool
	short bool
	asked *int
}

func (n noPage) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	list, err := n.Custody.CertsDone(ctx, t, keys)
	if !*n.on || err != nil {
		return list, err
	}
	*n.asked++
	if n.short {
		return list[:len(list)-1], nil
	}
	return nil, errors.New("unreadable")
}

func TestPageThatIsNoAnswerSendsNothing(t *testing.T) {
	t.Parallel()
	for name, short := range map[string]bool{"unreadable": false, "short": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, 3, 0)
			n := r.nodes[0]
			on, asked := true, 0
			n.hook = func(ten contracts.Ten) contracts.Ten {
				ten.Custody = noPage{ten.Custody, &on, short, &asked}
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
			if asked == 0 || r.relays(cert.Burn) != 0 {
				t.Fatal(asked, r.relays(cert.Burn))
			}
			on = false
			for range 3 {
				n.run()
			}
			if got := r.relays(cert.Burn); got != 3 {
				t.Fatal("relayed", got)
			}
		})
	}
}
