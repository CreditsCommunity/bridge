package scenarios

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// Mint takes the ids below the held vault view's next deposit id plus 256: a wave past it waits for the next view.
func TestAWavePastMintsWindowSaysSo(t *testing.T) {
	// the run of 2026-12-26: 240 deposits before the wave, the view of the hour's start holds none of them
	text := windowNote(240, 539, 0, 497_000)
	for _, want := range []string{"ids 240 to 539", "ends it at id 256", "284 of its 300", "hour 497000",
		"the next view"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in %q", want, text)
		}
	}
	// ids up to viewNext+255 are taken; the next one is the first that waits
	if text := windowNote(0, 255, 0, 1); text != "" {
		t.Error(text)
	}
	if text := windowNote(100, 356, 100, 1); !strings.Contains(text, "ends it at id 356: 1 of its 257") {
		t.Error(text)
	}
	// a wave wholly past the window waits as a whole
	if text := windowNote(600, 609, 100, 1); !strings.Contains(text, "10 of its 10") {
		t.Error(text)
	}
}

// mintContract embeds the adapter's interface: its field must not be named as the method Mint.
type mintContract = contracts.Mint

// viewless is Mint before the first vault view reached it, or with one.
type viewless struct {
	mintContract
	view cert.VaultValues
	err  error
}

func (m viewless) VaultView(context.Context) (cert.VaultValues, uint64, error) {
	return m.view, 7, m.err
}

// A cold first wave finds no view on Mint yet (run 51940500488): the genesis view takes the ids below 256.
func TestAWaveBeforeTheFirstVaultView(t *testing.T) {
	s := &stress{e: &harness.Env{Work: t.TempDir()}}
	wave := func(first, last uint64) []*customer {
		var out []*customer
		for id := first; id <= last; id++ {
			out = append(out, &customer{deposit: harness.Deposited{ID: id}})
		}
		return out
	}
	s.e.Ten.Mint = viewless{err: fmt.Errorf("vault view: %w", contracts.ErrNoRecord)}
	for _, c := range []struct {
		last uint64
		add  time.Duration
	}{{19, 0}, {256, windowWait}} {
		got, err := s.window(context.Background(), map[string]any{}, "w", wave(0, c.last))
		if err != nil || got != c.add {
			t.Error(c.last, got, err)
		}
	}
	s.e.Ten.Mint = viewless{err: errors.New("node unreachable")}
	if _, err := s.window(context.Background(), map[string]any{}, "w", wave(0, 1)); err == nil {
		t.Error("any other failure is one")
	}
}
