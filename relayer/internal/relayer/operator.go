package relayer

import (
	"context"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/links"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// byOperator is the API as ctl and the console reach it: its paid reads are the operator's, which have a share of the
// day's budget of their own (contracts.OperatorShare).
type byOperator struct{ api control.API }

func (o byOperator) Status(ctx context.Context) (control.Status, error) {
	return o.api.Status(contracts.Operator(ctx))
}

func (o byOperator) Pending(ctx context.Context) (control.Pending, error) {
	return o.api.Pending(contracts.Operator(ctx))
}

func (o byOperator) Alignment(ctx context.Context) ([]loops.Alignment, error) {
	return o.api.Alignment(contracts.Operator(ctx))
}

func (o byOperator) Incidents(ctx context.Context) ([]loops.Incident, error) {
	return o.api.Incidents(contracts.Operator(ctx))
}

func (o byOperator) Links(ctx context.Context, target string) (links.Report, error) {
	return o.api.Links(contracts.Operator(ctx), target)
}

func (o byOperator) Prepare(ctx context.Context, op control.Op) (control.Plan, error) {
	return o.api.Prepare(contracts.Operator(ctx), op)
}

func (o byOperator) Execute(ctx context.Context, planID string, walletSig []byte) (control.Result, error) {
	return o.api.Execute(contracts.Operator(ctx), planID, walletSig)
}
