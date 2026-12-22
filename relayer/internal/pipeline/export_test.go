package pipeline

import "time"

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
