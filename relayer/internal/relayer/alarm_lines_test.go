package relayer_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

type manyErrors struct{ contracts.Bonds }

func (manyErrors) Channels(context.Context) ([]contracts.ChannelEnd, error) {
	var errs []error
	for i := range 20_000 {
		errs = append(errs, fmt.Errorf("record %d: the archive cannot give it", i))
	}
	return nil, errors.Join(errs...)
}

// A step that fails with thousands of errors says so in a few KB, and the lines of an alarm start again each cycle.
func TestLinesOfAFailingStepAndOfAnAlarm(t *testing.T) {
	t.Parallel()
	g := three(t)
	x := g.Nodes[0]
	x.r.Close()
	x.change = func(d *relayer.Deps) { d.Ten.Bonds = manyErrors{d.Ten.Bonds} }
	x.start(t)
	x.cycle(t)
	var failed, left int
	for _, line := range strings.Split(x.logs.String(), "\n") {
		if len(line) > 8<<10 {
			t.Fatal("a line of", len(line), "bytes:", line[:200])
		}
		if strings.Contains(line, `"msg":"step failed"`) && strings.Contains(line, "more errors") {
			failed++
		}
	}
	if failed == 0 {
		t.Fatal("no step failed with a cut error")
	}
	for range 100 {
		x.r.Raise("archive-gap")
	}
	if !x.alarm("archive-gap") {
		x.cycle(t)
	}
	x.cycle(t)
	for range 100 {
		x.r.Raise("archive-gap")
	}
	s := x.logs.String()
	left = strings.Count(s, `"alarm":"archive-gap","left":80`)
	if strings.Count(s, `"msg":"alarm archive-gap"`) != 40 || left != 1 || !x.alarm("archive-gap") {
		t.Fatal(strings.Count(s, `"msg":"alarm archive-gap"`), left, x.r.Alarms())
	}
}
