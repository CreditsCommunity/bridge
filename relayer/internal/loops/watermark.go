package loops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// watermark is a value a contract showed at the head, with the node's head after that reading. It is a report, so that
// a restart does not start its depth again.
type watermark struct {
	Value uint64
	Head  int64
}

// deepMark takes now, a mark just read at the head, and returns the highest mark known deep, 0 when none is: the block
// that showed now may still be replaced, so no cursor moves past it (review G3, I-1). cursor names the mark and holds
// the value already reached.
func (e *Env) deepMark(ctx context.Context, cursor string, now uint64) (uint64, error) {
	reached, err := e.Store.Cursor(cursor)
	if err != nil {
		return 0, fmt.Errorf("loops: %w", err)
	}
	name := "watermark/" + cursor
	raw, held, err := e.Store.Report(name)
	if err != nil {
		return 0, fmt.Errorf("loops: %w", err)
	}
	var w watermark
	if held {
		if err := json.Unmarshal(raw, &w); err != nil {
			return 0, fmt.Errorf("loops: watermark of %s: %w", cursor, errors.Join(store.ErrCorrupt, err))
		}
	}
	var deep uint64
	switch {
	case held && w.Head <= e.Health.LastUncertain: // a block of the reading may be gone
	case held && !e.Health.SafeToSign(w.Head):
		return 0, nil // it waits
	case held:
		deep = min(w.Value, now) // what is no longer shown is not passed
	}
	if now > max(reached, deep) {
		sync, err := e.Chain.Sync(ctx)
		if err != nil {
			return 0, fmt.Errorf("loops: %w", err)
		}
		if raw, err = json.Marshal(watermark{now, sync.LastBlock}); err == nil {
			err = e.Store.PutReport(name, raw)
		}
		if err != nil {
			return 0, fmt.Errorf("loops: watermark of %s: %w", cursor, err)
		}
	} else if held {
		if err := e.Store.DeleteReport(name); err != nil {
			return 0, fmt.Errorf("loops: %w", err)
		}
	}
	return deep, nil
}

// lift moves cursor, now at, up to what is known deep of the mark just read, and returns its value.
func (e *Env) lift(ctx context.Context, cursor string, at, now uint64) (uint64, error) {
	deep, err := e.deepMark(ctx, cursor, now)
	if err != nil || deep <= at {
		return at, err
	}
	if err := e.Store.SetCursor(cursor, deep); err != nil {
		return at, fmt.Errorf("loops: %w", err)
	}
	return deep, nil
}
