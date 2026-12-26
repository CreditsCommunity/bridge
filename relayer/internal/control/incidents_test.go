package control_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// incident is a world whose watchdog holds a false Custody record of burn 0.
func incident(t *testing.T) *rig {
	t.Helper()
	g := newRig(t, sim.Options{Relayers: 3, Founders: 3}, 3)
	g.run(t, 2)
	funded(t, g)
	id, err := g.W.BurnForEvm(user(1), 10_000_000, common.HexToAddress("0x00000000000000000000000000000000000000a1"))
	must(t, err)
	b, _, err := g.W.Token(0).Burn(ctx, id)
	must(t, err)
	f, err := cert.NewBurn(id, b.Kind, b.From, common.HexToAddress("0x9999999999999999999999999999999999999999"),
		b.Amount, b.CreditsTo, b.Fallback)
	must(t, err)
	if _, err := g.W.Custody(0).Relay(ctx, g.W.Sign(f, 0, 1, 2)); err != nil {
		t.Fatalf("%v (%s)", err, g.W.LastRefusal())
	}
	g.run(t, 4)
	return g
}

func acceptOp(check string, id uint64) control.Op {
	return control.Op{Kind: "accept-incident", Check: check, ID: id, Reason: "colluders removed"}
}

func TestAcceptIncidentShowsAndKeeps(t *testing.T) {
	t.Parallel()
	g := incident(t)
	p := g.prepare(t, acceptOp("burn-record-differs", 0))
	shown := p.Summary + strings.Join(p.Warnings, " ")
	for _, want := range []string{"9999999999999999999999999999999999999999", "first seen", "signs again if nothing else fails"} {
		if !strings.Contains(strings.ToLower(shown), strings.ToLower(want)) {
			t.Fatal(want, "not in", shown)
		}
	}
	sent := g.sent(t)
	r, err := g.S.Execute(ctx, p.ID, nil)
	must(t, err)
	if len(r.Sent) != 1 || r.Sent[0].Outcome != control.Sent || g.sent(t) != sent {
		t.Fatalf("%+v", r)
	}
	g.run(t, 2)
	st, err := g.S.Status(ctx)
	must(t, err)
	if st.Watchdog != "ok" || len(st.Incidents) != 1 || st.Incidents[0].Reason != "colluders removed" {
		t.Fatalf("%s %+v %v", st.Watchdog, st.Incidents, st.Alarms)
	}
	list, err := g.S.Incidents(ctx)
	must(t, err)
	if len(list) != 1 || !list[0].Accepted {
		t.Fatalf("%+v", list)
	}
	g.do(t, control.Op{Kind: "undo-incident", Check: "burn-record-differs"})
	g.run(t, 4)
	st, err = g.S.Status(ctx)
	must(t, err)
	if st.Watchdog == "ok" || len(st.Incidents) != 0 {
		t.Fatalf("%s %+v", st.Watchdog, st.Incidents)
	}
}

func TestAcceptIncidentRefused(t *testing.T) {
	t.Parallel()
	g := incident(t)
	for _, check := range []string{"i1", "unbonded"} {
		if _, err := g.S.Prepare(ctx, acceptOp(check, 0)); err == nil || !strings.Contains(err.Error(), "refused") {
			t.Fatal(check, err)
		}
	}
	if _, err := g.S.Prepare(ctx, acceptOp("burn-record-differs", 7)); err == nil {
		t.Fatal("an id that is not listed")
	}
	op := acceptOp("burn-record-differs", 0)
	op.Reason = " "
	if _, err := g.S.Prepare(ctx, op); err == nil {
		t.Fatal("no reason")
	}

	// the finding changes between plan and execution
	p := g.prepare(t, acceptOp("burn-record-differs", 0))
	raw, ok, err := g.Nodes[0].st.Report("watchdog/ledger")
	must(t, err)
	var ledger map[string]json.RawMessage
	if !ok || json.Unmarshal(raw, &ledger) != nil {
		t.Fatal("no ledger")
	}
	ledger["badBurns"] = json.RawMessage(`{"0":"something else"}`)
	raw, err = json.Marshal(ledger)
	must(t, err)
	must(t, g.Nodes[0].st.PutReport("watchdog/ledger", raw))
	// without the run of the guard of the other commands: its watchdog writes the ledger anew
	if _, err := g.S.Service.Execute(ctx, p.ID, nil); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatal(err)
	}
	list, err := g.S.Incidents(ctx)
	must(t, err)
	if len(list) != 1 || list[0].Accepted {
		t.Fatalf("%+v", list)
	}
}
