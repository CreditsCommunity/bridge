package loops_test

import (
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// passedAsFalse is a record of a burn that the ledger holds as false, accepted as such, so that the withdrawal step
// has passed it without signing; the record is in truth Token's request, which the watchdog's next re-read finds.
func passedAsFalse(t *testing.T) (*wdCluster, *env, uint64) {
	t.Helper()
	c := funded(t, 3)
	e := c.Envs[0]
	e.L.Rewinds = &loops.Rewind{}
	id := c.burn(t, 10*usd)
	c.record(t, id)
	w, ok := c.W.Record(id)
	if !ok {
		t.Fatal("no record")
	}
	ledger := map[string]any{}
	e.report(t, "watchdog/ledger", &ledger)
	key := strconv.FormatUint(id, 10)
	ledger["badBurns"] = map[string]any{key: "differs"}
	ledger["badRecords"] = map[string]any{key: map[string]any{"leaf": w.Hash, "own": w.Amount}}
	putReport(t, e, "watchdog/ledger", ledger)
	accept(t, e, "burn-record-differs", id)
	c.sign(t, e)
	cursor, err := e.Store.Cursor(store.CurNextWithdrawalToSign)
	must(t, err)
	if e.claimed(t, id) || cursor <= id {
		t.Fatal("not passed as false", cursor)
	}
	return c, e, id
}

// hookedStore runs hooks at the save of the watchdog's ledger and at a move of the cursor of the claims to sign.
type hookedStore struct {
	loops.StoreAPI
	saving func()
	moving func() error
}

func (h *hookedStore) PutReport(name string, raw []byte) error {
	if f := h.saving; f != nil && name == "watchdog/ledger" {
		h.saving = nil
		f()
	}
	return h.StoreAPI.PutReport(name, raw)
}

func (h *hookedStore) SetCursor(name string, v uint64) error {
	if h.moving != nil && name == store.CurNextWithdrawalToSign {
		if err := h.moving(); err != nil {
			h.moving = nil
			return err
		}
	}
	return h.StoreAPI.SetCursor(name, v)
}

// The withdrawal step runs between the watchdog's re-read and the save of its ledger: it still reads the record as
// false, and the claim is signed all the same.
func TestAWithdrawalStepBeforeTheLedgerIsSavedLosesNoClaim(t *testing.T) {
	t.Parallel()
	c, e, id := passedAsFalse(t)
	c.jump(t, 20*time.Second)
	e.refresh(t)
	beside := *e.L // the lane's Env, with the values of the verdict before
	ran := false
	e.L.Store = &hookedStore{StoreAPI: e.L.Store, saving: func() {
		ran = true
		must(t, loops.WithdrawalStep(ctx, &beside))
	}}
	must(t, loops.WatchdogStep(ctx, e.L))
	if !ran {
		t.Fatal("the ledger was not saved")
	}
	c.sign(t, e)
	if !e.claimed(t, id) {
		t.Fatal("never signed", e.L.Alarms)
	}
}

// The process stops after the ledger is saved and before the cursor has moved back: the claim is signed all the same.
func TestACrashBeforeTheCursorMovesBackLosesNoClaim(t *testing.T) {
	t.Parallel()
	c, e, id := passedAsFalse(t)
	c.jump(t, 20*time.Second)
	e.refresh(t)
	real := e.L.Store
	crashed := false
	e.L.Store = &hookedStore{StoreAPI: real, moving: func() error {
		crashed = true
		return errors.New("crash")
	}}
	_ = loops.WatchdogStep(ctx, e.L) // the failed move is its error
	if !crashed {
		t.Fatal("the cursor was not moved")
	}
	e.L.Store, e.L.Rewinds = real, &loops.Rewind{}
	c.jump(t, 20*time.Second)
	watch(t, e)
	c.sign(t, e)
	if !e.claimed(t, id) {
		t.Fatal("never signed", e.L.Alarms)
	}
}

func putReport(t *testing.T, e *env, name string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	must(t, err)
	must(t, e.Store.PutReport(name, raw))
}
