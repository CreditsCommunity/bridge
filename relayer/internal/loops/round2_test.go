package loops_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math/big"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// ---- Gov's copy and the votes ----

func TestVotesNotCountedOnAGovCopyAppliedSince(t *testing.T) {
	t.Parallel()
	c := newClusterOf(t, sim.Options{Relayers: 7, Founders: 7, Spares: 2})
	id := c.govern(t, "param", "swapFee", "0.002") // passes with 4 yes of 7
	set := c.W.SignerSetFact(1, []int{0, 1, 2, 3, 4, 5, 6, 7, 8}, false)
	_, err := c.W.Gov(0).Relay(ctx, c.W.Sign(set, 0, 1, 2, 3, 4, 5, 6))
	must(t, err)
	c.jump(t, time.Minute)
	c.decide(t)
	if v := c.Envs[0]; len(v.L.View.Copies[cert.TargetGov].Members) != 9 {
		t.Fatal("Gov's copy did not grow", c.W.LastRefusal())
	}
	if !c.Envs[0].signedDecision(t, id) || len(c.targetsOf(id)) == 0 {
		t.Fatal("a valid decision refused after Gov's copy grew", c.Envs[0].L.Alarms)
	}
}

// fewVotes is Gov showing one yes for every proposal.
type fewVotes struct{ contracts.Gov }

func (g fewVotes) Proposal(ctx context.Context, id uint64) (contracts.Proposal, bool, error) {
	p, ok, err := g.Gov.Proposal(ctx, id)
	p.Yes = 1
	return p, ok, err
}

func TestTooFewVotesOnAnUnchangedCopyIsCritical(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.jump(t, time.Minute) // after the copy of the genesis
	id := c.govern(t, "param", "swapFee", "0.002")
	for _, e := range c.Envs {
		e.L.Ten.Gov = fewVotes{e.L.Ten.Gov}
	}
	c.decide(t)
	if c.Envs[0].signedDecision(t, id) {
		t.Fatal("signed with one yes")
	}
	if !c.Envs[0].alarm(loops.AlarmDecisionContradiction) {
		t.Fatal("no alarm", c.Envs[0].L.Alarms)
	}
}

// ---- the uphold ----

func TestUpholdFindsSlashesAboveEvictedIds(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	c.W.SkipSlashIDs(20)
	c.slashed(t, 6)
	c.jump(t, 2*time.Hour) // Bonds takes its hourly snapshot at a call's start
	c.appeal(t, 6, 20)
	c.upholdRounds(t, 4)
	if !c.upheld(t, 20) {
		t.Fatal("the appeal above evicted ids is not upheld", c.W.LastRefusal())
	}
}

func TestExpiredUpholdIsProposedAgain(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	c.slashed(t, 6)
	c.appeal(t, 6, 0)
	// one relayer alone proposes and votes; the proposal expires
	c.decide(t, c.Envs[0])
	c.jump(t, 3*time.Minute)
	c.decide(t, c.Envs[0])
	p, ok, err := c.W.Gov(0).Proposal(ctx, 0)
	must(t, err)
	if !ok || p.Key != "0" || p.Value != "uphold" {
		t.Fatalf("no first uphold proposal: %+v", p)
	}
	c.jump(t, 15*day)
	c.upholdRounds(t, 4)
	if !c.upheld(t, 0) {
		t.Fatal("not proposed again after it expired", c.W.LastRefusal())
	}
}

// ---- actions the vault can not take ----

const usdc = units.CsUSDC(1_000_000)

func lowCapCluster(t *testing.T) *cluster {
	t.Helper()
	c := newClusterOf(t, sim.Options{Relayers: 3, Founders: 3, Cap: 5_000 * usdc, DailyCap: 1_000 * usdc})
	c.fund()
	return c
}

func (c *cluster) cap(t *testing.T, cap, daily units.CsUSDC) {
	t.Helper()
	c.govern(t, "cap", "", capValue(cap*usdc, daily*usdc))
}

