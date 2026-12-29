package evm

// Review gate G5: a trace given up after 3 readings is tried again once an hour, and a reading that did not come in
// time is counted apart from one over the size limit.

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

// failingTrace counts the readings asked of it and answers each with *err, or the trace.
type failingTrace struct {
	traceSource
	err   *error
	asked *int
}

func (s failingTrace) TraceTransaction(ctx context.Context, tx common.Hash, read func(*json.Decoder) error) error {
	*s.asked++
	if *s.err != nil {
		return *s.err
	}
	return s.traceSource.TraceTransaction(ctx, tx, read)
}

// oneSource is a trusted tracer over one source that fails with *err, at the time *at.
func oneSource(err *error, asked *int, at *time.Time) *Tracer {
	x := tracer(true, failingTrace{traceSource{raw: root()}, err, asked})
	x.now = func() time.Time { return *at }
	return x
}

func TestTraceTriedAgainOnceAnHour(t *testing.T) {
	err, asked, at := error(ErrTraceTooLarge), 0, time.Unix(1_000_000, 0)
	x := oneSource(&err, &asked, &at)
	ask := func(want int) []string {
		t.Helper()
		_, _, alarms := ask2(t, x)
		if asked != want {
			t.Fatalf("asked %d times, want %d", asked, want)
		}
		return alarms
	}
	ask(1)
	ask(2)
	ask(3)
	ask(3)
	at = at.Add(59 * time.Minute)
	if got := ask(3); !slices.Equal(got, []string{AlarmTraceTooLarge}) {
		t.Fatal(got)
	}
	at = at.Add(time.Minute)
	ask(4)
	ask(4)
	at = at.Add(time.Hour)
	err = nil // the source gives it now
	if f, ok, alarms := ask2(t, x); !ok || asked != 5 || len(alarms) != 0 {
		t.Fatal(got(f), ok, asked, alarms)
	}
}

func TestTraceTimeoutKeptApartFromTheSizeLimit(t *testing.T) {
	release := make(chan struct{})
	s, asked := traceServer(t, holdBody(release))
	defer close(release)
	x := tracer(true, slowSource{traceable: s})
	x.timeout = 200 * time.Millisecond
	for range 5 {
		f, ok, alarms := ask2(t, x)
		hinted(t, f, ok)
		if !slices.Equal(alarms, []string{"trace-timeout"}) {
			t.Fatal(alarms)
		}
	}
	if n := asked.Load(); n != 3 {
		t.Fatal("asked", n)
	}
	// two readings that did not come in time take nothing from the three of one too large
	err, calls, at := error(context.DeadlineExceeded), 0, time.Unix(1_000_000, 0)
	y := oneSource(&err, &calls, &at)
	for range 2 {
		y.Calls(context.Background(), traceTx.Hash())
	}
	err = ErrTraceTooLarge
	for range 5 {
		y.Calls(context.Background(), traceTx.Hash())
	}
	if calls != 5 {
		t.Fatal("asked", calls)
	}
}
