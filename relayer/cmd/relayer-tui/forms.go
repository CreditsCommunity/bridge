package main

// The forms are the console's (console.FormOf), and the operation is made of them as the console makes it
// (console.OpOf). What differs here: a file is named by its path, a pause may take a reason typed in place (the
// evidence ctl would make of a file with that text), and lock-bond, which the console leaves to the command line.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/CreditsCommunity/bridge/relayer/internal/console"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

// maxInput bounds each file, as of relayer ctl.
const maxInput = 64 << 10

func formOf(kind string) (console.Form, bool) {
	if kind == "lock-bond" {
		return console.Form{Op: kind, Title: "Lock the bond", Button: "Prepare locking"}, true
	}
	f, ok := console.FormOf(kind)
	if ok && kind == "pause" {
		contracts := f.Fields[slices.IndexFunc(f.Fields, func(x console.Field) bool { return x.Name == "contract" })]
		f.Fields = []console.Field{
			{Name: "source", Label: "Evidence", Type: "select", Options: []string{"auto", "reason", "file"}},
			{Name: "reason", Label: "Reason (with \"reason\"): published as the evidence", Type: "text"},
			{Name: "evidence", Label: "Evidence file (with \"file\"): its path", Type: "file"},
			contracts,
		}
	}
	return f, ok
}

// operations are every operation there is, as the list of all of them shows it.
func operations() (out []console.Form) {
	for _, kind := range append(console.Operations(), "lock-bond") {
		f, _ := formOf(kind)
		out = append(out, f)
	}
	return out
}

func newInput() textinput.Model {
	in := textinput.New()
	in.Prompt = "  "
	in.CharLimit = maxInput
	in.Cursor.SetMode(cursor.CursorStatic)
	// ctrl+v would read the clipboard through other programs; the terminal's own paste works
	in.KeyMap.Paste = key.NewBinding(key.WithDisabled())
	in.Focus()
	return in
}

type field struct {
	console.Field
	input textinput.Model // of text and file
	pick  int             // of select
	on    bool            // of check
}

type formScreen struct {
	viewport
	form   console.Form
	fields []*field
	focus  int // of the fields that are asked for
	why    string
}

// open opens the form of kind, with fixed values; an operation that asks nothing is prepared at once.
func (a *app) open(kind string, fixed map[string]string) tea.Cmd {
	if a.blocked(kind) {
		return nil
	}
	f, ok := formOf(kind)
	if !ok {
		a.flash = "no form for " + kind
		return nil
	}
	if len(f.Fields) == 0 {
		return a.prepare(control.Op{Kind: kind}, false)
	}
	a.push(newFormScreen(f, fixed))
	return nil
}

func newFormScreen(f console.Form, fixed map[string]string) *formScreen {
	s := &formScreen{form: f}
	for _, x := range f.Fields {
		fd := &field{Field: x, input: newInput()}
		if v, ok := fixed[x.Name]; ok {
			fd.Type, fd.Value = "hidden", v
		}
		s.fields = append(s.fields, fd)
	}
	return s
}

// asked are the fields the operator fills in.
func (s *formScreen) asked() (out []*field) {
	for _, f := range s.fields {
		if f.Type != "hidden" {
			out = append(out, f)
		}
	}
	return out
}

func (s *formScreen) title() string { return s.form.Title }
func (*formScreen) takesText() bool { return true }
func (*formScreen) keys(*app) []string {
	return []string{"[tab] next field", "[left/right] choose", "[space] tick", "[ctrl+s] prepare", "[esc] back"}
}

func (s *formScreen) prompt(_ *app, p *page) {
	if s.why != "" {
		p.put(&stBad, "", "", shown(s.why))
	}
}

func (s *formScreen) draw(a *app, p *page) {
	if s.form.Note != "" {
		p.say("%s", s.form.Note)
	}
	focused := s.asked()[s.focus]
	for _, f := range s.fields {
		if f.Type == "hidden" {
			p.say("%s: %s", f.Name, f.Value)
			continue
		}
		p.item(f == focused, "%s", f.Label)
		switch f.Type {
		case "select":
			v := f.Options[f.pick]
			if v == "" {
				v = "(choose)"
			}
			p.detail("< %s >", v)
		case "check":
			box := "[ ] no"
			if f.on {
				box = "[x] yes"
			}
			p.detail("%s", box)
		default:
			f.input.Width = max(a.w-6, 10)
			p.lines = append(p.lines, f.input.View())
		}
		if f == focused {
			p.at = len(p.lines) - 1
		}
	}
}

