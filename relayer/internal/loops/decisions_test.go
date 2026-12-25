package loops_test

import (
	"bytes"
	"context"
	"log/slog"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const day = 24 * time.Hour

// govern proposes, votes with the relayers until it passes and executes it, waiting out the voting when the kind
// is not immediate. The time then moves on until the execution is deep.
func (c *cluster) govern(t *testing.T, kind, key, value string) uint64 {
	t.Helper()
	id, err := c.W.Gov(0).Propose(ctx, kind, key, value)
	if err != nil {
		t.Fatalf("propose %s %s %s: %v (%s)", kind, key, value, err, c.W.LastRefusal())
	}
	for _, e := range c.Envs {
		answer, err := c.W.Gov(e.I).Vote(ctx, id, true)
		if err != nil {
			t.Fatalf("vote: %v (%s)", err, c.W.LastRefusal())
		}
		if answer == "passed" {
			break
		}
	}
	if _, err := c.W.Gov(0).Execute(ctx, id); err != nil {
		c.jump(t, 14*day+time.Hour)
		if _, err := c.W.Gov(0).Execute(ctx, id); err != nil {
			t.Fatalf("execute: %v (%s)", err, c.W.LastRefusal())
		}
	}
	c.jump(t, time.Minute)
	return id
}

// decide is one DecisionStep of each of envs, all relayers without any, and a round of the pipeline.
func (c *cluster) decide(t *testing.T, envs ...*env) {
	t.Helper()
	if len(envs) == 0 {
		envs = c.Envs
	}
	for _, e := range envs {
		e.refresh(t)
		must(t, loops.DecisionStep(ctx, e.L))
	}
	c.pipe(t)
}

// signedDecision reports whether this relayer signed the decision of proposal id.
func (e *env) signedDecision(t *testing.T, id uint64) bool {
	t.Helper()
	_, ok := e.signed(t, cert.Decision, id)
	return ok
}

func (c *cluster) targetsOf(id uint64) (out []cert.Target) {
	for _, r := range c.W.Relays(cert.Decision) {
		if r.Key == strconv.FormatUint(id, 10) && !slices.Contains(out, r.Target) {
			out = append(out, r.Target)
		}
	}
	slices.Sort(out)
	return out
}

func TestDecisionSignedFromExecutedProposal(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	id := c.govern(t, "param", "swapFee", "0.002")
	c.decide(t)
	if !c.Envs[0].signedDecision(t, id) {
		t.Fatal("not signed")
	}
	if got := c.targetsOf(id); !slices.Equal(got, []cert.Target{cert.TargetToken, cert.TargetMint}) {
		t.Fatalf("relayed to %v", got)
	}
	for _, r := range c.W.Relays(cert.Decision) {
		if !strings.HasPrefix(r.Outcome, "pending") {
			t.Fatalf("%+v", r)
		}
	}
}

func TestTwoThirdsKindsNeedCeil2N3(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	id := c.govern(t, "bond", "", "200000.000000")
	c.decide(t, c.Envs[:4]...)
	if n := len(c.targetsOf(id)); n != 0 {
		t.Fatal("relayed with 4 of 7")
	}
	c.decide(t, c.Envs[4])
	c.pipe(t)
	if got := c.targetsOf(id); !slices.Equal(got, []cert.Target{cert.TargetBonds}) {
		t.Fatalf("relayed to %v with 5 of 7", got)
	}

	// with one ex-member whose bond Bonds still holds, the bar is ceil(2*8/3) = 6
	c = newCluster(t, 8)
	set := c.W.SignerSetFact(1, []int{0, 1, 2, 3, 4, 5, 6}, false)
	_, err := c.W.Bonds(0).Relay(ctx, c.W.Sign(set, 0, 1, 2, 3, 4, 5, 6))
	must(t, err)
	id = c.govern(t, "bond", "", "200000.000000")
	c.decide(t, c.Envs[:5]...)
	for _, r := range c.W.Relays(cert.Decision) {
		if !strings.HasPrefix(r.Outcome, "refused: signature") {
			t.Fatalf("%+v", r)
		}
	}
	c.decide(t, c.Envs[5])
	c.jump(t, time.Minute)
	c.pipe(t)
	all := c.W.Relays(cert.Decision)
	if len(all) == 0 || all[len(all)-1].Outcome != "applied" && !strings.HasPrefix(all[len(all)-1].Outcome, "pending") {
		t.Fatalf("%+v", all)
	}
}

func TestDecisionNotSentAfter14Days(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	id := c.govern(t, "param", "swapFee", "0.002")
	c.jump(t, 13*day-time.Hour)
	c.decide(t)
	if len(c.targetsOf(id)) != 2 {
		t.Fatalf("day 13: %v", c.targetsOf(id))
	}

	id = c.govern(t, "param", "bridgeFee", "0.06")
	c.jump(t, 14*day)
	var out bytes.Buffer
	for _, e := range c.Envs {
		e.L.Log = slog.New(slog.NewTextHandler(&out, nil))
	}
	c.decide(t)
	if len(c.targetsOf(id)) != 0 {
		t.Fatalf("day 14: relayed to %v", c.targetsOf(id))
	}
	if !c.Envs[0].alarm("decision-expired") {
		t.Fatal("no decision-expired")
	}
	if !strings.Contains(out.String(), "relayer ctl propose param bridgeFee 0.06") {
		t.Fatalf("no propose command in %s", out.String())
	}
}

// slashed proves a false signature of relayer of and applies the FalseClaim to Bonds; the slash id is given.
func (c *cluster) slashed(t *testing.T, of int) uint64 {
	t.Helper()
	claim := eip712.Claim{WithdrawalID: uint64(100 + of), To: c.W.Identities[0].Submitter.Address(), Amount: big.NewInt(1)}
	p := contracts.Proof{ID: claim.WithdrawalID, To: claim.To, Amount: 1, Sig: c.W.SignClaim(claim, of)[0]}
	id, err := c.W.Custody(0).ProveFalseSignature(ctx, p)
	if err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
	rec, _, err := c.W.Custody(0).FalseClaim(ctx, id)
	must(t, err)
	c.relayFalseClaim(t, rec.Fact(), of)
	return id
}

func (c *cluster) relayFalseClaim(t *testing.T, f cert.Fact, of int) {
	t.Helper()
	var ids []int
	for i := range c.Envs {
		if i != of {
			ids = append(ids, i)
		}
	}
	_, err := c.W.Bonds(0).Relay(ctx, c.W.Sign(f, ids...))
	if err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
}

func (c *cluster) appeal(t *testing.T, of int, slash uint64) {
	t.Helper()
	if err := c.W.Bonds(of).Appeal(ctx, slash, [32]byte{1}); err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
}

func TestReserveSubjectsPerSlash(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	for _, of := range []int{5, 6} {
		c.slashed(t, of)
	}
	var ids []uint64
	for _, s := range []struct{ key, value string }{{"0:r", "return"}, {"0:p", "prover"}, {"1:r", "return"},
		{"1:p", "prover"}} {
		ids = append(ids, c.govern(t, "reserve", s.key, s.value))
		c.decide(t)
	}
	for _, id := range ids {
		if !c.Envs[0].signedDecision(t, id) || len(c.targetsOf(id)) != 1 {
			t.Fatalf("decision %d not signed and relayed: %v", id, c.W.Relays(cert.Decision))
		}
	}
	for _, r := range c.W.Relays(cert.Decision) {
		if !strings.HasPrefix(r.Outcome, "pending") {
			t.Fatalf("%+v", r)
		}
	}
}

// withdrawView is Token with the vault view of a test.
type withdrawView struct {
	contracts.Token
	only *bool
}

func (w withdrawView) VaultView(context.Context) (cert.VaultValues, uint64, error) {
	return cert.VaultValues{WithdrawOnly: *w.only}, 1, nil
}

func (w withdrawView) StateRaw(context.Context) (string, error) { return "3|1|0|0|0|0|0", nil }

func TestMigrationOnlyWhileBlockedWithdrawOnly(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.govern(t, "block", "", "")
	c.decide(t)
	only := false
	for _, e := range c.Envs {
		e.L.Ten.Token = withdrawView{e.L.Ten.Token, &only}
	}
	key := [32]byte{31: 5}
	id := c.govern(t, "migration", base58.Encode(key[:]), "0x00000000000000000000000000000000000000aa")
	c.decide(t)
	if c.Envs[0].signedDecision(t, id) {
		t.Fatal("signed while not withdrawOnly")
	}
	only = true
	c.decide(t)
	if !c.Envs[0].signedDecision(t, id) {
		t.Fatal("not signed")
	}
}

func TestProverOnlyWithoutAppeal(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	c.slashed(t, 5)
	c.slashed(t, 6)
	c.appeal(t, 5, 0)
	appealed := c.govern(t, "reserve", "0:p", "prover")
	free := c.govern(t, "reserve", "1:p", "prover")
	c.decide(t)
	if c.Envs[0].signedDecision(t, appealed) {
		t.Fatal("prover of an appealed slash signed")
	}
	if !c.Envs[0].signedDecision(t, free) {
		t.Fatal("prover of a slash without appeal not signed")
	}
}

// upholdRounds runs DecisionStep and the pipeline over some hours.
func (c *cluster) upholdRounds(t *testing.T, n int) {
	t.Helper()
	for range n {
		c.decide(t)
		c.jump(t, 3*time.Minute)
		c.decide(t)
		c.jump(t, time.Hour)
	}
}

func (c *cluster) upheld(t *testing.T, slash uint64) bool {
	t.Helper()
	s, ok, err := c.W.Bonds(0).Slash(ctx, slash)
	must(t, err)
	if !ok {
		t.Fatal("no slash", slash)
	}
	return s.Upheld
}

func TestUpholdOnlyWithCustodyRecord(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	c.slashed(t, 6)
	// a FalseClaim that no proof in Custody made: a fabricated one
	f, err := cert.NewFalseClaim(7, c.W.Identities[5].Signer.Address(), 500, [32]byte{9}, c.W.Identities[0].NodeWallet,
		uint64(c.W.NowMs()))
	must(t, err)
	c.relayFalseClaim(t, f, 5)
	c.appeal(t, 6, 0)
	c.appeal(t, 5, 1)
	c.upholdRounds(t, 4)
	if !c.upheld(t, 0) {
		t.Fatal("the slash with its record is not upheld")
	}
	if c.upheld(t, 1) {
		t.Fatal("a slash without a record upheld")
	}
	for id := uint64(0); id < 4; id++ {
		p, ok, err := c.W.Gov(0).Proposal(ctx, id)
		must(t, err)
		if ok && p.Key == "1" {
			t.Fatalf("proposed for the slash without a record: %+v", p)
		}
	}
}

// evictedCustody shows no false claim.
type evictedCustody struct{ contracts.Custody }

func (evictedCustody) FalseClaim(context.Context, uint64) (contracts.FalseClaimRec, bool, error) {
	return contracts.FalseClaimRec{}, false, nil
}

type falseClaimArchive struct {
	loops.Records
	rec contracts.FalseClaimRec
}

func (a falseClaimArchive) Get(_ context.Context, src archive.Source, id uint64) (archive.Record, error) {
	if src != archive.FalseClaims || id != a.rec.FalseID {
		return archive.Record{}, archive.ErrNotFound
	}
	return archive.Record{Source: src, ID: id, Final: true, FalseClaim: &a.rec}, nil
}

func TestUpholdFromArchiveAfterEviction(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	id := c.slashed(t, 6)
	rec, _, err := c.W.Custody(0).FalseClaim(ctx, id)
	must(t, err)
	for _, e := range c.Envs {
		e.L.Ten.Custody = evictedCustody{e.L.Ten.Custody}
		e.L.Records = falseClaimArchive{rec: rec}
	}
	c.appeal(t, 6, 0)
	// Gov never received the Slashed: the slash is named by Bonds alone
	c.upholdRounds(t, 4)
	if !c.upheld(t, 0) {
		t.Fatal("not upheld from the archive")
	}
}

// ---- end of life -----------------------------------------------------------------------------

// eolVault is the vault with the userUsdc of a test: atBlock up to the block of the block decision, now afterwards.
type eolVault struct {
	evm.VaultReader
	now, atBlock *int64
	split        *uint64
}

func (v eolVault) Values(ctx context.Context, block uint64) (cert.VaultValues, error) {
	out, err := v.VaultReader.Values(ctx, block)
	out.UserUsdc = 0
	out.WithdrawOnly = block > *v.split
	if block > *v.split+1 {
		out.UserUsdc += units.CsUSDC(*v.now)
	} else {
		out.UserUsdc += units.CsUSDC(*v.atBlock)
	}
	return out, err
}

type eolBonds struct {
	contracts.Bonds
	bond *contracts.Bond
}

func (b eolBonds) Bond(context.Context, [32]byte) (contracts.Bond, bool, error) {
	return *b.bond, true, nil
}

func (b eolBonds) VaultView(context.Context) (cert.VaultValues, uint64, error) {
	return cert.VaultValues{SignerNonce: 9}, 1, nil
}

// endOfLife is a blocked cluster whose vault and Bonds answers are in the test's hands.
type endOfLife struct {
	*cluster
	node         [32]byte
	now, atBlock int64
	split        uint64
	bond         contracts.Bond
}

func newEndOfLife(t *testing.T) *endOfLife {
	t.Helper()
	x := &endOfLife{cluster: newCluster(t, 3), node: [32]byte{31: 7}, now: 100_000_000, atBlock: 100_000_000}
	x.govern(t, "block", "", "")
	x.decide(t)
	x.Envs[0].refresh(t)
	x.split = x.Envs[0].L.Finalized.Number.Uint64()
	x.bond = contracts.Bond{NodeWallet: x.node, ExitNonce: 1, ClearedExitNonce: 1, SlashID: -1,
		RemovedFromVaultAt: x.W.NowMs()}
	for _, e := range x.Envs {
		e.L.Vault = eolVault{e.L.Vault, &x.now, &x.atBlock, &x.split}
		e.L.Ten.Bonds = eolBonds{e.L.Ten.Bonds, &x.bond}
	}
	return x
}

func TestBondReleaseOnlyWhenEndOfLifeRuleHolds(t *testing.T) {
	t.Parallel()
	x := newEndOfLife(t)
	final := x.govern(t, "bondRelease", "final", "")
	x.decide(t)
	if x.Envs[0].signedDecision(t, final) {
		t.Fatal("final signed before 730 days with userUsdc > 0")
	}
	x.jump(t, 400*day)
	node := x.govern(t, "bondRelease", base58.Encode(x.node[:]), "")
	x.now = 1_000_000 // exactly 1 % of the base
	x.decide(t)
	if x.Envs[0].signedDecision(t, node) {
		t.Fatal("node wallet released at 1 % of the base")
	}
	x.now = 999_999
	x.bond.ClearedExitNonce = -1
	x.decide(t)
	if x.Envs[0].signedDecision(t, node) {
		t.Fatal("released without its BondClear")
	}
	x.bond.ClearedExitNonce = 1
	x.bond.RemovedFromVaultAt = x.W.NowMs() - (29 * day).Milliseconds()
	x.decide(t)
	if x.Envs[0].signedDecision(t, node) {
		t.Fatal("released 29 days after the vault dropped it")
	}
	x.bond.RemovedFromVaultAt = x.W.NowMs() - (31 * day).Milliseconds()
	x.decide(t)
	if !x.Envs[0].signedDecision(t, node) {
		t.Fatal("not signed", x.Envs[0].L.Alarms)
	}
	if got := x.targetsOf(node); !slices.Equal(got, []cert.Target{cert.TargetBonds}) {
		t.Fatalf("relayed to %v", got)
	}
}

func TestBondReleaseStateRetriedHourly(t *testing.T) {
	t.Parallel()
	x := newEndOfLife(t)
	x.jump(t, 400*day)
	x.now = 0
	x.bond.RemovedFromVaultAt = x.W.NowMs() - (31 * day).Milliseconds()
	id := x.govern(t, "bondRelease", base58.Encode(x.node[:]), "")
	x.decide(t)
	relays := func() (n int) {
		for _, r := range x.W.Relays(cert.Decision) {
			if r.Key == strconv.FormatUint(id, 10) {
				n++
				if !strings.HasPrefix(r.Outcome, "refused: state") {
					t.Fatalf("%+v", r)
				}
			}
		}
		return n
	}
	first := relays()
	if first == 0 {
		t.Fatal("not sent")
	}
	x.jump(t, 30*time.Minute)
	x.pipe(t)
	if relays() != first {
		t.Fatal("sent again within the hour")
	}
	x.jump(t, 31*time.Minute)
	x.pipe(t)
	if relays() <= first {
		t.Fatal("not sent again after an hour")
	}
}

func TestLoweringDecisionSignedWhileWatchdogFails(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	lower := c.govern(t, "param", "swapFee", "0.0005")
	raise := c.govern(t, "param", "bridgeFee", "0.06")
	for _, e := range c.Envs {
		e.refresh(t)
		e.L.WatchdogOK = false
		must(t, loops.DecisionStep(ctx, e.L))
	}
	if !c.Envs[0].signedDecision(t, lower) {
		t.Fatal("lowering not signed")
	}
	if c.Envs[0].signedDecision(t, raise) {
		t.Fatal("raising signed while the watchdog fails")
	}
}

func TestLowersRisk(t *testing.T) {
	t.Parallel()
	params := map[string]string{"swapFee": "0.001", "bridgeFeeRate": "0.005", "delegationMin": "100", "maxDonorShare": "0.5",
		"cap": "100", "dailyCap": "10"}
	for _, x := range []struct {
		kind       uint8
		key, value string
		want       bool
	}{
		{1, "bridgeFeeRate", "0.004", true}, {1, "bridgeFeeRate", "0.006", false}, {1, "swapFee", "0.0005", true}, {1, "swapFee", "0.002", false}, {1, "delegationMin", "200", true},
		{1, "delegationMin", "50", false}, {1, "maxDonorShare", "0.4", true}, {1, "minDeposit", "1", false},
		{1, "unknown", "1", false}, {2, "v1", "", false}, {3, "v1", "", true}, {5, "", "90|9", true},
		{5, "", "90|11", false}, {8, "", "1", false}, {9, "", "", true}, {10, "k", "0x", false},
		{11, "1", "0x", true}, {12, "1", "uphold", false}, {14, "final", "", false},
	} {
		if got := loops.LowersRisk(x.kind, x.key, x.value, params); got != x.want {
			t.Errorf("%+v: %v", x, got)
		}
	}
}

// TestBandParamsRebuiltFromGov: a relayer that never saw the value before a change rebuilds it from Gov's records.
func TestBandParamsRebuiltFromGov(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.govern(t, "param", "bandDown", "0.04")
	x.jump(t, 2*day)
	d := uint64(x.W.NowMs()/dayMs) - 1
	e := x.Envs[0]
	for range 3 {
		e.refresh(t)
		e.L.View.Genesis = &cert.GenesisValues{T0: uint64(genesisT0(t, x.W))}
		must(t, loops.BandStep(ctx, e.L))
	}
	f, ok := e.signed(t, cert.BandDay, d)
	if !ok {
		t.Fatal("not signed", e.L.Alarms)
	}
	// the value of 00:00 yesterday is the lowered one, which this relayer never saw being made
	if v := fields(t, f); v[2] != (v[1]*96+99)/100 {
		t.Fatal(v)
	}
}

// TestBandNeutralFromGovBlock: the block counts from Gov's execution, also before Mint has it.
func TestBandNeutralFromGovBlock(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.govern(t, "block", "", "")
	x.jump(t, 6*day)
	d := uint64(x.W.NowMs()/dayMs) - 1
	e := x.Envs[0]
	e.refresh(t)
	e.L.View.Genesis = &cert.GenesisValues{T0: uint64(genesisT0(t, x.W))}
	must(t, loops.BandStep(ctx, e.L))
	f, ok := e.signed(t, cert.BandDay, d)
	if !ok || fields(t, f)[1] != 100_000 {
		t.Fatal(ok, f.Fields, e.L.Alarms)
	}
}
