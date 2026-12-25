//go:build faults && acceptance

// The worked scenarios of spec §16 on the simulated chains. Initial parameters: bridge fee 0.5 % (at least 0.05 csUSDC) each way,
// conversion 2 % of a deposit (between 1 and 20), swap fee 0.1 % paid by the taker, price 0.020. The amounts are those
// the spec rounds, to the unit.
package acceptance_test

import (
	"encoding/json"
	"math/big"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

func (c *cluster) csBalance(wallet [32]byte) int64 {
	c.t.Helper()
	v, err := c.W.Chain().Balance(ctx, wallet)
	must(c.t, err)
	return int64(v)
}

// holds is a user's CS, in the wallet and claimable in Exchange: the relayers deliver a conversion's CS to a depositor
// who has none (DeliverStep).
func (c *cluster) holds(wallet [32]byte) int64 {
	c.t.Helper()
	return c.csBalance(wallet) + c.claimableCS(wallet)
}

// paid is what leaves the vault for the claim sent with the signatures of ids.
func (c *cluster) paid(s signedClaim, ids ...int) int64 {
	c.t.Helper()
	before := c.userUsdc()
	must(c.t, c.payWith(s, ids...))
	return before - c.userUsdc()
}

// hour is an hour of the cluster's life with two rounds in it, the second past the 2 minutes a relayer waits before it
// has Token take the hour's slice. The phase in the hour stays.
func (c *cluster) hour() {
	c.t.Helper()
	c.run(1)
	c.jump(2 * time.Minute)
	c.run(1)
	c.jump(time.Hour - 2*time.Minute - 2*round)
}

// Three relayers, the founders: T = 2. The basic cycle, step by step.
func TestScenario16_1(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: simOptions(3, 3, 20_000)})
	bob, alice, carol := user(1), user(2), user(3)
	for i := range 3 {
		must(t, c.W.SetSubmitter(i))
	}
	c.run(2)

	// 1: Bob asks
	c.W.SetBalance(bob, 50_000*micro)
	ask, err := c.W.Ask(bob, 50_000*micro, 20_000)
	must(t, err)
	c.W.SetBalance(bob, 0)

	// 2, 3, 3a: R3 is offline; two signatures mint, and the conversion buys from Bob
	c.stop(2)
	c.fund(alice, 100*usdc)
	c.until("the conversion's debits relayed", 30, func() bool { return c.balance(bob) == 1_988_010 })
	if got := c.balance(alice); got != 97_510_000 {
		t.Fatal("Alice got", got)
	}
	if got := c.holds(alice); got != 99_400_500 {
		t.Fatal("Alice's CS", got)
	}

	// 4: R3 comes back: its Mint is late, its signature only counts for participation
	c.start(2)
	mint := c.W.MintFact(0)
	c.refused(c.W.Mint(2).Mint(ctx, mint, c.W.Sign(mint, 0, 2).Sigs), "done")
	c.until("R3's signature reported", 30, func() bool {
		rec, err := c.W.Mint(0).MintRecord(ctx, 0)
		must(t, err)
		return rec.Mask == 0b111
	})
	if got := c.balance(alice); got != 97_510_000 {
		t.Fatal("R3's signature moved money:", got)
	}

	// 5: Alice has her CS in her wallet, to pay Credits fees with
	c.until("Alice's CS delivered", 10, func() bool { return c.csBalance(alice) == 99_400_500 })
	if got := c.claimableCS(alice); got != 0 {
		t.Fatal("left in Exchange", got)
	}

	// 6: Carol deposits 500
	c.fund(carol, 500*usdc)
	c.until("Carol's conversion", 30, func() bool { return c.balance(bob) == 11_928_060 })
	if c.balance(carol) != 487_550_000 || c.holds(carol) != 497_002_500 {
		t.Fatal("Carol", c.balance(carol), c.holds(carol))
	}

	// 7: Carol buys with 200.20: 0.2002 of fee, 199.9998 to Bob for 9,999.99 CS
	_, err = c.W.ToExchange(carol, 200_200_000, 20_000)
	must(t, err)
	c.until("Carol's buy", 30, func() bool { return c.balance(bob) == 211_927_860 })
	if c.balance(carol) != 287_350_000 || c.holds(carol) != 10_496_992_500 {
		t.Fatal("Carol", c.balance(carol), c.holds(carol))
	}

	// 8, 9, 10: Bob withdraws 200, paid at once
	// all three sign; which two are first depends on whose turn the Burn was (turns go by runs of ids, spec 7.10)
	claim := c.burn(bob, 200*usdc, evmUser(2), 3)
	if claim.claim.WithdrawalID != 0 || claim.claim.Amount.Int64() != 199_000_000 {
		t.Fatalf("%+v", claim.claim)
	}
	if got := c.paid(claim, 0, 2); got != 199_000_000 || !c.W.Paid(0) {
		t.Fatal("Bob got", got)
	}

	// after step 11's table: the vault holds what csUSDC there is
	accounts, err := c.W.Token(0).Accounts(ctx)
	must(t, err)
	if accounts.Supply != 401_000_000 || c.userUsdc() != 401_000_000 || accounts.Fund != 4_212_140 ||
		accounts.Exchange != 0 || accounts.Dust != 0 || accounts.Residuals != 0 {
		t.Fatalf("%+v, vault %d", accounts, c.userUsdc())
	}
	if c.balance(alice) != 97_510_000 || c.balance(carol) != 287_350_000 || c.balance(bob) != 11_927_860 {
		t.Fatal(c.balance(alice), c.balance(carol), c.balance(bob))
	}
	must(t, c.W.CancelAsk(bob, ask))
	if got := c.csBalance(bob) + c.claimableCS(bob); got != 39_403_607_000 {
		t.Fatal("left of Bob's ask", got)
	}

	// 11: R2 rotates its signing key: a Bind to Bonds and Registry, the set to the nine copies and the vault
	id := c.W.Identities[1]
	file := filepath.Join(t.TempDir(), "next.key")
	_, err = keys.GenerateECKey(file)
	must(t, err)
	next, err := keys.LoadECKey(file)
	must(t, err)
	rec, err := c.W.Registry(1).Relayer(ctx, id.RelayerID)
	must(t, err)
	b := bindArgs(c, id.NodeWallet, id.Wallet.Address(), next, rec.CsReturn, rec.BindNonce, id.Wallet)
	if err := c.W.Bonds(1).BindUpdate(ctx, b); err != nil {
		t.Fatal("bindUpdate", err, c.W.LastRefusal(), rec.BindNonce)
	}
	if err := c.W.Registry(1).RotateSigner(ctx, next.Address(), b.WalletSig, [65]byte(b.SignerSig)); err != nil {
		t.Fatal("rotateSigner", err, c.W.LastRefusal())
	}
	c.W.Identities[1].Signer = next
	c.N[1].restartWith("")
	copies := cert.Targets(cert.Fact{Type: cert.SignerSet})
	if len(copies) != 9 {
		t.Fatal("copies", copies)
	}
	vaultNonce := func() uint64 {
		n, _ := c.finalBlock()
		nonce, _, err := c.W.VaultReader().Signers(ctx, n)
		must(t, err)
		return nonce
	}
	c.until("the set in every copy and the vault", 60, func() bool {
		for _, to := range copies {
			if c.W.CopyNonce(to) != 1 {
				return false
			}
		}
		return vaultNonce() == 1
	})
	c.run(3)
	refunded := new(big.Int)
	accountsRefunded := 0
	for _, i := range c.W.Identities {
		if r := c.W.Refunds(i.Submitter.Address()); r.Sign() > 0 {
			refunded.Add(refunded, r)
			accountsRefunded++
		}
	}
	// one update, one refund to the registered account that sent it
	if accountsRefunded != 1 || refunded.Cmp(big.NewInt(5e16)) >= 0 {
		t.Fatal("refunds", accountsRefunded, refunded)
	}

	// the epoch of the deposits has no slice (the fund was empty at its start): the next one buys with the fund, and at
	// its close R1, R2 and R3 are paid the CS in equal shares
	shares := func() (out [3]int64) {
		for i, x := range c.W.Identities {
			out[i] = c.claimableCS(x.CsReturn) + c.csBalance(x.CsReturn)
		}
		return out
	}
	t0, err := strconv.ParseInt(c.W.GenesisFact().Fields[14], 10, 64)
	must(t, err)
	// the fund buys at 0.020 as long as the band is there: after 3 days with no trade of 100 csUSDC the reference falls
	// and leaves the ask behind (D17), so Carol's neighbour trades every third day
	neighbour := user(4)
	c.fund(neighbour, 1_000*usdc)
	trade := func() {
		t.Helper()
		if _, err := c.W.ToExchange(neighbour, 100_200_000, 20_000); err != nil {
			t.Fatal(err, c.W.LastRefusal())
		}
		c.run(3)
	}
	c.W.SetBalance(bob, 40_000*micro)
	_, err = c.W.Ask(bob, 40_000*micro, 20_000)
	must(t, err)
	for day := 1; day < 7; day++ {
		c.jump(time.Duration(t0+int64(day)*86_400_000+90*60_000-c.W.NowMs()) * time.Millisecond)
		c.run(3)
		if day%3 == 0 {
			trade()
		}
	}
	// from the middle of an hour, so that no hour's two rounds fall in two slots
	c.jump(time.Duration(t0+7*86_400_000+30*60_000-c.W.NowMs()) * time.Millisecond)
	accounts, err = c.W.Token(0).Accounts(ctx)
	must(t, err)
	fund := int64(accounts.Fund)
	before := shares()
	hours := 0
	paid := func() bool {
		return slices.ContainsFunc(c.W.Relays(cert.Payout), func(r sim.RelayCall) bool {
			return r.Key == "1:0" && r.Outcome == "applied"
		})
	}
	for range 10 * 24 {
		if paid() {
			break
		}
		c.hour()
		if hours++; hours%72 == 0 && hours < 168 {
			trade()
		}
	}
	if !paid() {
		c.dump()
		t.Fatal("no Payout of the second epoch", c.W.Relays(cert.Payout))
	}
	c.run(3)
	got := shares()
	for i := range got {
		got[i] -= before[i]
	}
	t.Log("shares of the epoch, micro CS:", got)
	// 168 hourly slices of the fund at 0.020, shared by three (about 6 CS each for the 0.36 of the spec; here the fund
	// also has the neighbour's fees)
	whole := fund * 50 / 3 // micro CS a share would be if every slot took its slice
	t.Log("the fund", fund, "a whole share", whole)
	if got[0] < whole*9/10 || got[0] > whole || got[0] != got[1] || got[1] != got[2] {
		t.Fatal("shares", got, whole)
	}
}

