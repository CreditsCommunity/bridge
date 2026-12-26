package loops

import (
	"context"
	"errors"
	"sync"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/period"
)

// A view, a digest and the check of a held view read the vault at the start of an hour, up to some hours later. Most
// Polygon providers drop a state after some minutes. So the vault is read when the hour begins and kept: the last
// heldViewHours hours before the running one, and it.

const (
	AlarmVaultHourUnread  = "vault-hour-unread"
	AlarmVaultHourChanged = "vault-hour-changed"
)

const (
	vaultHoursReport = "vault-hours"
	// refusedRetryS is how long into an hour a refused read of it is made again by VaultHourStep.
	refusedRetryS = 300
)

// errVaultStateGone is that no provider state is left for an hour that was not kept; it was said.
var errVaultStateGone = errors.New("loops: the vault at that hour can no longer be read")

// vaultHoursMu makes a read and write of the kept hours one, between the steps of a relayer.
var vaultHoursMu sync.Mutex

// keptHour is the vault at the start of an hour.
type keptHour struct {
	Block  uint64           `json:"block"`
	Hash   common.Hash      `json:"hash"`
	Values cert.VaultValues `json:"values"`
	// Unread: a provider refused the state, and that was said; there are no values.
	Unread bool `json:"unread,omitempty"`
}

// VaultHourStep reads the vault at the start of the running hour and keeps it, whether or not this relayer signs
// anything of it: the digest needs it an hour later.
func VaultHourStep(ctx context.Context, e *Env) error {
	if e.Vault == nil || e.Finalized == nil {
		return nil
	}
	hour := e.Finalized.Time / 3600
	kept, err := e.vaultHours()
	if err != nil {
		return err
	}
	if k, ok := kept[hour]; ok && (!k.Unread || e.Finalized.Time%3600 > refusedRetryS) {
		return nil
	}
	_, err = e.vaultAt(ctx, hour)
	if errors.Is(err, errVaultStateGone) || errors.Is(err, errNoVaultYet) || errors.Is(err, evm.ErrNotFinal) {
		return nil
	}
	return err
}

func (e *Env) vaultHours() (map[uint64]keptHour, error) {
	kept := map[uint64]keptHour{}
	return kept, e.loadReport(vaultHoursReport, &kept)
}

// keepable says whether hour is among those kept now.
func (e *Env) keepable(hour uint64) bool {
	return hour+heldViewHours >= e.Finalized.Time/3600
}

// vaultAt is the finalized vault at the start of hour: what was kept of it, else what Polygon says, which is kept.
func (e *Env) vaultAt(ctx context.Context, hour uint64) (none cert.VaultValues, err error) {
	kept, err := e.vaultHours()
	if err != nil {
		return none, err
	}
	// one kept from below the deploy block is read again: the configuration has changed
	if k, ok := kept[hour]; ok && !k.Unread && k.Block >= e.Cfg.Polygon.VaultDeployBlock {
		h, err := e.Polygon.Header(ctx, k.Block)
		if err != nil {
			return none, e.evmError(err)
		}
		if h.Hash() == k.Hash {
			return k.Values, nil
		}
		e.alarm(AlarmVaultHourChanged, "critical", true, "hour", hour, "block", k.Block, "kept", k.Hash.Hex(),
			"chain", h.Hash().Hex())
	}
	h, err := e.Polygon.HeaderAtOrBefore(ctx, uint64(period.HourStartMs(hour)/1000), e.Finalized)
	if err != nil {
		return none, e.evmError(err)
	}
	if h.Number.Uint64() < e.Cfg.Polygon.VaultDeployBlock {
		e.warnOfTheDeployBlock(ctx, h.Number.Uint64())
		return none, errNoVaultYet
	}
	v, err := e.Vault.Values(ctx, h.Number.Uint64())
	if errors.Is(err, evm.ErrNoState) {
		return none, e.vaultUnread(hour, err)
	}
	if err != nil {
		return none, e.evmError(err)
	}
	if !e.keepable(hour) {
		return v, nil
	}
	_, err = e.keepVaultHour(hour, keptHour{Block: h.Number.Uint64(), Hash: h.Hash(), Values: v})
	return v, err
}

// keepVaultHour keeps k for hour and drops the hours too old to keep; first is false when the hour was already marked
// unread.
func (e *Env) keepVaultHour(hour uint64, k keptHour) (first bool, err error) {
	vaultHoursMu.Lock()
	defer vaultHoursMu.Unlock()
	kept, err := e.vaultHours()
	if err != nil {
		return false, err
	}
	first = !kept[hour].Unread
	if k.Unread && !first {
		return false, nil
	}
	kept[hour] = k
	for h := range kept {
		if !e.keepable(h) {
			delete(kept, h)
		}
	}
	return first, e.saveReport(vaultHoursReport, kept)
}

// vaultUnread says, once for an hour, that its state is gone from the provider. An hour too old to keep is not said:
// nothing is waiting for it but the check of a view that was not replaced.
func (e *Env) vaultUnread(hour uint64, cause error) error {
	if e.keepable(hour) {
		first, err := e.keepVaultHour(hour, keptHour{Unread: true})
		if err != nil {
			return err
		}
		if first {
			e.alarm(AlarmVaultHourUnread, "hour", hour, "reason", "a Polygon provider no longer has the vault's "+
				"state at the start of this hour, and it was not kept: a provider with older states is needed for it",
				"error", cause)
		}
	}
	return errVaultStateGone
}
