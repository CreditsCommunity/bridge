package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

func errorsWrap(text string, err error) error { return fmt.Errorf(text+": %w", err) }

func TestHomeShowsTheRelayerAndWhatWaits(t *testing.T) {
	x := start(t, newFake(), 80, 24)
	x.fits(80, 24)
	x.has("Home", "relayer 3", "Active", "watchdog ok")
	x.seen("cs-low", "Add CS or POL.", "node wallet 12.5 CS", "LOW", "submitter 3.0 POL",
		"not read yet: a read is paid for")
	x.press("R")
	x.seen("application 7", "proposal 12", "to deliver: 4.5 CS of Wa11et")
	x.fits(80, 24)
}

func TestHomeSaysWhatStateTheRelayerIsIn(t *testing.T) {
	for status, words := range map[string]string{"Applied": "candidate", "Active": "active", "Exiting": "leaving",
		"Inactive": "inactive"} {
		f := newFake()
		f.StatusV.Relayer.Status = status
		x := start(t, f, 80, 24)
		x.has(status, words)
	}
	f := newFake()
	f.StatusV.Relayer = nil
	start(t, f, 80, 24).has("no record of this node wallet")
}

func TestHomeShowsPausesAndHold(t *testing.T) {
	f := newFake()
	f.StatusV.Pause = &control.PauseStatus{Level: "full", Nonce: 2, SinceMs: t0.UnixMilli()}
	f.StatusV.Vault.Paused = true
	f.StatusV.WalletHeldUntilMs = t0.Add(time.Hour).UnixMilli()
	f.StatusV.Warnings = []string{"the store is marked lost"}
	x := start(t, f, 80, 24)
	x.seen("Token pause: full", "vault: paused true", "node wallet held until 2026-12-26 13:00 UTC",
		"WARNING: the store is marked lost")
}

// The paid read is never made by the interface itself, and at most once in 10 minutes when asked.
func TestAnInterfaceLeftOpenSpendsNothing(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	for range 3600 {
		x.advance(time.Second)
	}
	for _, k := range []string{"v", "esc", "m", "esc", "p", "esc"} {
		x.press(k)
		x.advance(20 * time.Minute)
	}
	if f.pendingCalls != 0 {
		t.Fatal("pending was read by itself", f.pendingCalls)
	}
	x.press("v", "R")
	x.advance(time.Minute)
	x.press("R")
	if f.pendingCalls != 1 {
		t.Fatal("paid reads:", f.pendingCalls)
	}
	x.has("at most once in 10 minutes")
	x.advance(10 * time.Minute)
	x.press("R")
	if f.pendingCalls != 2 {
		t.Fatal("paid reads:", f.pendingCalls)
	}
}

// As the web console: status at most every 30 s, the channels every 5 minutes and only while they are looked at.
func TestReadsAreNoMoreOftenThanTheConsoles(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	for range 300 {
		x.advance(time.Second)
	}
	if f.statusCalls < 8 || f.statusCalls > 11 {
		t.Fatal("status read", f.statusCalls, "times in 5 minutes")
	}
	if f.alignCalls != 0 {
		t.Fatal("channels read while not looked at")
	}
	x.press("c", "esc", "c", "r")
	if f.alignCalls != 1 {
		t.Fatal("alignment read", f.alignCalls)
	}
	x.has("read")
	x.advance(5 * time.Minute)
	x.press("r")
	if f.alignCalls != 2 {
		t.Fatal("alignment read", f.alignCalls)
	}
}

func TestVotesAndProposals(t *testing.T) {
	for _, c := range []struct {
		keys []string
		want control.Op
	}{
		{[]string{"f"}, control.Op{Kind: "vote-application", ID: 7, Yes: true}},
		{[]string{"n"}, control.Op{Kind: "vote-application", ID: 7}},
		{[]string{"down", "f"}, control.Op{Kind: "vote-proposal", ID: 12, Yes: true}},
		{[]string{"down", "n"}, control.Op{Kind: "vote-proposal", ID: 12}},
		{[]string{"down", "e"}, control.Op{Kind: "execute", ID: 12}},
	} {
		f := newFake()
		x := start(t, f, 80, 24)
		x.press("v")
		x.has("not read yet")
		x.press("R")
		x.seen("relayers 1 of 2 needed", "cap", "30000|6000", "2 yes, 1 no", "not voted here")
		x.press(c.keys...)
		op, err := f.LastOp()
		if err != nil || fmt.Sprintf("%+v", op) != fmt.Sprintf("%+v", c.want) {
			t.Fatalf("%v: %+v, want %+v (%v)", c.keys, op, c.want, err)
		}
		if x.executed() != 0 {
			t.Fatal("executed without asking")
		}
	}
}