// ---- 16.2: seven relayers -------------------------------------------------------------------------

// seven is the cast of 16.2: R1 to R3 founders and whitelist, a cap of 10,000 and 2,000 a day, price 0.020, and
// Grace's ask.
func seven(t *testing.T) *cluster {
	t.Helper()
	c := newCluster(t, options{Options: simOptions(7, 3, 20_000)})
	c.run(2)
	grace := user(7)
	c.W.SetBalance(grace, 100_000*micro)
	_, err := c.W.Ask(grace, 100_000*micro, 20_000)
	must(t, err)
	return c
}

// A: a deposit with one relayer offline and one wrong.
func TestScenario16_2_A(t *testing.T) {
	t.Parallel()
	c := seven(t)
	erin := user(5)
	const r5, r7 = 4, 6
	c.stop(r5)
	c.N[r7].restartWith("wrong-mint")
	c.fund(erin, 1_500*usdc)
	c.until("the conversion", 30, func() bool { return c.holds(erin) > 0 })
	// 1,500 less the bridge fee of 7.5 and the conversion's maximum of 20, which buys 999 CS after the swap fee
	if c.balance(erin) != 1_472_500_000 || c.holds(erin) != 999*micro {
		t.Fatal("Erin", c.balance(erin), c.holds(erin))
	}

	bit := func(i int) uint64 {
		for k, j := range c.bySigner([]int{0, 1, 2, 3, 4, 5, 6}) {
			if i == j {
				return 1 << k
			}
		}
		return 0
	}
	// what R7 signed: the deposit's Mint with one unit more
	right := c.W.MintFact(0)
	wrong := right
	wrong.Fields = slices.Clone(right.Fields)
	wrong.Fields[2] = "1500.000001"
	c.until("R7's signature known as another", 30, func() bool {
		rec, err := c.W.Mint(0).MintRecord(ctx, 0)
		must(t, err)
		if rec.OtherMask != 0 {
			return true
		}
		// anyone reports it: the certificate R7 publishes
		f, ok, err := c.N[r7].pub.GetCert(cert.Mint, "0")
		must(t, err)
		if ok {
			_, _ = c.W.Mint(0).ReportMintSigs(ctx, wrong, [][65]byte{[65]byte(hexutil.MustDecode(f.Signature))})
		}
		return false
	})
	rec, err := c.W.Mint(0).MintRecord(ctx, 0)
	must(t, err)
	if rec.OtherMask != bit(r7) {
		t.Fatalf("the orphan mark is not R7's alone: %b, R7 %b", rec.OtherMask, bit(r7))
	}
	if rec.Mask&(bit(r7)|bit(r5)) != 0 {
		t.Fatalf("R7 or R5 counted as signer: %b", rec.Mask)
	}
	if _, open, err := c.W.Mint(0).Mismatch(ctx); err != nil || open {
		t.Fatal("one wrong signature blocks", open, err)
	}
	c.run(3)
	// R7 is as wrong about the chain as about what it signs: it takes the right mint for a false one and pauses, the
	// one pause any relayer has. Nothing else does, and the level is never full
	if p := c.W.PauseState(); p.Kind > 1 || p.HasBy && p.By != c.W.Identities[r7].NodeWallet {
		c.dump()
		t.Fatal(p)
	}
	if c.balance(erin) != 1_472_500_000 || c.W.Status(r7) != "Active" {
		t.Fatal(c.balance(erin), c.W.Status(r7))
	}
}