// apply has every relayer sign the next vault action and submit it.
func (c *cluster) applyActions(t *testing.T) {
	t.Helper()
	c.update(t)
	c.submitRounds(t)
}

func TestUnusableCapDoesNotBlockTheCutAfterIt(t *testing.T) {
	t.Parallel()
	c := lowCapCluster(t)
	c.cap(t, 15_000, 3_000) // three times: the vault never takes it
	c.cap(t, 2_500, 500)
	c.update(t)
	if !c.Envs[0].alarm(loops.AlarmActionUnusable) {
		t.Fatal("no alarm", c.Envs[0].L.Alarms)
	}
	c.submitRounds(t)
	if got := c.vaultValues(t).Cap; got != 2_500*usdc || c.vaultNonce(t, evm.KindCap) != 1 {
		t.Fatal("the cut is not applied", got, c.W.LastRefusal())
	}
	// the applied cut is not taken for the refused raise before it
	c.cap(t, 2_000, 400)
	c.applyActions(t)
	if got := c.vaultValues(t).Cap; got != 2_000*usdc || c.vaultNonce(t, evm.KindCap) != 2 {
		t.Fatal("the next cut is not applied", got, c.W.LastRefusal())
	}
}

func TestUnusableActionRaisesAlarm(t *testing.T) {
	t.Parallel()
	c := lowCapCluster(t)
	c.cap(t, 15_000, 3_000)
	c.update(t)
	if signedVault(t, c.Envs[0], "cap", 1) || !c.Envs[0].alarm(loops.AlarmActionUnusable) {
		t.Fatal("want nothing signed and an alarm", c.Envs[0].L.Alarms)
	}
}

func TestRaisesApprovedTogetherAreAppliedInTurn(t *testing.T) {
	t.Parallel()
	c := lowCapCluster(t)
	c.cap(t, 10_000, 2_000)
	c.cap(t, 20_000, 4_000) // four times the present cap
	c.applyActions(t)
	if c.vaultNonce(t, evm.KindCap) != 1 {
		t.Fatal("the first raise is not applied", c.W.LastRefusal())
	}
	c.applyActions(t)
	if signedVault(t, c.Envs[0], "cap", 2) {
		t.Fatal("signed the second before the first is in force")
	}
	c.jump(t, 7*day+time.Hour)
	c.update(t) // the watchdog needs a first cycle after the jump
	c.jump(t, time.Minute)
	c.applyActions(t)
	if c.vaultNonce(t, evm.KindCap) != 2 {
		t.Fatal("the second raise is not applied", c.W.LastRefusal())
	}
	e := c.Envs[0]
	p, err := e.L.Vault.PendingCaps(ctx, e.L.Finalized.Number.Uint64())
	must(t, err)
	if p.Cap != 20_000*usdc {
		t.Fatal(p)
	}
}

// without is Gov that no longer shows the proposals in gone.
type without struct {
	contracts.Gov
	gone map[uint64]bool
}

func (g without) Approved(ctx context.Context) ([]contracts.VaultAction, error) {
	all, err := g.Gov.Approved(ctx)
	return slices.DeleteFunc(all, func(a contracts.VaultAction) bool { return g.gone[a.ProposalID] }), err
}

func TestEvictedActionDoesNotShiftTheNext(t *testing.T) {
	t.Parallel()
	c := lowCapCluster(t)
	first := c.govern(t, "cap", "", capValue(4_000*usdc, 800*usdc))
	c.cap(t, 3_000, 600)
	c.cap(t, 2_000, 400)
	gone := map[uint64]bool{first: true} // evicted before it was applied
	for _, e := range c.Envs {
		e.L.Ten.Gov = without{e.L.Ten.Gov, gone}
	}
	c.applyActions(t)
	if got := c.vaultValues(t).Cap; got != 3_000*usdc {
		t.Fatal(got, c.W.LastRefusal())
	}
	c.applyActions(t)
	if got := c.vaultValues(t).Cap; got != 2_000*usdc || c.vaultNonce(t, evm.KindCap) != 2 {
		t.Fatal("the second is not the third approved", got)
	}
}

