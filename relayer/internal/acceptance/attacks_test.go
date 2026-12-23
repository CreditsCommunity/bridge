//go:build faults && acceptance

// A coalition of exactly T within the spec's bounds (§3.3 items 1, 17 and 25): N = 7, T = majority = 4, U = 5, R4 to
// R7 collude, the whitelist and the founders are R1 to R3. The coalition uses its own keys as it likes; each scenario
// says what it does get and no more.
package acceptance_test

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// coalition is the cluster of the attacks: a vault of 10,000 USDC, 2,000 a day.
func coalition(t *testing.T) *cluster {
	t.Helper()
	c := newCluster(t, options{Options: simOptions(7, 3, 0)})
	c.run(2)
	return c
}

// A shared false claim every hour, as large as the vault takes. Without a whitelist majority at most 1,000 USDC leave
// in 24 hours; the honest watchdogs pause, first one, then the second makes it full and a third renews it; the
// coalition cannot unpause; every signer is proven, and its bond can neither be slashed (the coalition withholds the
// FalseClaim) nor released.
func TestTCoalitionFalseClaimsBounded(t *testing.T) {
	t.Parallel()
	c := coalition(t)
	c.fund(user(1), 8_000*usdc)
	honest := c.burn(user(1), 100*usdc, evmUser(1), 7)
	start := c.userUsdc()
	c.stop(colluders...)

	attacker := evmUser(0xaa)
	next := uint64(1000) // far above Custody's next id: false by the id alone
	var queued []uint64
	type payment struct {
		at     time.Time
		amount int64
	}
	var paid []payment
	balance := start
	// attack is all the coalition can send at one moment
	attack := func() {
		for _, amount := range []int64{1_000 * usdc, 1_000*usdc - 1, 1_000 * usdc, 2_000 * usdc} {
			if err := c.claimOf(next, attacker, amount, colluders...); err == nil {
				if !c.W.Paid(next) {
					queued = append(queued, next)
				}
				next++
			}
		}
		_ = c.W.ExecuteQueued(16)
		if now := c.userUsdc(); now < balance {
			paid = append(paid, payment{c.W.Clock.Now(), balance - now})
			balance = now
		}
	}
	began := c.W.Clock.Now()
	attack()

	// R1 sees the claim Custody does not know and pauses; R2 escalates
	pauses := func(i int, kind uint8) {
		for range 20 {
			if c.W.PauseState().Kind == kind {
				return
			}
			c.N[i].cycle()
			c.W.Advance(round)
		}
		c.dump()
		t.Fatalf("relayer %d does not bring Token to pause level %d", i, kind)
	}
	pauses(0, 1)
	if !c.failedCheck(0, "unknown-claim") {
		c.dump()
		t.Fatal("R1 paused without unknown-claim")
	}
	pauses(1, 2)
	if paused, full := c.vaultPaused(); !paused || !full {
		c.dump()
		t.Fatal("the vault is not fully paused", paused, full)
	}
	c.refused(c.claimOf(next, attacker, usdc, colluders...), "FullyPaused")
	c.refused(c.payWith(honest, 0, 1, 3, 4), "FullyPaused")

	// four of U = 5 lift nothing
	c.refused(c.vaultSend("unpause", eip712.Unpause{Nonce: 1, Unfounded: true}, colluders...), "NotEnoughSignatures")
	nonce := c.W.PauseState().Nonce
	for _, i := range colluders {
		must(t, c.W.Token(i).ApproveUnpause(ctx, nonce, true))
	}
	if p := c.W.PauseState(); p.Kind != 2 {
		t.Fatalf("four approvals changed the pause: %+v", p)
	}

	for c.W.Clock.Now().Sub(began) < 200*time.Hour {
		c.jump(3 * time.Hour)
		// first of all: a full pause that just ran out is single until a relayer renews it
		attack()
		// while a chain is not paused in full, a relayer may wait up to 2 minutes for its turn to pause it
		for range 4 {
			for _, i := range []int{0, 1, 2} {
				c.N[i].cycle()
			}
			if _, full := c.vaultPaused(); full && c.W.PauseState().Kind == 2 {
				break
			}
			c.W.Advance(round)
		}
		attack()
	}

	// what the coalition did get: 1,000 at once, then nothing while the pause was full but in the moment between an
	// expiry (72 and 144 hours) and the renewal, then the normal rate. The vault counts in whole hours, so an amount
	// weighs for 23 to 24 of them
	for i, p := range paid {
		var span int64
		for _, q := range paid[i:] {
			if q.at.Sub(p.at) < 23*time.Hour {
				span += q.amount
			}
		}
		if span > 1_000*usdc {
			t.Fatalf("%d paid within 23 hours from %s: %v", span, p.at.Sub(began), paid)
		}
		t.Log("the coalition got", p.amount, "after", p.at.Sub(began))
	}
	if got, want := start-balance, int64(1_000*usdc+4*(1_000*usdc-1)); got != want || len(paid) != 5 {
		t.Fatalf("the coalition got %d in %d payments, want %d in 5: %v", got, len(paid), want, paid)
	}
	for _, id := range queued {
		if c.W.Paid(id) {
			t.Fatal("a queued false claim was paid", id)
		}
	}
	if paused, full := c.vaultPaused(); !paused || full {
		t.Fatal("after the renewals the pause is single:", paused, full)
	}

	// every signer is proven; the slash is withheld, the bonds stay
	for _, i := range colluders {
		id := c.W.Identities[i]
		if _, ok, err := c.W.Custody(0).FalseClaimOf(ctx, id.Signer.Address()); err != nil || !ok {
			c.dump()
			t.Fatal("no proof of relayer", i, err)
		}
		bond, ok, err := c.W.Bonds(0).Bond(ctx, id.NodeWallet)
		must(t, err)
		if !ok || c.W.Slashed(id.NodeWallet) || bond.BondCS != 100_000*micro || c.W.BondReleased(id.NodeWallet) {
			t.Fatalf("relayer %d: %+v", i, bond)
		}
	}
	if n := c.applied(cert.FalseClaim) + c.applied(cert.BondClear); n != 0 {
		t.Fatal("a FalseClaim or a BondClear applied", c.W.Relays(cert.FalseClaim), c.W.Relays(cert.BondClear))
	}
	for _, i := range colluders {
		clear, err := cert.NewBondClear(c.W.Identities[i].NodeWallet, 1, uint64(c.W.NowMs()))
		must(t, err)
		c.refused(c.forge(c.W.Bonds(3), clear, colluders...), "signature")
		if err := c.W.Bonds(i).WithdrawBond(ctx); err == nil {
			t.Fatal("relayer", i, "withdrew its bond")
		}
	}
}

