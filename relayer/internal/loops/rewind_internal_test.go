package loops

import "testing"

type cursors struct {
	StoreAPI
	at map[string]uint64
}

func (c cursors) Cursor(name string) (uint64, error)    { return c.at[name], nil }
func (c cursors) SetCursor(name string, v uint64) error { c.at[name] = v; return nil }

// The watchdog moves the cursor back while the withdrawal step runs: the step's own advance does not undo it.
func TestAStepThatBeganBeforeARewindDoesNotMoveTheCursor(t *testing.T) {
	st := cursors{at: map[string]uint64{}}
	shared := &Rewind{}
	lane, watchdog := &Env{Store: st, Rewinds: shared}, &Env{Store: st, Rewinds: shared}
	lane.noteRewinds()
	for id := range uint64(8) {
		if moved, err := lane.advanceWithdrawals(id); err != nil || !moved {
			t.Fatal(moved, err)
		}
	}
	if err := watchdog.signAgain(3); err != nil {
		t.Fatal(err)
	}
	if moved, err := lane.advanceWithdrawals(8); err != nil || moved {
		t.Fatal("moved over the rewind", moved, err)
	}
	for _, at := range st.at {
		if at != 3 {
			t.Fatal("cursor", at)
		}
	}
	lane.noteRewinds()
	if moved, err := lane.advanceWithdrawals(3); err != nil || !moved {
		t.Fatal(moved, err)
	}
}
