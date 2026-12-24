// The first wave: Registry and Bonds alone, the eight contracts of the second wave not deployed yet (spec 5.14).
package relayer_test

import (
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// firstWaveDeps leaves d with Registry and Bonds alone, in the configuration and in the adapters.
func firstWaveDeps(d *relayer.Deps) {
	c := d.Cfg.Contracts
	d.Cfg.Contracts.Token, d.Cfg.Contracts.Mint, d.Cfg.Contracts.Custody, d.Cfg.Contracts.Exchange = "", "", "", ""
	d.Cfg.Contracts.Attest, d.Cfg.Contracts.Tally, d.Cfg.Contracts.Rewards, d.Cfg.Contracts.Gov = "", "", "", ""
	d.Cfg.Contracts.Registry, d.Cfg.Contracts.Bonds = c.Registry, c.Bonds
	d.Ten = contracts.Ten{Registry: d.Ten.Registry, Bonds: d.Ten.Bonds}
	d.Cfg.Relayer.FullNodeMinAge = 50
}

// firstWaveRig is three applicants of Registry's Bootstrap whose relayers know the first wave only.
func firstWaveRig(t *testing.T) *rig {
	t.Helper()
	return firstWaveRigOf(t, 3)
}

// firstWaveRigOf is firstWaveRig with n applicants.
func firstWaveRigOf(t *testing.T, n int) *rig {
	t.Helper()
	g := newRig(t, sim.Options{Relayers: n, Founders: n, NoGenesis: true}, n)
	var founders []string
	for _, id := range g.W.Identities[:n] {
		founders = append(founders, base58.Encode(id.NodeWallet[:]))
	}
	for i := range g.Nodes {
		id := g.W.Identities[i]
		reg := g.W.Registry(i)
		nonce, err := reg.ApplyNonce(ctx, id.NodeWallet)
		must(t, err)
		chain := new(big.Int).SetUint64(g.W.ChainID())
		digest := eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: id.NodeWallet,
			EvmWallet: id.Wallet.Address(), EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, ChainID: chain,
			CreditsContract: g.W.Bridge(), Nonce: nonce})
		wallet, err := id.Wallet.SignDigest(digest)
		must(t, err)
		signer, err := id.Signer.SignDigest(digest)
		must(t, err)
		_, err = reg.ApplyRelayer(ctx, contracts.Application{EvmWallet: id.Wallet.Address(),
			EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, SignatureURL: url(i),
			NodeAPI: "r" + strconv.Itoa(i) + ".example:9090", Version: "0.1.0", WalletSig: wallet, SignerSig: signer})
		must(t, err)
	}
	g.W.Advance(time.Minute) // the day's first block is deep
	for _, x := range g.Nodes {
		x.change = func(d *relayer.Deps) {
			firstWaveDeps(d)
			d.Cfg.Relayer.Founders = founders
		}
		x.restart(t)
		x.forget()
	}
	return g
}

func TestFirstWaveStarts(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{NoGenesis: true}, 1)
	x := g.Nodes[0]
	d := x.deps(t)
	firstWaveDeps(&d)
	r, err := relayer.New(d)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	if !strings.Contains(x.logs.String(), "first wave") {
		t.Fatal("the log does not say first wave:", x.logs.String())
	}
}

func TestSecondWaveStillNeedsToken(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	d := g.Nodes[0].deps(t)
	d.Ten.Token = nil
	if _, err := relayer.New(d); err == nil || !strings.Contains(err.Error(), "Token") {
		t.Fatal(err)
	}
}

func TestFirstWaveRunsTheBootstrapStepOnly(t *testing.T) {
	t.Parallel()
	g := firstWaveRig(t)
	for _, x := range g.Nodes {
		x.cycle(t)
		got := x.steps()
		slices.Sort(got)
		if !slices.Equal(got, []string{"Bootstrap", "Refresh"}) {
			t.Fatal("steps", got, x.logs.String())
		}
	}
}

func TestFirstWaveConditionsReachRegistryWithoutAVerdict(t *testing.T) {
	t.Parallel()
	g := firstWaveRig(t)
	g.run(t, 3)
	values, err := g.W.Registry(0).Bootstrap(ctx, uint64(g.W.NowMs()/86_400_000))
	must(t, err)
	if len(values) != 3 {
		t.Fatal(values)
	}
	for _, v := range values {
		if v.B != cert.True {
			t.Fatalf("B of %d is %v: no BootstrapConditions were taken; %s", v.RelayerID, v.B, g.Nodes[0].logs.String())
		}
	}
}

func TestFirstWaveStatusSaysSoAndNeverLooksWell(t *testing.T) {
	t.Parallel()
	g := firstWaveRig(t)
	x := g.Nodes[0]
	x.cycle(t)
	data, err := os.ReadFile(filepath.Join(x.tree(), "status.json"))
	must(t, err)
	var s publish.Status
	must(t, json.Unmarshal(data, &s))
	if s.Phase != "first wave" || s.Watchdog != "unknown" {
		t.Fatalf("status %s", data)
	}
}

func TestSecondWaveStatusHasNoPhase(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	x.cycle(t)
	data, err := os.ReadFile(filepath.Join(x.tree(), "status.json"))
	must(t, err)
	if strings.Contains(string(data), "phase") {
		t.Fatalf("status %s", data)
	}
}

func TestFirstWaveRefusedOnceBondsHasAGenesis(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1) // a linked bridge
	x := g.Nodes[0]
	x.change = firstWaveDeps
	x.restart(t)
	x.forget()
	// in this order: Run closes the relayer when it ends
	for _, c := range []struct {
		name string
		f    func() error
	}{
		{"Cycle", func() error { return x.r.Cycle(ctx) }},
		{"Run", func() error { return x.r.Run(ctx) }},
	} {
		name, err := c.name, c.f()
		if !errors.Is(err, relayer.ErrFirstWaveAfterGenesis) || !strings.Contains(err.Error(), "contracts.token") ||
			!strings.Contains(err.Error(), "contracts.gov") {
			t.Fatal(name, err)
		}
	}
	if len(x.steps()) != 0 {
		t.Fatal("ran", x.steps())
	}
}

// a Token that is not there is not wrapped into one that is: the watchdog of a watch-only relayer sees none
func TestWatchOnlyWrapsNoMissingToken(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Spares: 1}, 1)
	x := g.Nodes[0]
	x.change = func(d *relayer.Deps) {
		d.NodeWallet = [32]byte{9} // no record in Registry
		d.GuardTen = d.Ten
		d.GuardTen.Token = nil
	}
	x.restart(t)
	x.cycle(t)
	if logs := x.logs.String(); x.alarm(relayer.AlarmStepPanic) || strings.Contains(logs, "nil pointer") {
		t.Fatal(logs)
	}
}
