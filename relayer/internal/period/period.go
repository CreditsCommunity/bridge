// Package period derives the hour, day, epoch and slot keys from block times in milliseconds since the
// Unix epoch (UTC), with integer arithmetic only, as the contracts do.
//
// A negative time or t0, and a result that does not fit, are programming or input errors: they panic
// rather than wrap into a wrong period key.
package period

import (
	"fmt"
	"math"
)

const (
	hourMs  = 3_600_000
	dayMs   = 24 * hourMs
	slots   = 168
	epochMs = slots * hourMs
)

// Hour is the number of the UTC hour that contains ms.
func Hour(ms int64) uint64 { return nonNegative(ms) / hourMs }

// HourStartMs is the first millisecond of hour h.
func HourStartMs(h uint64) int64 { return start(h, hourMs, 0) }

// Day is the number of the UTC day that contains ms.
func Day(ms int64) uint64 { return nonNegative(ms) / dayMs }

// DayStartMs is the first millisecond of day d.
func DayStartMs(d uint64) int64 { return start(d, dayMs, 0) }

// InFirstHourOfDay reports whether ms is in the first hour of its UTC day.
func InFirstHourOfDay(ms int64) bool { return nonNegative(ms)%dayMs < hourMs }

// Epoch is the number of the 7-day epoch from the genesis time t0Ms; 0 before t0Ms, as in the contracts.
func Epoch(ms, t0Ms int64) uint64 { return sinceT0(ms, t0Ms) / epochMs }

// Slot is the hour slot (0-167) of ms within its epoch; 0 before t0Ms.
func Slot(ms, t0Ms int64) uint64 { return sinceT0(ms, t0Ms) % epochMs / hourMs }

// EpochEndMs is the end of epoch e, which is the first millisecond of epoch e+1.
func EpochEndMs(e uint64, t0Ms int64) int64 {
	nonNegative(t0Ms)
	if e == math.MaxUint64 {
		panic("period: epoch out of range")
	}
	return start(e+1, epochMs, t0Ms)
}

func sinceT0(ms, t0Ms int64) uint64 {
	t, t0 := nonNegative(ms), nonNegative(t0Ms)
	if t < t0 {
		return 0
	}
	return t - t0
}

func nonNegative(ms int64) uint64 {
	if ms < 0 {
		panic(fmt.Sprintf("period: negative time %d", ms))
	}
	return uint64(ms)
}

// start is from + n*length, for from >= 0.
func start(n uint64, length, from int64) int64 {
	if n > uint64((math.MaxInt64-from)/length) {
		panic(fmt.Sprintf("period: period %d out of range", n))
	}
	return from + int64(n)*length
}
