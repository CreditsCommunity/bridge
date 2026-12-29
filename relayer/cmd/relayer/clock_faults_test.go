//go:build faults

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClockOffsetOnlyGrows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "offset")
	t.Setenv(clockOffsetEnv, path)
	c := runClock().(*offsetClock)
	stopped := 0
	c.die = func(error) { stopped++ }
	ahead := func() time.Duration { return time.Until(c.Now()).Round(time.Minute) }
	for i, x := range []struct {
		text    string // "": no file
		want    time.Duration
		stopped int
	}{
		{"", 0, 1},
		{"0\n", 0, 1},
		{"3600\n", time.Hour, 1},
		{"3599", time.Hour, 2},
		{"x", time.Hour, 3},
		{"-1", time.Hour, 4},
		{"7200", 2 * time.Hour, 4},
	} {
		if x.text != "" {
			if err := os.WriteFile(path, []byte(x.text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := ahead(); got != x.want || stopped != x.stopped {
			t.Errorf("%d %q: ahead %v, stopped %d; want %v, %d", i, x.text, got, stopped, x.want, x.stopped)
		}
	}
}
