package main

// A model driven by keys, with a fake relayer and a clock of the test's own.

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/control/controltest"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

var t0 = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

// lostError is what control.Client gives when nothing answers at the socket.
var lostError = &url.Error{Op: "Get", URL: "http://relayer/v1/status",
	Err: &net.OpError{Op: "dial", Net: "unix", Err: errors.New("connection refused")}}

func transportError() error {
	return errorsWrap("control: the relayer did not answer (it refuses another user)", lostError)
}

type fake struct {
	*controltest.Fake
	mu                                                    sync.Mutex
	statusErr, execErr, prepareErr                        error
	pendingErr, incidentsErr, alignErr                    error
	statusCalls, pendingCalls, alignCalls, incidentsCalls int
}

func (f *fake) Status(ctx context.Context) (control.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusCalls++
	v, _ := f.Fake.Status(ctx)
	return v, f.statusErr
}

func (f *fake) Pending(ctx context.Context) (control.Pending, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pendingCalls++
	v, _ := f.Fake.Pending(ctx)
	return v, f.pendingErr
}

func (f *fake) Alignment(ctx context.Context) ([]loops.Alignment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.alignCalls++
	return f.Fake.Alignment(ctx)
}

func (f *fake) Incidents(ctx context.Context) ([]loops.Incident, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.incidentsCalls++
	v, _ := f.Fake.Incidents(ctx)
	return v, f.incidentsErr
}

func (f *fake) Prepare(ctx context.Context, op control.Op) (control.Plan, error) {
	f.mu.Lock()
	err := f.prepareErr
	f.mu.Unlock()
	p, perr := f.Fake.Prepare(ctx, op)
	if err != nil {
		return control.Plan{}, err
	}
	return p, perr
}

func (f *fake) Execute(ctx context.Context, id string, sig []byte) (control.Result, error) {
	r, _ := f.Fake.Execute(ctx, id, sig)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.execErr != nil {
		return control.Result{}, f.execErr
	}
	return r, nil
}

type harness struct {
	t    *testing.T
	f    *fake
	a    *app
	now  time.Time
	quit bool
}

func newFake() *fake {
	return &fake{Fake: &controltest.Fake{StatusV: sampleStatus(), PendingV: samplePending(),
		AlignmentV: []loops.Alignment{{Channel: "burns", Source: "Token", Target: "Custody", SourceCounter: 9,
			TargetCounter: 7, Lag: 2, Missing: []string{"8", "9"}}},
		IncidentsV: []loops.Incident{{Check: "burn-record-differs", ID: 41, Values: map[string]string{"found": "5"}}}}}
}

func sampleStatus() control.Status {
	admitted := true
	return control.Status{
		Relayer:  &control.RelayerStatus{ID: 3, Status: "Active", Version: "v1", VersionAdmitted: true},
		Build:    control.BuildStatus{Version: "v1", Admitted: &admitted},
		Watchdog: "ok", Alarms: []string{"cs-low"}, NodeCS: "12.5", SubmitterPOL: "3.0", WalletPOL: "1.0",
		Bond:  &control.BondStatus{BondCS: "1000000", Locked: true, Clear: "none", SlashID: -1},
		Pause: &control.PauseStatus{Level: "none"},
		Vault: &control.VaultStatus{UserUsdc: "100", Cap: "20000", DailyCap: "3000"},
	}
}

func samplePending() control.Pending {
	return control.Pending{
		Applications: []control.Application{{ID: 7, VoteEndMs: t0.Add(48 * time.Hour).UnixMilli(), NeedRelayers: 2,
			NeedTotal: 3, YesRelayers: 1, YesTotal: 1}},
		Proposals: []control.Proposal{{ID: 12, Kind: "cap", Value: "30000|6000", Status: "open", Yes: 2, No: 1,
			VotingEndMs: t0.Add(72 * time.Hour).UnixMilli()}},
		Claims: []control.ClaimToDeliver{{Wallet: "Wa11et", CS: "4.5"}},
	}
}

func start(t *testing.T, f *fake, w, h int) *harness {
	t.Helper()
	x := &harness{t: t, f: f, now: t0}
	// a short path: it is shown whole on one line of the screen
	dir, err := os.MkdirTemp("", "d")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	x.a = newApp(f, options{now: func() time.Time { return x.now }, typedDir: dir})
	x.send(tea.WindowSizeMsg{Width: w, Height: h})
	x.run(x.a.Init())
	return x
}

