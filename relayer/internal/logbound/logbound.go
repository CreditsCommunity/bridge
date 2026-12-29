// Package logbound keeps a failure that repeats from filling the log: the lines of one alarm are bounded in a cycle,
// and the text of a long error is cut. Only the log is concerned: what is raised and what an error is stay whole.
package logbound

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	// Lines is how many lines one alarm name writes in a cycle.
	Lines = 20
	// TextBytes is how much of an error's text is written.
	TextBytes = 4096
)

type written struct {
	n, left  int
	critical bool // a critical line was written
}

// Alarms bounds the lines of the alarms of one cycle. Its zero value is ready.
type Alarms struct {
	mu sync.Mutex
	m  map[string]*written
}

// Take says whether to write the line of a raise of name. Past the bound a critical raise is still written when none
// was yet, so that uncritical ones do not hide it.
func (a *Alarms) Take(name string, critical bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	w := a.m[name]
	if w == nil {
		if a.m == nil {
			a.m = map[string]*written{}
		}
		w = &written{}
		a.m[name] = w
	}
	if w.n < Lines || critical && !w.critical {
		w.n++
		w.critical = w.critical || critical
		return true
	}
	w.left++
	return false
}

// Next says in one line for each name what was left out, and starts the bound again.
func (a *Alarms) Next(log *slog.Logger) {
	if a == nil {
		return
	}
	a.mu.Lock()
	m := a.m
	a.m = nil
	a.mu.Unlock()
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if w := m[name]; w.left > 0 {
			log.Warn("alarm lines left out", "alarm", name, "left", w.left)
		}
	}
}

// Cut is s, or what of it is written when it is longer than TextBytes: whole lines, which for a joined error are its
// errors, and how many are left out.
func Cut(s string) string {
	if len(s) <= TextBytes {
		return s
	}
	if i := strings.LastIndexByte(s[:TextBytes+1], '\n'); i > 0 {
		return fmt.Sprintf("%s\n(%d more errors)", s[:i], strings.Count(s[i:], "\n"))
	}
	i := TextBytes
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return fmt.Sprintf("%s (%d bytes left out)", s[:i], len(s)-i)
}

// Handler is h with the errors it is given cut as Cut does.
func Handler(h slog.Handler) slog.Handler { return handler{h} }

type handler struct{ slog.Handler }

func cut(a slog.Attr) (slog.Attr, bool) {
	var s string
	switch v := a.Value.Resolve(); v.Kind() {
	case slog.KindAny:
		err, ok := v.Any().(error)
		if !ok {
			return a, false
		}
		s = err.Error()
	case slog.KindString:
		if a.Key != "error" && a.Key != "details" {
			return a, false
		}
		s = v.String()
	default:
		return a, false
	}
	if len(s) <= TextBytes {
		return a, false
	}
	return slog.String(a.Key, Cut(s)), true
}

func (h handler) Handle(ctx context.Context, r slog.Record) error {
	attrs, changed := make([]slog.Attr, 0, r.NumAttrs()), false
	r.Attrs(func(a slog.Attr) bool {
		b, c := cut(a)
		attrs, changed = append(attrs, b), changed || c
		return true
	})
	if changed {
		r = slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
		r.AddAttrs(attrs...)
	}
	return h.Handler.Handle(ctx, r)
}

func (h handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	out := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		out[i], _ = cut(a)
	}
	return handler{h.Handler.WithAttrs(out)}
}

func (h handler) WithGroup(name string) slog.Handler { return handler{h.Handler.WithGroup(name)} }
