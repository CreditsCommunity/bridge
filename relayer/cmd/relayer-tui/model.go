package main

// The interface reads the relayer as the web console does: the status at most every 30 s, the channels every 5
// minutes and only while they are looked at, and what is pending, which is read with paid calls, only when asked and at
// most once in 10 minutes.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

const (
	statusLife    = 30 * time.Second
	alignmentLife = 5 * time.Minute
	incidentsLife = 30 * time.Second
	paidEvery     = 10 * time.Minute
	retryEvery    = 5 * time.Second
	readLimit     = 2 * time.Minute
	overdueAfter  = 10 * time.Second
	// a y answers a question that has been on the screen for this long, after this long without a key
	readBeforeYes = time.Second
	quietBeforeY  = 500 * time.Millisecond
)

type options struct {
	now      func() time.Time
	tick     func() tea.Cmd // nil: no clock of its own
	typedDir string         // where the typed data of the Polygon wallet is written
}

type tickMsg struct{}

// reading is the last answer of one kind of read.
type reading[T any] struct {
	value T
	err   error
	ok    bool      // value holds an answer
	at    time.Time // when the read of value began
	began time.Time // when the last read began
	busy  bool
	// gen counts the operations that have run; seen is gen when the read of value began
	gen, seen int
}

func (r *reading[T]) stale() bool { return r.seen != r.gen }

type answered[T any] struct {
	value T
	err   error
	began time.Time
	gen   int
}

// ask starts a read unless one is under way.
func ask[T any](a *app, r *reading[T], f func(context.Context) (T, error)) tea.Cmd {
	if r.busy {
		return nil
	}
	r.busy, r.began = true, a.o.now()
	began, gen := r.began, r.gen
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), readLimit)
		defer cancel()
		v, err := f(ctx)
		return answered[T]{v, err, began, gen}
	}
}

// take keeps an answer; a failed read keeps what was read before.
func take[T any](r *reading[T], m answered[T]) {
	r.busy, r.err = false, m.err
	if m.err == nil {
		r.value, r.ok, r.at, r.seen = m.value, true, m.began, m.gen
	}
}

// due asks again when the answer is older than life, or an operation has run since.
func due[T any](a *app, r *reading[T], life time.Duration) bool {
	return r.began.IsZero() || r.stale() && r.err == nil || a.o.now().Sub(r.began) >= life
}

type screen interface {
	title() string
	// draw writes the body.
	draw(a *app, p *page)
	// prompt is what stays under the body, whatever is scrolled.
	prompt(a *app, p *page)
	keys(a *app) []string
	key(a *app, k tea.KeyMsg) tea.Cmd
	view() *viewport
}

// viewport is how far a screen is scrolled.
type viewport struct {
	off int
	// follow brings the selected line into view at the next layout
	follow bool
}

func (v *viewport) view() *viewport { return v }

type app struct {
	api   control.API
	o     options
	w, h  int
	stack []screen
	flash string

	status    reading[control.Status]
	alignment reading[[]loops.Alignment]
	incidents reading[[]loops.Incident]
	pending   reading[control.Pending]
	// lost is set while the relayer does not answer: what is shown is old, and no action but the pause is taken.
	lost bool
	// lastKey is when a key came last, prevKey the one before it: an answer is taken only from a quiet keyboard.
	lastKey, prevKey time.Time
	// running counts the plans being executed.
	running int
}

func newApp(api control.API, o options) *app {
	if o.now == nil {
		o.now = time.Now
	}
	a := &app{api: api, o: o, w: 80, h: 24}
	a.stack = []screen{&homeScreen{}}
	return a
}

// transport says that err is of the way to the relayer and not an answer of it: then nothing is known of what was
// asked. The client gives an answer of the relayer as a plain error, and wraps what went wrong on the way.
func transport(err error) bool {
	return err != nil && (errors.Unwrap(err) != nil || strings.HasPrefix(err.Error(), "control: the relayer answered "))
}

// lostBy says that a read shows the connection lost. One that ran out of its own time does not: the relayer is only
// slow, and takes commands all the same.
func lostBy(err error) bool { return transport(err) && !errors.Is(err, context.DeadlineExceeded) }

