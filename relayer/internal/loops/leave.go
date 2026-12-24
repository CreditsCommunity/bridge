package loops

// What a leave would give up: Rewards splits an epoch's pot among the members of its copy at the close (spec 5.9.4),
// so a member that leaves after the end of an epoch and before its close gets nothing for it, nor do its delegators.
// Once closed, the Payout parts are fixed and Exchange pays them whoever has left since.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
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
	t0, err := e.leaveT0(ctx)
	if err != nil {
		return 0, false, err
	}
	// the last block read may be from before an epoch's end, and a new process has read none
	now := max(e.Clock.Now().UnixMilli(), e.View.NowMs)
	if now < t0 {
		return 0, false, nil
	}
	cur := period.Epoch(now, t0)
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

// leaveT0 is the genesis' t0 without a cycle's view: from this relayer's own files, else from a member's.
func (e *Env) leaveT0(ctx context.Context) (int64, error) {
	if e.View.Genesis == nil {
		e.View.Genesis = e.genesisValues(ctx)
	}
	if e.View.Genesis == nil && e.Ten.Registry != nil {
		set, err := e.Ten.Registry.CopySet(ctx, -1)
		if err != nil {
			return 0, fmt.Errorf("loops: set of Registry: %w", err)
		}
		list, err := e.Ten.Registry.Relayers(ctx)
		if err != nil {
			return 0, fmt.Errorf("loops: records of Registry: %w", err)
		}
		urls := map[common.Address]string{}
		for _, x := range list {
			urls[x.EvmSigner] = x.SignatureURL
		}
		// a new map: the one adopted is the cycle's
		e.View.Copies = map[cert.Target]contracts.CopySet{cert.TargetRegistry: set}
		e.MemberURLs = func() map[common.Address]string { return urls }
		e.fetchGenesis(ctx)
	}
	t0, ok := e.t0()
	if !ok {
		return 0, errors.New("loops: the genesis is not at hand: no file of it here, and none from a member")
	}
	return t0, nil
}
