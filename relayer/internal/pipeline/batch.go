package pipeline

// Several certificates go to Credits together (task 38c): SubmitStep decides one after the other, then sends the
// chosen ones at once and records each outcome on its own. The strict channels, a signer set and what a later one of
// the same subject replaces keep their order.

import (
	"context"
	"sync"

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

// together sends the relays of out, at most MaxInFlight at once, and records their outcomes.
func (p *Pipeline) together(ctx context.Context, out []*outgoing) []error {
	before, measured := p.balance(ctx)
	places := make(chan struct{}, p.d.MaxInFlight)
	var wg sync.WaitGroup
	for _, o := range out {
		places <- struct{}{}
		if ctx.Err() != nil || p.held() {
			<-places
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-places }()
			if o.err = p.start(o); o.err == nil {
				p.call(ctx, o)
			}
		}()
	}
	wg.Wait()
	// the fee of each is its share of what the wallet lost over all of them
	var fee, rest units.CS
	handed := 0
	for _, o := range out {
		if o.handed {
			handed++
		}
	}
	if measured && handed > 0 {
		if after, ok := p.balance(ctx); ok && before > after {
			fee, rest = (before-after)/units.CS(handed), (before-after)%units.CS(handed)
		}
	}
	var errs []error
	for _, o := range out {
		if o.handed {
			o.rec.FeeCS, rest = fee+rest, 0
		}
		if o.begun {
			if err := p.finish(ctx, o); err != nil {
				errs = append(errs, relayError(o.k, o.t, err))
			}
		} else if o.err != nil {
			errs = append(errs, relayError(o.k, o.t, o.err))
		}
	}
	return errs
}
