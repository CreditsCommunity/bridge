package relayer_test

import (
	"context"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/control/controltest"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

// marked records whether each call carried the operator's mark.
type marked struct {
	controltest.Fake
	seen []bool
}

func (m *marked) note(ctx context.Context) { m.seen = append(m.seen, contracts.IsOperator(ctx)) }
func (m *marked) Status(ctx context.Context) (control.Status, error) {
	m.note(ctx)
	return control.Status{}, nil
}
func (m *marked) Pending(ctx context.Context) (control.Pending, error) {
	m.note(ctx)
	return control.Pending{}, nil
}
func (m *marked) Alignment(ctx context.Context) ([]loops.Alignment, error) {
	m.note(ctx)
	return nil, nil
}
func (m *marked) Incidents(ctx context.Context) ([]loops.Incident, error) {
	m.note(ctx)
	return nil, nil
}
func (m *marked) Prepare(ctx context.Context, _ control.Op) (control.Plan, error) {
	m.note(ctx)
	return control.Plan{}, nil
}
func (m *marked) Execute(ctx context.Context, _ string, _ []byte) (control.Result, error) {
	m.note(ctx)
	return control.Result{}, nil
}

// What comes through control.API, from ctl or the console, is the operator's: its paid reads have a share of their own.
func TestControlCallsAreTheOperators(t *testing.T) {
	m := &marked{}
	api := relayer.ByOperator(m)
	api.Status(ctx)
	api.Pending(ctx)
	api.Alignment(ctx)
	api.Incidents(ctx)
	api.Prepare(ctx, control.Op{})
	api.Execute(ctx, "", nil)
	if len(m.seen) != 6 {
		t.Fatal(m.seen)
	}
	for i, ok := range m.seen {
		if !ok {
			t.Fatal("call", i, "is not marked")
		}
	}
}
