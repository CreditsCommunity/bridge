package period

import (
	"math"
	"testing"
)

const (
	ms  = int64(1765152000000) // 2025-12-08T00:00Z
	day = int64(86400000)
	hr  = int64(3600000)
)

func TestPeriods(t *testing.T) {
	if got := Day(ms); got != 20430 {
		t.Errorf("Day = %d", got)
	}
	if Day(ms-1) != 20429 || DayStartMs(20430) != ms {
		t.Errorf("day boundary")
	}
	h := uint64(20430 * 24)
	if Hour(ms) != h || Hour(ms+hr-1) != h || Hour(ms+hr) != h+1 || HourStartMs(h) != ms {
		t.Errorf("hour boundary: %d", Hour(ms))
	}
	if !InFirstHourOfDay(ms) || !InFirstHourOfDay(ms+3599999) {
		t.Errorf("first hour false")
	}
	if InFirstHourOfDay(ms+3600000) || InFirstHourOfDay(ms-1) {
		t.Errorf("outside first hour true")
	}
}

func TestEpochFromT0(t *testing.T) {
	t0 := ms
	if Epoch(t0+7*day-1, t0) != 0 || Epoch(t0+7*day, t0) != 1 {
		t.Errorf("epoch boundary")
	}
	if got := Slot(t0+2*hr+5, t0); got != 2 {
		t.Errorf("Slot = %d", got)
	}
	if Slot(t0+7*day, t0) != 0 || Slot(t0+7*day-1, t0) != 167 {
		t.Errorf("slot boundary")
	}
	// t0 is the genesis hour, which need not be a day boundary: epochs and slots count from it.
	t1 := ms + 5*hr
	if Epoch(t1+7*day-1, t1) != 0 || Slot(t1+hr, t1) != 1 {
		t.Errorf("t0 offset")
	}
	// as the contracts: before t0 the epoch is 0
	if Epoch(t0-1, t0) != 0 || Slot(t0-1, t0) != 0 {
		t.Errorf("before t0")
	}
	if EpochEndMs(0, t0) != t0+7*day || EpochEndMs(3, t0) != t0+28*day {
		t.Errorf("epoch end")
	}
	if Epoch(EpochEndMs(3, t0), t0) != 4 || Epoch(EpochEndMs(3, t0)-1, t0) != 3 {
		t.Errorf("epoch end is exclusive")
	}
}

func TestOutOfRangePanics(t *testing.T) {
	for name, f := range map[string]func(){
		"hour of negative time": func() { Hour(-1) },
		"day of negative time":  func() { Day(-1) },
		"hour start overflow":   func() { HourStartMs(math.MaxInt64/uint64(hr) + 1) },
		"day start overflow":    func() { DayStartMs(math.MaxUint64) },
		"epoch end overflow":    func() { EpochEndMs(math.MaxInt64/uint64(7*day), ms) },
		"epoch end wrap":        func() { EpochEndMs(math.MaxUint64, ms) },
		"negative t0":           func() { Epoch(ms, -1) },
		"negative time":         func() { Slot(-1, ms) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			f()
		}()
	}
}
