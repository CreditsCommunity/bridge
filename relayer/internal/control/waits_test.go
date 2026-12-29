package control_test

import (
	"context"
	"math/big"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

// waiting is a running relayer whose watchdog has a check that waits.
type waiting struct {
	*relayer.Relayer
	why string
}

func (w waiting) ControlEnv() *loops.Env {
	e := w.Relayer.ControlEnv()
	e.WatchdogOK, e.Waits = false, []loops.Wait{{Check: "mints", SinceMs: 1_700_000_000_000, Why: w.why}}
	return e
}

// status gives why a check waits; a source whose URL holds a key appears by its host only.
func TestStatusNamesTheWaitingCheck(t *testing.T) {
	t.Parallel()
	const key = "SECRETAPIKEY0123456789"
	src, err := evm.DialSource("http://127.0.0.1:1/v2/" + key + "?key=" + key)
	must(t, err)
	_, unreachable := src.BalanceAt(context.Background(), [20]byte{}, big.NewInt(1))
	if unreachable == nil {
		t.Fatal("something answers on port 1")
	}
	g := three(t)
	st, err := control.NewService(waiting{g.Nodes[0].r, unreachable.Error()}, control.Options{}).Status(ctx)
	must(t, err)
	text := marshal(t, st)
	if len(st.Waits) != 1 || st.Waits[0].Check != "mints" || !strings.Contains(text, "127.0.0.1:1") ||
		strings.Contains(text, key) {
		t.Fatal(text)
	}
}
