package main

import (
	"context"
	"io"
	"strings"
	"testing"
)

// A wrong call of a command of the running network fails before anything is read or sent.
func TestLiveUsage(t *testing.T) {
	for _, args := range [][]string{
		{"live"},
		{"live", "-dir", "/nonexistent"},
		{"live", "-dir", "/nonexistent", "fund"},
		{"live", "-dir", "/nonexistent", "fund", "notakey"},
		{"live", "-dir", "/nonexistent", "deposit", "11111111111111111111111111111112"},
		{"live", "-dir", "/nonexistent", "deposit", "11111111111111111111111111111112", "1e3"},
		{"live", "-dir", "/nonexistent", "claim", "x"},
		{"live", "-dir", "/nonexistent", "deposit", "11111111111111111111111111111112", "0"},
		{"live", "-dir", "/nonexistent", "fund", "11111111111111111111111111111112", "0"},
		{"live", "-dir", "/nonexistent", "send"},
		{"live", "-dir", "/nonexistent", "orders", "1"},
	} {
		err := command(context.Background(), args, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Errorf("%v: %v", args, err)
		}
	}
	// the usage text says what AMOUNT is and whom a claim pays
	for _, want := range []string{"before the bridge's fee", "needs no key", "orders ", "conversion is over"} {
		if !strings.Contains(liveUsage, want) {
			t.Errorf("the usage text does not say %q", want)
		}
	}
	// without a running network, status fails
	if err := command(context.Background(), []string{"live", "-dir", t.TempDir(), "status"}, io.Discard); err == nil {
		t.Error("status of no network passed")
	}
}