func (a *app) readStatus() tea.Cmd    { return ask(a, &a.status, a.api.Status) }
func (a *app) readAlignment() tea.Cmd { return ask(a, &a.alignment, a.api.Alignment) }
func (a *app) readIncidents() tea.Cmd { return ask(a, &a.incidents, a.api.Incidents) }

// readPaid reads what is pending, which costs CS: only on the operator's key.
func (a *app) readPaid() tea.Cmd {
	switch {
	case a.lost:
		a.flash = "no connection: nothing can be read"
	case a.pending.busy:
		a.flash = "the paid read is under way"
	case !a.pending.began.IsZero() && a.o.now().Sub(a.pending.began) < paidEvery:
		a.flash = "a paid read at most once in 10 minutes: the next in " +
			(paidEvery - a.o.now().Sub(a.pending.began)).Round(time.Second).String()
	default:
		return ask(a, &a.pending, a.api.Pending)
	}
	return nil
}

// forget marks all that was read as older than an operation.
func (a *app) forget() {
	a.status.gen++
	a.alignment.gen++
	a.incidents.gen++
	a.pending.gen++
}

func (a *app) clockTick() tea.Cmd {
	if a.o.tick == nil {
		return nil
	}
	return a.o.tick()
}

func (a *app) Init() tea.Cmd { return tea.Batch(a.readStatus(), a.clockTick()) }

func (a *app) top() screen { return a.stack[len(a.stack)-1] }

func (a *app) push(s screen) { a.stack = append(a.stack, s) }

func (a *app) pop() {
	if len(a.stack) > 1 {
		a.stack = a.stack[:len(a.stack)-1]
	}
}

func (a *app) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		a.w, a.h = m.Width, m.Height
		// the plans are wrapped anew: they are read again
		for _, s := range a.stack {
			if p, ok := s.(*planScreen); ok {
				p.upto, p.seen, p.askedAt = 0, false, time.Time{}
			}
		}
	case tickMsg:
		life := statusLife
		if a.lost {
			life = retryEvery
		}
		var read tea.Cmd
		if due(a, &a.status, life) {
			read = a.readStatus()
		}
		for _, s := range a.stack {
			if p, ok := s.(*planScreen); ok && (p.stage == stageSigning || p.stage == stageConfirming) && p.expired(a) {
				p.stage = stageExpired
			}
		}
		cmd = tea.Batch(read, a.clockTick())
	case answered[control.Status]:
		take(&a.status, m)
		if !errors.Is(m.err, context.DeadlineExceeded) {
			a.lost = transport(m.err)
		}
		if !a.lost && m.err == nil && a.status.stale() {
			cmd = a.readStatus()
		}
	case answered[[]loops.Alignment]:
		take(&a.alignment, m)
		a.lost = a.lost || lostBy(m.err)
	case answered[[]loops.Incident]:
		take(&a.incidents, m)
		a.lost = a.lost || lostBy(m.err)
	case answered[control.Pending]:
		take(&a.pending, m)
		a.lost = a.lost || lostBy(m.err)
	case planMsg:
		cmd = m.to.planned(a, m)
	case resultMsg:
		cmd = m.to.executedWith(a, m)
	case tea.KeyMsg:
		a.prevKey, a.lastKey = a.lastKey, a.o.now()
		cmd = a.key(m)
	}
	a.settle()
	return a, cmd
}

// tooSmall is a terminal that cannot show a plan and its question: nothing is asked or answered there.
func (a *app) tooSmall() bool { return a.w < 30 || a.h < 10 }

// reread reads again the lists of the open screens, after an operation.
func (a *app) reread() (cmds []tea.Cmd) {
	for _, s := range a.stack {
		switch s.(type) {
		case *channelsScreen:
			cmds = append(cmds, a.readAlignment())
		case *incidentsScreen, *pauseScreen:
			cmds = append(cmds, a.readIncidents())
		}
	}
	return cmds
}

func (a *app) key(k tea.KeyMsg) tea.Cmd {
	switch {
	case a.tooSmall() && k.String() != "ctrl+c":
		return nil
	case k.Paste:
		// a paste is text for a field and never a key of the interface
		if t, ok := a.top().(typing); ok && t.takesText() {
			return a.top().key(a, k)
		}
		return nil
	case k.String() == "ctrl+c":
		return tea.Quit
	case k.String() == "ctrl+p":
		return a.emergency()
	}
	a.flash = ""
	v := a.top().view()
	switch k.String() {
	case "pgdown":
		v.off += a.pageStep()
		return nil
	case "pgup":
		v.off -= a.pageStep()
		return nil
	}
	return a.top().key(a, k)
}

