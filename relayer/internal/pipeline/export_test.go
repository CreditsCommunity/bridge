package pipeline

import "time"

// SetPeerBudget and SetQueueLimit lower the bounds for a test.
func (p *Pipeline) SetPeerBudget(d time.Duration) { p.peerBudget = d }
func (p *Pipeline) SetQueueLimit(n int)           { p.maxQueue = n }
