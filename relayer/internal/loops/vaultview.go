package loops

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync/atomic"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/period"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// VaultViewStep signs the VaultView of the running hour of block time, once: the vault at the finalized block with
// the greatest time not after the start of the hour, so that every relayer reads the same values. The pipeline
// carries it to Token, Mint and Bonds. While that block is not finalized the next cycle tries again.
func VaultViewStep(ctx context.Context, e *Env) error {
	if !e.Health.Synced || e.Finalized == nil || e.Vault == nil || e.View.RegistryState != "Normal" ||
		!e.CanSign(cert.VaultView, false) {
		return nil
	}
	hour := period.Hour(e.View.NowMs)
	key := "vaultview/" + strconv.FormatUint(hour, 10)
	state, known, err := e.Store.IntentState(key)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if known && state != store.IntentPending {
		return nil
	}
	values, err := e.vaultAt(ctx, hour)
	if errors.Is(err, evm.ErrNotFinal) || errors.Is(err, errNoVaultYet) {
		return nil
	}
	if err != nil {
		return err
	}
	f, err := cert.NewVaultView(hour, values)
	if err != nil {
		return fmt.Errorf("loops: vault view %d: %w", hour, err)
	}
	_, err = e.Store.Intent(key, f.StructHash(e.bridge()), e.View.NowMs)
	if err == nil {
		err = e.Pipe.Sign(ctx, pipeline.Item{Fact: f})
	}
	switch {
	case errors.Is(err, store.ErrConflict):
		e.alarm(AlarmCertConflict, "hour", hour, "error", err)
		return nil
	case errors.Is(err, pipeline.ErrQueueFull):
		return nil
	case err != nil:
		return fmt.Errorf("loops: vault view %d: %w", hour, err)
	}
	// a withheld one is not signed: the hour stays open
	if _, signed, err := e.signed(cert.VaultView, f.Key()); err != nil || !signed {
		return err
	}
	return e.Store.SetIntentState(key, store.IntentDone)
}

// errNoVaultYet is an hour that began before the block the vault was deployed in (polygon.vault_deploy_block): there
// is no vault to read, ever, and nothing is signed for it. It is no disagreement of the sources.
var errNoVaultYet = errors.New("loops: the hour began before the vault was deployed")

// vaultAt is the vault at the start of hour; it wraps evm.ErrNotFinal while the finalized block is before it, and is
// errNoVaultYet for an hour before the vault.
func (e *Env) vaultAt(ctx context.Context, hour uint64) (cert.VaultValues, error) {
	var none cert.VaultValues
	h, err := e.Polygon.HeaderAtOrBefore(ctx, uint64(period.HourStartMs(hour)/1000), e.Finalized)
	if err != nil {
		return none, e.evmError(err)
	}
	if h.Number.Uint64() < e.Cfg.Polygon.VaultDeployBlock {
		e.warnOfTheDeployBlock(ctx, h.Number.Uint64())
		return none, errNoVaultYet
	}
	v, err := e.Vault.Values(ctx, h.Number.Uint64())
	if err != nil {
		return none, e.evmError(err)
	}
	return v, nil
}

// warnOfTheDeployBlock warns, once, when the vault answers at a block before polygon.vault_deploy_block: the number is
// then too high, and nothing is signed of the hours before it.
func (e *Env) warnOfTheDeployBlock(ctx context.Context, block uint64) {
	if e.DeployWarned == nil {
		e.DeployWarned = &atomic.Bool{}
	}
	if e.DeployWarned.Load() || e.Vault == nil {
		return
	}
	if _, err := e.Vault.Values(ctx, block); err != nil {
		return // no vault there yet, as it should be
	}
	if e.DeployWarned.CompareAndSwap(false, true) {
		e.log().Warn("the vault answers at a block before polygon.vault_deploy_block: the number is too high, and no "+
			"view or digest is signed for the hours before it", "block", block,
			"vault_deploy_block", e.Cfg.Polygon.VaultDeployBlock)
	}
}
