// Mint takes a deposit's id only below the next deposit id of the vault view it holds, plus 4,096; the relayers bring
// a view about once an hour. A wave past that waits for the next one, and its times are the hour's as much as the
// bridge's: the suite says so. Its other bound, mintedBelow + 256, moves with the mints: it makes nobody wait for a view.

package scenarios

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// mintWindow is the ids above the held view's next deposit id that Mint takes.
const mintWindow = 4_096

// windowWait is added to the time a wave past the window is served in: the next view comes within the hour.
const windowWait = time.Hour

// windowNote is what summary.txt says of a wave of the deposits first to last under the view of hour, whose next
// deposit id is viewNext; "" when Mint takes them all.
func windowNote(first, last, viewNext, hour uint64) string {
	end := viewNext + mintWindow
	if last < end {
		return ""
	}
	return fmt.Sprintf("PAST MINT'S WINDOW: deposit ids %d to %d; the view held at the wave's start (hour %d, next "+
		"deposit id %d) ends it at id %d: %d of its %d deposits wait for the next view, and the wave has an hour more. "+
		"Its times are not the bridge's alone.", first, last, hour, viewNext, end, last-max(first, end)+1, last-first+1)
}

// window marks a wave past the view Mint holds now, and returns the time to add to the wave's limit.
func (s *stress) window(ctx context.Context, fact map[string]any, name string, fresh []*customer) (time.Duration, error) {
	if len(fresh) == 0 {
		return 0, nil
	}
	// before the first view Mint holds its genesis one, with no deposit: the next id is 0, at hour 0
	view, hour, err := s.e.Ten.Mint.VaultView(ctx)
	if err != nil && !errors.Is(err, contracts.ErrNoRecord) {
		return 0, fmt.Errorf("Mint's vault view: %w", err)
	}
	first, last := fresh[0].deposit.ID, fresh[0].deposit.ID
	for _, c := range fresh {
		first, last = min(first, c.deposit.ID), max(last, c.deposit.ID)
	}
	note := windowNote(first, last, view.NextDepositID, hour)
	if note == "" {
		return 0, nil
	}
	fact["mintWindow"] = note
	s.e.Summarise("== " + name + ": " + note)
	return windowWait, nil
}