func TestSameValuesApprovedTwice(t *testing.T) {
	t.Parallel()
	c := lowCapCluster(t)
	c.cap(t, 3_000, 600)
	c.cap(t, 3_000, 600)
	c.applyActions(t)
	c.applyActions(t)
	if c.vaultNonce(t, evm.KindCap) != 2 {
		t.Fatal("the second approval is not applied", c.vaultNonce(t, evm.KindCap))
	}
	c.applyActions(t)
	if signedVault(t, c.Envs[0], "cap", 3) {
		t.Fatal("applied actions signed again")
	}
}

func TestRelayersThatSignedDifferentCandidatesConverge(t *testing.T) {
	t.Parallel()
	c := lowCapCluster(t)
	c.cap(t, 10_000, 2_000)
	c.update(t, c.Envs[0])
	if !signedVault(t, c.Envs[0], "cap", 1) {
		t.Fatal("not signed")
	}
	c.W.SetVaultCap(2_000*usdc, 400*usdc) // now the signed raise is more than twice the cap
	c.cap(t, 3_000, 600)
	sent := c.sends()
	c.update(t, c.Envs[1:]...)
	c.update(t, c.Envs[0])
	if !c.Envs[0].alarm(loops.AlarmActionUnusable) {
		t.Fatal("no alarm for the signed raise")
	}
	c.submitRounds(t)
	if c.vaultNonce(t, evm.KindCap) != 1 || len(*sent) == 0 {
		t.Fatal("no convergence", c.W.LastRefusal())
	}
	m := (*sent)[0].Message.(eip712.Cap)
	if m.Cap.Int64() != int64(3_000*usdc) || len((*sent)[0].Sigs) != 3 {
		t.Fatal(m.Cap, len((*sent)[0].Sigs))
	}
}

// The first signs the raise; the others sign the cut while the vault can not take the raise. Once it can again, all
// must be on the same action, or neither may ever have a majority.
func TestAnActionUsableAgainIsSignedByAll(t *testing.T) {
	t.Parallel()
	c := lowCapCluster(t)
	c.cap(t, 10_000, 2_000)
	c.update(t, c.Envs[0])
	c.W.SetVaultCap(2_000*usdc, 400*usdc)
	c.cap(t, 3_000, 600)
	c.update(t, c.Envs[1:]...)
	c.W.SetVaultCap(5_000*usdc, 1_000*usdc)
	c.jump(t, time.Minute) // to a finalized block
	sent := c.sends()
	c.update(t)
	c.submitRounds(t)
	if len(*sent) == 0 {
		t.Fatal("nothing sent", c.W.LastRefusal())
	}
	m := (*sent)[0].Message.(eip712.Cap)
	if m.Cap.Int64() != int64(10_000*usdc) || len((*sent)[0].Sigs) != 3 {
		t.Fatal("not all on the first usable action", m.Cap, len((*sent)[0].Sigs))
	}
}

func TestMigrationWaitsForATargetWithCode(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.fund()
	c.govern(t, "block", "", "")
	c.decide(t)
	c.jump(t, time.Minute)
	c.applyActions(t)
	if !c.vaultValues(t).WithdrawOnly {
		t.Fatal("not blocked", c.W.LastRefusal())
	}
	target := common.HexToAddress("0xaa")
	c.W.SetCode(target, false)
	key := [32]byte{31: 5}
	c.govern(t, "migration", base58.Encode(key[:]), target.Hex())
	c.update(t)
	if signedVault(t, c.Envs[0], "migration", 1) || !c.Envs[0].alarm(loops.AlarmActionUnusable) {
		t.Fatal("a target without code signed or not alarmed", c.Envs[0].L.Alarms)
	}
	c.W.SetCode(target, true)
	c.applyActions(t)
	if c.vaultNonce(t, evm.KindMigration) != 1 {
		t.Fatal("not applied", c.W.LastRefusal())
	}
}

