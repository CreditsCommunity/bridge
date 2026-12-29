//go:build faults

package meter

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestReportCountsReadsByStepAndByGetter(t *testing.T) {
	on = true
	defer func() { on = false }()
	ctx, end := In(context.Background(), "Burns")
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	Read(ctx, [32]byte{1}, "getPause", time.Now().Add(-40*time.Millisecond))
	Read(ctx, [32]byte{1}, "getPause", time.Now().Add(-20*time.Millisecond))
	Read(ctx, [32]byte{}, "evm", time.Now())
	end()
	var out bytes.Buffer
	all.report(&out, time.Now())
	for _, want := range []string{`"kind":"time","name":"Burns","n":1`, `"kind":"reads of","name":"Burns","n":2`,
		`getPause","n":2`, `"kind":"evm of","name":"Burns","n":1`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %s in\n%s", want, out.String())
		}
	}
	out.Reset()
	if all.report(&out, time.Now()); out.Len() != 0 {
		t.Error("a new window holds the old one's sums:", out.String())
	}
}

// What the read cache does is counted apart from the getter runs, by contract and outcome.
func TestReportCountsTheReadCache(t *testing.T) {
	on = true
	defer func() { on = false }()
	for _, what := range []string{"marker", "marker", "hit confirmed", "hit provisional", "miss new", "miss blocks",
		"miss age", "miss behind", "changed"} {
		Cache([32]byte{1}, what, time.Now().Add(-20*time.Millisecond))
	}
	var out bytes.Buffer
	all.report(&out, time.Now())
	for _, want := range []string{` marker","n":2,"ms":40`, ` hit confirmed","n":1`, ` hit provisional","n":1`,
		` miss behind","n":1`, ` miss new","n":1`, ` miss blocks","n":1`, ` miss age","n":1`, ` changed","n":1`} {
		if !strings.Contains(out.String(), `"kind":"cache"`) || !strings.Contains(out.String(), want) {
			t.Errorf("no %s in\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), `"kind":"read`) {
		t.Error("counted as a read:", out.String())
	}
}

func TestNothingIsMeasuredUnlessAsked(t *testing.T) {
	for _, every := range []string{"", "0", "-1", "x"} {
		if start(every, nil) {
			t.Error(every)
		}
	}
	ctx := context.Background()
	if got, _ := In(ctx, "x"); got != ctx {
		t.Error("marked")
	}
}

// A moment is written at once, with its time to the millisecond or finer; First writes a name and id once only.
func TestMomentsAreWrittenWhenTheyHappen(t *testing.T) {
	on = true
	var out bytes.Buffer
	events.mu.Lock()
	events.out = &out
	events.mu.Unlock()
	defer func() {
		on = false
		events.mu.Lock()
		events.out, events.seen = nil, nil
		events.mu.Unlock()
	}()
	Event("sent", "7", 120)
	Event("sent", "7", 121)
	First("quorum", "7", 120)
	First("quorum", "7", 130)
	First("quorum", "8", 120)
	got := out.String()
	for want, n := range map[string]int{`"kind":"event","name":"sent","id":"7"`: 2,
		`"name":"quorum","id":"7","at":120`: 1, `"name":"quorum","id":"7","at":130`: 0, `"name":"quorum","id":"8"`: 1} {
		if strings.Count(got, want) != n {
			t.Errorf("%s: not %d times in\n%s", want, n, got)
		}
	}
	on = false
	out.Reset()
	if Event("sent", "9", 1); out.Len() != 0 {
		t.Error("written while off")
	}
}
