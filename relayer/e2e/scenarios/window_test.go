package scenarios

import (
	"strings"
	"testing"
)

// Mint takes the ids below the held vault view's next deposit id plus 256: a wave past it waits for the next view.
func TestAWavePastMintsWindowSaysSo(t *testing.T) {
	// the run of 2026-12-26: 240 deposits before the wave, the view of the hour's start holds none of them
	text := windowNote(240, 539, 0, 497_000)
	for _, want := range []string{"ids 240 to 539", "ends it at id 256", "284 of its 300", "hour 497000",
		"the next view"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in %q", want, text)
		}
	}
	// ids up to viewNext+255 are taken; the next one is the first that waits
	if text := windowNote(0, 255, 0, 1); text != "" {
		t.Error(text)
	}
	if text := windowNote(100, 356, 100, 1); !strings.Contains(text, "ends it at id 356: 1 of its 257") {
		t.Error(text)
	}
	// a wave wholly past the window waits as a whole
	if text := windowNote(600, 609, 100, 1); !strings.Contains(text, "10 of its 10") {
		t.Error(text)
	}
}
