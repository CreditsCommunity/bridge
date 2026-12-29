//go:build !faults

package main

import "github.com/CreditsCommunity/bridge/relayer/internal/clock"

// runClock is the clock of relayer run: the machine's.
func runClock() clock.Clock { return clock.System{} }