// run executes a command and feeds what it gives back into the model.
func (x *harness) run(cmd tea.Cmd) {
	x.t.Helper()
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case nil:
	case tea.BatchMsg:
		for _, c := range msg {
			x.run(c)
		}
	case tea.QuitMsg:
		x.quit = true
	default:
		x.send(msg)
	}
}

func (x *harness) send(msg tea.Msg) {
	x.t.Helper()
	_, cmd := x.a.Update(msg)
	x.a.View() // as bubbletea does: a question is asked once it is drawn
	x.run(cmd)
}

var named = map[string]tea.KeyType{"enter": tea.KeyEnter, "esc": tea.KeyEsc, "up": tea.KeyUp, "down": tea.KeyDown,
	"left": tea.KeyLeft, "right": tea.KeyRight, "tab": tea.KeyTab, "shift+tab": tea.KeyShiftTab, "ctrl+p": tea.KeyCtrlP,
	"ctrl+c": tea.KeyCtrlC, "pgdown": tea.KeyPgDown, "pgup": tea.KeyPgUp, "space": tea.KeySpace,
	"end": tea.KeyEnd, "backspace": tea.KeyBackspace, "ctrl+s": tea.KeyCtrlS}

func keyOf(k string) tea.KeyMsg {
	if t, ok := named[k]; ok {
		if t == tea.KeySpace {
			return tea.KeyMsg{Type: t, Runes: []rune(" ")}
		}
		return tea.KeyMsg{Type: t}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

// press sends keys one by one, running what each asks for.
func (x *harness) press(keys ...string) {
	x.t.Helper()
	for _, k := range keys {
		x.send(keyOf(k))
	}
}

// hold presses a key and keeps its command unrun: what it asked of the relayer is still on the way.
func (x *harness) hold(k string) tea.Cmd {
	_, cmd := x.a.Update(keyOf(k))
	x.a.View()
	return cmd
}

func (x *harness) typ(s string) {
	x.t.Helper()
	for _, r := range s {
		if r == ' ' {
			x.press("space")
			continue
		}
		x.press(string(r))
	}
}

func (x *harness) paste(s string) {
	x.t.Helper()
	x.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s), Paste: true})
}

func (x *harness) advance(d time.Duration) {
	x.t.Helper()
	x.now = x.now.Add(d)
	x.send(tickMsg{})
}

func (x *harness) view() string { return ansi.Strip(x.a.View()) }

// flat is the view with its wrapping undone, to find a sentence.
func (x *harness) flat() string { return strings.Join(strings.Fields(x.view()), " ") }

func (x *harness) has(parts ...string) {
	x.t.Helper()
	for _, p := range parts {
		if !strings.Contains(x.flat(), p) {
			x.t.Fatalf("the screen lacks %q:\n%s", p, x.view())
		}
	}
}

func (x *harness) lacks(parts ...string) {
	x.t.Helper()
	for _, p := range parts {
		if strings.Contains(x.flat(), p) {
			x.t.Fatalf("the screen has %q:\n%s", p, x.view())
		}
	}
}

// all scrolls the screen to its end and gives all that was shown, flat.
func (x *harness) all() string {
	x.t.Helper()
	out := x.flat()
	for range 40 {
		x.press("pgdown")
		out += " " + x.flat()
	}
	return out
}

func (x *harness) seen(parts ...string) {
	x.t.Helper()
	all := x.all()
	for _, p := range parts {
		if !strings.Contains(all, p) {
			x.t.Fatalf("nothing shown has %q:\n%s", p, all)
		}
	}
}

func (x *harness) fits(w, h int) {
	x.t.Helper()
	lines := strings.Split(x.a.View(), "\n")
	if len(lines) > h {
		x.t.Fatalf("%d lines for %d:\n%s", len(lines), h, x.view())
	}
	for _, l := range lines {
		if ansi.StringWidth(l) > w {
			x.t.Fatalf("a line of %d for %d: %q", ansi.StringWidth(l), w, l)
		}
	}
}

func (x *harness) executed() int { return len(x.f.Executed) }

func sizeOf(w, h int) tea.WindowSizeMsg { return tea.WindowSizeMsg{Width: w, Height: h} }

// executedCount reads the fake's record while its server may still write it.
func (f *fake) executedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.Executed)
}

// wait lets time pass without the clock's message.
func (x *harness) wait(d time.Duration) { x.now = x.now.Add(d) }

// yes answers y once the question has been read a while and the keyboard is quiet.
func (x *harness) yes() {
	x.t.Helper()
	x.wait(2 * time.Second)
	x.press("y")
}