// deafVault does not answer for the vault's events.
type deafVault struct{ evm.VaultReader }

func (deafVault) Actions(context.Context, uint64, uint64) ([]evm.ActionEvent, error) {
	return nil, errors.New("no logs")
}

func TestUnreadEventsMeanWait(t *testing.T) {
	t.Parallel()
	c := lowCapCluster(t)
	c.cap(t, 3_000, 600)
	c.applyActions(t)
	c.cap(t, 2_000, 400)
	e := c.Envs[0]
	e.L.Vault = deafVault{e.L.Vault}
	e.refresh(t)
	if err := loops.UpdatesStep(ctx, e.L); err == nil {
		t.Fatal("no error")
	}
	if signedVault(t, e, "cap", 2) || e.alarm(loops.AlarmActionUnusable) {
		t.Fatal("unread taken for unusable or signed")
	}
}

// ---- submitting the candidates ----

func TestSubmitterTriesTheNextCandidateAndCountsFounders(t *testing.T) {
	t.Parallel()
	for _, bad := range []int{4, 3} { // 4 non-founders pass the count, 3 do not
		c := newClusterOf(t, sim.Options{Relayers: 7, Founders: 3})
		c.fund()
		sent := c.sends()
		a, b := c.W.Identities[0].Signer.Address(), c.W.Identities[1].Signer.Address()
		if a.Cmp(b) > 0 {
			a, b = b, a
		}
		good := eip712.Whitelist{Nonce: 1, Whitelist: []common.Address{a, b}}
		unsorted := eip712.Whitelist{Nonce: 1, Whitelist: []common.Address{b, a}}
		for _, e := range c.Envs[:2] {
			e.refresh(t)
			must(t, loops.SignAndPublish(e.L, "whitelist", 1, good))
		}
		for _, e := range c.Envs[3 : 3+bad] {
			e.refresh(t)
			must(t, loops.SignAndPublish(e.L, "whitelist", 1, unsorted))
		}
		c.submitRounds(t, c.Envs[2])
		if c.vaultNonce(t, evm.KindWhitelist) != 1 {
			t.Fatal(bad, "the good update is not applied", len(*sent), c.W.LastRefusal())
		}
		if bad == 3 && len(*sent) != 1 {
			t.Fatal("a candidate short of founders was sent", len(*sent))
		}
	}
}

// ---- the checks of the signing and submitting ----

// notBlocked is Token showing no block, while its vault view is withdraw-only.
type notBlocked struct{ contracts.Token }

func (notBlocked) VaultView(context.Context) (cert.VaultValues, uint64, error) {
	return cert.VaultValues{WithdrawOnly: true}, 1, nil
}

func (notBlocked) StateRaw(context.Context) (string, error) { return "3|0|0|0|0|0|0", nil }

func TestMigrationWaitsForTheBlock(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.govern(t, "block", "", "")
	c.decide(t)
	for _, e := range c.Envs {
		e.L.Ten.Token = notBlocked{e.L.Ten.Token}
	}
	key := [32]byte{31: 5}
	id := c.govern(t, "migration", base58.Encode(key[:]), "0x00000000000000000000000000000000000000aa")
	c.decide(t)
	if c.Envs[0].signedDecision(t, id) {
		t.Fatal("signed while Token is not blocked")
	}
}

// yes is Gov showing n yes for every proposal.
type yes struct {
	contracts.Gov
	n uint64
}

func (g yes) Proposal(ctx context.Context, id uint64) (contracts.Proposal, bool, error) {
	p, ok, err := g.Gov.Proposal(ctx, id)
	p.Yes = g.n
	return p, ok, err
}

