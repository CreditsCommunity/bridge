// Package clock is the relayer's source of wall-clock time, replaceable in tests. Hours, days, epochs and
// deadlines come from block time, not from here (internal/period).
package clock

import (
	"sync"
	"time"
)

// Clock tells the time.
type Clock interface {
	Now() time.Time
}

// System is the machine's clock.
type System struct{}

// Now is time.Now.
func (System) Now() time.Time { return time.Now() }

// Fake is a clock that moves only when told. Set T before the first use and read it with Now afterwards;
// Now and Advance are safe for concurrent use.
type Fake struct {
	T  time.Time
	mu sync.Mutex
}

// Now is the fake time.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.T
}

// Advance moves the time by d.
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.T = f.T.Add(d)
}
