//go:build faults && acceptance

package acceptance_test

import (
	"math/big"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// pass lets n times d days go by, with a few cycles after each.
func (c *cluster) pass(n, d int) {
	c.t.Helper()
	for range n {
		c.jump(time.Duration(d) * 24 * time.Hour)
		c.run(5)
	}
}

// csReturn is what the CS return wallet of relayer i holds.
func (c *cluster) csReturn(i int) units.CS {
	c.t.Helper()
	v, err := c.W.Chain().Balance(ctx, c.W.Identities[i].CsReturn)
	must(c.t, err)
	return v
}

// H5: four colluders certify a slash Bonds never made. The Registry expels the member; its bond leaves Bonds as an
// exiting one once its BondClear applies, and no honest relayer signed that Slashed.
func TestSlashedWithoutBondsSlash(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	victim := c.N[0]
	f, err := cert.NewSlashed(cert.SlashValues{SlashID: 50, NodeWallet: victim.wallet(), Signer: victim.signer(),
		SlashedAt: uint64(c.W.NowMs()), Prover: c.N[3].wallet(), ReserveCS: 100 * cs})
	must(t, err)
	_, err = c.W.Registry(3).Relay(ctx, c.W.Sign(f, 3, 4, 5, 6))
	must(t, err)
	c.run(20)
	if got := c.W.Status(0); got != "Slashed" {
		t.Fatal("Registry has", got, c.W.LastRefusal())
	}
	c.pass(5, 8)
	// the vault's history since is read a part a step
	c.until("the bond released", 200, func() bool { return c.W.BondReleased(victim.wallet()) })
	if c.W.Slashed(victim.wallet()) {
		t.Fatal("slashed")
	}
	for _, i := range span(1, 3) {
		rec, ok, err := c.N[i].st.Cert(cert.Slashed, f.Key())
		must(t, err)
		if ok && rec.Sig != ([65]byte{}) {
			t.Fatal("signed by honest", i)
		}
	}
}

// §3.3 item 32, M-8: three relayers withhold the BondClear (and any uphold) of R7, which has left. R7 signs a junk claim with its old
// key; the four honest relay the FalseClaim and Bonds slashes. R7 appeals, the three cannot uphold, and after 60 days
// returnSlash pays R7 the whole bond, the prover's share included.
func TestHeldLeaverSelfSlashValve(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	const leaver = 6
	c.do(leaver, control.Op{Kind: "leave"})
	for _, i := range []int{3, 4, 5} {
		// nor do they vote the uphold, which honest software votes
		c.N[i].restartWith("withhold=BondClear,Decision")
	}
	c.run(10)
	c.pass(5, 8)
	wallet := c.N[leaver].wallet()
	if c.W.BondReleased(wallet) {
		t.Fatal("released with three withholding")
	}
	bond, ok, err := c.W.Bonds(0).Bond(ctx, wallet)
	must(t, err)
	if !ok {
		t.Fatal("no bond")
	}
	to := c.W.Identities[0].Submitter.Address()
	claim := eip712.Claim{WithdrawalID: 4_000, To: to, Amount: big.NewInt(1)}
	_, err = c.W.Custody(0).ProveFalseSignature(ctx, contracts.Proof{ID: 4_000, To: to, Amount: 1,
		Sig: c.W.SignClaim(claim, leaver)[0]})
	must(t, err)
	c.until("slashed", 60, func() bool { return c.W.Slashed(wallet) })
	slash, ok := c.slashOf(wallet)
	if !ok {
		t.Fatal("no slash record")
	}
	owned := c.csReturn(leaver)
	c.do(leaver, control.Op{Kind: "appeal", ID: slash, Value: "0x" + hex32})
	c.pass(8, 8)
	if got := c.csReturn(leaver) - owned; bond.BondCS == 0 || got != bond.BondCS {
		t.Fatal("returned", got, "of", bond.BondCS, strconv.FormatUint(slash, 10))
	}
}

// C-2, N = 7: after a fabricated slash the victim is out of the copy, but its bond is still at stake and it counts:
// the four cannot uphold their own slash, which needs five.
func TestSlashDoesNotLowerItsOwnBar(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	victim := c.N[0]
	bad := span(3, 7)
	f := contracts.FalseClaimRec{FalseID: 77, Signer: victim.signer(), WithdrawalID: 999, ClaimHash: [32]byte{1},
		Prover: c.N[3].wallet(), ProvedAt: uint64(c.W.NowMs())}.Fact()
	_, err := c.W.Bonds(3).Relay(ctx, c.W.Sign(f, bad...))
	must(t, err)
	id, ok := c.slashOf(victim.wallet())
	if !ok {
		t.Fatal(c.W.LastRefusal())
	}
	c.do(0, control.Op{Kind: "appeal", ID: id, Value: "0x" + hex32})
	s, ok, err := c.W.Bonds(0).Slash(ctx, id)
	must(t, err)
	if !ok {
		t.Fatal("no record")
	}
	slashed, err := cert.NewSlashed(cert.SlashValues{SlashID: id, NodeWallet: s.NodeWallet, Signer: s.Signer,
		SlashedAt: s.SlashedAt, Prover: s.Prover, ReserveCS: s.ReserveCS})
	must(t, err)
	_, err = c.W.Registry(3).Relay(ctx, c.W.Sign(slashed, bad...))
	must(t, err)
	nonce := c.W.CopyNonce(cert.TargetBonds)
	c.until("the victim out of Bonds' copy", 40, func() bool { return c.W.CopyNonce(cert.TargetBonds) > nonce })
	uphold, err := cert.NewDecision(cert.DecisionValues{ProposalID: 1, Kind: 12, Seq: 1,
		ExecutedAt: uint64(c.W.NowMs()), Targets: []cert.Target{cert.TargetBonds}},
		strconv.FormatUint(id, 10), "uphold")
	must(t, err)
	if _, err := c.W.Bonds(3).Relay(ctx, c.W.Sign(uphold, bad...)); err == nil {
		t.Fatal("upheld by four")
	}
	if r := c.W.LastRefusal(); !strings.Contains(r, "signature") {
		t.Fatal("refused for another reason", r)
	}
}

// Back after 15 days: the relayer takes what it missed from the archive and the replay and is one of the threshold
// again, with no failure of its watchdog.
func TestRelayerOfflineTwoWeeks(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	c.fund(user(1), 1_000*usdc)
	c.stop(0)
	id, err := c.W.BurnForEvm(user(1), 10*usdc, evmUser(1))
	must(t, err)
	c.run(10)
	c.pass(3, 5)
	c.start(0)
	c.run(30)
	c.stop(4, 5, 6) // without it there are three: a mint needs four
	later := c.fund(user(3), 100*usdc)
	second, err := c.W.BurnForEvm(user(1), 10*usdc, evmUser(1))
	must(t, err)
	c.until("the next burn recorded", 40, func() bool { _, ok := c.W.Record(second); return ok })
	if _, ok := c.W.Record(id); !ok || !c.W.Credited(later) || c.N[0].alarm("watchdog-failure") || c.paused() {
		t.Fatal(c.N[0].r.Alarms(), c.N[0].logs.tail(5))
	}
}
