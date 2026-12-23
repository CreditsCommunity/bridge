package loops_test

// A check that answers "not yet" blocks every signature: status.json and the log say which and since when.

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// notYetMint is a Mint whose records the watchdog cannot finish reading.
type notYetMint struct{ wdMint }

func (m notYetMint) Window(ctx context.Context) (contracts.Window, error) {
	w, err := m.wdMint.Window(ctx)
	w.MintedAbove++ // one id to read
	return w, err
}

func (m notYetMint) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	if calledBy(".checkMints") {
		return contracts.MintRecord{}, loops.ErrNotYet
	}
	return m.wdMint.MintRecord(ctx, id)
}

func TestWaitingCheckIsNamed(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.W.Deposit(user(1), 10*usd, 0)
	c.finalize()
	e := c.Envs[0]
	e.L.Ten.Mint = notYetMint{e.L.Ten.Mint}
	var out bytes.Buffer
	e.L.Log = slog.New(slog.NewTextHandler(&out, nil))
	lines := func() int {
		n := strings.Count(out.String(), "watchdog: waiting")
		out.Reset()
		return n
	}
	c.jump(t, 20*time.Second)
	watch(t, e)
	if e.L.WatchdogOK || len(e.L.Waits) != 1 || e.L.Waits[0].Check != "mints" || e.L.Waits[0].SinceMs == 0 ||
		e.L.Waits[0].Why == "" {
		t.Fatalf("%v %+v", e.L.WatchdogOK, e.L.Waits)
	}
	s, ok, err := e.Pub.GetStatus()
	must(t, err)
	if !ok || len(s.Waits) != 1 || s.Waits[0] != loops.Published(e.L.Waits)[0] {
		t.Fatal(ok, s.Waits)
	}
	if !strings.Contains(out.String(), "check=mints") {
		t.Fatal(out.String())
	}
	if n := lines(); n != 1 {
		t.Fatal(n, "lines at the change")
	}
}

func TestWaitingCheckIsLoggedOnChangeAndOnceAMinute(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.W.Deposit(user(1), 10*usd, 0)
	c.finalize()
	e := c.Envs[0]
	var out bytes.Buffer
	e.L.Log = slog.New(slog.NewTextHandler(&out, nil))
	e.L.Ten.Mint = notYetMint{e.L.Ten.Mint}
	var logged []int
	for range 8 { // every 20 s for 2 min 20 s
		c.jump(t, 20*time.Second)
		watch(t, e)
		logged = append(logged, strings.Count(out.String(), "watchdog: waiting"))
		out.Reset()
	}
	if logged[0] != 1 || logged[1] != 0 || logged[2] != 0 || logged[3] != 1 {
		t.Fatal(logged)
	}
}
