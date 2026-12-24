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
	at      time.Time // of value; zero: none that still counts
	running chan struct{}
	forgot  int
}

// reading is what a page got: the value, when it was read, and why there is none.
type reading[T any] struct {
	Value T
	At    time.Time
	Err   error
}

func (c *cache[T]) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = time.Time{}
	c.forgot++
}

func get[T any](ctx context.Context, s *Server, c *cache[T], ttl time.Duration, what string,
	read func(context.Context) (T, error)) reading[T] {
	c.mu.Lock()
	if !c.at.IsZero() && s.clk.Now().Sub(c.at).Abs() < ttl {
		defer c.mu.Unlock()
		return reading[T]{c.value, c.at, c.err}
	}
	done := c.running
	if done == nil {
		done = make(chan struct{})
		c.running = done
		forgot := c.forgot
		go func() {
			var value T
			err := errors.New("the read crashed: see the relayer's log")
			defer func() {
				if p := recover(); p != nil {
					s.panicked("read of "+what, p)
				}
				c.mu.Lock()
				defer c.mu.Unlock()
				c.value, c.err, c.at, c.running = value, err, s.clk.Now(), nil
				// an operation ran meanwhile: the next page reads again
				if forgot != c.forgot {
					c.at = time.Time{}
				}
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
	timer := time.NewTimer(pageWait)
	defer timer.Stop()
	select {
	case <-done:
		c.mu.Lock()
		defer c.mu.Unlock()
		return reading[T]{c.value, s.clk.Now(), c.err}
	case <-timer.C:
	case <-ctx.Done():
	}
	return reading[T]{Err: errors.New("still being read: reload this page in a while")}
}

// forget drops what was read, after an operation that may have changed it.
func (s *Server) forget() {
	s.status.forget()
	s.pending.forget()
	s.alignment.forget()
	s.incidents.forget()
}

func (s *Server) readStatus(ctx context.Context) reading[control.Status] {
	return get(ctx, s, &s.status, statusLife, "status", s.api.Status)
}

func (s *Server) readPending(ctx context.Context) reading[control.Pending] {
	return get(ctx, s, &s.pending, statusLife, "pending", s.api.Pending)
}

func (s *Server) readAlignment(ctx context.Context) reading[aligned] {
	return get(ctx, s, &s.alignment, alignmentLife, "alignment", s.api.Alignment)
}

func (s *Server) readIncidents(ctx context.Context) reading[incidentList] {
	return get(ctx, s, &s.incidents, statusLife, "incidents", s.api.Incidents)
}
