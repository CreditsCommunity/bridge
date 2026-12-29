package relayer

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// relayersEvery is how often relayers.json is made again: each member's node wallet is read from the vault.
const relayersEvery = time.Minute

// writeRelayers publishes relayers.json, where the claim page finds the other relayers' signatures: the relayers of
// the vault's signer set at the finalized block and of the set recorded next, with the URL Registry holds, and the
// vault's thresholds. Users' browsers open these URLs, so nobody else is listed, and none that the rule for peers
// refuses. The page takes nothing from the file as proof. A source that cannot be read leaves the last file.
func (r *Relayer) writeRelayers(ctx context.Context, e *loops.Env) error {
	members, ok := e.Vault.(evm.VaultMembers)
	if e.Finalized == nil || e.Ten.Registry == nil || !ok {
		return nil
	}
	block := e.Finalized.Number.Uint64()
	nonce, signers, err := e.Vault.Signers(ctx, block)
	if err != nil {
		return fmt.Errorf("relayer: relayers.json: %w", err)
	}
	t, u, err := e.Vault.Thresholds(ctx, block)
	if err != nil {
		return fmt.Errorf("relayer: relayers.json: %w", err)
	}
	// the signing key of each member, by node wallet
	keys := map[[32]byte]common.Address{}
	for _, signer := range signers {
		node, err := members.NodeWalletOf(ctx, signer, block)
		if err != nil {
			return fmt.Errorf("relayer: relayers.json: %w", err)
		}
		keys[node] = signer
	}
	next, recorded, err := e.Ten.Registry.SignerSetRecord(ctx, int64(nonce)+1)
	if err != nil {
		return fmt.Errorf("relayer: relayers.json: %w", err)
	}
	if recorded {
		for _, m := range next.Members {
			if _, in := keys[m.NodeWallet]; !in {
				keys[m.NodeWallet] = m.Signer
			}
		}
	}
	list, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return fmt.Errorf("relayer: relayers.json: %w", err)
	}
	f := publish.RelayersFile{Relayers: []publish.RelayerEntry{}, T: t, U: u}
	for _, x := range list {
		signer, in := keys[x.NodeWallet]
		if in && publish.PeerURLAllowed(x.SignatureURL, e.Cfg.Relayer.AllowHTTPPeers) {
			f.Relayers = append(f.Relayers, publish.RelayerEntry{ID: x.ID, Signer: signer.Hex(), URL: x.SignatureURL})
		}
	}
	slices.SortFunc(f.Relayers, func(a, b publish.RelayerEntry) int { return int(a.ID) - int(b.ID) })
	old, there, err := e.Pub.GetRelayers()
	if err == nil && there && old.T == f.T && old.U == f.U && slices.Equal(old.Relayers, f.Relayers) {
		return nil
	}
	if err := e.Pub.PutRelayers(f); err != nil {
		return fmt.Errorf("relayer: relayers.json: %w", err)
	}
	return nil
}