func TestAMajorityIsNotTwoThirds(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	c.jump(t, time.Minute) // after the copy of the genesis
	id := c.govern(t, "bond", "", "200000.000000")
	for _, e := range c.Envs {
		e.L.Ten.Gov = yes{e.L.Ten.Gov, 4}
	}
	c.Envs[0].refresh(t)
	must(t, loops.DecisionStep(ctx, c.Envs[0].L))
	if c.Envs[0].signedDecision(t, id) || !c.Envs[0].alarm(loops.AlarmDecisionContradiction) {
		t.Fatal("a majority taken for two thirds")
	}
}

func TestPauseOnlyWhenTheVaultWouldTakeIt(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 5)
	c.fund()
	offered := []evm.SignedUpdate{}
	drop := 0
	for _, e := range c.Envs[:2] {
		e.L.Submitter = pauser{Submitter: e.L.Submitter, drop: &drop, offered: &offered}
	}
	first, second := c.Envs[0], c.Envs[1]
	first.pause(t)
	c.jump(t, 20*time.Second)
	if !first.paused(t) {
		t.Fatal("not paused", c.W.LastRefusal())
	}
	c.jump(t, 8*day)
	first.pause(t) // its cooldown is over, but it paused in this episode already
	if len(offered) != 1 {
		t.Fatal("offered twice in one episode")
	}
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.SignAndPublish(e.L, "unpause", 1, eip712.Unpause{Nonce: 1}))
	}
	c.submitRounds(t, c.Envs[2])
	if first.paused(t) {
		t.Fatal("still paused", c.W.LastRefusal())
	}
	second.pause(t)
	c.jump(t, 20*time.Second)
	if len(offered) != 2 || !second.paused(t) {
		t.Fatal("another node wallet not offered", c.W.LastRefusal())
	}
	unpause := func(nonce uint64) {
		for _, e := range c.Envs {
			e.refresh(t)
			must(t, loops.SignAndPublish(e.L, "unpause", nonce, eip712.Unpause{Nonce: nonce}))
		}
		c.submitRounds(t, c.Envs[2])
	}
	unpause(2)
	second.pause(t) // within its cooldown
	if len(offered) != 2 || second.paused(t) {
		t.Fatal("offered within the cooldown", len(offered), c.W.LastRefusal())
	}
	first.pause(t)
	if len(offered) != 3 || offered[2].Message.(eip712.Pause).Nonce != 2 {
		t.Fatal("want the next nonce after the cooldown", offered)
	}
}

// The members' signatures of one message, own and peers', in signer order; nothing else of a published file counts.
func TestCollectSignatures(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	m := eip712.Unpause{Nonce: 1}
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.SignAndPublish(e.L, "unpause", 1, m))
	}
	me := c.Envs[0]
	outsider, err := keys.GenerateECKey(filepath.Join(t.TempDir(), "key"))
	must(t, err)
	domain := eip712.VaultDomain(new(big.Int).SetUint64(c.W.ChainID()), c.W.VaultAddress())
	me.L.Peers = hostilePeers{me.L.Peers, map[string]func(publish.UpdateFile) publish.UpdateFile{
		"1": func(f publish.UpdateFile) publish.UpdateFile { // the message padded past the bound
			f.Message = append(bytes.Repeat([]byte(" "), 1<<17), f.Message...)
			return f
		},
		"2": func(f publish.UpdateFile) publish.UpdateFile { // a key outside the set
			sig, err := outsider.SignDigest(eip712.Digest(domain, m))
			must(t, err)
			f.Signature = hexutil.Encode(sig[:])
			return f
		},
		"3": func(f publish.UpdateFile) publish.UpdateFile { // a signature with a byte too many
			f.Signature += "00"
			return f
		},
		"4": func(f publish.UpdateFile) publish.UpdateFile { // another nonce
			f.Nonce = 2
			return f
		},
	}}
	members := map[common.Address]bool{}
	var want []common.Address
	for i, id := range c.W.Identities {
		members[id.Signer.Address()] = true
		if i == 0 || i > 4 {
			want = append(want, id.Signer.Address())
		}
	}
	slices.SortFunc(want, func(a, b common.Address) int { return a.Cmp(b) })
	sigs, err := loops.CollectSignatures(ctx, me.L, "unpause", 1, eip712.HashStruct(m), members)
	must(t, err)
	var got []common.Address
	for _, sig := range sigs {
		signer, err := eip712.Recover(eip712.Digest(domain, m), sig)
		must(t, err)
		got = append(got, signer)
	}
	if !slices.Equal(got, want) {
		t.Fatal(got, want)
	}
	other, err := loops.CollectSignatures(ctx, me.L, "unpause", 1, [32]byte{1}, members)
	must(t, err)
	if len(other) != 0 {
		t.Fatal("signatures of another message")
	}
}

