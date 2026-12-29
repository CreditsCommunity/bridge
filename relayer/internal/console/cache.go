package console

// What the pages show is read from the relayer at most once in each ttl, one read at a time, whatever the number of
// pages open or reloaded: a read holds the relayer's cycle or asks its node.

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

const (
	statusLife = 30 * time.Second
	// alignmentLife is longer: the report reads every channel
	alignmentLife = 5 * time.Minute
	readLimit     = 2 * time.Minute
	// pageWait is how long a page waits for a read before it says that it goes on.
	pageWait = 20 * time.Second
)

type aligned = []loops.Alignment
type incidentList = []loops.Incident

type cache[T any] struct {
	mu      sync.Mutex
	value   T
	err     error
	at      time.Time // when the read of value began
	valid   bool      // no operation has run since it began
	running chan struct{}
	forgot  int // operations that have run
	seen    int // forgot when the read of value began
}

// reading is what a page got: the value, when its read began, and why there is none.
type reading[T any] struct {
	Value T
	At    time.Time
	Err   error
}

func (c *cache[T]) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.valid = false
	c.forgot++
}

// get gives what was read in the last ttl, or reads. A read that began before an operation that had run when this was
// called is not given: another one is made.
func get[T any](ctx context.Context, s *Server, c *cache[T], ttl time.Duration, what string,
	read func(context.Context) (T, error)) reading[T] {
	timer := time.NewTimer(pageWait)
	defer timer.Stop()
	c.mu.Lock()
	since := c.forgot
	if c.valid && s.clk.Now().Sub(c.at).Abs() < ttl {
		defer c.mu.Unlock()
		return reading[T]{c.value, c.at, c.err}
	}
	for {
		done := c.running
		if done == nil {
			done = make(chan struct{})
			c.running = done
			forgot, began := c.forgot, s.clk.Now()
			go func() {
				var value T
				err := errors.New("the read crashed: see the relayer's log")
				defer func() {
					if p := recover(); p != nil {
						s.panicked("read of "+what, p)
					}
					c.mu.Lock()
					defer c.mu.Unlock()
					c.value, c.err, c.at, c.running = value, err, began, nil
					c.seen, c.valid = forgot, forgot == c.forgot
					close(done)
				}()
				// not the request's: others wait for the same read
				rctx, cancel := context.WithTimeout(context.Background(), readLimit)
				defer cancel()
				v, e := read(rctx)
				value, err = v, e
			}()
		}
		c.mu.Unlock()
		select {
		case <-done:
			c.mu.Lock()
			if c.seen >= since {
				defer c.mu.Unlock()
				return reading[T]{c.value, c.at, c.err}
			}
		case <-timer.C:
			return reading[T]{Err: errors.New("still being read: reload this page in a while")}
		case <-ctx.Done():
			return reading[T]{Err: ctx.Err()}
		}
	}
}

// Pending is read with paid calls, so nothing reads it by itself: the pages show the last one, and the button "Read
// again (paid)" makes the next, at most once in paidEvery.
const paidEvery = 10 * time.Minute

type paid struct {
	mu    sync.Mutex
	value control.Pending
	err   error
	at    time.Time // when the read of value began; zero: never read
	tried time.Time // when the last read began
	ran   int       // operations that have run
	seen  int       // ran when the read of value began
}

func (p *paid) forget() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ran++
}

// last is what was read, and whether an operation has run since.
func (p *paid) last() (reading[control.Pending], bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return reading[control.Pending]{p.value, p.at, p.err}, p.seen != p.ran
}

// readPaid reads what is pending, unless the last read began less than paidEvery ago: then it says how long to wait.
func (s *Server) readPaid(ctx context.Context) (wait time.Duration) {
	p := &s.pending
	p.mu.Lock()
	began := s.clk.Now()
	if since := began.Sub(p.tried).Abs(); !p.tried.IsZero() && since < paidEvery {
		p.mu.Unlock()
		return paidEvery - since
	}
	p.tried = began
	ran := p.ran
	p.mu.Unlock()
	// what is paid for is kept although the browser goes away
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readLimit)
	defer cancel()
	v, err := s.api.Pending(rctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.value, p.err, p.at, p.seen = v, err, began, ran
	return 0
}

// forget drops what was read, after an operation that may have changed it; the paid read stays, marked old.
func (s *Server) forget() {
	s.status.forget()
	s.pending.forget()
	s.alignment.forget()
	s.incidents.forget()
}

func (s *Server) readStatus(ctx context.Context) reading[control.Status] {
	return get(ctx, s, &s.status, statusLife, "status", s.api.Status)
}

func (s *Server) readAlignment(ctx context.Context) reading[aligned] {
	return get(ctx, s, &s.alignment, alignmentLife, "alignment", s.api.Alignment)
}

func (s *Server) readIncidents(ctx context.Context) reading[incidentList] {
	return get(ctx, s, &s.incidents, statusLife, "incidents", s.api.Incidents)
}
