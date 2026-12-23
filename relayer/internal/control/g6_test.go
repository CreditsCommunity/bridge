package control_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// The vault's unpause lets claims be paid: it shows what the watchdog fails for, again when it runs, and is signed all
// the same.
func TestVaultUnpauseShowsTheFailingChecks(t *testing.T) {
	t.Parallel()
	g := three(t)
	exchanged(t, g)
	g.do(t, pauseAll())
	g.run(t, 2)
	vault := control.Op{Kind: "unpause", Contract: "vault"}
	if p := g.prepare(t, vault); warned(p, "watchdog") {
		t.Fatal("a warning with a healthy watchdog", p.Warnings)
	}
	g.W.ForceShortfall()
	g.run(t, 3)
	if p := g.prepare(t, vault); !warned(p, "shortfalls") {
		t.Fatal(p.Warnings)
	}
	// asked again when it runs: the watchdog of that moment has not completed
	s, a := g.altered()
	p, err := s.Prepare(ctx, vault)
	must(t, err)
	a.change = func(e *loops.Env) { e.NoVerdict() }
	r, err := s.Execute(ctx, p.ID, nil)
	must(t, err)
	outcome(t, r, 0, "vault", control.Published, "")
	if !strings.Contains(r.Note, "did not complete") {
		t.Fatalf("%+v", r)
	}
}

func TestAcceptFabricatedSlashSaysSigningStaysStopped(t *testing.T) {
	t.Parallel()
	g := three(t)
	must(t, g.Nodes[0].st.PutReport("watchdog/ledger", []byte(`{"badSlash":{"1":"no record"}}`)))
	p := g.prepare(t, acceptOp("fabricated-slash", 1))
	for _, want := range []string{"unbonded", "leave", "does not restart"} {
		if !warned(p, want) {
			t.Fatal(want, p.Warnings)
		}
	}
	if strings.Contains(p.Summary, "signs again") {
		t.Fatal(p.Summary)
	}
}

// reserveList is Bonds with one executed reserve list: entry 0 paid, entry 1 open, entry 2 more than the free reserve.
type reserveList struct {
	contracts.Bonds
	sent *[]int
}

func (reserveList) Reserve(context.Context) (contracts.ReserveState, error) {
	return contracts.ReserveState{Payouts: []contracts.ReservePayout{{ProposalID: 7, Paid: 1, Entries: 3}}}, nil
}

func (r reserveList) PayReserve(_ context.Context, id uint64, index int) error {
	*r.sent = append(*r.sent, index)
	switch index {
	case 0:
		return &contracts.CallError{Prefix: "state", Message: "state: payout"}
	case 2:
		return &contracts.CallError{Prefix: "state", Message: "state: reserve"}
	}
	return nil
}

func TestPayReserveSendsEveryEntry(t *testing.T) {
	t.Parallel()
	g := three(t)
	s, a := g.altered()
	sent := &[]int{}
	a.change = func(e *loops.Env) { e.Ten.Bonds = reserveList{e.Ten.Bonds, sent} }
	if _, err := s.Prepare(ctx, control.Op{Kind: "pay-reserve", ID: 8}); err == nil {
		t.Fatal("a list that is not there")
	}
	p, err := s.Prepare(ctx, control.Op{Kind: "pay-reserve", ID: 7})
	must(t, err)
	wants(t, p, "Bonds.payReserve", "Bonds.payReserve", "Bonds.payReserve")
	if !strings.Contains(p.Summary, "1 of 3") {
		t.Fatal(p.Summary)
	}
	r, err := s.Execute(ctx, p.ID, nil)
	must(t, err)
	if !slices.Equal(*sent, []int{0, 1, 2}) {
		t.Fatal(*sent)
	}
	outcome(t, r, 0, "Bonds", control.Refused, "already paid")
	outcome(t, r, 1, "Bonds", control.Sent, "")
	outcome(t, r, 2, "Bonds", control.Refused, "state: reserve")
	if !strings.Contains(r.Note, "entry 2") || r.Refusal == nil || r.Refusal.Message != "state: reserve" {
		t.Fatal(marshalled(r))
	}
}

func marshalled(v any) string { b, _ := json.Marshal(v); return string(b) }
