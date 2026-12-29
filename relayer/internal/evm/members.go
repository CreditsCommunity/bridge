package evm

import (
	"context"

	"github.com/ethereum/go-ethereum/common"
)

// VaultMembers reads whose a signing key of the vault is, at a finalized block; the reader of NewVaultReader is one.
type VaultMembers interface {
	// NodeWalletOf is nodeWalletOf(signer): the node wallet, zero for a key that is not registered.
	NodeWalletOf(ctx context.Context, signer common.Address, block uint64) ([32]byte, error)
	// EvmWalletOf is evmWalletOf(nodeWallet): the Polygon wallet registered for it.
	EvmWalletOf(ctx context.Context, nodeWallet [32]byte, block uint64) (common.Address, error)
}

var _ VaultMembers = (*vaultReader)(nil)

func (r *vaultReader) NodeWalletOf(ctx context.Context, signer common.Address, block uint64) ([32]byte, error) {
	return call[[32]byte](ctx, r, block, "nodeWalletOf", signer)
}

func (r *vaultReader) EvmWalletOf(ctx context.Context, nodeWallet [32]byte, block uint64) (common.Address, error) {
	return call[common.Address](ctx, r, block, "evmWalletOf", nodeWallet)
}