// B: a large withdrawal: at once with a whitelist majority, after 24 hours without; more than the daily cap is refused.
func TestScenario16_2_B(t *testing.T) {
	t.Parallel()
	c := seven(t)
	erin := user(5)
	c.fund(erin, 3_000*usdc)

	first := c.burn(erin, 1_200*usdc, evmUser(5), 7)
	if got := c.paid(first, 0, 1, 3, 5); got != 1_194_000_000 {
		t.Fatal("R1, R2, R4, R6:", got)
	}
	c.jump(25 * time.Hour)
	second := c.burn(erin, 1_200*usdc, evmUser(5), 7)
	id := second.claim.WithdrawalID
	if got := c.paid(second, 3, 4, 5, 6); got != 0 || c.W.Paid(id) {
		t.Fatal("R4 to R7 paid at once:", got)
	}
	c.run(5)
	c.jump(23 * time.Hour)
	c.run(2)
	_ = c.W.ExecuteQueued(8)
	if c.W.Paid(id) {
		t.Fatal("paid before 24 hours")
	}
	// after 24 hours the relayers pay it by themselves (spec 7.10), one of them, once
	c.jump(time.Hour)
	before := c.userUsdc()
	c.run(2)
	if got := before - c.userUsdc(); got != 1_194_000_000 || !c.W.Paid(id) {
		t.Fatal("after 24 hours:", got)
	}
	if pays := c.W.QueuePays(); len(pays) != 1 || pays[0].Paid != 1 {
		t.Fatal("queue payments of the relayers:", pays)
	}
	if c.W.PauseState().Kind != 0 {
		c.dump()
		t.Fatal("a queued claim that is right paused the bridge")
	}
	_, err := c.W.BurnForEvm(erin, 5_000*usdc, evmUser(5))
	c.refused(err, "daily cap")
}