func TestThePauseScreen(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	x.press("p")
	x.has("Pause", "Token pause: none", "vault: paused false")
	x.press("u", "ctrl+s")
	op, _ := f.LastOp()
	if op.Kind != "unpause" || op.Contract != "all" || op.Unfounded || op.Replace {
		t.Fatalf("%+v", op)
	}
	// with the reason typed here: the evidence is that text, as ctl makes of a file that is not JSON
	x.press("esc", "esc")
	x.press("p", "p", "right", "enter")
	x.typ("bad burn")
	x.press("ctrl+s")
	op, _ = f.LastOp()
	if op.Kind != "pause" || string(op.Evidence) != `"bad burn"` || op.Contract != "all" {
		t.Fatalf("%+v %s", op, op.Evidence)
	}
}

// The emergency: one key from anywhere gives the plan of a pause of both, and only y sends it.
func TestPauseFromEveryScreen(t *testing.T) {
	ways := map[string][]string{
		"home": {}, "votes": {"v"}, "votes read": {"v", "R"}, "pause": {"p"}, "membership": {"m"}, "channels": {"c"},
		"incidents": {"i"}, "operations": {"a"}, "operations filtered": {"a", "r", "e"}, "help": {"?"},
		"a form being typed": {"a", "p", "r", "o", "p", "o", "s", "e", "enter", "x"},
		"another plan":       {"v", "R", "f"},
		"the pause form":     {"p", "p"},
	}
	for name, way := range ways {
		f := newFake()
		x := start(t, f, 80, 24)
		x.press(way...)
		x.press("ctrl+p")
		op, err := f.LastOp()
		if err != nil || op.Kind != "pause" || op.Contract != "all" || op.Evidence != nil {
			t.Fatalf("%s: %+v %v\n%s", name, op, err, x.view())
		}
		x.has("plan of pause", "proceed? [y/N]")
		x.yes()
		if x.executed() != 1 {
			t.Fatal(name, "not executed:", x.executed())
		}
	}
}

func TestPauseWithoutAFindingAsksForTheReason(t *testing.T) {
	f := newFake()
	f.prepareErr = errors.New("control: no evidence: the watchdog finds no failure now; give it with --evidence <file>")
	x := start(t, f, 80, 24)
	x.press("ctrl+p")
	x.has("the watchdog finds no failure now", "Reason")
	f.prepareErr = nil
	x.typ("seen by hand")
	x.press("ctrl+s")
	op, _ := f.LastOp()
	if op.Kind != "pause" || string(op.Evidence) != `"seen by hand"` {
		t.Fatalf("%+v %s", op, op.Evidence)
	}
	x.has("proceed? [y/N]")
}

func TestPauseWhileAnotherOperationRuns(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	x.press("m")
	x.press("enter") // deliver CS: the first of the list
	x.press("enter")
	x.has("proceed? [y/N]")
	x.wait(2 * time.Second)
	running := x.hold("y")
	x.has("executing")
	f.Result = control.Result{Note: "the first one"}
	x.press("ctrl+p")
	x.has("plan of pause")
	x.run(running)
	x.has("plan of pause") // the result of the other does not take the emergency's screen
	x.press("esc")
	x.has("the first one")
}

func TestMembership(t *testing.T) {
	f := newFake()
	f.StatusV.WalletHeldUntilMs = t0.Add(time.Hour).UnixMilli()
	x := start(t, f, 80, 24)
	x.press("m")
	x.has("bond 1000000 CS", "node wallet held until 2026-12-26 13:00 UTC")
	x.seen("Hold the node wallet", "End the hold", "Leave", "Rotate the signing key", "Set the CS return wallet",
		"Cancel the application", "Lock the bond", "Deliver CS")
}

