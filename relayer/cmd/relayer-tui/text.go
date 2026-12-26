package main

// Everything drawn that comes from the relayer is cleaned first: much of it is text of the chain or of peers.

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Styles only add to what the words say: with NO_COLOR, or where colour is not read, nothing is lost.
var (
	stTitle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#005f87", Dark: "#5fd7ff"})
	stDim   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#6c6c6c", Dark: "#8a8a8a"})
	stWarn  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#af5f00", Dark: "#ffaf00"})
	stBad   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#af0000", Dark: "#ff5f5f"})
	stSel   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#005f87", Dark: "#5fd7ff"})
)

// clean takes the control and format characters out of text that may come from outside, as relayer ctl does, so that
// it cannot move the cursor, set the title, hide what follows or pose as a line of its own.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, s)
}

// addresses are those in a text, as an error of an RPC carries it: the path of one may hold an API key.
var addresses = regexp.MustCompile(`(?i)\b(?:https?|wss?)://[^\s"'<>,]+`)

// shown is a text of a status or of an error: cleaned and without addresses. A plan is shown with clean alone, whole.
func shown(s string) string { return addresses.ReplaceAllString(clean(s), "(address hidden)") }

// page is the lines of a screen, wrapped to the width.
type page struct {
	width int
	lines []string
	// at is the line of the selected item, -1 when there is none.
	at int
}

// put adds text, which is already clean, wrapped; what does not fit the first line is indented.
func (p *page) put(style *lipgloss.Style, first, rest, text string) {
	room := max(p.width-max(len(first), len(rest)), 1)
	wrapped := ansi.Hardwrap(ansi.Wrap(text, room, ""), room, true)
	for i, l := range strings.Split(wrapped, "\n") {
		if style != nil {
			l = style.Render(l)
		}
		prefix := first
		if i > 0 {
			prefix = rest
		}
		p.lines = append(p.lines, ansi.Truncate(prefix+l, p.width, ""))
	}
}

func (p *page) say(format string, a ...any) { p.put(nil, "", "  ", shown(fmt.Sprintf(format, a...))) }
func (p *page) detail(format string, a ...any) {
	p.put(nil, "  ", "    ", shown(fmt.Sprintf(format, a...)))
}
func (p *page) warn(format string, a ...any) {
	p.put(&stWarn, "", "  ", shown(fmt.Sprintf(format, a...)))
}
func (p *page) head(title string) {
	if len(p.lines) > 0 {
		p.lines = append(p.lines, "")
	}
	p.put(&stTitle, "", "", title)
}

// item starts a line that can be selected.
func (p *page) item(selected bool, format string, a ...any) {
	mark, style := "  ", (*lipgloss.Style)(nil)
	if selected {
		mark, style, p.at = "> ", &stSel, len(p.lines)
	}
	p.put(style, mark, "    ", shown(fmt.Sprintf(format, a...)))
}

func at(ms int64) string {
	if ms == 0 {
		return "-"
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 MST")
}

func clock(t time.Time) string { return t.UTC().Format("15:04:05 MST") }

// notSent is a request that never left: no relayer was reached.
type notSent struct{ err error }

func (e notSent) Error() string { return e.err.Error() }

// criticalAlarms are the alarms counted as critical.
var criticalAlarms = map[string]bool{}
