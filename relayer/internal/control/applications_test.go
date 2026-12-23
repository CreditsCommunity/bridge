package control_test

import (
	"math/big"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// voting is a world of four founders, so that one yes does not decide, with a fifth identity's application before them.
func voting(t *testing.T) (*rig, uint64) {
	t.Helper()
	g := newRig(t, sim.Options{Relayers: 4, Founders: 4, Spares: 1}, 4)
	g.run(t, 2)
	id := g.W.Identities[4]
	nonce, err := g.W.Registry(4).ApplyNonce(ctx, id.NodeWallet)
	must(t, err)
	chain := new(big.Int).SetUint64(g.W.ChainID())
	digest := eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: id.NodeWallet,
		EvmWallet: id.Wallet.Address(), EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, ChainID: chain,
		CreditsContract: g.W.Bridge(), Nonce: nonce})
	walletSig, err := id.Wallet.SignDigest(digest)
	must(t, err)
	signerSig, err := id.Signer.SignDigest(digest)
	must(t, err)
	n, err := g.W.Registry(4).ApplyRelayer(ctx, contracts.Application{EvmWallet: id.Wallet.Address(),
		EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, SignatureURL: "https://r.example/s",
		NodeAPI: "https://r.example:9090", Version: "0.1.0", WalletSig: walletSig, SignerSig: signerSig})
	if err != nil {
		t.Fatalf("apply: %v (%s)", err, g.W.LastRefusal())
	}
	g.run(t, 6)
	return g, n
}

func pendingApplication(t *testing.T, g *rig, id uint64) control.Application {
	t.Helper()
	p, err := g.S.Pending(ctx)
	must(t, err)
	for _, a := range p.Applications {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("no application %d in %+v", id, p)
	return control.Application{}
}

// The relayers' votes are counted, with what the rule needs of them and of all; a decided application has no counts.
func TestApplicationVotesShown(t *testing.T) {
	t.Parallel()
	g, id := voting(t)
	vote := control.Op{Kind: "vote-application", ID: id, Yes: true}
	says := func(p control.Plan, text string) {
		t.Helper()
		if !strings.Contains(p.Summary, text) {
			t.Errorf("summary %q, want %q", p.Summary, text)
		}
	}
	says(g.prepare(t, vote), "(relayers 0 of 2 needed, all together 0 of 2 needed, 0 no)")
	if r := g.do(t, vote); r.Refusal != nil {
		t.Fatalf("%+v", r)
	}
	second := control.NewService(g.Nodes[1].r, control.Options{})
	p, err := second.Prepare(ctx, vote)
	must(t, err)
	says(p, "(relayers 1 of 2 needed, all together 1 of 2 needed, 0 no)")
	a := pendingApplication(t, g, id)
	if a.YesRelayers != 1 || a.NeedRelayers != 2 || a.YesTotal != 1 || a.NeedTotal != 2 || a.Yes != 0 || a.Decided != "" {
		t.Errorf("%+v", a)
	}
	r, err := second.Execute(ctx, p.ID, nil)
	must(t, err)
	if r.Refusal != nil {
		t.Fatalf("%+v", r)
	}
	// prepared, not refused here, whatever the contract will say
	p = g.prepare(t, vote)
	says(p, "(already passed)")
	if !strings.Contains(strings.Join(p.Warnings, "; "), "the contract refuses the vote") {
		t.Errorf("warnings %q", p.Warnings)
	}
	if a := pendingApplication(t, g, id); a.Decided != "passed" {
		t.Errorf("%+v", a)
	}
}

func TestApplicationCounts(t *testing.T) {
	t.Parallel()
	for a, want := range map[control.Application]string{
		{YesRelayers: 1, NeedRelayers: 3, YesTotal: 4, NeedTotal: 5, No: 2}: "relayers 1 of 3 needed, all together 4 of 5 needed, 2 no",
		{Decided: "passed"}:   "already passed",
		{Decided: "rejected"}: "already rejected",
		{}:                    "Tally counts no votes of it yet",
	} {
		if got := a.Counts(); got != want {
			t.Errorf("%+v: %q, want %q", a, got, want)
		}
	}
}
