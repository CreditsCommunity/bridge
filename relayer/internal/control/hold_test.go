package control_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// fakeHolder is the node wallet's hold, without a node.
type fakeHolder struct {
	now     func() time.Time
	mu      sync.Mutex
	until   time.Time
	unknown []store.InFlight
}

func (h *fakeHolder) Hold(_ context.Context, d time.Duration) (time.Time, []store.InFlight, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.until = h.now().Add(d)
	return h.until, h.unknown, nil
}

func (h *fakeHolder) Release() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.until = time.Time{}
	return nil
}

func (h *fakeHolder) Held() (time.Time, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.until, h.now().Before(h.until)
}

func TestCtlRefusesToSendDuringAHold(t *testing.T) {
	t.Parallel()
	g := three(t)
	h := g.Nodes[0].holder
	p := g.prepare(t, control.Op{Kind: "wallet-hold"})
	if len(p.Calls) != 0 || !strings.Contains(p.Summary, "30m") {
		t.Fatalf("%+v", p)
	}
	r := g.do(t, control.Op{Kind: "wallet-hold", Value: "45m"})
	until, on := h.Held()
	if !on || !strings.Contains(r.Note, "the wallet is free until "+until.UTC().Format("15:04")) {
		t.Fatal(on, r.Note)
	}
	status, err := g.S.Status(ctx)
	must(t, err)
	if status.WalletHeldUntilMs != until.UnixMilli() {
		t.Fatal(status.WalletHeldUntilMs)
	}
	sent := g.sent(t)
	_, err = g.S.Prepare(ctx, control.Op{Kind: "set-signature-url", URL: "https://new.example/sig"})
	if err == nil || !strings.Contains(err.Error(), "wallet-release") {
		t.Fatal(err)
	}
	if g.sent(t) != sent {
		t.Fatal("sent during a hold")
	}
	// the emergency pause is still sent
	pause := g.prepare(t, control.Op{Kind: "pause", Contract: "token", Evidence: json.RawMessage(`{"why":"test"}`)})
	res, err := g.S.Execute(ctx, pause.ID, nil)
	must(t, err)
	if len(res.Sent) != 1 || res.Sent[0].Outcome != control.Sent || g.W.PauseState().Kind == 0 {
		t.Fatalf("%+v", res)
	}
	// a plan made before the hold is refused when it is run
	g.do(t, control.Op{Kind: "wallet-release"})
	if _, on := h.Held(); on {
		t.Fatal("still held")
	}
	before := g.prepare(t, control.Op{Kind: "set-signature-url", URL: "https://new.example/sig"})
	g.do(t, control.Op{Kind: "wallet-hold"})
	if _, err := g.S.Execute(ctx, before.ID, nil); err == nil || !strings.Contains(err.Error(), "wallet-release") {
		t.Fatal(err)
	}
}

// An unknown outcome is named and the hold stands; more than four hours is refused.
func TestCtlHoldSaysWhatIsUnknown(t *testing.T) {
	t.Parallel()
	g := three(t)
	h := g.Nodes[0].holder
	for _, v := range []string{"5h", "0s", "-1m", "soon"} {
		if _, err := g.S.Prepare(ctx, control.Op{Kind: "wallet-hold", Value: v}); err == nil {
			t.Fatal(v)
		}
	}
	h.unknown = []store.InFlight{{ID: 48, Method: "reportConditions"}}
	r := g.do(t, control.Op{Kind: "wallet-hold", Value: "1h"})
	if !strings.Contains(r.Note, "reportConditions") || !strings.Contains(r.Note, "48") {
		t.Fatal(r.Note)
	}
	if _, on := h.Held(); !on {
		t.Fatal("the hold does not stand")
	}
}