// typing is a screen with fields: letters are text there.
type typing interface{ takesText() bool }

func (a *app) pageStep() int {
	_, _, _, room := a.layout()
	return max(room-1, 1)
}

// emergency is the one key of the pause: the plan of a pause of Token and the vault, from any screen.
func (a *app) emergency() tea.Cmd {
	a.flash = ""
	if p, ok := a.top().(*planScreen); ok && p.op.Kind == "pause" &&
		(p.stage == stagePreparing || p.stage == stageSigning || p.stage == stageConfirming) {
		a.flash = "the plan of the pause is on the screen"
		return nil
	}
	return a.prepare(control.Op{Kind: "pause", Contract: "all"}, true)
}

// blocked refuses an operation while the connection is lost. The pause is always tried: a socket that does not answer
// says so at once.
func (a *app) blocked(kind string) bool {
	if !a.lost || kind == "pause" {
		return false
	}
	a.flash = "blocked: no connection to the relayer"
	return true
}

// prepare opens the plan of op.
func (a *app) prepare(op control.Op, emergency bool) tea.Cmd {
	if a.blocked(op.Kind) {
		return nil
	}
	s := newPlan(op, emergency)
	a.push(s)
	api := a.api
	return func() tea.Msg {
		// no limit of time: a resend reads a call for each certificate
		plan, err := api.Prepare(context.Background(), op)
		return planMsg{s, plan, err}
	}
}

// ---- layout ------------------------------------------------------------------------------------

func (a *app) header() (head []string) {
	left := "Relayer: " + a.top().title()
	right := ""
	overdue := a.status.busy && a.o.now().Sub(a.status.began) > overdueAfter
	switch {
	case a.status.ok && overdue:
		right = "read " + clock(a.status.at) + ", overdue"
	case a.status.ok:
		right = "read " + clock(a.status.at)
	case overdue:
		right = "status overdue"
	}
	if gap := a.w - ansi.StringWidth(left) - ansi.StringWidth(right); gap > 0 && right != "" {
		head = []string{stTitle.Render(left) + strings.Repeat(" ", gap) + stDim.Render(right)}
	} else {
		head = []string{stTitle.Render(ansi.Truncate(left, a.w, "…"))}
	}
	if a.status.ok {
		head = append(head, a.stateLine())
	}
	p := &page{width: a.w}
	switch {
	case a.lost:
		since := "nothing read yet"
		if a.status.ok {
			when := clock(a.status.at)
			if a.status.at.UTC().Format(time.DateOnly) != a.o.now().UTC().Format(time.DateOnly) {
				when = at(a.status.at.UnixMilli())
			}
			since = "old, read " + when
		}
		p.put(&stBad, "", "", "CONNECTION LOST: "+since+"; actions blocked but the pause")
		if a.status.err != nil {
			p.put(&stDim, "", "", ansi.Truncate(shown(a.status.err.Error()), a.w, "…"))
		}
	case a.status.err != nil:
		p.put(&stBad, "", "", ansi.Truncate("status not read: "+shown(a.status.err.Error()), a.w, "…"))
	}
	return append(head, p.lines...)
}

