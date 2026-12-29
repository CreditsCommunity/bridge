package scenarios

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
)

// A call that was just sealed has no outcome for a few blocks: the replay is tried again, for a bounded time.
func TestReplayWaitsForTheOutcomeOfTheNewestCalls(t *testing.T) {
	unresolved := fmt.Errorf("%w: 3164.1", archive.ErrUnresolved)
	other := errors.New("another failure")
	for _, c := range []struct {
		name  string
		errs  []error // of each try; the last one repeats
		tries int     // 0: more than one
		want  error
	}{
		{"at once", []error{nil}, 1, nil},
		{"after two", []error{unresolved, unresolved, nil}, 3, nil},
		{"another failure is not tried again", []error{other}, 1, other},
		{"never", []error{unresolved}, 0, archive.ErrUnresolved},
	} {
		tries := 0
		err := settled(context.Background(), 50*time.Millisecond, time.Millisecond, func() error {
			tries++
			return c.errs[min(tries, len(c.errs))-1]
		})
		if !errors.Is(err, c.want) || c.tries != 0 && tries != c.tries || c.tries == 0 && tries < 2 {
			t.Errorf("%s: %d tries, %v", c.name, tries, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := settled(ctx, time.Minute, time.Minute, func() error { return unresolved }); !errors.Is(err, context.Canceled) {
		t.Error("a cancelled context:", err)
	}
}