// C: a false signature, proven by anyone, slashed by the six honest.
func TestScenario16_2_C(t *testing.T) {
	t.Parallel()
	c := seven(t)
	const r7 = 6
	liar := c.W.Identities[r7]
	to := liar.Signer.Address()
	next, err := c.W.Custody(0).NextWithdrawalID(ctx)
	must(t, err)
	claim := eip712.Claim{WithdrawalID: next + 64, To: to, Amount: big.NewInt(900 * micro)}
	sig := c.W.SignClaim(claim, r7)[0]
	before := c.userUsdc()
	c.refused(c.W.Claim(claim, [][65]byte{sig}), "NotEnoughSignatures")

	// anyone who sees the signature proves it: here with R1's `ctl prove-false-claim`
	file, err := json.Marshal(publish.ClaimFile{WithdrawalID: big.NewInt(int64(claim.WithdrawalID)).String(),
		To: to.Hex(), Amount: claim.Amount.String(), CreditsTo: hexutil.Encode(claim.CreditsTo[:]),
		Fallback: common.Address{}.Hex()})
	must(t, err)
	svc := control.NewService(c.N[0].r, control.Options{})
	plan, err := svc.Prepare(ctx, control.Op{Kind: "prove-false-claim", Payload: string(file),
		Members: []string{hexutil.Encode(sig[:])}})
	must(t, err)
	res, err := svc.Execute(ctx, plan.ID, nil)
	must(t, err)
	if _, ok, err := c.W.Custody(0).FalseClaimOf(ctx, to); err != nil || !ok {
		t.Fatalf("no proof: %v %+v", err, res)
	}

	c.until("slashed and out of the set", 60, func() bool {
		return c.W.Slashed(liar.NodeWallet) && c.W.Status(r7) == "Slashed" && c.W.CopyNonce(cert.TargetBonds) == 1 &&
			c.W.CopyNonce(cert.TargetToken) == 1
	})
	relayed := c.appliedTo(cert.FalseClaim, cert.TargetBonds)
	if len(relayed) != 1 || relayed[0] == r7 {
		t.Fatal("FalseClaim applied by", relayed)
	}
	bond, ok, err := c.W.Bonds(0).Bond(ctx, liar.NodeWallet)
	must(t, err)
	if !ok || bond.SlashID < 0 || bond.BondCS != 0 {
		t.Fatalf("%+v", bond)
	}
	slash, ok, err := c.W.Bonds(0).Slash(ctx, uint64(bond.SlashID))
	must(t, err)
	if !ok || slash.ReserveCS != 100_000*micro || slash.ProverShare != 10_000*micro ||
		slash.Prover != c.W.Identities[0].NodeWallet || slash.Signer != to {
		t.Fatalf("%+v", slash)
	}
	reserve, err := c.W.Bonds(0).Reserve(ctx)
	must(t, err)
	if reserve.Total != 100_000*micro || reserve.UnpaidProverShares != 10_000*micro {
		t.Fatalf("%+v", reserve)
	}

	// N = 6, T = 4, U = 4, on Credits and on the vault
	c.until("the set of six on the vault", 30, func() bool {
		n, _ := c.finalBlock()
		nonce, signers, err := c.W.VaultReader().Signers(ctx, n)
		must(t, err)
		return nonce == 1 && len(signers) == 6
	})
	n, _ := c.finalBlock()
	th, u, err := c.W.VaultReader().Thresholds(ctx, n)
	must(t, err)
	set, err := c.W.Token(0).CopySet(ctx, -1)
	must(t, err)
	if th != 4 || u != 4 || len(set.Members) != 6 {
		t.Fatal("T, U, N", th, u, len(set.Members))
	}
	if got := before - c.userUsdc(); got != 0 {
		t.Fatal("the vault paid", got)
	}
	// the slashed member stays listed unbonded until Registry takes it out: fewer than T such members are an alarm and
	// no failure, so nothing is paused
	if paused, _ := c.vaultPaused(); paused || c.W.PauseState().Kind != 0 {
		c.dump()
		t.Fatal("a slash paused the bridge", c.W.PauseState())
	}
}

