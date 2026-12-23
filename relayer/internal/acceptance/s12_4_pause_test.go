//go:build faults && acceptance

package acceptance_test

import (
	"encoding/hex"
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// §3.3 item 33: a conflict in Mint stops the orders; the honest watchdogs pause Token fully and keep it paused, the
// conflict decision resolves it and only then U lets Token go on.
func TestMintConflictRelayerFullPause(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	deposit := c.fund(user(1), 100*usdc)
	c.W.ForceMintConflict(deposit)
	// made before the watchdogs close the vault to deposits
	held := c.W.Deposit(user(2), 100*usdc, 0)
	// a few seconds apart, as processes are: all in one instant would each use its one pause a week at once, and none
	// would be left to renew
	for range 3 {
		for _, x := range c.N {
			x.cycle()
			c.W.Advance(10 * time.Second)
		}
	}
	c.until("paused fully", 20, func() bool { return c.W.PauseState().Kind == 2 })
	orders := c.applied(cert.MintOrder)
	c.run(20)
	if c.applied(cert.MintOrder) != orders || c.W.Credited(held) {
		t.Fatal("orders go on")
	}
	until := c.W.PauseState().FullUntilMs
	c.jump(71 * time.Hour)
	c.run(10)
	if s := c.W.PauseState(); s.Kind != 2 || s.FullUntilMs <= until {
		t.Fatal("not renewed", s, until)
	}
	m, open, err := c.W.Mint(0).Mismatch(ctx)
	must(t, err)
	if !open {
		t.Fatal("no mismatch")
	}
	c.do(0, control.Op{Kind: "propose", ProposalKind: "conflict", Key: strconv.FormatUint(deposit, 10),
		Value: "0x" + hex.EncodeToString(m.HashA[:])})
	prop := c.proposal()
	for i := range c.N {
		c.do(i, control.Op{Kind: "vote-proposal", ID: prop, Yes: true})
	}
	c.run(10)
	c.do(0, control.Op{Kind: "execute", ID: prop})
	c.until("the conflict resolved", 40, func() bool {
		_, open, err := c.W.Mint(0).Mismatch(ctx)
		must(t, err)
		return !open
	})
	c.run(10)
	for i := range c.N {
		c.do(i, control.Op{Kind: "unpause", Contract: "token"})
	}
	c.until("unpaused", 40, func() bool { return !c.paused() })
	c.until("the held deposit credited", 60, func() bool { return c.W.Credited(held) })
}

// proposal is the id of Gov's newest proposal.
func (c *cluster) proposal() (id uint64) {
	c.t.Helper()
	found := false
	for i := range uint64(100) {
		_, ok, err := c.W.Gov(0).Proposal(ctx, i)
		must(c.t, err)
		if ok {
			id, found = i, true
		}
	}
	if !found {
		c.t.Fatal("no proposal", c.W.LastRefusal())
	}
	return id
}

// Review H-3: 300 deposits made while Token is paused are all credited.
func TestTokenPauseWith300Deposits(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	// by hand: ctl pause asks for the evidence of a failure
	must(t, c.W.Token(0).PauseCall(credits.Pause(ctx), "acceptance"))
	c.until("paused", 10, c.paused)
	var ids []uint64
	for i := range 300 {
		ids = append(ids, c.W.Deposit(wallet(i), 10*usdc, 0))
	}
	left := func() (n int) {
		for _, id := range ids {
			if !c.W.Credited(id) {
				n++
			}
		}
		return n
	}
	c.run(40)
	for i := range c.N {
		c.do(i, control.Op{Kind: "unpause", Contract: "token"})
	}
	c.until("unpaused", 40, func() bool { return !c.paused() })
	t.Log("still to credit at the unpause", left())
	c.until("every deposit credited", 200, func() bool { return left() == 0 })
}