func (s *formScreen) key(a *app, k tea.KeyMsg) tea.Cmd {
	asked := s.asked()
	f := asked[s.focus]
	move := func(d int) {
		s.focus = (s.focus + d + len(asked)) % len(asked)
		s.follow = true
	}
	if !k.Paste {
		switch k.String() {
		case "esc":
			a.pop()
			return nil
		case "tab", "down":
			move(1)
			return nil
		case "shift+tab", "up":
			move(-1)
			return nil
		case "ctrl+s":
			return s.submit(a)
		case "enter":
			// the reason of a pause is all it needs: enter must not wander on to the file
			reason := s.form.Op == "pause" && f.Name == "reason" && strings.TrimSpace(f.input.Value()) != ""
			if reason || s.focus == len(asked)-1 {
				return s.submit(a)
			}
			move(1)
			return nil
		}
	}
	s.follow = true
	switch f.Type {
	case "select":
		switch k.String() {
		case "right", " ":
			f.pick = (f.pick + 1) % len(f.Options)
		case "left":
			f.pick = (f.pick + len(f.Options) - 1) % len(f.Options)
		}
	case "check":
		if s := k.String(); s == " " || s == "x" {
			f.on = !f.on
		}
	default:
		f.input, _ = f.input.Update(k)
	}
	return nil
}

func readInput(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxInput+1))
	if err == nil && len(data) > maxInput {
		err = fmt.Errorf("%s holds more than %d bytes", path, maxInput)
	}
	return data, err
}

// op is the operation of the form as it is filled in.
func (s *formScreen) op() (control.Op, error) {
	if s.form.Op == "lock-bond" {
		return control.Op{Kind: s.form.Op}, nil
	}
	fields, files := map[string]string{}, map[string][]byte{}
	reason := ""
	for _, f := range s.fields {
		switch f.Type {
		case "hidden":
			fields[f.Name] = f.Value
		case "select":
			fields[f.Name] = f.Options[f.pick]
		case "check":
			if f.on {
				fields[f.Name] = "true"
			}
		case "file":
			path := strings.TrimSpace(f.input.Value())
			if path == "" {
				continue
			}
			data, err := readInput(path)
			if err != nil {
				return control.Op{}, err
			}
			files[f.Name] = data
		default:
			v := strings.TrimSpace(f.input.Value())
			switch {
			case s.form.Op == "pause" && f.Name == "reason":
				reason = v
				continue
			case f.Name == "new-key" && v != "": // as ctl: the relayer reads it from its own directory
				abs, err := filepath.Abs(v)
				if err != nil {
					return control.Op{}, err
				}
				v = abs
			}
			fields[f.Name] = v
		}
	}
	if s.form.Op == "pause" {
		switch {
		case fields["source"] != "reason":
			if reason != "" {
				return control.Op{}, errors.New("a reason is written: choose \"reason\" as the evidence")
			}
		case reason == "":
			return control.Op{}, errors.New("write the reason")
		case files["evidence"] != nil:
			return control.Op{}, errors.New("a file is given: choose \"file\" as the evidence")
		default:
			fields["source"], files["evidence"] = "file", []byte(reason)
		}
	}
	return console.OpOf(s.form.Op, fields, files)
}

func (s *formScreen) submit(a *app) tea.Cmd {
	op, err := s.op()
	if err != nil {
		s.why = err.Error()
		return nil
	}
	s.why = ""
	return a.prepare(op, false)
}

// ---- every operation ---------------------------------------------------------------------------

type opsScreen struct {
	list
	filter string
}

func (*opsScreen) title() string      { return "All operations" }
func (*opsScreen) takesText() bool    { return true }
func (*opsScreen) prompt(*app, *page) {}
func (*opsScreen) keys(*app) []string {
	return []string{"type to search", "[enter] open", "[esc] back"}
}

// found are the operations of the filter, the one of that very name first.
func (s *opsScreen) found() (out []console.Form) {
	want := strings.ToLower(s.filter)
	for _, f := range operations() {
		if strings.Contains(f.Op, want) || strings.Contains(strings.ToLower(f.Title), want) {
			if f.Op == want {
				out = append([]console.Form{f}, out...)
				continue
			}
			out = append(out, f)
		}
	}
	return out
}

func (s *opsScreen) draw(_ *app, p *page) {
	p.say("search: %s_", s.filter)
	found := s.found()
	if len(found) == 0 {
		p.say("nothing of that name")
	}
	for i, f := range found {
		p.item(s.sel == i, "%s (%s)", f.Title, f.Op)
	}
}

func (s *opsScreen) key(a *app, k tea.KeyMsg) tea.Cmd {
	found := s.found()
	switch {
	case k.Type == tea.KeyRunes || k.Type == tea.KeySpace:
		s.filter += clean(string(k.Runes))
		s.sel, s.off = 0, 0
	case k.String() == "backspace":
		if r := []rune(s.filter); len(r) > 0 {
			s.filter = string(r[:len(r)-1])
			s.sel, s.off = 0, 0
		}
	case k.String() == "esc":
		a.pop()
	case k.String() == "enter":
		if s.sel < len(found) {
			return a.open(found[s.sel].Op, nil)
		}
	default:
		s.move(k, len(found))
	}
	return nil
}
