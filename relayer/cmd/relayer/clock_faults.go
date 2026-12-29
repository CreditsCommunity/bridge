//go:build faults

package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
)

// clockOffsetEnv names a file of the seconds the relayer's clock runs ahead of the machine's: the end-to-end tests move
// it together with their chains, to cross days and epochs. Only a binary built with the tag faults reads it. Timers and
// timeouts stay on the machine's time.
const clockOffsetEnv = "RELAYER_CLOCK_OFFSET_FILE"

func runClock() clock.Clock {
	path := os.Getenv(clockOffsetEnv)
	if path == "" {
		return clock.System{}
	}
	return &offsetClock{path: path, die: func(err error) {
		fmt.Fprintln(os.Stderr, "relayer:", err)
		os.Exit(1)
	}}
}

// offsetClock is the machine's clock moved on by the seconds in the file at path. The offset only grows: a file that
// cannot be read, or a smaller value, stops the relayer, whose time must never go back.
type offsetClock struct {
	path string
	die  func(error)

	mu   sync.Mutex
	last int64
}

func (c *offsetClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	raw, err := os.ReadFile(c.path)
	var s int64
	if err == nil {
		s, err = strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 32)
	}
	switch {
	case err != nil:
		c.die(fmt.Errorf("clock offset: %w", err))
	case s < c.last:
		c.die(fmt.Errorf("clock offset: %d s after %d s: it only grows", s, c.last))
	default:
		c.last = s
	}
	return time.Now().Add(time.Duration(c.last) * time.Second)
}
