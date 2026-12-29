package loops_test

import (
	"context"
	"errors"
	"math/big"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

const usd = units.CsUSDC(1_000_000)

func user(n byte) [32]byte { return [32]byte{0: 0xee, 31: n} }

// refresh is Refresh with a passing watchdog (Task 26 sets it).
func (e *env) refresh(t *testing.T) {
	t.Helper()
	must(t, e.L.Refresh(ctx))
	e.L.WatchdogOK = true
}

// cycle is one relayer's refresh and its three deposit steps.
func (e *env) cycle(t *testing.T) {
	t.Helper()
	e.refresh(t)
	must(t, loops.DepositStep(ctx, e.L))
	must(t, loops.MintOrderStep(ctx, e.L))
	must(t, loops.ReportMintStep(ctx, e.L))
}

// finalize lets the Polygon blocks of what happened become final.
func (c *cluster) finalize() { c.W.Advance(10 * time.Second) }

// run is n rounds of every relayer's loops and pipeline.
func (c *cluster) run(t *testing.T, n int) {
	t.Helper()
	for range n {
		for _, e := range c.Envs {
			e.cycle(t)
		}
		c.pipe(t)
	}
}

// jump moves the time on by d, as if every watch had seen the blocks in between.
func (c *cluster) jump(t *testing.T, d time.Duration) {
	t.Helper()
	c.W.Advance(d)
	for _, e := range c.Envs {
		must(t, c.W.PrimeStore(e.Store, watched))
	}
}

func (e *env) alarm(name string) bool { return slices.Contains(e.L.Alarms, name) }

// signed is the Mint this relayer signed for a deposit id.
func (e *env) signed(t *testing.T, ty cert.Type, id uint64) (cert.Fact, bool) {
	t.Helper()
	rec, ok, err := e.Store.Cert(ty, strconv.FormatUint(id, 10))
	must(t, err)
	if !ok || rec.Sig == ([65]byte{}) {
		return cert.Fact{}, false
	}
	f, err := cert.Parse(rec.Type, rec.Fields, rec.Payload)
	must(t, err)
	return f, true
}

func (e *env) cursor(t *testing.T, name string) uint64 {
	t.Helper()
	v, err := e.Store.Cursor(name)
	must(t, err)
	return v
}

// mintDirect mints deposit id outside the loops, signed by the relayers ids.
func (c *cluster) mintDirect(t *testing.T, id uint64, ids ...int) {
	t.Helper()
	s := c.W.Sign(c.W.MintFact(id), ids...)
	if err := c.W.Mint(ids[0]).Mint(ctx, s.Fact, s.Sigs); err != nil {
		t.Fatalf("mint %d: %v (%s)", id, err, c.W.LastRefusal())
	}
}

// view relays a vault view of the present hour to the targets; an hour must have passed since the last one.
func (c *cluster) view(t *testing.T, v cert.VaultValues, targets ...contracts.Common) {
	t.Helper()
	f, err := cert.NewVaultView(uint64(c.W.NowMs()/3_600_000), v)
	must(t, err)
	for _, x := range targets {
		if _, err := x.Relay(ctx, c.W.Sign(f, 0, 1)); err != nil {
			t.Fatalf("view: %v (%s)", err, c.W.LastRefusal())
		}
	}
}

func (c *cluster) mints(t *testing.T) (applied int) {
	for _, r := range c.W.Relays(cert.Mint) {
		if r.Outcome == "applied" {
			applied++
		}
	}
	return applied
}

func TestRefreshReadsTheView(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[1]
	must(t, e.L.Refresh(ctx))
	v := e.L.View
	if v.NowMs != c.W.NowMs() || v.RegistryState != "Normal" || v.Blocked || v.BlockDepositLimit != nil ||
		v.MintMismatch != nil || v.TokenPause.Kind != 0 || len(v.Copies[cert.TargetMint].Members) != 3 ||
		e.L.Finalized == nil || !e.L.Health.Synced || e.L.WatchdogOK {
		t.Fatalf("%+v %+v", v, e.L.Health)
	}
	members := v.Copies[cert.TargetMint].Members
	if members[e.L.Self.MemberIndex[cert.TargetMint]].Signer != e.W.Identities[1].Signer.Address() {
		t.Fatalf("member index %v", e.L.Self.MemberIndex)
	}
}

// A failed Refresh leaves nothing that looks fresh.
func TestRefreshFailureLeavesNothing(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	e.refresh(t)
	c.W.SourceFault(1, sim.Fault{HashDisagreeAt: e.L.Finalized.Number.Uint64() + 1})
	c.W.Advance(2 * time.Second)
	err := e.L.Refresh(ctx)
	if !errors.Is(err, evm.ErrDisagree) || !e.alarm("evm-disagree") {
		t.Fatalf("%v %v", err, e.L.Alarms)
	}
	if e.L.Finalized != nil || e.L.View.NowMs != 0 || e.L.View.RegistryState != "" || e.L.View.Copies != nil ||
		e.L.Health.Synced || e.L.WatchdogOK || e.L.Self.MemberIndex != nil {
		t.Fatalf("stale: %+v %+v", e.L.View, e.L.Health)
	}
}

func TestCanSignWhileWatchdogFails(t *testing.T) {
	t.Parallel()
	e := &loops.Env{}
	for _, ty := range []cert.Type{cert.Mint, cert.MintOrder, cert.Decision, cert.Payout} {
		if e.CanSign(ty, false) {
			t.Error(ty.Name())
		}
	}
	if !e.CanSign(cert.Burn, false) || !e.CanSign(cert.SignerSet, false) || !e.CanSign(cert.Decision, true) ||
		e.CanSign(cert.Mint, true) {
		t.Error("watchdog rule")
	}
}

func TestMintSignedAndSubmittedOnce(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	id := c.W.Deposit(user(1), 100*usd, 30_000)
	c.finalize()
	c.run(t, 1)
	for _, e := range c.Envs {
		f, ok := e.signed(t, cert.Mint, id)
		if !ok || f.FieldsText() != c.W.MintFact(id).FieldsText() {
			t.Fatalf("%+v", f)
		}
		if f.Fields[2] != "100000000" || f.Fields[3] != "30000" {
			t.Fatalf("%v", f.Fields)
		}
	}
	c.run(t, 2)
	if !c.W.Minted(id) || c.mints(t) != 1 || len(c.W.Relays(cert.Mint)) != 1 {
		t.Fatalf("%+v", c.W.Relays(cert.Mint))
	}
	for _, e := range c.Envs {
		if got := e.cursor(t, store.CurNextDeposit); got != 1 {
			t.Fatalf("cursor %d", got)
		}
	}
}

func TestMintPriceClamped(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	id := c.W.DepositOld(user(1), 100*usd, 1_000_000_000_001)
	c.finalize()
	c.run(t, 2)
	if !c.W.Minted(id) {
		t.Fatal("not minted")
	}
	for _, e := range c.Envs {
		f, ok := e.signed(t, cert.Mint, id)
		h, have, err := e.Store.SignedMint(id)
		must(t, err)
		if !ok || f.Fields[3] != "1000000000000" || !have || h != f.StructHash(c.W.Bridge()) {
			t.Fatalf("%v", f.Fields)
		}
	}
}

func TestDepositWaitsForFinality(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	id := c.W.Deposit(user(1), 100*usd, 0)
	e := c.Envs[0]
	e.cycle(t)
	if _, ok := e.signed(t, cert.Mint, id); ok {
		t.Fatal("signed before finality")
	}
	c.finalize()
	e.cycle(t)
	if _, ok := e.signed(t, cert.Mint, id); !ok {
		t.Fatal("not signed")
	}
}

// deposits makes n deposits, each in its own Polygon block, and finalizes them.
func (c *cluster) deposits(n int) {
	for range n {
		c.W.Deposit(user(1), 10*usd, 0)
		c.W.Advance(2 * time.Second)
	}
	c.finalize()
}

// polygonBlock is the block of deposit i of those deposits made at the start: one a Polygon block.
func polygonBlock(i int) uint64 { return deployBlock + uint64(i) }

func TestDepositGapStopsWithoutSkipping(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.deposits(3)
	c.W.SourceFault(1, sim.Fault{GapAt: polygonBlock(1)})
	for _, e := range c.Envs {
		e.L.Cfg.Polygon.LogWindow = 1
		e.refresh(t)
		if err := loops.DepositStep(ctx, e.L); !errors.Is(err, evm.ErrDisagree) {
			t.Fatal(err)
		}
	}
	c.pipe(t)
	c.W.AdvanceCreditsBlocks(20) // the mint is deep
	for _, e := range c.Envs {
		e.refresh(t)
		_ = loops.DepositStep(ctx, e.L)
		_, zero := e.signed(t, cert.Mint, 0)
		_, one := e.signed(t, cert.Mint, 1)
		_, two := e.signed(t, cert.Mint, 2)
		if !zero || one || two || e.cursor(t, store.CurNextDeposit) != 1 || !e.alarm("evm-disagree") {
			t.Fatalf("%v %v %v %d %v", zero, one, two, e.cursor(t, store.CurNextDeposit), e.L.Alarms)
		}
	}
	// the sources agree again: nothing was skipped
	c.W.SourceFault(1, sim.Fault{})
	c.run(t, 3)
	if !c.W.Minted(1) || !c.W.Minted(2) {
		t.Fatal("skipped")
	}
}

// Every source omitting one log (or a deploy block set too high) is a gap, not a skip.
func TestDepositMissingFromEverySource(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.deposits(2)
	e := c.Envs[0]
	e.L.Cfg.Polygon.VaultDeployBlock = polygonBlock(1)
	e.refresh(t)
	if err := loops.DepositStep(ctx, e.L); !errors.Is(err, evm.ErrGap) || !e.alarm("deposit-gap") {
		t.Fatal(err, e.L.Alarms)
	}
	if _, ok := e.signed(t, cert.Mint, 1); ok {
		t.Fatal("signed over a gap")
	}
	e.L.Cfg.Polygon.VaultDeployBlock = deployBlock
	e.cycle(t)
	if _, ok := e.signed(t, cert.Mint, 0); !ok {
		t.Fatal("not signed")
	}
}

func TestDepositForkedLogNoSignature(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.deposits(1)
	c.W.SourceFault(1, sim.Fault{ForkLogAt: polygonBlock(0)})
	e := c.Envs[0]
	e.refresh(t)
	if err := loops.DepositStep(ctx, e.L); !errors.Is(err, evm.ErrDisagree) || !e.alarm("evm-disagree") {
		t.Fatal(err, e.L.Alarms)
	}
	if _, ok := e.signed(t, cert.Mint, 0); ok {
		t.Fatal("signed a disputed log")
	}
}

func TestNeverSignsTwoMintsForOneID(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.deposits(2)
	e := c.Envs[0]
	must(t, e.Store.RecordMint(0, [32]byte{1}))
	e.cycle(t)
	_, zero := e.signed(t, cert.Mint, 0)
	_, one := e.signed(t, cert.Mint, 1)
	if zero || !e.alarm("cert-conflict") || e.cursor(t, store.CurNextDeposit) != 0 {
		t.Fatal(zero, e.L.Alarms)
	}
	if !one {
		t.Fatal("the deposit behind it is blocked")
	}
}

func TestDepositWindow(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	for range 260 {
		c.W.Deposit(user(1), 5*usd, 0)
	}
	c.finalize()
	e := c.Envs[0]
	check := func() {
		t.Helper()
		e.cycle(t)
		if _, ok := e.signed(t, cert.Mint, 255); !ok {
			t.Fatal("255 not signed")
		}
		if _, ok := e.signed(t, cert.Mint, 256); ok {
			t.Fatal("256 signed")
		}
	}
	check() // over the view's nextDepositId 0 and mintedBelow 0
	c.jump(t, time.Hour)
	c.view(t, cert.VaultValues{NextDepositID: 260}, c.W.Mint(0))
	check() // over mintedBelow 0 alone
}

// Deposits of one hour are all minted and credited under the one view taken before them: the view holds them up only
// from 4,096 above its nextDepositId on.
func TestManyDepositsUnderOneView(t *testing.T) {
	t.Parallel()
	for _, n := range []uint64{300, 600} {
		c := newCluster(t, 3)
		c.jump(t, time.Hour)
		c.view(t, cert.VaultValues{}, c.W.Mint(0))
		began := c.W.NowMs()
		for range n {
			c.W.Deposit(user(1), 5*usd, 0)
		}
		c.finalize()
		for round := 0; round < 30 && !c.W.Credited(n-1); round++ {
			c.run(t, 1)
		}
		for id := range n {
			if !c.W.Minted(id) || !c.W.Credited(id) {
				t.Fatal(n, "not minted and credited", id, c.W.Minted(id))
			}
		}
		view, _, err := c.W.Mint(0).VaultView(ctx)
		must(t, err)
		if view.NextDepositID != 0 || c.W.NowMs()-began >= time.Hour.Milliseconds() {
			t.Fatal(n, "not under one view", view.NextDepositID, c.W.NowMs()-began)
		}
		for _, r := range c.W.Relays(cert.Mint) {
			if r.Outcome != "applied" {
				t.Fatalf("a paid refusal: %+v", r)
			}
		}
	}
}

type wrappedMint = contracts.Mint

// mintedFar is Mint whose mintedBelow is far on, so that only the vault view's bound speaks.
type mintedFar struct {
	wrappedMint
	below uint64
}

func (m mintedFar) MintedBelow(context.Context) (uint64, error) { return m.below, nil }

// farDeposits is a Polygon source whose deposits have ids from by on: the vault of a test has no room for thousands.
type farDeposits struct {
	evm.Source
	by uint64
}

func (s farDeposits) FilterLogs(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	logs, err := s.Source.FilterLogs(ctx, q)
	for i := range logs {
		if logs[i].Topics[0] == evm.DepositTopic {
			id := new(big.Int).SetBytes(logs[i].Topics[1][:]).Uint64() + s.by
			logs[i].Topics = []common.Hash{logs[i].Topics[0], common.BigToHash(new(big.Int).SetUint64(id)), logs[i].Topics[2]}
		}
	}
	return logs, err
}

type farVault struct {
	evm.VaultReader
	by uint64
}

func (v farVault) Values(ctx context.Context, block uint64) (cert.VaultValues, error) {
	values, err := v.VaultReader.Values(ctx, block)
	values.NextDepositID += v.by
	return values, err
}

// The relayer signs 4,095 above the view's nextDepositId and not 4,096.
func TestDepositWindowOverTheView(t *testing.T) {
	t.Parallel()
	const first = 4090
	c := newCluster(t, 3)
	c.deposits(10)
	c.finalize()
	e := c.Envs[0]
	m, err := evm.NewMulti([]evm.Source{farDeposits{c.W.Source(0), first}, farDeposits{c.W.Source(1), first}})
	must(t, err)
	e.L.Polygon, e.L.Vault = m, farVault{e.L.Vault, first}
	e.L.Ten.Mint = mintedFar{e.L.Ten.Mint, first}
	must(t, e.Store.SetCursor(store.CurNextDeposit, first))
	e.cycle(t)
	if _, ok := e.signed(t, cert.Mint, 4095); !ok {
		t.Fatal("4095 not signed")
	}
	if _, ok := e.signed(t, cert.Mint, 4096); ok {
		t.Fatal("4096 signed")
	}
}

// A deposit no certificate takes does not stop those behind it.
func TestDepositInvalidAmountSkippedNotBlocking(t *testing.T) {
	t.Parallel()
	for _, amount := range []string{"0", "1000000000001", "18446744073709551616"} {
		c := newCluster(t, 3)
		c.deposits(2)
		e := c.Envs[0]
		bad := badVault(t, e, 0, amount)
		e.cycle(t)
		_, zero := e.signed(t, cert.Mint, 0)
		_, one := e.signed(t, cert.Mint, 1)
		if zero || !one || !e.alarm("deposit-invalid") || e.cursor(t, store.CurNextDeposit) != 0 {
			t.Fatal(amount, zero, one, e.L.Alarms, bad)
		}
	}
}

func TestMintSubmittedWhileTokenPaused(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	must(t, c.W.Token(0).PauseCall(ctx, "test"))
	id := c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	c.run(t, 3)
	if c.Envs[0].L.View.TokenPause.Kind == 0 || !c.W.Minted(id) || c.W.Credited(id) {
		t.Fatal(c.Envs[0].L.View.TokenPause, c.W.Minted(id), c.W.Credited(id))
	}
	c.unpause(t)
	c.run(t, 2)
	if !c.W.Credited(id) {
		t.Fatal("order not applied after the unpause")
	}
}

func (c *cluster) unpause(t *testing.T) {
	t.Helper()
	nonce := c.W.PauseState().Nonce
	for i := range c.Envs {
		if c.W.PauseState().Kind == 0 {
			return
		}
		if err := c.W.Token(i).ApproveUnpause(ctx, nonce, false); err != nil {
			t.Fatalf("unpause: %v (%s)", err, c.W.LastRefusal())
		}
	}
	if k := c.W.PauseState().Kind; k != 0 {
		t.Fatalf("still paused: %d", k)
	}
}

func TestMismatchStopsMintSubmission(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.deposits(1)
	c.run(t, 2)
	c.W.ForceMintConflict(0)
	c.W.Deposit(user(1), 10*usd, 0)
	c.finalize()
	c.run(t, 2)
	if len(c.W.Relays(cert.Mint)) != 1 || c.W.Minted(1) {
		t.Fatalf("%+v", c.W.Relays(cert.Mint))
	}
	for _, e := range c.Envs {
		if _, ok := e.signed(t, cert.Mint, 1); ok || !e.alarm("mint-mismatch") {
			t.Fatal(e.L.Alarms)
		}
	}
}

// block executes a block decision and relays it to Mint, then the first vault view of the block.
func (c *cluster) block(t *testing.T, v cert.VaultValues) {
	t.Helper()
	p, err := c.W.Gov(0).Propose(ctx, "block", "", "")
	must(t, err)
	for i := range 3 {
		if _, err := c.W.Gov(i).Vote(ctx, p, true); err != nil {
			t.Fatalf("vote: %v (%s)", err, c.W.LastRefusal())
		}
	}
	c.jump(t, 14*24*time.Hour+time.Hour)
	_, err = c.W.Gov(0).Execute(ctx, p)
	must(t, err)
	d, ok, err := c.W.Gov(0).Decision(ctx, p)
	must(t, err)
	if !ok {
		t.Fatal("no decision")
	}
	if _, err := c.W.Mint(0).Relay(ctx, c.W.Sign(d.Fact(), 0, 1)); err != nil {
		t.Fatalf("block: %v (%s)", err, c.W.LastRefusal())
	}
	c.view(t, v, c.W.Mint(0))
}

func TestBlockedOnlyBelowLimit(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.deposits(8)
	c.block(t, cert.VaultValues{WithdrawOnly: true, BlockedDepositID: 5, NextDepositID: 8})
	c.run(t, 3)
	e := c.Envs[0]
	if !e.L.View.Blocked || e.L.View.BlockDepositLimit == nil || *e.L.View.BlockDepositLimit != 5 {
		t.Fatalf("%+v", e.L.View)
	}
	for id := range uint64(8) {
		if _, ok := e.signed(t, cert.Mint, id); ok != (id < 5) || c.W.Minted(id) != (id < 5) {
			t.Fatal(id, ok)
		}
	}
}

func TestWatchdogFailingSignsNoMint(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.deposits(1)
	e := c.Envs[0]
	must(t, e.L.Refresh(ctx))
	must(t, loops.DepositStep(ctx, e.L))
	if _, ok := e.signed(t, cert.Mint, 0); ok {
		t.Fatal("signed while the watchdog fails")
	}
}

// An uncertain Credits block stops signing for proofDepth blocks.
func TestUncertainBlockSignsNoMint(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.deposits(1)
	e := c.Envs[0]
	e.refresh(t)
	c.W.ReplaceCreditsBlock(e.L.Health.Head)
	c.W.AdvanceCreditsBlocks(1)
	e.cycle(t)
	if _, ok := e.signed(t, cert.Mint, 0); ok {
		t.Fatal("signed after an uncertain block")
	}
}

// A relayer that restarts signs the same mint and is not stuck by what it did before.
func TestDepositAfterRestart(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.deposits(1)
	e := c.Envs[0]
	e.cycle(t)
	first, _ := e.signed(t, cert.Mint, 0)
	e.start(t)
	must(t, e.Pipe.Restore(ctx))
	e.cycle(t)
	again, ok := e.signed(t, cert.Mint, 0)
	if !ok || again.FieldsText() != first.FieldsText() || len(e.L.Alarms) != 0 {
		t.Fatal(ok, e.L.Alarms)
	}
}

// The cursor passes an id only once its mint is deep: a replaced block could take it away again. getMint gives the
// time of the call, not of its state, so it waits twice the confirmations.
func TestDepositCursorWaitsForADeepMint(t *testing.T) {
	t.Parallel()
	c := minted(t)
	e := c.Envs[0]
	e.cycle(t)
	if got := e.cursor(t, store.CurNextDeposit); got != 0 {
		t.Fatal("cursor passed a fresh mint", got)
	}
	c.W.AdvanceCreditsBlocks(19)
	e.cycle(t)
	if got := e.cursor(t, store.CurNextDeposit); got != 0 {
		t.Fatal("cursor passed early", got)
	}
	c.W.AdvanceCreditsBlocks(1)
	e.cycle(t)
	if got := e.cursor(t, store.CurNextDeposit); got != 1 {
		t.Fatal("cursor", got)
	}
}
