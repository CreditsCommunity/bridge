package sim

import (
	"context"
	"math"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// Rewards as an identity calls it.

type rewardsView struct{ contractView }

var _ contracts.Rewards = (*rewardsView)(nil)

// Rewards is CsUsdcRewards as identity i calls it.
func (w *World) Rewards(i int) contracts.Rewards {
	return &rewardsView{contractView{w, i, cert.TargetRewards}}
}

func (v *rewardsView) read(fn func(m *rewardsModel)) {
	defer v.lock()()
	fn(v.w.rewards())
}

func (v *rewardsView) CloseAccounting(_ context.Context, epoch uint64) (out string, err error) {
	p, err := longArg(epoch)
	if err != nil {
		return "", err
	}
	defer v.lock()()
	err = v.send("closeAccounting", []*general.Variant{p}, func(c *callCtx, x model) {
		m := x.(*rewardsModel)
		budget := m.beginBudget(c)
		if !m.linked {
			throw("state", "closed")
		}
		out = "more"
		if m.close(c, epoch, budget) {
			out = "done"
		}
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

func (v *rewardsView) Accounting(_ context.Context, epoch uint64) (out contracts.Accounting, err error) {
	v.read(func(m *rewardsModel) {
		out = contracts.Accounting{Epoch: epoch, Closed: m.closed[epoch]}
		if ep := m.eps[epoch]; ep != nil {
			out.Sources = uint8(ep.sources)
		}
		if int64(epoch) == m.planEpoch {
			out.Parts, out.Eligible = uint64(m.emitted), uint64(m.eligibleN)
		}
	})
	return out, nil
}

func (v *rewardsView) Payout(_ context.Context, epoch uint64, part uint32) (out string, ok bool, err error) {
	v.read(func(m *rewardsModel) {
		if epoch > math.MaxInt64 || int64(epoch) != m.planEpoch || int(part) >= m.emitted {
			return
		}
		out, ok = m.payoutFact(int(part)).Payload, true
	})
	return out, ok, nil
}

func (v *rewardsView) Flag(_ context.Context, node [32]byte, reason uint8) (out contracts.Flag, err error) {
	v.read(func(m *rewardsModel) { out = m.flags.get(node, reason) })
	return out, nil
}
