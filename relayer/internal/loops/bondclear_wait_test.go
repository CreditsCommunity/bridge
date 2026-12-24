package loops_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// Why a BondClear waits is said when the reason changes, and kept with since when for the status.
func TestBondClearSaysWhyItWaits(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	c.exit(t, 3)
	e := c.Envs[0]
	var out bytes.Buffer
	e.L.Log = slog.New(slog.NewTextHandler(&out, nil))
	wallet := base58Of(c.bond(t, 3).NodeWallet)
	waits := func() loops.ClearWait {
		t.Helper()
		w, err := loops.ClearWaits(e.L)
		must(t, err)
		if len(w) != 1 || w[0].NodeWallet != wallet {
			t.Fatalf("%+v", w)
		}
		return w[0]
	}
	c.clear(t, e)
	first := waits()
	if !strings.Contains(first.Why, "not due") || first.SinceMs == 0 {
		t.Fatalf("%+v", first)
	}
	// an hour later the reason is the same: nothing is said again and since stays
	c.jump(t, time.Hour+time.Minute)
	c.clear(t, e)
	if again := waits(); again != first {
		t.Fatalf("%+v, was %+v", again, first)
	}
	if n := strings.Count(out.String(), `msg="BondClear waits"`); n != strings.Count(out.String(), "why=") || n == 0 ||
		strings.Count(out.String(), "not due") != 1 {
		t.Fatal(out.String())
	}
	// signed: what is awaited now
	c.due(t)
	c.clear(t, e)
	if w := waits(); !strings.Contains(w.Why, "signed") || w.SinceMs <= first.SinceMs {
		t.Fatalf("%+v", w)
	}
	// applied: it waits no more
	c.clear(t, c.Envs[:3]...)
	c.pipe(t)
	c.clear(t, e)
	if w, err := loops.ClearWaits(e.L); err != nil || len(w) != 0 {
		t.Fatalf("%+v %v", w, err)
	}
}
