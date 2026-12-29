package scenarios

import (
	"slices"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// The relayers stopped so that a claim needs every one left, the rotated one among them.
func TestSpares(t *testing.T) {
	for _, c := range []struct {
		n, keep, need int
		want          []int
	}{
		{7, 1, 4, []int{4, 5, 6}},
		{7, 6, 4, []int{3, 4, 5}},
		{7, 4, 4, []int{3, 5, 6}},
	} {
		if got := spares(c.n, c.keep, c.need); !slices.Equal(got, c.want) {
			t.Fatalf("spares(%d, %d, %d) = %v, want %v", c.n, c.keep, c.need, got, c.want)
		}
	}
}

func TestSaysRestart(t *testing.T) {
	const now = "every contract and the vault hold the signing key 0xab of the record: set " +
		"polygon.signer_key_file to its file and restart now"
	const later = "the signing key 0xab of the record is not the one in use, which goes on for now; not held yet by " +
		"vault. relayer ctl status says when to restart with it"
	if !saysRestart([]string{"something else", now}) {
		t.Fatal("not seen")
	}
	if saysRestart([]string{later}) || saysRestart(nil) {
		t.Fatal("seen")
	}
}

// Neither a lost store nor a conflict: in the status published after the restart, and in what was logged since.
func TestNoLoss(t *testing.T) {
	good := publish.Status{Watchdog: "ok", AtMs: 20}
	if err := noLoss(good, []byte(`{"msg":"relayer running"}`)); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"conflict alarm": noLoss(publish.Status{Alarms: []string{"cert-conflict"}}, nil),
		"lost alarm":     noLoss(publish.Status{Alarms: []string{"store-lost"}}, nil),
		"conflict log":   noLoss(good, []byte(`{"level":"ERROR","msg":"alarm cert-conflict"}`)),
		"lost log":       noLoss(good, []byte(`{"level":"ERROR","msg":"alarm store-lost"}`)),
	} {
		if err == nil {
			t.Fatal(name, "passed")
		}
	}
}

// A status says something of the run that started after before only if it was written after it, with the restart
// checks passed.
func TestRestarted(t *testing.T) {
	if !restarted(publish.Status{Watchdog: "ok", AtMs: 20}, 10) {
		t.Fatal("a good status")
	}
	for name, s := range map[string]publish.Status{
		"of the run before": {Watchdog: "ok", AtMs: 10},
		"unchecked":         {Watchdog: "ok", AtMs: 20, Alarms: []string{"restart-unchecked"}},
		"watchdog":          {Watchdog: "unknown", AtMs: 20},
		"first wave":        {Watchdog: "ok", AtMs: 20, Phase: "first wave"},
	} {
		if restarted(s, 10) {
			t.Fatal(name, "taken")
		}
	}
}