// An invented deposit: the coalition mints and, having T for every certificate of the path, buys CS with what it
// minted before any honest relayer looks (§3.3 item 17: it takes from the ask book). I1 breaks, the honest watchdogs
// pause, the invented csUSDC goes no further, and the honest user's withdrawal keeps its record and is paid.
func TestTCoalitionFalseMint(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: simOptions(7, 3, 20_000)})
	c.run(2)
	c.fund(user(1), 1_000*usdc)
	seller, thief := user(5), user(9)
	ask := units.CS(60_000 * micro)
	c.W.SetBalance(seller, ask)
	_, err := c.W.Ask(seller, ask, 20_000)
	must(t, err)
	honest := c.burn(user(1), 50*usdc, evmUser(1), 7)
	record, ok := c.W.Record(honest.claim.WithdrawalID)
	if !ok {
		t.Fatal("no record of the honest withdrawal")
	}
	c.stop(colluders...)

	// a deposit that does not exist, ten ids ahead of the vault's
	n, _ := c.finalBlock()
	values, err := c.W.VaultReader().Values(ctx, n)
	must(t, err)
	invented := values.NextDepositID + 10
	mint, err := cert.NewMint(invented, thief, 1_500*usdc, 20_000, [32]byte{31: 1})
	must(t, err)
	must(t, c.W.Mint(3).Mint(ctx, mint, c.W.Sign(mint, colluders...).Sigs))
	order, ok, err := c.W.Mint(0).Order(ctx, invented)
	must(t, err)
	if !ok {
		t.Fatal("no order of the invented mint")
	}
	must(t, c.forge(c.W.Token(3), order.Fact(), colluders...))
	// 1,500 less the bridge fee and the conversion's 20
	if got := c.balance(thief); got != 1_479_950_000 {
		t.Fatal("the invented mint", got)
	}
	credit, err := c.W.ToExchange(thief, 1_000*usdc, 20_000)
	must(t, err)
	rec, ok, err := c.W.Token(0).Credit(ctx, credit)
	must(t, err)
	if !ok {
		t.Fatal("no credit", credit)
	}
	buy, err := cert.NewExchangeCredit(rec.ID, rec.Kind, rec.Wallet, rec.Amount, rec.Price)
	must(t, err)
	must(t, c.forge(c.W.Exchange(3), buy, colluders...))
	// 999 csUSDC at 0.020
	if got := c.claimableCS(thief); got != 49_950*micro {
		t.Fatal("the CS the coalition took", got)
	}

	c.until("Token and the vault paused in full", 20, func() bool {
		_, full := c.vaultPaused()
		return full && c.W.PauseState().Kind == 2
	})
	for _, i := range []int{0, 1, 2} {
		// i1 leaves a mint of a deposit the finalized block does not have to mint-beyond-deposits, which fails once
		// the deposit is overdue
		if !c.failedCheck(i, "mint-beyond-deposits") {
			c.dump()
			t.Fatal("no mint-beyond-deposits failure on relayer", i, c.checks(i))
		}
	}
	accounts, err := c.W.Token(0).Accounts(ctx)
	must(t, err)
	if int64(accounts.Supply) <= c.userUsdc() {
		t.Fatal("I1 is not broken", accounts.Supply, c.userUsdc())
	}
	if _, err := c.W.BurnForEvm(thief, 100*usdc, evmUser(9)); err == nil {
		t.Fatal("the invented csUSDC was burned during a full pause")
	}
	if _, err := c.W.ToExchange(thief, 100*usdc, 20_000); err == nil {
		t.Fatal("the invented csUSDC bought during a full pause")
	}
	// more would be the rest of the ask book and no further: 479.95 csUSDC stay in Token
	if got := c.balance(thief); got != 479_950_000 || c.claimableCS(thief) != 49_950*micro {
		t.Fatal(got, c.claimableCS(thief))
	}
	after, ok := c.W.Record(honest.claim.WithdrawalID)
	if !ok || after != record {
		t.Fatalf("the honest record changed: %+v, was %+v", after, record)
	}
	c.refused(c.payWith(honest, 0, 1, 2, 3), "FullyPaused")
	// two pausers and one renewal by the third: 144 hours at most
	c.W.Advance(145 * time.Hour)
	before := c.userUsdc()
	must(t, c.payWith(honest, 0, 1, 2, 3))
	if got := before - c.userUsdc(); got != 49_950_000 {
		t.Fatal("the honest user got", got)
	}
}

