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
	if hour == e.noVaultHour {
		return nil
	}
	kept, err := e.vaultHours()
	if err != nil {
		return err
	}
	if k, ok := kept[hour]; ok && (!k.Unread || e.Finalized.Time%3600 > refusedRetryS) {
		return nil
	}
	_, err = e.vaultAt(ctx, hour)
	if errors.Is(err, errNoVaultYet) {
		// nothing to keep of it, ever: finding its block again would cost as much each cycle
		e.noVaultHour = hour
		return nil
	}
	if errors.Is(err, errVaultStateGone) || errors.Is(err, evm.ErrNotFinal) {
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
	var gone common.Hash // that of the kept block when the chain no longer has it
	// one kept from below the deploy block is read again: the configuration has changed
	if k, ok := kept[hour]; ok && !k.Unread && k.Block >= e.Cfg.Polygon.VaultDeployBlock {
		stands, err := e.stands(ctx, hour, k)
		if err != nil {
			return none, err
		}
		if stands {
			return k.Values, nil
		}
		gone = k.Hash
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
		return e.vaultUnread(ctx, hour, err, gone)
	}
	if err != nil {
		return none, e.evmError(err)
	}
	if !e.keepable(hour) {
		return v, nil
	}
	_, _, err = e.keepVaultHour(hour, keptHour{Block: h.Number.Uint64(), Hash: h.Hash(), Values: v}, common.Hash{})
	return v, err
}

// stands says whether the block of a kept hour is still the chain's, and raises the alarm when it is not.
func (e *Env) stands(ctx context.Context, hour uint64, k keptHour) (bool, error) {
	h, err := e.Polygon.Header(ctx, k.Block)
	if err != nil {
		return false, e.evmError(err)
	}
	if h.Hash() == k.Hash {
		return true, nil
	}
	e.alarm(AlarmVaultHourChanged, "critical", true, "hour", hour, "block", k.Block, "kept", k.Hash.Hex(),
		"chain", h.Hash().Hex())
	return false, nil
}

// keepVaultHour keeps k for hour and drops the hours too old to keep. A mark of unread never takes the place of
// values, another step having read them, unless gone is the hash of their block. now is what the hour holds after it;
// marked says that this call put the first mark.
func (e *Env) keepVaultHour(hour uint64, k keptHour, gone common.Hash) (now keptHour, marked bool, err error) {
	vaultHoursMu.Lock()
	defer vaultHoursMu.Unlock()
	kept, err := e.vaultHours()
	if err != nil {
		return now, false, err
	}
	if cur, ok := kept[hour]; k.Unread && ok && (cur.Unread || cur.Hash != gone) {
		return cur, false, nil
	}
	kept[hour] = k
	for h := range kept {
		if !e.keepable(h) {
			delete(kept, h)
		}
	}
	return k, k.Unread, e.saveReport(vaultHoursReport, kept)
}

// vaultUnread is what is left when a provider refused the state of hour: the values another step kept meanwhile, else
// errVaultStateGone, said once for the hour. An hour too old to keep is not said: nothing is waiting for it but the
// check of a view that was not replaced.
func (e *Env) vaultUnread(ctx context.Context, hour uint64, cause error, gone common.Hash) (none cert.VaultValues, _ error) {
	if !e.keepable(hour) {
		return none, errVaultStateGone
	}
	now, marked, err := e.keepVaultHour(hour, keptHour{Unread: true}, gone)
	if err != nil {
		return none, err
	}
	if !now.Unread {
		stands, err := e.stands(ctx, hour, now)
		if err != nil {
			return none, err
		}
		if stands {
			return now.Values, nil
		}
		return e.vaultUnread(ctx, hour, cause, now.Hash)
	}
	if marked {
		e.alarm(AlarmVaultHourUnread, "hour", hour, "reason", "a Polygon provider no longer has the vault's "+
			"state at the start of this hour, and it was not kept: a provider with older states is needed for it",
			"error", cause)
	}
	return none, errVaultStateGone
}
