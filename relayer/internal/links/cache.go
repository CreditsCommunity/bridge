package links

import (
	"context"
	"sync"
	"time"
)

const (
	cacheLife = time.Hour
	// retryLife is how long a reading that failed or is not complete is kept.
	retryLife = 5 * time.Minute
	// maxKept bounds the wallets kept.
	maxKept = 256
)

// Cache keeps what was read and reads one wallet at a time, apart from whoever asks.
type Cache struct {
	chain  Chain
	limits Limits
	one    chan struct{} // held by the reading under way
	wg     sync.WaitGroup

	mu      sync.Mutex
	entries map[[32]byte]*entry
}

type entry struct {
	report  Report
	err     error
	at      time.Time // zero: not read yet
	running chan struct{}
}

// NewCache reads chain within limits.
func NewCache(chain Chain, limits Limits) *Cache {
	if limits.Now == nil {
		limits.Now = time.Now
	}
	return &Cache{chain: chain, limits: limits, one: make(chan struct{}, 1), entries: map[[32]byte]*entry{}}
}

// Wait waits for the readings under way.
func (c *Cache) Wait() { c.wg.Wait() }

func (e *entry) fresh(now time.Time) bool {
	life := cacheLife
	if e.err != nil || len(e.report.Gaps) > 0 {
		life = retryLife
	}
	return !e.at.IsZero() && now.Sub(e.at).Abs() < life
}

// look is the entry of subject, with a reading started if it is old or missing.
func (c *Cache) look(subject Party, others []Party) (entry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[subject.Wallet]
	if !ok {
		if len(c.entries) >= maxKept {
			for k, old := range c.entries {
				if old.running == nil {
					delete(c.entries, k)
					break
				}
			}
		}
		e = &entry{}
		c.entries[subject.Wallet] = e
	}
	fresh := e.fresh(c.limits.Now())
	if !fresh && e.running == nil {
		done := make(chan struct{})
		e.running = done
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.one <- struct{}{}
			defer func() { <-c.one }()
			// the time limit is Read's
			report, err := Read(context.Background(), c.chain, subject, others, c.limits)
			c.mu.Lock()
			defer c.mu.Unlock()
			e.report, e.err, e.at, e.running = report, err, c.limits.Now(), nil
			close(done)
		}()
	}
	return *e, fresh
}

// Line is the one line of subject as it is known now; it never waits.
func (c *Cache) Line(subject Party, others []Party) string {
	switch e, _ := c.look(subject, others); {
	case e.at.IsZero():
		return "links being read"
	case e.err != nil:
		return "links not checked: " + e.err.Error()
	default:
		return e.report.Summary()
	}
}

// Report is what is known of subject if it is not old, else what a new reading says.
func (c *Cache) Report(ctx context.Context, subject Party, others []Party) (Report, error) {
	e, fresh := c.look(subject, others)
	if fresh {
		return e.report, e.err
	}
	select {
	case <-e.running:
	case <-ctx.Done():
		return Report{}, ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if x, ok := c.entries[subject.Wallet]; ok {
		return x.report, x.err
	}
	return Report{}, context.Canceled
}
