package control

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// Incidents implements API.
func (s *Service) Incidents(context.Context) (out []loops.Incident, err error) {
	err = s.host.Locked(func() error {
		out, err = loops.Incidents(s.host.ControlEnv())
		return err
	})
	return out, err
}

// acceptedIncidents are those with an acceptance, standing or not.
func acceptedIncidents(e *loops.Env) ([]loops.Incident, error) {
	list, err := loops.Incidents(e)
	return slices.DeleteFunc(list, func(i loops.Incident) bool { return i.AcceptedAtMs == 0 }), err
}

// local is a plan of one change of this relayer's store: nothing is sent to a chain.
func (p *prepared) local(method string, do func(*loops.Env) error) {
	op := p.plan.Op
	p.call(inPipeline, "store", method, op.Check, strconv.FormatUint(op.ID, 10))
	c := p.plan.Calls[len(p.plan.Calls)-1]
	p.run = func(_ context.Context, x *exec) error {
		x.send(c, func() (string, error) { return "kept in this relayer's store", do(x.e) })
		return nil
	}
}

func (s *Service) acceptIncident(_ context.Context, e *loops.Env, p *prepared) error {
	op := p.plan.Op
	found, err := loops.FindIncident(e, op.Check, op.ID)
	switch {
	case err != nil:
		return fmt.Errorf("control: refused: %w", err)
	case found.Blocked != "":
		return fmt.Errorf("control: refused: %s", found.Blocked)
	case strings.TrimSpace(op.Reason) == "":
		return errors.New("control: give the reason with --reason")
	}
	p.plan.Summary = fmt.Sprintf("accept incident %s %d: this relayer signs again if nothing else fails", op.Check,
		op.ID)
	if op.Check == "fabricated-slash" {
		p.plan.Summary = fmt.Sprintf("accept incident %s %d", op.Check, op.ID)
		p.warn("signing does not restart: the slashed member stays in Bonds' copy without a bond, so `unbonded` keeps " +
			"failing and cannot be accepted; the way out is the member's own leave")
	}
	keys := make([]string, 0, len(found.Values))
	for k := range found.Values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		p.warn("%s: %s", k, found.Values[k])
	}
	if found.FirstSeenMs != 0 {
		p.warn("first seen %s", when(found.FirstSeenMs))
	}
	p.warn("no pause ends by this; a change of the finding, or another one, fails the check again")
	p.verdict = func(_ context.Context, e *loops.Env) error {
		now, err := loops.FindIncident(e, op.Check, op.ID)
		if err != nil || now.Blocked != "" || now.Hash != found.Hash {
			return errors.Join(errors.New("control: refused: the finding changed since the plan: prepare it again"), err)
		}
		return nil
	}
	p.local("accept-incident", func(e *loops.Env) error { return loops.AcceptIncident(e, found, op.Reason) })
	return nil
}

func (s *Service) undoIncident(_ context.Context, e *loops.Env, p *prepared) error {
	op := p.plan.Op
	list, err := acceptedIncidents(e)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	if !slices.ContainsFunc(list, func(i loops.Incident) bool { return i.Check == op.Check && i.ID == op.ID }) {
		return fmt.Errorf("control: %s %d was not accepted", op.Check, op.ID)
	}
	p.plan.Summary = fmt.Sprintf("take back the acceptance of %s %d: the check fails for it again", op.Check, op.ID)
	p.local("undo-incident", func(e *loops.Env) error { return loops.UnacceptIncident(e, op.Check, op.ID) })
	return nil
}
