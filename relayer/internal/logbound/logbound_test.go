package logbound

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

var errWaited = errors.New("waited")

func TestOnlyTheTextOfAnErrorIsCut(t *testing.T) {
	var out bytes.Buffer
	var errs []error
	for i := range 1000 {
		errs = append(errs, fmt.Errorf("error %d: %w", i, errWaited))
	}
	err := errors.Join(errs...)
	log := slog.New(Handler(slog.NewJSONHandler(&out, nil))).With("step", "x")
	log.Error("step failed", "error", err)
	s := out.String()
	if len(s) > TextBytes+512 || !strings.Contains(s, "error 0:") || !strings.Contains(s, " more errors") ||
		!strings.Contains(s, `"step":"x"`) {
		t.Fatal(len(s), s)
	}
	out.Reset()
	log.With("error", err).Info("kept with the logger")
	if out.Len() > TextBytes+512 {
		t.Fatal("an attribute of the logger is not cut", out.Len())
	}
	out.Reset()
	log.Error("step failed", "error", err)
	s = out.String()
	if !errors.Is(err, errWaited) || len(err.Error()) < 10_000 {
		t.Fatal("the error changed")
	}
	kept := strings.Count(s, `\n`)
	if !strings.Contains(s, fmt.Sprintf("(%d more errors)", 1000-kept)) {
		t.Fatal(kept, s[len(s)-100:])
	}
}

func TestCut(t *testing.T) {
	for _, s := range []string{"", "short", strings.Repeat("a", TextBytes)} {
		if Cut(s) != s {
			t.Fatal(len(s))
		}
	}
	one := "a" + strings.Repeat("é", TextBytes) // the bound falls inside a rune
	got := Cut(one)
	if len(got) > TextBytes+64 || !strings.Contains(got, "bytes left out") || strings.ContainsRune(got, '�') ||
		!strings.HasPrefix(one, got[:strings.Index(got, " (")]) {
		t.Fatal(len(got))
	}
}