func TestChannelsResendAndWhy(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	x.press("c")
	x.has("burns", "Token 9", "Custody 7", "lag 2", "8,9")
	x.press("s", "ctrl+s")
	op, _ := f.LastOp()
	if op.Kind != "resend" || op.Channel != "burns" || op.Keys != nil {
		t.Fatalf("%+v", op)
	}
	x.press("esc", "esc")
	x.press("w")
	x.typ("Burn")
	x.press("enter")
	x.typ("8")
	x.press("enter")
	x.typ("Custody")
	x.press("enter")
	op, _ = f.LastOp()
	if op.Kind != "why" || op.ProposalKind != "Burn" || op.Key != "8" || op.Value != "Custody" {
		t.Fatalf("%+v", op)
	}
	// why explains and nothing is run
	x.has("plan of why", "nothing is sent")
	x.lacks("proceed?")
	x.press("y")
	if x.executed() != 0 {
		t.Fatal("why executed")
	}
}

func TestIncidents(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	x.press("i")
	x.has("burn-record-differs 41", "not accepted", "found: 5")
	x.press("a")
	x.typ("see report")
	x.press("ctrl+s")
	op, _ := f.LastOp()
	if op.Kind != "accept-incident" || op.Check != "burn-record-differs" || op.ID != 41 || op.Reason != "see report" {
		t.Fatalf("%+v", op)
	}
}

func TestEscapeSequencesAreNotDrawn(t *testing.T) {
	evil := "x\x1b[2J\x1b]0;title\x07\u009b31m\u202eevil\r\nrelayer 3: Active"
	f := newFake()
	f.PendingV.Proposals[0].Value = evil
	f.PendingV.Proposals[0].Kind = evil
	f.PendingV.Claims[0].Wallet = evil
	f.StatusV.Alarms = []string{evil}
	f.StatusV.Warnings = []string{evil}
	f.AlignmentV[0].Channel = evil
	f.IncidentsV[0].Values[evil] = evil
	f.Plan = func(op control.Op) (control.Plan, error) {
		return control.Plan{ID: "p1", Op: op, Summary: evil, Warnings: []string{evil}, Published: []string{evil},
			Calls:     []control.PlannedCall{{Chain: "Credits", Contract: "Gov", Method: "vote", Args: []string{evil}}},
			TypedData: []byte("{\"a\":\"\x1b[31m\"}"), ExpectedSigner: evil}, nil
	}
	f.Result = control.Result{Note: evil, Sent: []control.SentCall{{Contract: "Gov", Method: "vote", Outcome: "failed",
		Detail: evil}}}
	x := start(t, f, 80, 24)
	check := func() {
		t.Helper()
		for range 30 {
			for _, r := range x.a.View() {
				if r != '\n' && (r < 0x20 || r >= 0x7f && r < 0xa0 || r == '\u202e') {
					t.Fatalf("character %U drawn:\n%q", r, x.a.View())
				}
			}
			x.fits(80, 24)
			x.press("pgdown")
		}
	}
	for _, way := range [][]string{{"R"}, {"v"}, {"p"}, {"c"}, {"i"}, {"v", "down", "f"}} {
		x.press(way...)
		check()
		x.press("esc", "esc")
	}
}

func TestErrorsDoNotShowAddresses(t *testing.T) {
	f := newFake()
	f.StatusV.Unread = []string{`vault: Post "https://rpc.example/v2/s3cretkey": timeout`}
	x := start(t, f, 80, 24)
	if strings.Contains(x.all(), "s3cretkey") {
		t.Fatal("an address with a key is shown")
	}
}

func TestANarrowTerminal(t *testing.T) {
	f := newFake()
	x := start(t, f, 40, 12)
	for _, way := range [][]string{{}, {"R"}, {"v"}, {"p"}, {"m"}, {"c"}, {"i"}, {"a"}, {"?"}, {"a", "enter"},
		{"ctrl+p"}} {
		x.press(way...)
		x.fits(40, 12)
		for range 10 {
			x.press("pgdown")
			x.fits(40, 12)
		}
		x.press("esc", "esc")
	}
}

func TestLostConnection(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	x.has("relayer 3")
	f.statusErr = transportError()
	x.advance(31 * time.Second)
	x.has("CONNECTION LOST", "old, read 12:00:00 UTC", "relayer 3")
	x.press("v", "R")
	if f.pendingCalls != 0 {
		t.Fatal("read while lost")
	}
	x.press("esc", "m", "enter")
	x.has("blocked")
	if len(f.Prepared) != 0 {
		t.Fatal("prepared while lost")
	}
	x.press("esc")
	f.statusErr = nil
	x.advance(6 * time.Second)
	x.lacks("CONNECTION LOST", "old, read")
	x.press("m", "enter", "enter")
	if len(f.Prepared) != 1 {
		t.Fatal("not prepared after the connection came back")
	}
}

