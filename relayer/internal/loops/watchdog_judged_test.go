package loops_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// judgedChecks enter what a step and the gate read of a run of the watchdog: they run before OnJudged. alarmOnlyChecks
// only raise alarms: they run after it.
var (
	judgedChecks = []string{"mint-mismatch", "ledger", "custody", "applied", "debits", "i1", "mints", "orders", "genesis",
		"fabricated-slash", "bonds", "signed-burn-removed", "copies", "spurious"}
	alarmOnlyChecks = []string{"records", "channels", "flags", "decisions", "applications", "bonds-wallets",
		"own-bond", "budgets", "held-views"}
)

// Every check of the watchdog is in one of the two lists, and the judged ones come first.
func TestEveryCheckHasItsSide(t *testing.T) {
	t.Parallel()
	names, alarmOnly := loops.CheckNames()
	if want := append(slices.Clone(judgedChecks), alarmOnlyChecks...); !slices.Equal(names, want) {
		t.Fatal("checks", names)
	}
	for i, n := range names {
		if alarmOnly[i] != slices.Contains(alarmOnlyChecks, n) {
			t.Error(n, "alarm only", alarmOnly[i])
		}
	}
}

// judgedRun runs the watchdog of the first relayer with hook answering for some checks, and gives what stood when
// OnJudged ran and the checks that had run by then.
func judgedRun(t *testing.T, e *env, hook func(string) (bool, []loops.Failure, error)) (at *loops.Env,
	before []string) {
	t.Helper()
	var ran []string
	e.L.SetCheckHook(func(name string) (bool, []loops.Failure, error) {
		ran = append(ran, name)
		if hook != nil {
			return hook(name)
		}
		return false, nil, nil
	})
	calls := 0
	e.L.OnJudged = func() {
		calls++
		at, before = e.L.Snapshot(), slices.Clone(ran)
	}
	e.refresh(t)
	_ = loops.WatchdogStep(ctx, e.L)
	if calls != 1 {
		t.Fatal("OnJudged ran", calls)
	}
	return at, before
}

// A failure and a check that could not be read are in what OnJudged sees, for every check that can cause either.
func TestJudgedChecksAreInTheResultAtOnce(t *testing.T) {
	t.Parallel()
	for _, name := range judgedChecks {
		for what, answer := range map[string]struct {
			found []loops.Failure
			err   error
		}{
			"fails":      {[]loops.Failure{{Check: name, Critical: true}}, nil},
			"unreadable": {nil, errors.New("down")},
			"waits":      {nil, loops.ErrNotYet},
		} {
			t.Run(name+" "+what, func(t *testing.T) {
				t.Parallel()
				c := funded(t, 3)
				at, _ := judgedRun(t, c.Envs[0], func(n string) (bool, []loops.Failure, error) {
					return n == name, answer.found, answer.err
				})
				if at.WatchdogOK {
					t.Error("passed")
				}
				if answer.found != nil && !slices.Contains(loops.Failing(at), name) {
					t.Error("failing", loops.Failing(at))
				}
				if answer.err == loops.ErrNotYet && !slices.ContainsFunc(at.Waits,
					func(w loops.Wait) bool { return w.Check == name }) {
					t.Error("waits", at.Waits)
				}
				if answer.found != nil && c.pauseKind() == 0 {
					t.Error("not paused")
				}
			})
		}
	}
}

// What only alarms runs after OnJudged, changes nothing of the result, and reaches the alarms and status.json of the
// same run. What the run keeps is saved before.
func TestAlarmOnlyChecksFollow(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	waits := false
	var ran []string
	var state, ledger []byte
	report := func(key string) []byte {
		b, _, err := e.Store.Report(key)
		must(t, err)
		return b
	}
	// something for the run to keep: a record the ledger takes up, and a check that waits
	c.record(t, c.burn(t, 10*usd))
	before1 := report("watchdog/ledger")
	e.L.SetCheckHook(func(name string) (bool, []loops.Failure, error) {
		ran = append(ran, name)
		if name == "genesis" && waits {
			return true, nil, loops.ErrNotYet
		}
		if name == "bonds-wallets" {
			panic("boom")
		}
		return slices.Contains(alarmOnlyChecks, name), nil, errors.New("down")
	})
	var at *loops.Env
	var before []string
	e.L.OnJudged = func() {
		at, before = e.L.Snapshot(), slices.Clone(ran)
		state, ledger = report("watchdog/state"), report("watchdog/ledger")
	}
	e.refresh(t)
	must(t, loops.WatchdogStep(ctx, e.L))
	if at == nil {
		t.Fatal("OnJudged did not run")
	}
	if bytes.Equal(ledger, before1) || !bytes.Equal(ledger, report("watchdog/ledger")) {
		t.Error("the ledger is not saved before, or is written after")
	}
	if !slices.Equal(before, judgedChecks) || !slices.Equal(ran[len(before):], alarmOnlyChecks) {
		t.Error("order", before, ran)
	}
	if !at.WatchdogOK || !e.L.WatchdogOK {
		t.Error("changed the result", at.WatchdogOK, e.L.WatchdogOK)
	}
	waits, at = true, nil
	e.refresh(t)
	_ = loops.WatchdogStep(ctx, e.L)
	if at == nil || !strings.Contains(string(state), `"genesis":`) {
		t.Error("the state is not saved before:", string(state))
	}
	waits = false
	e.refresh(t)
	ran = nil
	must(t, loops.WatchdogStep(ctx, e.L))
	if !e.alarm(loops.AlarmWatchdogUnreadable) {
		t.Error("alarms", e.L.Alarms)
	}
	s, ok, err := e.Pub.GetStatus()
	must(t, err)
	if !ok || s.Watchdog != "ok" || !slices.Contains(s.Alarms, loops.AlarmWatchdogUnreadable) {
		t.Error("status", s.Watchdog, s.Alarms)
	}
}
