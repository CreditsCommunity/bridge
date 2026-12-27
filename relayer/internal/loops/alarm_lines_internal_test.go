package loops

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
	"testing"
)

// The lines of one alarm are bounded in a cycle; the alarm itself is raised as before (spec 7.9 changes nothing).
func TestAlarmLinesAreBoundedPerCycle(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	e := &Env{Log: slog.New(slog.NewJSONHandler(&out, nil))}
	lines := func(of string) (n int) { return strings.Count(out.String(), `"msg":"alarm `+of+`"`) }
	for i := range 1000 {
		e.alarm("archive-gap", "critical", false, "id", i)
	}
	e.alarm("rebuild-mismatch", "id", 1)
	for range 50 {
		e.alarm("archive-gap", "critical", true, "id", "the critical one")
	}
	if lines("archive-gap") != 21 || lines("rebuild-mismatch") != 1 {
		t.Fatal(lines("archive-gap"), lines("rebuild-mismatch"))
	}
	if strings.Count(out.String(), "the critical one") != 1 {
		t.Fatal("the critical raise is hidden, or written again and again")
	}
	if !slices.Equal(e.Alarms, []string{"archive-gap", "rebuild-mismatch"}) {
		t.Fatal(e.Alarms)
	}
	out.Reset()
	e.Adopt(&Env{}) // the next cycle
	if !strings.Contains(out.String(), `"alarm":"archive-gap","left":1029`) || strings.Contains(out.String(), "rebuild") ||
		strings.Count(out.String(), "\n") != 1 {
		t.Fatal(out.String())
	}
	out.Reset()
	for range 1000 {
		e.alarm("archive-gap", "critical", true)
	}
	if lines("archive-gap") != 20 || !slices.Contains(e.Alarms, "archive-gap") {
		t.Fatal("the bound does not start again", lines("archive-gap"), e.Alarms)
	}
}