// D: csUSDC above the vault's USDC. One pause leaves Frank's small withdrawal open, a second stops it for 72 hours.
func TestScenario16_2_D(t *testing.T) {
	t.Parallel()
	c := seven(t)
	frank := user(6)
	c.fund(frank, 1_000*usdc)
	first := c.burn(frank, 300*usdc, evmUser(6), 7)
	second := c.burn(frank, 200*usdc, evmUser(6), 7)

	const r1, r3 = 0, 2
	c.stop(1, 2, 3, 4, 5, 6)
	c.W.ForceMint(user(9), 5_000*usdc)
	c.until("R1 pauses both chains", 20, func() bool {
		paused, _ := c.vaultPaused()
		return paused && c.W.PauseState().Kind == 1
	})
	if !c.failedCheck(r1, "i1") {
		c.dump()
		t.Fatal("R1 paused without i1")
	}
	if _, err := c.W.TryDeposit(frank, 100*usdc, 0); err == nil {
		t.Fatal("a deposit during a pause")
	}
	if got := c.paid(first, 0, 1, 3, 4); got != 298_500_000 {
		t.Fatal("Frank got", got)
	}

	c.start(r3)
	c.until("R3 makes it full", 20, func() bool {
		_, full := c.vaultPaused()
		return full && c.W.PauseState().Kind == 2
	})
	c.refused(c.payWith(second, 0, 1, 3, 4), "FullyPaused")

	// U = 5 of 7 lift it, on each chain; four do not
	nonce := c.W.PauseState().Nonce
	for i := range 4 {
		must(t, c.W.Token(i).ApproveUnpause(ctx, nonce, false))
	}
	c.refused(c.vaultSend("unpause", eip712.Unpause{Nonce: 1}, 0, 1, 2, 3), "NotEnoughSignatures")
	if c.W.PauseState().Kind != 2 {
		t.Fatal("four lifted Token's pause")
	}

	// not solved in 72 hours, and no third pauser: the pause falls back to single and Frank is paid
	c.stop(r1, r3)
	c.W.Advance(73 * time.Hour)
	if paused, full := c.vaultPaused(); !paused || full || c.W.PauseState().Kind != 1 {
		t.Fatal("after 72 hours", paused, full, c.W.PauseState())
	}
	if got := c.paid(second, 0, 1, 3, 4); got != 199_000_000 {
		t.Fatal("Frank got", got)
	}
	must(t, c.W.Token(4).ApproveUnpause(ctx, nonce, false))
	must(t, c.vaultSend("unpause", eip712.Unpause{Nonce: 1}, 0, 1, 2, 3, 4))
	if paused, _ := c.vaultPaused(); paused || c.W.PauseState().Kind != 0 {
		t.Fatal("five did not lift it", c.W.PauseState())
	}
}

