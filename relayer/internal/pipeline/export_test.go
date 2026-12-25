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
