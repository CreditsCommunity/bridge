package loops

// What a leave would give up: Rewards splits an epoch's pot among the members of its copy at the close (spec 5.9.4),
// so a member that leaves after the end of an epoch and before its close gets nothing for it, nor do its delegators.
// Once closed, the Payout parts are fixed and Exchange pays them whoever has left since.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/period"
)

// EpochAtStake is the ended epoch whose share a leave would give up now: the last ended one, not closed, of a member
// of Rewards' copy that was one from its start on. An error says that it cannot be told. When the relayer does not
// know since when it is a member, it takes it as from the start.
func (e *Env) EpochAtStake(ctx context.Context) (epoch uint64, atStake bool, err error) {
	r := e.Ten.Rewards
	if r == nil {
		return 0, false, errors.New("loops: Rewards is not configured")
	}
	set, err := r.CopySet(ctx, -1)
	if err != nil {
		return 0, false, fmt.Errorf("loops: Rewards' copy: %w", err)
	}
	if !slices.ContainsFunc(set.Members, func(m cert.Member) bool { return m.NodeWallet == e.Self.NodeWallet }) {
		return 0, false, nil
	}
	// a relayer that did not sign the genesis may hold it in no Env but the one of the step that fetched it
	if e.View.Genesis == nil {
		if e.View.Genesis = e.genesisValues(ctx); e.View.Genesis == nil {
			e.fetchGenesis(ctx)
		}
	}
	now, t0, cur, ok := e.rewardsClock()
	if !ok {
		return 0, false, errors.New("loops: the node's time and the genesis are not read")
	}
	// the last block read may be from before an epoch's end
	if wall := e.Clock.Now().UnixMilli(); wall > now {
		cur = period.Epoch(wall, t0)
	}
	if cur == 0 {
		return 0, false, nil
	}
	ep := cur - 1
	acc, err := r.Accounting(ctx, ep)
	if err != nil {
		return ep, false, fmt.Errorf("loops: accounting of %d: %w", ep, err)
	}
	if acc.Closed {
		return ep, false, nil
	}
	if st, err := loadStored(e.Store.Report, rwInputsRewards); err == nil {
		if since, ok := st.Now.Joined[base58.Encode(e.Self.NodeWallet[:])]; ok && since > rwEpochStart(ep, t0) {
			return ep, false, nil
		}
	}
	return ep, true, nil
}