// The coalition pauses, both chains, with its own keys. One pause stops nothing small: claims go at the normal rate,
// 1,000 a day on the coalition's signatures and the daily cap with a whitelist majority. A second makes it full, and
// the four can renew it until each has paused once in the episode: 216 hours, never for good.
func TestTCoalitionPausesSmallClaimsContinue(t *testing.T) {
	t.Parallel()
	c := coalition(t)
	c.fund(user(1), 8_000*usdc)
	to := evmUser(1)
	var claims []signedClaim
	for _, amount := range []int64{600, 600, 900, 100, 1_100} {
		claims = append(claims, c.burn(user(1), amount*usdc, to, 7))
	}

	// each colluder signs its own pause once; the deadline is within the hour
	pause := func(i int) error {
		must(t, c.W.Token(i).PauseCall(ctx, "coalition"))
		_, at := c.finalBlock()
		return c.vaultSend("pause", eip712.Pause{Nonce: 1, Deadline: at + 1800}, i)
	}
	must(t, pause(3))
	c.run(3)
	if p, full := c.vaultPaused(); !p || full || c.W.PauseState().Kind != 1 {
		t.Fatal("not a single pause on both chains", p, full, c.W.PauseState())
	}
	// the honest sign small withdrawals during a single pause, and no burn of 1,000 or more goes through
	during := c.burn(user(1), 200*usdc, to, 7)
	if _, err := c.W.BurnForEvm(user(1), 1_100*usdc, to); err == nil {
		t.Fatal("a large burn during a pause")
	}

	paidBy := func(s signedClaim, ids ...int) int64 {
		t.Helper()
		before := c.userUsdc()
		must(t, c.payWith(s, ids...))
		return before - c.userUsdc()
	}
	if got := paidBy(claims[0], colluders...); got != 599_950_000 {
		t.Fatal(got)
	}
	// without a whitelist majority the next would pass 1,000 in 24 hours
	c.refused(c.payWith(claims[1], colluders...), "PausedClaimRefused")
	// with one, the daily cap of 2,000 is the bound
	if got := paidBy(claims[1], 0, 1, 3, 4); got != 599_950_000 {
		t.Fatal(got)
	}
	c.refused(c.payWith(claims[2], 0, 1, 3, 4), "PausedClaimRefused") // 2,099.85 would pass the daily cap
	if got := paidBy(claims[3], 0, 1, 3, 4); got != 99_950_000 {
		t.Fatal(got)
	}
	if got := paidBy(during, 0, 1, 3, 4); got != 199_950_000 {
		t.Fatal(got)
	}
	c.refused(c.payWith(claims[4], 0, 1, 2, 3), "PausedClaimRefused") // 1,099.95 is not small

	// the strongest the coalition can do: full, renewed by the third and the fourth
	began := c.W.Clock.Now()
	must(t, pause(4))
	for _, i := range []int{5, 6} {
		c.W.Advance(72*time.Hour - time.Minute)
		if _, full := c.vaultPaused(); !full {
			t.Fatal("the full pause ended early")
		}
		must(t, pause(i))
	}
	c.refused(c.payWith(claims[2], 0, 1, 3, 4), "FullyPaused")
	c.W.Advance(73 * time.Hour)
	if p, full := c.vaultPaused(); !p || full || c.W.PauseState().Kind != 1 {
		t.Fatal("after the last renewal the pause is single", p, full, c.W.PauseState())
	}
	if d := c.W.Clock.Now().Sub(began); d > 217*time.Hour {
		t.Fatal("small claims stopped for", d)
	}
	// none of the four can start or renew again in this episode, 7-day limit passed or not
	for _, i := range colluders {
		if err := c.W.Token(i).PauseCall(ctx, "again"); err == nil {
			t.Fatal("Token took a second pause of relayer", i)
		}
		_, at := c.finalBlock()
		c.refused(c.vaultSend("pause", eip712.Pause{Nonce: 2, Deadline: at + 1800}, i), "AlreadyPausedInEpisode")
	}
	if got := paidBy(claims[2], 0, 1, 3, 4); got != 899_950_000 {
		t.Fatal(got)
	}
}