func TestAConfirmationWhileLostIsBlocked(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	x.press("m", "enter", "enter")
	f.statusErr = transportError()
	x.advance(31 * time.Second)
	x.yes()
	x.has("CONNECTION LOST", "blocked")
	if x.executed() != 0 {
		t.Fatal("executed while lost")
	}
}

func TestAListIsReadAgainAfterAnOperation(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	x.press("i", "a")
	x.typ("why")
	x.press("ctrl+s")
	x.typ("41")
	x.press("enter")
	if f.incidentsCalls != 2 {
		t.Fatal("incidents read", f.incidentsCalls)
	}
}

func TestAFailedStatusIsNotAskedAgainAtOnce(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	f.statusErr = errors.New("control: not now")
	x.press("ctrl+p", "y")
	before := f.statusCalls
	for range 10 {
		x.advance(time.Second)
	}
	if f.statusCalls != before {
		t.Fatal("asked", f.statusCalls-before, "times in 10 s")
	}
}

func TestATerminalTooSmallTakesNoAnswer(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	x.press("ctrl+p")
	x.send(tea.WindowSizeMsg{Width: 20, Height: 5})
	x.has("too small")
	x.fits(20, 5)
	x.press("y")
	if x.executed() != 0 {
		t.Fatal("confirmed on a screen that shows no plan")
	}
}

func TestPauseAgainAfterARefusedPause(t *testing.T) {
	f := newFake()
	f.prepareErr = errors.New("control: refused: nothing to pause")
	x := start(t, f, 80, 24)
	x.press("p", "p", "ctrl+s")
	x.has("not prepared", "nothing to pause")
	f.prepareErr = nil
	x.press("ctrl+p")
	x.has("proceed? [y/N]")
}

// I1: no key that asks for a plan confirms it, and neither does a y that was not meant for the question.
func TestAHeldOrRepeatedKeyDoesNotVote(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	x.press("v", "R", "y")
	if len(f.Prepared) != 0 {
		t.Fatal("y asks for a plan")
	}
	loading := x.hold("f")
	x.press("y", "y")
	x.run(loading)
	x.press("y")
	if x.executed() != 0 {
		t.Fatal("voted unread")
	}
	x.has("proceed? [y/N]", "not yet")
	// held: one repeat after another
	for range 100 {
		x.wait(30 * time.Millisecond)
		x.press("y")
	}
	if x.executed() != 0 {
		t.Fatal("a held key voted")
	}
	// read long enough, but another key just before
	x.wait(2 * time.Second)
	x.press("down")
	x.wait(100 * time.Millisecond)
	x.press("y")
	if x.executed() != 0 {
		t.Fatal("voted while the keys were not quiet")
	}
	x.wait(600 * time.Millisecond)
	x.press("y")
	if x.executed() != 1 {
		t.Fatal("not voted", x.view())
	}
}

// I2: the pause is tried whatever the interface thinks of the connection, and a read that ran out of time is not a
// lost one.
func TestThePauseIsNeverBlocked(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	f.statusErr = transportError()
	x.advance(31 * time.Second)
	x.has("CONNECTION LOST")
	x.press("ctrl+p")
	x.has("plan of pause")
	x.yes()
	if x.executed() != 1 {
		t.Fatal("the pause was not sent")
	}
	x.press("esc", "p", "p")
	x.has("Evidence")
	x.press("ctrl+s")
	x.yes()
	if x.executed() != 2 {
		t.Fatal("the pause of the form was not sent")
	}
}

func TestASlowReadIsNotALostConnection(t *testing.T) {
	deadline := errorsWrap("control: the relayer did not answer (it refuses another user)",
		&url.Error{Op: "Get", URL: "http://relayer/v1/status", Err: context.DeadlineExceeded})
	f := newFake()
	x := start(t, f, 80, 24)
	f.statusErr, f.alignErr = deadline, deadline
	x.advance(31 * time.Second)
	x.press("c")
	x.lacks("CONNECTION LOST")
	x.press("m", "enter", "enter")
	x.yes()
	if x.executed() != 1 {
		t.Fatal("blocked by a slow read")
	}
}

