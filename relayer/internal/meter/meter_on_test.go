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
