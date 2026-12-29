package archive

import (
	"errors"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// A replay that no snapshot confirms gives the same result until a new snapshot exists: it is not run again every
// minute (review M-7).
func TestUnverifiedReplayWaitsForTheNextSnapshot(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	burns(r.w, 600) // all within one hour
	r.w.deepen(10)
	r.a.depth = depth{r.w}
	now := time.Date(2027, 1, 4, 10, 5, 0, 0, time.UTC)
	r.a.o.Now = func() time.Time { return now }
	if _, err := r.try(Burns, 3); !errors.Is(err, ErrUnverified) {
		t.Fatalf("got %v", err)
	}
	ran := len(r.w.executed)
	now = now.Add(5 * time.Minute)
	if _, err := r.try(Burns, 3); !errors.Is(err, ErrUnverified) || len(r.w.executed) != ran {
		t.Fatalf("replayed again after %d transactions: %d, %v", ran, len(r.w.executed), err)
	}
	now = now.Add(time.Hour)
	_, _ = r.try(Burns, 3)
	if len(r.w.executed) == ran {
		t.Fatal("never replayed again")
	}
}
