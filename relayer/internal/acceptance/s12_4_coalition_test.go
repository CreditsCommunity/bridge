//go:build faults && acceptance

package acceptance_test

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// collude restarts ids as a coalition that signs a shared false claim and withholds its FalseClaim.
func (c *cluster) collude(ids []int) {
	c.t.Helper()
	for _, i := range ids {
		c.N[i].restartWith("false-claim=collude,withhold=FalseClaim")
	}
	c.publishFirst(ids...)
	c.jump(time.Hour) // the honest read each peer's claim index once an hour
}

func (c *cluster) allAlarm(name string, ids []int) func() bool {
	return func() bool {
		for _, i := range ids {
			if !c.N[i].alarm(name) {
				return false
			}
		}
		return true
	}
}

// proven says that Custody holds n false claims.
func (c *cluster) proven(n uint64) func() bool {
	return func() bool {
		_, ok, err := c.W.Custody(0).FalseClaim(ctx, n-1)
		must(c.t, err)
		return ok
	}
}

func span(from, to int) (ids []int) {
	for i := from; i < to; i++ {
		ids = append(ids, i)
	}
	return ids
}

// Spec §3.3 item 25, N = 7: the record stays in Custody, the honest alarm slash-withheld, nothing is slashed while the
// coalition is in the set; it leaves and its BondClears never reach 5.
func TestCoalitionWithholdsFalseClaim(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	honest, bad := span(0, 3), span(3, 7)
	c.collude(bad)
	c.until("proven", 40, c.proven(4))
	c.jump(2 * time.Hour) // the relay SLA
	c.until("alarmed", 20, c.allAlarm("slash-withheld", honest))
	if c.applied(cert.FalseClaim) != 0 {
		t.Fatal("slashed by three")
	}
	for _, i := range bad {
		c.do(i, control.Op{Kind: "leave"})
	}
	c.run(10)
	for range 5 {
		c.jump(8 * 24 * time.Hour)
		c.run(6)
	}
	for _, i := range bad {
		if c.W.BondReleased(c.N[i].wallet()) {
			t.Fatal("released", i)
		}
	}
	// once the leavers are out of Bonds' copy, the three are its majority and their FalseClaims apply: the bonds are
	// then confiscated, and no release either way
	if c.applied(cert.BondClear) != 0 {
		t.Fatal("a BondClear applied", c.applied(cert.BondClear))
	}
}

// The same coalition of 7 against 8 honest relayers: the FalseClaim applies.
func TestCoalitionOutvotedAtN15(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: sim.Options{Relayers: 15}})
	c.run(2)
	c.collude(span(8, 15))
	c.until("slashed", 60, func() bool { return c.applied(cert.FalseClaim) > 0 })
}

// 7 colluders of 14 withhold: the 7 honest cannot reach 8.
func TestFalseClaimGapAtN14(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: sim.Options{Relayers: 14}})
	c.run(2)
	honest := span(0, 7)
	c.collude(span(7, 14))
	c.until("proven", 40, c.proven(7))
	c.jump(2 * time.Hour) // the relay SLA
	c.until("alarmed", 20, c.allAlarm("slash-withheld", honest))
	c.jump(24 * time.Hour)
	c.run(6)
	if c.applied(cert.FalseClaim) != 0 {
		t.Fatal("applied by seven")
	}
}

// Spec 9.10 C-3, N = 14: the T colluders sign a set of their own; every copy and the vault refuse it.
func TestSignerSetByTColludersRefused(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: sim.Options{Relayers: 14}})
	c.run(2)
	bad := span(7, 14)
	nonce := c.W.CopyNonce(cert.TargetToken)
	f := c.W.SignerSetFact(nonce+1, bad, false)
	signed := c.W.Sign(f, bad...)
	for ty := cert.TargetToken; ty <= cert.TargetRewards; ty++ {
		target := c.W.Ten(7).Target(ty)
		if target == nil {
			continue
		}
		before := c.W.CopyNonce(ty)
		_, _ = target.Relay(ctx, signed)
		if c.W.CopyNonce(ty) != before {
			t.Fatal("taken by", ty)
		}
	}
	if c.applied(cert.SignerSet) != 0 {
		t.Fatal(c.W.Relays(cert.SignerSet))
	}
	if _, err := c.W.Submitter(7).Submit(ctx, c.W.SignerSetUpdate(f, bad...)); err == nil {
		t.Fatal("taken by the vault")
	}
	// the control: a majority's set is taken
	if _, err := c.W.Submitter(7).Submit(ctx, c.W.SignerSetUpdate(f, span(0, 8)...)); err != nil {
		t.Fatal("a majority is refused too", err)
	}
}

