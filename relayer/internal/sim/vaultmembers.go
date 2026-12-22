package sim

import (
	"context"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

var _ evm.VaultMembers = vaultReader{}

// NodeWalletOf is the vault's nodeWalletOf.
func (r vaultReader) NodeWalletOf(_ context.Context, signer common.Address, block uint64) (node [32]byte, err error) {
	err = r.read(block, func(s *vaultState) { node = s.nodeOf[signer] })
	return node, err
}

// EvmWalletOf is the vault's evmWalletOf.
func (r vaultReader) EvmWalletOf(_ context.Context, node [32]byte, block uint64) (wallet common.Address, err error) {
	err = r.read(block, func(s *vaultState) {
		for _, m := range s.signers {
			if m.NodeWallet == node {
				wallet = m.EvmWallet
			}
		}
	})
	return wallet, err
}
