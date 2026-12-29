package loops

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

type markedPause struct {
	contracts.Token
	mark *time.Time
	has  *bool
}

func (p markedPause) Pause(ctx context.Context) (contracts.PauseState, error) {
	*p.mark, *p.has = credits.RoundOf(ctx)
	return contracts.PauseState{}, nil
}

// The read of Token's pause that several steps wait for is a round of its own: it outlives the step that started it
// and others join it, so that it takes nothing read before it began.
func TestSharedPauseReadIsARoundOfItsOwn(t *testing.T) {
	var mark time.Time
	var has bool
	reads := NewPauseReads(context.Background())
	caller := credits.Round(context.Background())
	began, _ := credits.RoundOf(caller)
	time.Sleep(time.Millisecond)
	for _, c := range []struct {
		of     context.Context
		marked bool
	}{{caller, true}, {context.Background(), false}} {
		if _, err := reads.read(c.of, markedPause{mark: &mark, has: &has}, context.WithTimeout); err != nil {
			t.Fatal(err)
		}
		reads.Wait()
		if has != c.marked || has && !mark.After(began) {
			t.Fatal(c.marked, has, mark, began)
		}
	}
}