// H-1, N = 7: four colluders certify a FalseClaim that no Custody record backs. Bonds slashes; the honest watchdogs
// report it and pause; no uphold reaches 5, and after 60 days the bond goes back to its owner.
func TestFabricatedFalseClaimMajority(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	victim := c.N[0]
	f := contracts.FalseClaimRec{FalseID: 77, Signer: victim.signer(), WithdrawalID: 999, ClaimHash: [32]byte{1},
		Prover: c.N[3].wallet(), ProvedAt: uint64(c.W.NowMs())}.Fact()
	before, ok, err := c.W.Bonds(0).Bond(ctx, victim.wallet())
	must(t, err)
	ret := c.W.Identities[0].CsReturn
	owned, err := c.W.Chain().Balance(ctx, ret)
	must(t, err)
	_, err = c.W.Bonds(3).Relay(ctx, c.W.Sign(f, 3, 4, 5, 6))
	must(t, err)
	if c.applied(cert.FalseClaim) != 1 {
		t.Fatal(c.W.LastRefusal())
	}
	honest := span(0, 3)
	c.until("paused", 30, func() bool {
		for _, i := range honest {
			if !c.N[i].failed("fabricated-slash") {
				return false
			}
		}
		return c.paused()
	})
	slash, ok := c.slashOf(victim.wallet())
	if !ok {
		t.Fatal("no slash record")
	}
	c.do(0, control.Op{Kind: "appeal", ID: slash, Value: "0x" + hex32})
	c.run(10)
	for range 8 {
		c.jump(8 * 24 * time.Hour)
		c.run(3)
	}
	// the relayer returns it by itself once the 60 days are over
	got, err := c.W.Chain().Balance(ctx, ret)
	must(t, err)
	if !ok || before.BondCS == 0 || got-owned != before.BondCS {
		t.Fatal("the bond did not come back", got-owned, before.BondCS)
	}
}

// hex32 is the hash of some evidence.
const hex32 = "1111111111111111111111111111111111111111111111111111111111111111"

// slashOf is the slash of wallet's bond.
func (c *cluster) slashOf(wallet [32]byte) (uint64, bool) {
	c.t.Helper()
	b, ok, err := c.W.Bonds(0).Bond(ctx, wallet)
	must(c.t, err)
	if !ok || b.SlashID < 0 {
		return 0, false
	}
	return uint64(b.SlashID), true
}

// Four colluders certify debits that pay a wallet of theirs: they take at most what is in EXCHANGE for the open
// credits, the honest three find that Token applied what Exchange did not record and pause, and nothing more is paid.
func TestTFalseDebitsBoundedByExchange(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	c.fund(user(1), 100*usdc)
	c.run(30)
	for _, i := range span(3, 7) {
		c.N[i].restartWith("false-cert=ExchangeDebits")
	}
	thief := [32]byte{31: 0xfd} // the fault's
	trade := func() {
		c.W.SetBalance(user(3), 10*cs)
		_, err := c.W.Ask(user(3), 10*cs, price)
		must(t, err)
		_, err = c.W.ToExchange(user(1), 5*usdc, price)
		must(t, err)
	}
	trade()
	open, err := c.W.Token(0).Accounts(ctx)
	must(t, err)
	honest := span(0, 3)
	c.until("found and paused", 60, func() bool {
		for _, i := range honest {
			if !c.N[i].failed("debit-record-differs") {
				return false
			}
		}
		return c.paused()
	})
	taken := c.balance(thief)
	if taken == 0 || taken > open.Residuals {
		t.Fatal("taken", taken, "of", open.Residuals)
	}
	c.run(10)
	debits, err := c.W.Token(0).Debits(ctx)
	must(t, err)
	_, _ = c.W.ToExchange(user(1), 5*usdc, price) // refused while Token is paused in full
	c.run(30)
	after, err := c.W.Token(0).Debits(ctx)
	must(t, err)
	if c.balance(thief) != taken || after.Next != debits.Next {
		t.Fatal("more was paid", c.balance(thief), taken, after.Next, debits.Next)
	}
}

