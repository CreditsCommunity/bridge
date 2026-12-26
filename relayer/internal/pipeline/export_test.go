package pipeline

import (
	"context"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// SetPeerBudget and SetQueueLimit lower the bounds for a test.
func (p *Pipeline) SetPeerBudget(d time.Duration) { p.peerBudget = d }
func (p *Pipeline) SetQueueLimit(n int)           { p.maxQueue = n }

// The bounds of the cache of posted signatures, per sender.
const (
	MaxPostKeys = maxPostKeys
	MaxPostSigs = maxPostSigs
)

// CachedPosts is how many posted signatures wait for their certificate.
func (p *Pipeline) CachedPosts() int { return p.posted.len() }

// Decisions are what the pipeline knows of the Decisions signed here and shown by Gov.
func (p *Pipeline) Decisions(ctx context.Context) ([]cert.Fact, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.decisions(ctx)
}

// Cut is cutBatches for facts of need signatures each, of which have are held: the entries of each call.
func Cut(facts []cert.Fact, need, have []int, chars int) (calls [][]cert.Signed) {
	var list []*outgoing
	for i, f := range facts {
		list = append(list, &outgoing{k: id{f.Type, f.Key()}, need: need[i],
			signed: cert.Signed{Fact: f, Sigs: make([][65]byte, have[i])}})
	}
	for _, u := range cutBatches(list, chars) {
		var call []cert.Signed
		for _, o := range u {
			call = append(call, o.signed)
		}
		calls = append(calls, call)
	}
	return calls
}

// Single has every certificate go in its own call, as those that are not batched do.
func Single(p *Pipeline) { p.perCall = 1 }

// StepClock has SubmitStep measure its time by now and withDeadline.
func StepClock(p *Pipeline, now func() time.Time,
	withDeadline func(context.Context, time.Time) (context.Context, context.CancelFunc)) {
	p.clock = stepClock{now, withDeadline}
}

// Resume is the key the next step reads the rest from, "" when the last one read it to its end.
func Resume(p *Pipeline) string { return p.resume.k.key }
