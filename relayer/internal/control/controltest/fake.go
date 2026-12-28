// Package controltest is a fake of control.API for the CLI's tests.
package controltest

import (
	"context"
	"errors"
	"sync"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/links"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// Executed is one call of Execute.
type Executed struct {
	PlanID string
	Sig    []byte
}

// Fake answers what its fields hold and records what it is asked.
type Fake struct {
	StatusV    control.Status
	PendingV   control.Pending
	AlignmentV []loops.Alignment
	IncidentsV []loops.Incident
	LinksV     links.Report
	LinksAsked string
	// Plan answers Prepare; nil gives a plan with the op and ID "p1".
	Plan    func(control.Op) (control.Plan, error)
	Result  control.Result
	ExecErr error

	mu       sync.Mutex
	Prepared []control.Op
	Executed []Executed
}

var _ control.API = (*Fake)(nil)

func (f *Fake) Status(context.Context) (control.Status, error)       { return f.StatusV, nil }
func (f *Fake) Pending(context.Context) (control.Pending, error)     { return f.PendingV, nil }
func (f *Fake) Alignment(context.Context) ([]loops.Alignment, error) { return f.AlignmentV, nil }

func (f *Fake) Incidents(context.Context) ([]loops.Incident, error) { return f.IncidentsV, nil }

func (f *Fake) Links(_ context.Context, target string) (links.Report, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.LinksAsked = target
	return f.LinksV, nil
}

func (f *Fake) Prepare(_ context.Context, op control.Op) (control.Plan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Prepared = append(f.Prepared, op)
	if f.Plan != nil {
		return f.Plan(op)
	}
	return control.Plan{ID: "p1", Op: op, Summary: "plan of " + op.Kind}, nil
}

func (f *Fake) Execute(_ context.Context, id string, sig []byte) (control.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Executed = append(f.Executed, Executed{id, sig})
	if f.ExecErr != nil {
		return control.Result{}, f.ExecErr
	}
	return f.Result, nil
}

// LastOp is the last op prepared.
func (f *Fake) LastOp() (control.Op, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.Prepared) == 0 {
		return control.Op{}, errors.New("nothing prepared")
	}
	return f.Prepared[len(f.Prepared)-1], nil
}