// I3: the emergency of the README, key by key.
func TestTheEmergencySequenceOfTheReadme(t *testing.T) {
	f := newFake()
	f.prepareErr = errors.New("control: no evidence: the watchdog finds no failure now")
	x := start(t, f, 80, 24)
	x.press("ctrl+p")
	f.prepareErr = nil
	x.typ("seen by hand")
	x.press("enter")
	x.has("proceed? [y/N]")
	x.yes()
	op, _ := f.LastOp()
	if op.Kind != "pause" || string(op.Evidence) != `"seen by hand"` || x.executed() != 1 {
		t.Fatalf("%+v %s %d\n%s", op, op.Evidence, x.executed(), x.view())
	}
}

// I4: the pause, the watchdog and the alarms are on every screen.
func TestEveryScreenSaysThePauseTheWatchdogAndTheAlarms(t *testing.T) {
	f := newFake()
	f.StatusV.Watchdog = "failing"
	f.StatusV.Pause = &control.PauseStatus{Level: "full"}
	f.StatusV.Vault.Paused = true
	f.StatusV.Alarms = []string{"cs-low", "watchdog-failure", "pause-polygon-missing:x"}
	for _, size := range [][2]int{{80, 24}, {40, 12}, {30, 10}} {
		x := start(t, f, size[0], size[1])
		for _, way := range [][]string{{}, {"v"}, {"p"}, {"m"}, {"c"}, {"i"}, {"a"}, {"?"}, {"a", "enter"}, {"ctrl+p"}} {
			x.press(way...)
			line := strings.Split(x.view(), "\n")[1]
			want := []string{"Token full", "vault", "watchdog failing", "alarms 3", "critical 2+"}
			if size[0] < 60 {
				want = []string{"full+vault", "wd fail", "al 3", "cr 2+"}
			}
			for _, w := range want {
				if !strings.Contains(line, w) {
					t.Fatalf("%v after %v lacks %q:\n%s", size, way, w, x.view())
				}
			}
			x.fits(size[0], size[1])
			x.press("esc", "esc")
		}
	}
	quiet := start(t, newFake(), 80, 24)
	quiet.has("pause: none", "watchdog ok", "alarms 1")
	quiet.lacks("critical 0")
}

func TestCriticalAlarmsAreFirstOnHome(t *testing.T) {
	f := newFake()
	f.StatusV.Alarms = []string{"cs-low", "watchdog-failure"}
	x := start(t, f, 80, 24)
	if v := x.view(); strings.Index(v, "! watchdog-failure") > strings.Index(v, "! cs-low") {
		t.Fatal(v)
	}
}

// I5: a failed paid read keeps the older lists under their own time.
func TestAFailedPaidReadDoesNotDateTheOldLists(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	x.press("v", "R")
	x.wait(5 * time.Hour)
	f.pendingErr = errors.New("control: not now")
	x.press("R")
	x.has("failed", "17:00:00", "old: below, the read of 12:00:00 UTC", "application 7")
	x.press("f")
	x.has("this list is old", "12:00:00 UTC")
}

func TestWhatWasNotReadIsAtTheTop(t *testing.T) {
	f := newFake()
	f.StatusV.Relayer, f.StatusV.NodeCS = nil, ""
	f.StatusV.Unread = []string{"Registry: timeout"}
	x := start(t, f, 80, 24)
	x.has("not read: Registry: timeout", "Registry was not read", "node wallet not read")
	x.lacks("no record of this node wallet")
}

func TestThePauseScreenSaysWhenTheIncidentsWereRead(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	x.press("p")
	x.seen("incidents read 12:00:00 UTC")
	x.press("esc")
	x.wait(time.Minute)
	f.incidentsErr = errors.New("control: not now")
	x.press("p")
	x.seen("incidents not read")
}

func TestOldAndOverdueStatusesSayWhen(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	x.wait(31 * time.Second)
	x.a.Update(tickMsg{}) // the read hangs
	x.wait(15 * time.Second)
	x.has("overdue")
	y := start(t, f, 80, 24)
	f.statusErr = transportError()
	y.advance(25 * time.Hour)
	y.has("old, read 2026-12-26 12:00 UTC")
}
