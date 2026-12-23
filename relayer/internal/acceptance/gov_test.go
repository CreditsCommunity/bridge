//go:build faults && acceptance

// The acts of governance and rewards the scenarios need: a decision, an application, an unfounded pause, delegations.
package acceptance_test

import (
	"math/big"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// decideAdmit has Gov admit a version.
func (c *cluster) decideAdmit(version string) {
	c.t.Helper()
	id := c.proposed("admitVersion", version)
	c.do(0, control.Op{Kind: "execute", ID: id})
}

// proposed is a proposal made and voted by every relayer, its voting over: ready to execute.
func (c *cluster) proposed(kind, key string) uint64 {
	c.t.Helper()
	return c.proposedWith(kind, key, "")
}

func (c *cluster) proposedWith(kind, key, value string) uint64 {
	c.t.Helper()
	c.do(0, control.Op{Kind: "propose", ProposalKind: kind, Key: key, Value: value})
	c.run(3)
	id := c.proposal()
	for i := range c.N {
		if p, _, err := c.W.Gov(0).Proposal(ctx, id); err == nil && p.Status == "open" {
			c.do(i, control.Op{Kind: "vote-proposal", ID: id, Yes: true})
			c.run(1)
		}
	}
	c.jump(14*24*time.Hour + time.Hour)
	c.run(2)
	return id
}

// apply is the application of identity i, which is in no set, to be a relayer.
func (c *cluster) apply(i int) uint64 {
	c.t.Helper()
	n, err := c.tryApply(i, "0.1.0")
	must(c.t, err)
	return n
}

// applyVersion is identity i's application saying it runs version.
func (c *cluster) applyVersion(i int, version string) error {
	_, err := c.tryApply(i, version)
	return err
}

func (c *cluster) tryApply(i int, version string) (uint64, error) {
	c.t.Helper()
	id := c.W.Identities[i]
	nonce, err := c.W.Registry(i).ApplyNonce(ctx, id.NodeWallet)
	must(c.t, err)
	chain := new(big.Int).SetUint64(c.W.ChainID())
	d := eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address(),
		EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, ChainID: chain, CreditsContract: c.W.Bridge(),
		Nonce: nonce})
	sign := func(k interface {
		SignDigest([32]byte) ([65]byte, error)
	}) [65]byte {
		sig, err := k.SignDigest(d)
		must(c.t, err)
		return sig
	}
	return c.W.Registry(i).ApplyRelayer(ctx, contracts.Application{EvmWallet: id.Wallet.Address(),
		EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, SignatureURL: url(i),
		NodeAPI: "https://relayer.example:9090", Version: version, WalletSig: sign(id.Wallet), SignerSig: sign(id.Signer)})
}

// unfoundedPause has relayer i pause Token and the others approve the unpause as unfounded.
func (c *cluster) unfoundedPause(i int) {
	c.t.Helper()
	must(c.t, c.W.Token(i).PauseCall(credits.Pause(ctx), "look"))
	c.run(2)
	p, err := c.W.Token(0).Pause(ctx)
	must(c.t, err)
	for k := range c.N {
		if k != i && c.paused() {
			must(c.t, c.W.Token(k).ApproveUnpause(ctx, p.Nonce, true))
		}
	}
	if c.paused() {
		c.t.Fatal("still paused", c.W.LastRefusal())
	}
}

// donors gives every relayer delegations to list.
func (c *cluster) donors() {
	year := c.W.NowMs()/1000 + 365*86400
	for _, id := range c.W.Identities {
		ds := []credits.Delegation{{From: id.NodeWallet, Sum: 5_000_000_000, ValidUntil: year, FromTime: 1, Coeff: 4}}
		for i := range 3 {
			ds = append(ds, credits.Delegation{From: [32]byte{0: 0xdd, 31: byte(i)}, Sum: units.CS(100*(i+1)) * 1_000_000,
				ValidUntil: year, FromTime: 1, Coeff: 4})
		}
		c.W.SetDelegations(id.NodeWallet, ds)
	}
}

// backed gives every relayer the delegations the conditions ask of it.
func (c *cluster) backed() {
	for _, id := range c.W.Identities {
		var ds []credits.Delegation
		for i, sum := range []units.CS{300_000, 200_000} {
			ds = append(ds, credits.Delegation{From: [32]byte{0: 0xd0, 31: byte(i)}, Sum: sum * 1_000_000,
				ValidUntil: c.W.NowMs()/1000 + 365*86400, FromTime: 1, Coeff: 4})
		}
		c.W.SetDelegations(id.NodeWallet, ds)
	}
}

// week lets a week go by, a few cycles at a time.
func (c *cluster) week() {
	c.t.Helper()
	c.jump(7 * 24 * time.Hour)
	c.run(10)
}

// live is n hours lived: every relayer cycles once an hour, so that what is reported by the hour is there.
func (c *cluster) live(n int) {
	c.t.Helper()
	for range n {
		c.jump(time.Hour - round)
		c.step()
	}
}

// closeWeek lives the week that runs and goes past the two days Rewards waits before it closes it.
func (c *cluster) closeWeek() {
	c.t.Helper()
	c.live(7 * 24)
	c.jump(2*24*time.Hour + time.Hour)
	c.run(20)
}