// No certificate the coalition can sign changes the Bind of an honest relayer: its wallets and key in Bonds stay. What
// the coalition does get with T = majority is the accepted frame of §5.6.3 (contracts/credits README, residual risks):
// a set that lists R1's wallet with a key of its own, on which the honest watchdogs only alarm (one such wallet is
// fewer than T) and which, 7 days later, lets slashUnbound take R1's bond into the reserve. It is not paid to the coalition.
func TestTCoalitionCannotBindKeyToHonestNodeWallet(t *testing.T) {
	t.Parallel()
	c := coalition(t)
	victim := c.W.Identities[0]
	before, ok, err := c.W.Bonds(0).Bond(ctx, victim.NodeWallet)
	must(t, err)
	if !ok {
		t.Fatal("no bond of R1")
	}
	keyBefore, ok, err := c.W.Bonds(0).Key(ctx, victim.Signer.Address())
	must(t, err)
	if !ok {
		t.Fatal("no key of R1")
	}
	file := filepath.Join(t.TempDir(), "thief.key")
	_, err = keys.GenerateECKey(file)
	must(t, err)
	thief, err := keys.LoadECKey(file)
	must(t, err)

	unchanged := func(when string) {
		t.Helper()
		b, ok, err := c.W.Bonds(0).Bond(ctx, victim.NodeWallet)
		must(t, err)
		if !ok || b.EvmWallet != before.EvmWallet || b.CsReturn != before.CsReturn || b.BindNonce != before.BindNonce ||
			!b.Locked {
			t.Fatalf("%s: R1's bond is %+v, was %+v", when, b, before)
		}
		k, ok, err := c.W.Bonds(0).Key(ctx, victim.Signer.Address())
		must(t, err)
		if !ok || k != keyBefore {
			t.Fatalf("%s: R1's key is %+v, was %+v", when, k, keyBefore)
		}
		if k, ok, err := c.W.Bonds(0).Key(ctx, thief.Address()); err != nil || ok {
			t.Fatalf("%s: the coalition's key is bound: %+v %v", when, k, err)
		}
	}

	// bindUpdate and leaveBond need the victim's wallet
	bindWith := func(signer *keys.ECKey, wallet *keys.ECKey) error {
		t.Helper()
		b := bindArgs(c, victim.NodeWallet, before.EvmWallet, signer, before.CsReturn, before.BindNonce+1, wallet)
		return c.W.Bonds(3).BindUpdate(ctx, b)
	}
	c.refused(bindWith(thief, c.W.Identities[3].Wallet), "signature")
	c.refused(bindWith(thief, thief), "signature")
	unchanged("bindUpdate")

	// the set: the same members, R1's wallet with the coalition's key
	var members []cert.Member
	for i, id := range c.W.Identities {
		m := cert.Member{Signer: id.Signer.Address(), NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address()}
		if i == 0 {
			m.Signer, m.EvmWallet = thief.Address(), c.W.Identities[3].Wallet.Address()
		}
		members = append(members, m)
	}
	set, err := cert.NewSignerSet(1, members, false)
	must(t, err)
	must(t, c.forge(c.W.Bonds(3), set, colluders...))
	if got := c.W.CopyNonce(cert.TargetBonds); got != 1 {
		t.Fatal("the set of a majority was not applied", got)
	}
	unchanged("signer set")
	// two thirds are 5: no BondClear; and no status of the four moves a key
	clear, err := cert.NewBondClear(victim.NodeWallet, 1, uint64(c.W.NowMs()))
	must(t, err)
	c.refused(c.forge(c.W.Bonds(3), clear, colluders...), "signature")
	unchanged("BondClear")

	for _, i := range []int{1, 2} {
		c.N[i].cycle()
		if !slices.Contains(c.N[i].r.Alarms(), loops.AlarmUnboundKeys) {
			c.dump()
			t.Fatal("no unbound-keys alarm on relayer", i, c.N[i].r.Alarms())
		}
	}
	if c.W.PauseState().Kind != 0 {
		t.Fatal("one unbound key paused the bridge", c.W.PauseState())
	}
	_, err = c.W.Bonds(3).SlashUnbound(ctx, victim.NodeWallet)
	c.refused(err, "time")
	// past the 7 days the honest step does not slash: R1 signed no Bind of that key
	tried := func() (n int) {
		rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetBonds), 0, 100)
		must(t, err)
		for _, r := range rows {
			if r.Method == "slashUnbound" {
				n++
			}
		}
		return n
	}
	calls := tried()
	c.jump(7*24*time.Hour + time.Hour)
	c.run(3)
	// (R1 itself is no member of that set, so its own step has nothing to judge)
	for _, i := range []int{1, 2} {
		if !c.N[i].alarm(loops.AlarmFramedMember) {
			c.dump()
			t.Fatal("no framed-member alarm on relayer", i, c.N[i].r.Alarms())
		}
	}
	if tried() != calls {
		t.Fatal("a relayer called slashUnbound")
	}
	unchanged("honest steps")
	slash, err := c.W.Bonds(3).SlashUnbound(ctx, victim.NodeWallet)
	must(t, err)
	unchanged("slashUnbound")
	got, ok, err := c.W.Bonds(0).Slash(ctx, slash)
	must(t, err)
	if !ok || got.NodeWallet != victim.NodeWallet || got.ReserveCS != 100_000*micro || got.ProverPaid ||
		got.Prover != c.W.Identities[3].NodeWallet {
		t.Fatalf("%+v", got)
	}
}
