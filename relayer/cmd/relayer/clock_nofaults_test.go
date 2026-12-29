//go:build !faults

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The normal binary has no clock offset: neither the variable's name nor any effect of it.
func TestNoClockOffsetWithoutFaults(t *testing.T) {
	name := "RELAYER_CLOCK_" + "OFFSET_FILE"
	path := filepath.Join(t.TempDir(), "offset")
	if err := os.WriteFile(path, []byte("3600"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(name, path)
	if d := time.Until(runClock().Now()); d > time.Minute || d < -time.Minute {
		t.Fatal("the clock is off by", d)
	}
	bin := filepath.Join(t.TempDir(), "relayer")
	for _, x := range []struct {
		tags string
		has  bool
	}{{"", false}, {"faults", true}} {
		out, err := exec.Command("go", "build", "-tags", x.tags, "-o", bin, ".").CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		raw, err := os.ReadFile(bin)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(name)) != x.has {
			t.Fatalf("tags %q: the binary holds the name: %v", x.tags, !x.has)
		}
	}
}
