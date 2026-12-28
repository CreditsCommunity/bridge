package contracts

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// A believed pause in a block the node then drops: the answer of the chain without it is older. It is refused while the
// node's last block is at most rolledBackBlocks past the one the believed answer was asked at; later an older answer can
// only mean that block is gone, and it is believed, with a warning.
func TestARolledBackPauseIsNotWaitedForForEver(t *testing.T) {
	for _, c := range []struct {
		name     string
		believed PauseState
		calls    bool // the pause was read for its call, which is dropped with its block
	}{
		{"read at a new call", single, true},
		{"read at a new call, not yet shown", single, false},
	} {
		w, watch := freshWatch(t, off)
		var out bytes.Buffer
		source := func() PauseSource {
			s := w.source()
			s.Log = slog.New(slog.NewTextHandler(&out, nil))
			return s
		}
		rows := len(w.rows)
		w.call(mPauseCall, member)
		at := w.head
		w.state = c.believed
		if !c.calls {
			w.state = off // the node did not show it before it dropped it: only the awaited call is left
			if _, err := watch.State(ctx, source()); err == nil {
				t.Fatal(c.name, "believed")
			}
		} else if _, err := watch.State(ctx, source()); err != nil {
			t.Fatal(c.name, err)
		}
		// the node drops the pause; something calls for a reading
		w.rows, w.state = w.rows[:rows], off
		watch.owed = true
		if c.calls {
			for _, head := range []int64{at - 1, at, at + rolledBackBlocks} {
				w.head = head
				if p, err := watch.State(ctx, source()); err == nil {
					t.Fatalf("%s: older answer taken at %d: %+v", c.name, head, p)
				}
			}
			if out.Len() != 0 {
				t.Fatal(c.name, out.String())
			}
		}
		w.head = at + rolledBackBlocks + 1
		p, err := watch.State(ctx, source())
		if err != nil || p.Kind != 0 || p.Nonce != 0 {
			t.Fatalf("%s: %+v %v", c.name, p, err)
		}
		// one line for an older answer taken, none where nothing older was
		if n := strings.Count(out.String(), "level=WARN"); c.calls && n != 1 || !c.calls && n != 0 {
			t.Fatalf("%s: log %q", c.name, out.String())
		}
	}
}