// stateLine is on every screen: the pauses, the watchdog and how many alarms there are.
func (a *app) stateLine() string {
	s := a.status.value
	var paused []string
	if s.Pause != nil && s.Pause.Level != "none" {
		paused = append(paused, clean(s.Pause.Level))
	}
	token := len(paused) == 1
	vault := s.Vault != nil && s.Vault.Paused
	state := "none"
	if s.Pause == nil || s.Vault == nil {
		state = "not read"
	}
	long, short := state, state
	if token {
		long, short = "Token "+paused[0], paused[0]
	}
	if vault {
		if token {
			long, short = long+", vault", short+"+vault"
		} else {
			long, short = "vault", "vault"
		}
	}
	crit := 0
	for _, name := range s.Alarms {
		if critical(name) {
			crit++
		}
	}
	dog, briefly := clean(s.Watchdog), clean(s.Watchdog)
	if briefly == "failing" {
		briefly = "fail"
	}
	// the status gives no alarm's level: some are critical only in some cases, so the count is a least one, and
	// none counted is not said to be none
	most, few := "", ""
	if crit > 0 {
		most, few = fmt.Sprintf(", critical %d+", crit), fmt.Sprintf("|cr %d+", crit)
	}
	line := fmt.Sprintf("pause: %s | watchdog %s | alarms %d%s", long, dog, len(s.Alarms), most)
	if ansi.StringWidth(line) > a.w {
		line = fmt.Sprintf("P %s|wd %s|al %d%s", short, briefly, len(s.Alarms), few)
	}
	if ansi.StringWidth(line) > a.w {
		line = strings.TrimPrefix(line, "P ") // the narrowest: the label goes, never a number
	}
	style := stDim
	if token || vault || s.Watchdog == "failing" || crit > 0 {
		style = stBad
	}
	return style.Render(ansi.Truncate(line, a.w, "…"))
}

// footer is the keys of the screen; the pause comes first, so that it is never cut.
func (a *app) footer() []string {
	p := &page{width: a.w}
	line := "[ctrl+p] PAUSE"
	for _, k := range a.top().keys(a) {
		if ansi.StringWidth(line)+2+ansi.StringWidth(k) > a.w {
			p.lines = append(p.lines, stDim.Render(ansi.Truncate(line, a.w, "…")))
			line = k
			continue
		}
		line += "  " + k
	}
	p.lines = append(p.lines, stDim.Render(ansi.Truncate(line, a.w, "…")))
	return p.lines[:min(len(p.lines), 3)]
}

// layout gives the lines above the body, the body, the lines under it and the room of the body.
func (a *app) layout() (head []string, body *page, foot []string, room int) {
	head = a.header()
	body = &page{width: a.w, at: -1}
	a.top().draw(a, body)
	under := &page{width: a.w, at: -1}
	a.top().prompt(a, under)
	foot = under.lines
	if a.flash != "" {
		f := &page{width: a.w}
		f.put(&stWarn, "", "", shown(a.flash))
		foot = append(foot, f.lines[:min(len(f.lines), 3)]...)
	}
	foot = append(foot, a.footer()...)
	return head, body, foot, max(a.h-len(head)-len(foot), 1)
}

// seer is a screen that wants to know that its body has been shown, all of it.
type seer interface{ saw(from, to, of int) }

// settle keeps the scroll within the body, after whatever changed it.
func (a *app) settle() {
	_, body, _, room := a.layout()
	v := a.top().view()
	if v.follow && body.at >= 0 {
		if body.at < v.off {
			v.off = body.at
		}
		if body.at >= v.off+room {
			v.off = body.at - room + 1
		}
	}
	v.follow = false
	v.off = max(min(v.off, len(body.lines)-room), 0)
	if s, ok := a.top().(seer); ok {
		to := v.off + room
		if to < len(body.lines) {
			to-- // the last line says how many more there are
		}
		s.saw(v.off, min(to, len(body.lines)), len(body.lines))
	}
}

func (a *app) View() string {
	if a.tooSmall() {
		p := &page{width: max(a.w, 1)}
		p.say("too small: 30x10 at least. ctrl+c quits")
		return strings.Join(p.lines[:min(len(p.lines), max(a.h, 1))], "\n")
	}
	head, body, foot, room := a.layout()
	off := max(min(a.top().view().off, len(body.lines)-room), 0)
	lines := body.lines[off:min(off+room, len(body.lines))]
	out := append(append([]string{}, head...), lines...)
	for range room - len(lines) {
		out = append(out, "")
	}
	if more := len(body.lines) - off - len(lines); more > 0 && len(out) > len(head) {
		out[len(out)-1] = stDim.Render(ansi.Truncate(fmt.Sprintf("-- %d more lines: pgdn --", more+1), a.w, ""))
	}
	out = append(out, foot...)
	if s, ok := a.top().(*planScreen); ok && s.stage == stageConfirming && s.seen && s.askedAt.IsZero() {
		s.askedAt = a.o.now() // the question is drawn
	}
	return strings.Join(out[:min(len(out), max(a.h, 1))], "\n")
}