// An action applied before a later approval of the same values is not that approval's.
func TestAnEventDoesNotApplyALaterApproval(t *testing.T) {
	t.Parallel()
	c := lowCapCluster(t)
	first := c.govern(t, "cap", "", capValue(3_000*usdc, 600*usdc))
	c.applyActions(t)
	c.cap(t, 3_000, 600)
	for _, e := range c.Envs {
		e.L.Ten.Gov = without{e.L.Ten.Gov, map[uint64]bool{first: true}} // evicted once applied
	}
	c.applyActions(t)
	if c.vaultNonce(t, evm.KindCap) != 2 {
		t.Fatal("the later approval is not applied", c.W.LastRefusal())
	}
}

// laggingVault shows no event yet.
type laggingVault struct{ evm.VaultReader }

func (laggingVault) Actions(context.Context, uint64, uint64) ([]evm.ActionEvent, error) {
	return nil, nil
}

func TestMissingEventsMeanWait(t *testing.T) {
	t.Parallel()
	c := lowCapCluster(t)
	c.cap(t, 3_000, 600)
	c.applyActions(t)
	c.cap(t, 2_000, 400)
	e := c.Envs[0]
	e.L.Vault = laggingVault{e.L.Vault}
	c.update(t, e)
	if signedVault(t, e, "cap", 2) {
		t.Fatal("signed with the applied events not read")
	}
}

// Each kind of update the founder rules or a threshold make ready stays ready with one signature more.
func TestAnExtraSignatureNeverMakesAnUpdateUnready(t *testing.T) {
	t.Parallel()
	c := newClusterOf(t, sim.Options{Relayers: 7, Founders: 3}) // T = 4, U = 5
	c.fund()
	sent := c.sends()
	founder := c.W.Identities[2].Signer.Address()
	sign := func(kind string, m eip712.Message, envs ...*env) {
		for _, e := range envs {
			e.refresh(t)
			must(t, loops.SignAndPublish(e.L, kind, 1, m))
		}
	}
	// the founder's own removal, with one more member's signature: the founder's alone is sent
	sign("founderremoval", eip712.FounderRemoval{Nonce: 1, Founder: founder}, c.Envs[2], c.Envs[5])
	c.submitRounds(t, c.Envs[3])
	if c.vaultNonce(t, evm.KindFounderRemoval) != 1 || len(*sent) != 1 || len((*sent)[0].Sigs) != 1 {
		t.Fatal("founder removal", len(*sent), c.W.LastRefusal())
	}
	// whitelist: the founders left are 2, both sign, and one more member
	a, b := c.W.Identities[0].Signer.Address(), c.W.Identities[1].Signer.Address()
	if a.Cmp(b) > 0 {
		a, b = b, a
	}
	sign("whitelist", eip712.Whitelist{Nonce: 1, Whitelist: []common.Address{a, b}}, c.Envs[0], c.Envs[1], c.Envs[5])
	c.submitRounds(t, c.Envs[3])
	if c.vaultNonce(t, evm.KindWhitelist) != 1 {
		t.Fatal("whitelist", c.W.LastRefusal())
	}
	// unpause: U and one more
	c.Envs[4].pause(t)
	c.jump(t, 20*time.Second)
	sign("unpause", eip712.Unpause{Nonce: 1}, c.Envs[:6]...)
	c.submitRounds(t, c.Envs[3])
	if c.Envs[3].paused(t) {
		t.Fatal("unpause", c.W.LastRefusal())
	}
}