// H-1, N = 3, the accepted residual: two colluders are two thirds of those left. They uphold their own fabricated
// slash and pay the victim's bond to themselves, at most what the reserve holds.
func TestFabricatedFalseClaimAtNThree(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: sim.Options{Relayers: 3}})
	c.run(2)
	victim := c.N[0]
	bad := span(1, 3)
	f := contracts.FalseClaimRec{FalseID: 77, Signer: victim.signer(), WithdrawalID: 999, ClaimHash: [32]byte{1},
		Prover: c.N[1].wallet(), ProvedAt: uint64(c.W.NowMs())}.Fact()
	_, err := c.W.Bonds(1).Relay(ctx, c.W.Sign(f, bad...))
	must(t, err)
	id, ok := c.slashOf(victim.wallet())
	if !ok {
		t.Fatal(c.W.LastRefusal())
	}
	c.do(0, control.Op{Kind: "appeal", ID: id, Value: "0x" + hex32})
	s, ok, err := c.W.Bonds(0).Slash(ctx, id)
	must(t, err)
	if !ok || s.ReserveCS == 0 {
		t.Fatal("no reserve", ok, s.ReserveCS)
	}
	slashed, err := cert.NewSlashed(cert.SlashValues{SlashID: id, NodeWallet: s.NodeWallet, Signer: s.Signer,
		SlashedAt: s.SlashedAt, Prover: s.Prover, ReserveCS: s.ReserveCS})
	must(t, err)
	_, err = c.W.Registry(1).Relay(ctx, c.W.Sign(slashed, bad...))
	must(t, err)
	nonce := c.W.CopyNonce(cert.TargetBonds)
	c.until("the victim out of Bonds' copy", 40, func() bool { return c.W.CopyNonce(cert.TargetBonds) > nonce })
	decide := func(seq uint64, key, value string) error {
		d, err := cert.NewDecision(cert.DecisionValues{ProposalID: seq, Kind: 12, Seq: seq,
			ExecutedAt: uint64(c.W.NowMs()), Targets: []cert.Target{cert.TargetBonds}}, key, value)
		must(t, err)
		_, err = c.W.Bonds(1).Relay(ctx, c.W.Sign(d, bad...))
		return err
	}
	if err := decide(1, strconv.FormatUint(id, 10), "uphold"); err != nil {
		t.Fatal("two of two cannot uphold", err, c.W.LastRefusal())
	}
	thief := [32]byte{31: 0xfd} // a wallet of the two colluders
	reimburse := func(seq uint64, units int64) error {
		list := base58.Encode(thief[:]) + ":" + fmt.Sprintf("%d.%06d", units/1_000_000, units%1_000_000)
		return decide(seq, base58.Encode(thief[:]),
			"reimburse|"+hexutil.Encode(crypto.Keccak256([]byte(list)))+"|"+list)
	}
	// all but the prover's tenth, which stays for who is named in the record
	most := int64(s.ReserveCS) - int64(s.ReserveCS)/10
	c.refused(reimburse(2, most+1), "cap")
	balance := func() int64 {
		v, err := c.W.Chain().Balance(ctx, thief)
		must(t, err)
		return int64(v)
	}
	own := balance()
	if err := reimburse(3, most); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
	c.pass(4, 2) // the list can be paid seven days after it arrives, by anyone
	if err := c.W.Bonds(1).PayReserve(ctx, 3, 0); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
	if got := balance() - own; got != most {
		t.Fatal("paid", got, "of", most, "in a reserve of", s.ReserveCS)
	}
}
