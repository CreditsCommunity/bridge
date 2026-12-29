package pipeline

// Several calls go to Credits together (task 38c): SubmitStep decides one certificate after the other, then sends the
// calls at once and records each certificate's outcome on its own. The strict channels, a signer set and what a later
// one of the same subject replaces keep their order.

import (
	"context"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// outgoing is a relay SubmitStep has decided.
type outgoing struct {
	c              contracts.Common
	k              id
	t              cert.Target
	signed         cert.Signed
	old            store.RelayRec
	signers, nonce uint64

	rec    store.RelayRec
	result contracts.RelayResult
	err    error
	handed bool // the call was made
	begun  bool // the state before the call is stored
	// need is the signatures the certificate takes at least; batched: it went with others in one call.
	need    int
	batched bool
	at      int // where the pass's queue has it, of one kept for a batch
}

// line names what of one channel goes one at a time, "" for a certificate that waits for no other.
func line(f cert.Fact) string {
	switch f.Type {
	case cert.Burn, cert.ExchangeDebits:
		return f.Type.Name()
	case cert.RelayerStatus:
		return "status " + f.Fields[1]
	case cert.RelayerFlag:
		return "flag " + f.Fields[0] + " " + f.Fields[2] + " " + f.Fields[3]
	case cert.Decision:
		return "decision " + subjectOf(f).subject
	}
	return ""
}

// record stores the outcomes of the calls of out, each with the certificates it carried, which have all ended. The fee
// of a call is its share of what the wallet lost over all of them, from before, and that of a certificate its share of
// the call's.
func (p *Pipeline) record(ctx context.Context, out [][]*outgoing, before units.CS, measured bool) []error {
	var fee, rest units.CS
	handed := 0
	for _, u := range out {
		if u[0].handed {
			handed++
		}
	}
	if measured && handed > 0 {
		if after, ok := p.balance(ctx); ok && before > after {
			fee, rest = (before-after)/units.CS(handed), (before-after)%units.CS(handed)
		}
	}
	var errs []error
	for _, u := range out {
		var paid units.CS
		if u[0].handed {
			paid, rest = fee+rest, 0
		}
		for i, o := range u {
			if o.handed {
				n := units.CS(len(u))
				o.rec.FeeCS = paid / n
				if i == 0 {
					o.rec.FeeCS += paid % n
				}
			}
			if o.begun {
				if err := p.finish(ctx, o); err != nil {
					errs = append(errs, relayError(o.k, o.t, err))
				}
			} else if o.err != nil {
				errs = append(errs, relayError(o.k, o.t, o.err))
			}
		}
	}
	return errs
}
