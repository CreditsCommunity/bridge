package sim

import (
	"fmt"
	"math/big"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
)

// A world made with its genesis is a running bridge: Registry holds set 0 as Active records, and their statuses are
// already relayed to Attest, Tally, Bonds and Rewards.
func (w *World) seedRelayers(now int64) {
	r := w.registry()
	c := &callCtx{w: w, now: now}
	chain := new(big.Int).SetUint64(w.chainID)
	for i, id := range w.Identities[:w.opts.Relayers] {
		d := eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address(),
			EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, ChainID: chain, CreditsContract: w.bridge, Nonce: 0})
		walletSig, err := id.Wallet.SignDigest(d)
		if err != nil {
			panic("sim: " + err.Error())
		}
		signerSig, err := id.Signer.SignDigest(d)
		if err != nil {
			panic("sim: " + err.Error())
		}
		r.relayers[r.nextID] = &relayerRec{id: r.nextID, node: id.NodeWallet, wallet: id.Wallet.Address(), cs: id.CsReturn,
			binds: []bindEntry{{id.Signer.Address(), id.CsReturn, 0, walletSig, signerSig, true}}, nonce: 1,
			url: fmt.Sprintf("https://relayer%d.example/sig", i), api: fmt.Sprintf("https://relayer%d.example:9090", i),
			ver: w.versions[0], status: contracts.RelayerActive, appliedAt: now, exitNonce: -1, slashID: -1, dirty: true}
		r.history[id.Signer.Address()] = true
		r.nextID++
	}
	for _, v := range w.versions {
		r.versions[v] = permanent
	}
	if s := r.record(c); s == nil && len(w.set0) > 1 {
		panic("sim: no set 0")
	}
	r.phase = stateNormal
	ids := r.ids()
	r.flush(c)
	// Genesis reaches Rewards and Mint by a relay, which their histories show: the sets of a copy are read there
	g := w.genesisFact()
	for _, t := range []cert.Target{cert.TargetMint, cert.TargetRewards} {
		w.record(t, w.Identities[0].NodeWallet, seedRelay(g), true, 0)
	}
	for _, id := range ids {
		x := r.relayers[id]
		f := mustFact(cert.NewRelayerStatus(statusValues(x.seq, x.id, x.node, x.status, x.cs, 0, 0)))
		for _, a := range []struct {
			m   *mirrorT
			b   *base
			win *seqWin
		}{{&w.attest().mirror, &w.attest().base, &w.attest().statusWin},
			{&w.tally().mirror, &w.tally().base, &w.tally().statusWin},
			{&w.rewards().mirror, &w.rewards().base, &w.rewards().statusWin}} {
			a.m.apply(f, now)
			a.win.first(x.seq)
			a.b.end("statuses").add(f.Key(), f.StructHash(w.bridge))
		}
		w.bonds().status(c, f)
		// Rewards' mirror is filled by relays alone, so its history shows them
		w.record(cert.TargetRewards, x.node, seedRelay(f), true, 0)
	}
}

// seedRelay is the history row of a relay of f made by the seeding.
func seedRelay(f cert.Fact) txInfo {
	return txInfo{method: "relay", params: []*general.Variant{credits.VString(f.Type.Name()),
		credits.VString(f.FieldsText()), credits.VString(f.Payload), credits.VString("")}}
}