func TestAnExtraSignatureKeepsACancelReady(t *testing.T) {
	t.Parallel()
	c := newClusterOf(t, sim.Options{Relayers: 7, Founders: 3})
	c.fund()
	founder := c.W.Identities[2].Signer.Address()
	sign := func(kind string, m eip712.Message, envs ...*env) {
		for _, e := range envs {
			e.refresh(t)
			must(t, loops.SignAndPublish(e.L, kind, 1, m))
		}
	}
	sign("founderremoval", eip712.FounderRemoval{Nonce: 1, Founder: founder}, c.Envs[3:7]...) // the threshold
	c.submitRounds(t)
	if c.vaultNonce(t, evm.KindFounderRemoval) != 1 {
		t.Fatal("removal not requested", c.W.LastRefusal())
	}
	sign("founderremovalcancel", eip712.FounderRemovalCancel{Nonce: 1, Founder: founder}, c.Envs[0], c.Envs[1], c.Envs[5])
	c.submitRounds(t)
	if c.vaultNonce(t, evm.KindFounderRemovalCancel) != 1 {
		t.Fatal("cancel", c.W.LastRefusal())
	}
}

// reading is a submitter whose last agreed reading of the pause state is at *at.
type reading struct {
	evm.Submitter
	at *uint64
}

func (r reading) PauseStateTime() uint64 { return *r.at }

func TestAnOldPauseStateIsAlarmed(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	at := uint64(0)
	e.L.Submitter = reading{e.L.Submitter, &at}
	var out bytes.Buffer
	check := func(want, critical bool) {
		t.Helper()
		out.Reset()
		e.refresh(t)
		e.L.Log = slog.New(slog.NewTextHandler(&out, nil))
		must(t, loops.SubmitterStep(ctx, e.L))
		if e.alarm(loops.AlarmPauseStateOld) != want || strings.Contains(out.String(), "critical=true") != critical {
			t.Fatal(want, critical, out.String())
		}
	}
	now := func() uint64 { return uint64(c.W.NowMs() / 1000) }
	check(false, false) // never read, in the first hour
	c.jump(t, 61*time.Minute)
	check(true, true)
	at = now()
	c.jump(t, 23*time.Hour)
	check(false, false)
	c.jump(t, 2*time.Hour)
	check(true, false)
	c.jump(t, 4*day)
	check(true, true)
}

// downToken is a Token no one answers for: Refresh fails.
type downToken struct{ contracts.Token }

func (downToken) CopySet(context.Context, int64) (contracts.CopySet, error) {
	return contracts.CopySet{}, errors.New("down")
}

func TestThePauseStateAgesWhileRefreshFails(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	at := uint64(c.W.NowMs() / 1000)
	e.L.Submitter = reading{e.L.Submitter, &at}
	e.L.Ten.Token = downToken{e.L.Ten.Token}
	var out bytes.Buffer
	step := func() {
		t.Helper()
		out.Reset()
		if err := e.L.Refresh(ctx); err == nil || e.L.Finalized != nil {
			t.Fatal("Refresh did not fail", err)
		}
		e.L.Log = slog.New(slog.NewTextHandler(&out, nil))
		must(t, loops.SubmitterStep(ctx, e.L))
	}
	c.jump(t, 24*time.Hour)
	step()
	if !e.alarm(loops.AlarmPauseStateOld) || strings.Contains(out.String(), "critical=true") {
		t.Fatal("want the plain alarm", out.String())
	}
	c.jump(t, 4*day)
	step()
	if !e.alarm(loops.AlarmPauseStateOld) || !strings.Contains(out.String(), "critical=true") {
		t.Fatal("want the critical alarm", out.String())
	}
}