// The first day here is the genesis day, so that the trades come before any idle day: with no qualifying trade ever,
// the reference falls from the first band after the genesis.
//
// E: the price band. 0.015 is refused and 0.019 accepted; the day's trades average 0.0195, which is the next day's
// reference; after three days without a trade it starts to fall.
func TestScenario16_2_E(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: simOptions(7, 3, 20_000)})
	c.run(2)
	grace, heidi, buyer := user(7), user(8), user(9)
	if ref, floor, ceil := c.W.Band(); ref != 20_000 || floor != 19_000 || ceil != 24_000 {
		t.Fatal("the band of day 1", ref, floor, ceil)
	}
	day := func() {
		now := c.W.Clock.Now().UTC()
		c.jump(now.Truncate(24 * time.Hour).Add(24*time.Hour + time.Minute).Sub(now))
		c.run(6)
	}
	c.fund(buyer, 500*usdc)
	c.run(3)
	if c.balance(buyer) == 0 || c.holds(buyer) != 0 {
		t.Fatal("the buyer", c.balance(buyer), c.holds(buyer))
	}
	c.W.SetBalance(grace, 10_000*micro)
	c.W.SetBalance(heidi, 10_000*micro)
	if _, err := c.W.Ask(grace, 10_000*micro, 15_000); err == nil {
		t.Fatal("an ask at 0.015 was taken")
	}
	if got := c.W.LastRefusal(); !strings.Contains(got, "outside the band") {
		t.Fatal("refused for", got)
	}
	_, err := c.W.Ask(grace, 10_000*micro, 19_000)
	must(t, err)
	_, err = c.W.Ask(heidi, 10_000*micro, 20_000)
	must(t, err)
	// 10,000 CS at each price: 390 csUSDC after the swap fee
	_, err = c.W.ToExchange(buyer, 390_390_391, 20_000)
	must(t, err)
	c.until("both asks bought", 30, func() bool { return c.holds(buyer) >= 20_000*micro })

	bandIs := func(when string, ref units.Price) {
		t.Helper()
		if got, floor, ceil := c.W.Band(); got != ref || floor != (ref*95+99)/100 || ceil != ref*120/100 {
			c.dump()
			t.Fatal(when, "the band is", got, floor, ceil, "want the reference", ref)
		}
	}
	day()
	bandIs("day 2:", 19_500)
	day()
	bandIs("after one quiet day:", 19_500)
	day()
	bandIs("after two:", 19_500)
	day()
	bandIs("after three:", 18_525)
}
