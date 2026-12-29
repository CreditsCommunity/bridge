package pipeline_test

// stepTime is the time of a SubmitStep's budget in a test: it moves only when a slow read moves it, so that where a
// step is cut does not depend on the machine.

import (
	"context"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
)

type stepTime struct {
	mu  sync.Mutex
	now time.Time
}

func (c *stepTime) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// take is a read that lasts d: it fails when the context ends meanwhile.
func (c *stepTime) take(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
	return ctx.Err()
}

type stepContext struct {
	context.Context
	c   *stepTime
	end time.Time
}

func (s stepContext) Deadline() (time.Time, bool) { return s.end, true }

func (s stepContext) Err() error {
	if err := s.Context.Err(); err != nil {
		return err
	}
	if !s.c.Now().Before(s.end) {
		return context.DeadlineExceeded
	}
	return nil
}

var closed = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

// Done is closed when the deadline passed before it was asked for: nothing waits on a step's end while the time, which
// only reads move, could still pass it.
func (s stepContext) Done() <-chan struct{} {
	if s.Err() != nil {
		return closed
	}
	return s.Context.Done()
}

func (c *stepTime) deadline(parent context.Context, end time.Time) (context.Context, context.CancelFunc) {
	if d, ok := parent.Deadline(); ok && d.Before(end) {
		end = d
	}
	return stepContext{parent, c, end}, func() {}
}

// step has n measure its steps by a time of the test's, and returns it with one step of at most limit.
func (n *node) stepTime() (c *stepTime, step func(limit time.Duration)) {
	c = &stepTime{now: time.Unix(1_800_000_000, 0)}
	pipeline.StepClock(n.p, c.Now, c.deadline)
	return c, func(limit time.Duration) {
		short, cancel := c.deadline(ctx, c.Now().Add(limit))
		defer cancel()
		_ = n.p.SubmitStep(short)
	}
}