// A submitter that could not pay the full pause it would have to sign is critical at once, no pause wanted.
func TestLowFundsForTheFullPauseAreCriticalBeforeAnyPause(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	c.W.SetPOL(c.W.Identities[0].Submitter.Address(), new(big.Int).Mul(big.NewInt(2), big.NewInt(1e18)))
	drop, offered := 0, []evm.SignedUpdate{}
	step := func(full bool) string {
		t.Helper()
		var out bytes.Buffer
		e.L.Submitter = pauser{Submitter: c.W.Submitter(0), drop: &drop, offered: &offered, full: full}
		e.refresh(t)
		e.L.Log = slog.New(slog.NewTextHandler(&out, nil))
		must(t, loops.SubmitterStep(ctx, e.L))
		return out.String()
	}
	log := step(true)
	// 8 POL is the full pause's cost: 6 are missing
	if !e.alarm(loops.AlarmPauseFunds) || !strings.Contains(log, "critical=true") ||
		!strings.Contains(log, "add=6000000000000000000") || len(offered) != 0 {
		t.Fatal(e.L.Alarms, log)
	}
	step(false)
	if e.alarm(loops.AlarmPauseFunds) {
		t.Fatal("alarmed with the small limit")
	}
}

// A vault already paused in full takes a further pauser's signature, which only moves the expiry by the minutes that
// have passed and spends that relayer's one pause: none is signed until the full level has ended (spec 8.9, D16).
func TestPauseKeptWhileTheVaultIsPausedInFull(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 5)
	c.fund()
	offered := []evm.SignedUpdate{}
	drop := 0
	for _, e := range c.Envs[:3] {
		e.L.Submitter = pauser{Submitter: e.L.Submitter, drop: &drop, offered: &offered}
	}
	first, second, third := c.Envs[0], c.Envs[1], c.Envs[2]
	first.pause(t)
	c.jump(t, 20*time.Second)
	second.pause(t)
	c.jump(t, 2*time.Hour)
	third.pause(t)
	if len(offered) != 2 {
		t.Fatal("signed while the vault is paused in full:", len(offered))
	}
	c.jump(t, 71*time.Hour) // the full level has ended
	third.pause(t)
	c.jump(t, 20*time.Second)
	third.refresh(t)
	_, full, err := third.L.Vault.Paused(ctx, third.L.Finalized.Number.Uint64())
	must(t, err)
	if len(offered) != 3 || !full {
		t.Fatal("the third relayer did not renew after the expiry", len(offered), full, c.W.LastRefusal())
	}
}

// youngGov shows, the first time a decision is asked for, the record of a block that is replaced afterwards: the same
// decision a second later.
type youngGov struct {
	contracts.Gov
	asked map[uint64]bool
}

func (g youngGov) Decision(ctx context.Context, id uint64) (contracts.DecisionRec, bool, error) {
	d, ok, err := g.Gov.Decision(ctx, id)
	if ok && err == nil && !g.asked[id] {
		g.asked[id] = true
		d.ExecutedAt += 1000
	}
	return d, ok, err
}

// Review F3-6: a decision read while its block was the head was kept for good. When that block was replaced, the
// relayer never signed the decision and raised decision-contradiction, critical, for 60 days.
func TestADecisionReadInAReplacedBlockIsReadAgain(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.jump(t, time.Minute)
	e := c.Envs[0]
	e.L.Ten.Gov = youngGov{e.L.Ten.Gov, map[uint64]bool{}}
	id := c.govern(t, "param", "swapFee", "0.002")
	for range 4 {
		c.decide(t)
	}
	if !e.signedDecision(t, id) || e.alarm(loops.AlarmDecisionContradiction) {
		t.Fatalf("signed %v, alarms %v", e.signedDecision(t, id), e.L.Alarms)
	}
}
