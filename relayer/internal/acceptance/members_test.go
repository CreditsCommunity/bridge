//go:build faults && acceptance

// Spec §12.4, the rows on rotations, stranger genesis, the reserve bar and unbonded members (Task 36c). The row H6
// ("a stranger sends its own Genesis to a second-wave contract") is loops.TestSecondWaveRefusesStrangerGenesis.
package acceptance_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/signer/core/apitypes"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// H1: the rotation exists in Registry only. Bonds has the new key before any contract takes the set that names it,
// and a false claim signed with it slashes the relayer.
func TestRotationInRegistryOnly(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	key := c.rotateInRegistry(1)
	if c.bound(1, key) {
		t.Fatal("bound before any relay")
	}
	for range 40 {
		c.step()
		if c.anyCopyAt(1) && !c.bound(1, key) {
			t.Fatal("a set that names the new key was taken before its Bind")
		}
		if c.setsAt(1) {
			break
		}
	}
	if !c.setsAt(1) || !c.bound(1, key) {
		c.dump()
		t.Fatal("no set 1")
	}
	c.switchKey(1, key)
	c.slashByHand(1)
	if !c.W.Slashed(c.N[1].wallet()) {
		t.Fatal("the new key is not slashable", c.W.LastRefusal())
	}
}

// N5: two rotations before any relay. Both Binds reach Bonds, both sets are signed, the membership keeps moving and
// the last key is provable.
func TestTwoRotationsNeitherBound(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	first := c.rotateInRegistry(1)
	second := c.rotateInRegistry(1)
	c.until("both sets taken", 60, func() bool { return c.setsAt(2) })
	if !c.bound(1, first) || !c.bound(1, second) {
		t.Fatal("unbound")
	}
	c.switchKey(1, second)
	c.do(6, control.Op{Kind: "leave"})
	c.until("the next change", 60, func() bool { return c.setsAt(3) })
	c.slashByHand(1)
	if !c.W.Slashed(c.N[1].wallet()) {
		t.Fatal("the new key is not slashable", c.W.LastRefusal())
	}
}

// Spec §12.4 "Unbonded member in Bonds' copy": four colluders certify a set that adds a wallet with no bond. The honest
// three find it, and that it is a set Registry never made (applied-differs, spec 9.24), which is critical: a second
// relayer makes the pause of the vault and Token full, and the honest sign nothing.
func TestUnbondedMember(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{})
	c.run(2)
	before := c.fund(user(1), 100*usdc)
	stranger := c.newKey()
	members := []cert.Member{{Signer: stranger.Address(), NodeWallet: [32]byte{0: 0x77, 31: 1},
		EvmWallet: stranger.Address()}}
	for i := range 7 {
		id := c.W.Identities[i]
		members = append(members, cert.Member{Signer: id.Signer.Address(), NodeWallet: id.NodeWallet,
			EvmWallet: id.Wallet.Address()})
	}
	f, err := cert.NewSignerSet(1, members, false)
	must(t, err)
	must(t, c.forge(c.W.Bonds(3), f, 3, 4, 5, 6))
	// made before the watchdogs close the vault to deposits
	held := c.W.Deposit(user(2), 100*usdc, 0)
	honest := span(0, 3)
	c.until("unbonded and the set found and both paused fully", 40, func() bool {
		for _, i := range honest {
			if !c.failedCheck(i, "unbonded") || !c.failedCheck(i, "applied-differs") {
				return false
			}
		}
		_, full := c.vaultPaused()
		return full && c.W.PauseState().Kind == 2
	})
	c.run(20) // past every turn
	if paused, full := c.vaultPaused(); !paused || !full || c.W.PauseState().Kind != 2 {
		t.Fatal("vault", paused, full, "Token", c.W.PauseState().Kind)
	}
	for _, i := range honest {
		served := func(id uint64) bool {
			_, ok, err := c.N[i].pub.GetCert(cert.Mint, strconv.FormatUint(id, 10))
			must(t, err)
			return ok
		}
		if !served(before) || served(held) {
			t.Fatal("relayer", i, "serves", served(before), served(held))
		}
	}
	if c.W.Credited(held) {
		t.Fatal("credited under the full pause")
	}
}

// unbondedMember answers Bonds' getState with one member of its copy listed unbonded, as for the set-0 member whose
// key did not sign the genesis (N-1).
type unbondedMember struct {
	contracts.Bonds
	wallet [32]byte
}

func (b unbondedMember) Health(c context.Context) (contracts.BondsHealth, error) {
	h, err := b.Bonds.Health(c)
	h.Unbonded = append(h.Unbonded, b.wallet)
	return h, err
}

// Spec §12.4 "Unbonded member in Bonds' copy", of a set Registry did make: `unbonded` is the only failure. Not being
// critical, it pauses once a chain, not full, the others kept.
func TestUnbondedFounderPausesOnce(t *testing.T) {
	t.Parallel()
	var member [32]byte
	c := newCluster(t, options{wire: func(x *node, d *relayer.Deps) {
		member = x.c.W.Identities[6].NodeWallet
		for _, ten := range []*contracts.Ten{&d.Ten, &d.GuardTen} {
			if ten.Bonds != nil {
				ten.Bonds = unbondedMember{ten.Bonds, member}
			}
		}
	}})
	c.until("unbonded found and both paused", 30, func() bool {
		for i := range c.N {
			if !c.failedCheck(i, "unbonded") {
				return false
			}
		}
		paused, _ := c.vaultPaused()
		return paused && c.paused()
	})
	c.run(20) // past every turn
	paused, full := c.vaultPaused()
	n, _ := c.finalBlock()
	pausers, err := c.W.VaultReader().EpisodePausers(ctx, n)
	must(t, err)
	p := c.W.PauseState()
	if !paused || full || len(pausers) != 1 || p.Kind != 1 || p.HasSecond {
		t.Fatal("vault", paused, full, len(pausers), "Token", p.Kind, p.HasSecond)
	}
	for i := range c.N {
		if c.failedCheck(i, "applied-differs") {
			t.Fatal("relayer", i, "failed applied-differs")
		}
	}
}

// ---- a stranger's genesis (spec 9.7 C-1, 9.8 N-1) -----------------------------------------------

// hijack is a world before its genesis: founders 0..2 and two strangers (3, 4), every bond bound and none locked. The
// strangers link Bonds with a genesis of set 0 = set, signed by themselves.
func hijack(t *testing.T, set ...int) *cluster {
	t.Helper()
	o := simOptions(3, 3, 0)
	o.Spares, o.NoGenesis = 2, true
	c := newCluster(t, options{Options: o})
	values, _, err := loops.DecodeGenesis(c.W.GenesisFact())
	must(t, err)
	values.Cap, values.DailyCap = values.Cap/2, values.DailyCap/2 // its own values, not the founders'
	var members []cert.Member
	for _, i := range set {
		id := c.W.Identities[i]
		members = append(members, cert.Member{Signer: id.Signer.Address(), NodeWallet: id.NodeWallet,
			EvmWallet: id.Wallet.Address()})
	}
	f, err := cert.NewGenesis(values, members, []string{"0.1.0"})
	must(t, err)
	must(t, c.forge(c.W.Bonds(3), f, 3, 4))
	return c
}

func (c *cluster) locked(i int) bool {
	c.t.Helper()
	b, ok, err := c.W.Bonds(0).Bond(ctx, c.W.Identities[i].NodeWallet)
	must(c.t, err)
	if !ok {
		c.t.Fatal("no bond", i)
	}
	return b.Locked
}

// fabricated is a FalseClaim for the key of relayer i that Custody never recorded.
func (c *cluster) fabricated(i int, id uint64) cert.Fact {
	return contracts.FalseClaimRec{FalseID: id, Signer: c.W.Identities[i].Signer.Address(), WithdrawalID: 900 + id,
		ClaimHash: [32]byte{1}, Prover: c.W.Identities[3].NodeWallet, ProvedAt: uint64(c.W.NowMs())}.Fact()
}

// founderIsSafe says that no certificate of the strangers reaches the bond of founder i and that it withdraws it.
func (c *cluster) founderIsSafe(i int, falseID uint64) {
	c.t.Helper()
	c.refused(c.forge(c.W.Bonds(3), c.fabricated(i, falseID), 3, 4), "inert")
	c.unreachable(i)
}

// unreachable says that slashUnbound finds founder i's bond inert, and that nothing has locked or slashed it.
func (c *cluster) unreachable(i int) {
	c.t.Helper()
	_, err := c.W.Bonds(3).SlashUnbound(ctx, c.W.Identities[i].NodeWallet)
	c.refused(err, "inert")
	if c.W.Slashed(c.W.Identities[i].NodeWallet) || c.locked(i) {
		c.t.Fatal("the founder's bond was reached")
	}
}

func (c *cluster) withdraws(i int) {
	c.t.Helper()
	b, ok, err := c.W.Bonds(0).Bond(ctx, c.W.Identities[i].NodeWallet)
	must(c.t, err)
	if !ok {
		c.t.Fatal("no bond", i)
	}
	before := c.csReturn(i)
	must(c.t, c.W.Bonds(i).WithdrawBond(ctx))
	if got := c.csReturn(i) - before; b.BondCS == 0 || got != b.BondCS {
		c.t.Fatal("returned", got, "of", b.BondCS)
	}
}

// refusesLock: relayer i's operator cannot lock its bond; the refusal names word.
func (c *cluster) refusesLock(i int, word string) {
	c.t.Helper()
	s := control.NewService(c.N[i].r, control.Options{})
	p, err := s.Prepare(ctx, control.Op{Kind: "lock-bond"})
	if err == nil {
		var r control.Result
		r, err = s.Execute(ctx, p.ID, nil)
		if err == nil && r.Refusal == nil {
			c.t.Fatalf("relayer %d locked its bond in the stranger's Bonds", i)
		}
	}
	if err != nil && !strings.Contains(err.Error(), word) {
		c.t.Fatalf("relayer %d: %q expected in: %v", i, word, err)
	}
	if c.locked(i) {
		c.t.Fatal("locked", i)
	}
}

// N-1: the strangers' set 0 names founder 0 with its real set-0 key. Bonds takes it and locks the two strangers only.
func TestStrangerGenesisNamingFounder(t *testing.T) {
	t.Parallel()
	c := hijack(t, 3, 4, 0)
	if !c.locked(3) || !c.locked(4) || c.locked(0) || c.locked(1) || c.locked(2) {
		t.Fatal("locked: not the signers' bonds only", c.W.LastRefusal())
	}
	c.founderIsSafe(0, 1)
	// the strangers slash their own, so the certificate itself is good
	must(t, c.forge(c.W.Bonds(3), c.fabricated(4, 2), 3, 4))
	if !c.W.Slashed(c.W.Identities[4].NodeWallet) {
		t.Fatal(c.W.LastRefusal())
	}
	c.unreachable(0)
	c.withdraws(0)
}

// C-1: two strangers link Bonds, then certify a FalseClaim for a founder and a set that adds honest node wallets: the
// set is taken and reaches no honest bond. The founders' software does not lock; they withdraw.
func TestHijackedBondsGenesis(t *testing.T) {
	t.Parallel()
	c := hijack(t, 3, 4)
	c.founderIsSafe(0, 1)
	var members []cert.Member
	for _, i := range []int{0, 1, 2, 3, 4} {
		id := c.W.Identities[i]
		members = append(members, cert.Member{Signer: id.Signer.Address(), NodeWallet: id.NodeWallet,
			EvmWallet: id.Wallet.Address()})
	}
	f, err := cert.NewSignerSet(1, members, false)
	must(t, err)
	must(t, c.forge(c.W.Bonds(3), f, 3, 4))
	if c.W.CopyNonce(cert.TargetBonds) != 1 {
		t.Fatal(c.W.LastRefusal())
	}
	// the strangers are now two of five: they certify nothing more, and slashUnbound finds the honest bonds inert
	c.refused(c.forge(c.W.Bonds(3), c.fabricated(1, 2), 3, 4), "signature")
	for i := range 3 {
		c.unreachable(i)
	}
	// relayer 0 has the founders' genesis file, the others the genesis each signed: both differ from Bonds'.
	c.genesisFile(0)
	c.run(3)
	c.refusesLock(0, "genesis")
	c.refusesLock(1, "the one this relayer signed")
	for i := range 3 {
		c.withdraws(i)
	}
}

// ---- a member's two lives (P1) ------------------------------------------------------------------

// P1: a relayer takes every key a record holds, exits, applies again and takes as many again. Bonds counts them per
// bond record as Registry does: every Bind binds, none is left for slashUnbound.
func TestRelayerRotates16TimesPerLife(t *testing.T) {
	t.Parallel()
	const relayer, keysPerRecord = 1, 16
	c := newCluster(t, options{})
	c.run(2)
	id := &c.W.Identities[relayer]
	node := id.NodeWallet
	// fill takes the record's other keys and returns how many sets that made
	var all []*keys.ECKey
	fill := func(life int, set uint64) {
		t.Helper()
		for range keysPerRecord - 1 {
			all = append(all, c.rotateInRegistry(relayer))
		}
		rec, err := c.W.Registry(relayer).Relayer(ctx, id.RelayerID)
		must(t, err)
		over := c.newKey()
		b := bindArgs(c, node, id.Wallet.Address(), over, rec.CsReturn, rec.BindNonce, id.Wallet)
		c.refused(c.W.Registry(relayer).RotateSigner(ctx, over.Address(), b.WalletSig, [65]byte(b.SignerSig)), "limit")
		c.until("every Bind relayed and set "+strconv.FormatUint(set, 10)+" everywhere", 150, func() bool {
			return c.bound(relayer, all[len(all)-1]) && c.setsAt(set)
		})
		for _, k := range all {
			if !c.bound(relayer, k) {
				t.Fatal("a key is not bound")
			}
		}
		c.switchKey(relayer, all[len(all)-1])
	}
	// sets 1-15 are the rotations; 16 the exit, 17 the new record, 18-32 the rotations again
	fill(1, keysPerRecord-1)

	// the exit, the bond back, and the same node applies again with a new record
	c.do(relayer, control.Op{Kind: "leave"})
	c.run(10)
	c.pass(5, 8)
	c.until("the bond released", 100, func() bool { return c.W.BondReleased(node) })
	c.do(relayer, control.Op{Kind: "withdraw-bond"})
	// 30 days past the exit the record is Exited; the next call that changes Registry drops it
	c.jump(30 * 24 * time.Hour)
	if _, err := c.W.Registry(0).UpdateStatus(ctx, c.W.Identities[0].RelayerID); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
	next := c.newKey()
	nonce, err := c.W.Registry(relayer).ApplyNonce(ctx, node)
	must(t, err)
	b := bindArgs(c, node, id.Wallet.Address(), next, id.CsReturn, nonce, id.Wallet)
	c.W.SetBalance(node, 200_000*cs)
	bonds := c.W.Bonds(relayer)
	must(t, bonds.PayBond(ctx, 100_000*cs))
	must(t, bonds.BindBond(ctx, b))
	must(t, bonds.LockBond(ctx))
	record, err := c.W.Registry(relayer).ApplyRelayer(ctx, contracts.Application{EvmWallet: id.Wallet.Address(),
		EvmSigner: next.Address(), CsReturn: id.CsReturn, SignatureURL: url(relayer), NodeAPI: "r1.example:9090",
		Version: "0.1.0", WalletSig: b.WalletSig, SignerSig: [65]byte(b.SignerSig)})
	if err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
	id.RelayerID = record
	all = append(all, next)
	c.switchKey(relayer, next)
	rec, err := c.W.Registry(0).Relayer(ctx, record)
	must(t, err)
	passed, err := cert.NewVoteOutcome(record, uint64(rec.VoteStartMs), true, uint64(c.W.NowMs()))
	must(t, err)
	must(t, c.forge(c.W.Registry(0), passed, 0, 2, 3, 4))
	listed, err := cert.NewConditionsDay(uint64(c.W.NowMs())/86_400_000, []uint64{record})
	must(t, err)
	must(t, c.forge(c.W.Registry(0), listed, 0, 2, 3, 4))
	if got, err := c.W.Registry(0).Activate(ctx, record); err != nil || got != "Active" {
		t.Fatal("not a member again:", got, err, c.W.LastRefusal())
	}
	fill(2, 2*keysPerRecord)

	health, err := c.W.Bonds(0).Health(ctx)
	must(t, err)
	if len(health.UnboundKeys) != 0 {
		t.Fatal("unbound", health.UnboundKeys)
	}
	c.pass(1, 8)
	_, err = c.W.Bonds(0).SlashUnbound(ctx, node)
	c.refused(err, "bound")
	if c.W.Slashed(node) {
		t.Fatal("slashed")
	}
}

// ---- the bar of a reserve decision (C-2) --------------------------------------------------------

// shrunk is the variant of README "Residual of the final re-review" that the owner accepted on 2026-12-21, up to the
// BondClear: four of seven slash two honest members by fabricated claims, shrink the copy to themselves and clear the
// third honest member. The honest watchdogs paused and published at the first slash.
type shrunk struct {
	*cluster
	slashes []uint64
	// bond is one honest member's, before anything
	bond units.CS
	// slash proves a fabricated claim against relayer i; uphold is the four's decision on a slash
	slash  func(i int, falseID uint64) uint64
	uphold func(slashID, proposal uint64) error
}

// shrink builds it. With early it stops before the third is cleared, while all three honest bonds can still be counted.
func shrink(t *testing.T, early func(shrunk)) shrunk {
	t.Helper()
	c := newCluster(t, options{})
	c.firstVaultView()
	bad := span(3, 7)
	bond, ok, err := c.W.Bonds(0).Bond(ctx, c.N[0].wallet())
	must(t, err)
	if !ok {
		t.Fatal("no bond")
	}
	slash := func(i int, falseID uint64) uint64 {
		t.Helper()
		must(t, c.forge(c.W.Bonds(3), c.fabricated(i, falseID), bad...))
		id, ok := c.slashOf(c.N[i].wallet())
		if !ok {
			t.Fatal("no slash", c.W.LastRefusal())
		}
		return id
	}
	first := slash(0, 1)
	c.until("paused at the first fabricated slash", 30, func() bool {
		for i := range 3 {
			if !c.failedCheck(i, "fabricated-slash") || len(c.evidenceOf(i, "fabricated-slash")) == 0 {
				return false
			}
		}
		return c.paused()
	})
	slashes := []uint64{first, slash(1, 2)}
	for i, id := range slashes {
		c.do(i, control.Op{Kind: "appeal", ID: id, Value: "0x" + hex32})
	}
	// Registry expels all three (the third by a slash Bonds never made), and every copy takes the four
	for i := range 3 {
		slashID := uint64(60 + i)
		if i < 2 {
			slashID = slashes[i]
		}
		f, err := cert.NewSlashed(cert.SlashValues{SlashID: slashID, NodeWallet: c.N[i].wallet(), Signer: c.N[i].signer(),
			SlashedAt: uint64(c.W.NowMs()), Prover: c.N[3].wallet(), ReserveCS: 100 * cs})
		must(t, err)
		must(t, c.forge(c.W.Registry(3), f, bad...))
	}
	// Registry recorded one set per expulsion: Bonds takes all three, so that no later set brings a member back
	for n := 1; n <= 3; n++ {
		var members []cert.Member
		for i := n; i < 7; i++ {
			id := c.W.Identities[i]
			members = append(members, cert.Member{Signer: id.Signer.Address(), NodeWallet: id.NodeWallet,
				EvmWallet: id.Wallet.Address()})
		}
		set, err := cert.NewSignerSet(uint64(n), members, false)
		must(t, err)
		must(t, c.forge(c.W.Bonds(3), set, bad...))
	}
	if c.W.CopyNonce(cert.TargetBonds) != 3 {
		t.Fatal(c.W.LastRefusal())
	}

	uphold := func(slashID, proposal uint64) error {
		f, err := cert.NewDecision(cert.DecisionValues{ProposalID: proposal, Kind: 12, Seq: 1,
			ExecutedAt: uint64(c.W.NowMs()), Targets: []cert.Target{cert.TargetBonds}},
			strconv.FormatUint(slashID, 10), "uphold")
		must(t, err)
		return c.forge(c.W.Bonds(3), f, bad...)
	}
	s := shrunk{cluster: c, slashes: slashes, bond: bond.BondCS, slash: slash, uphold: uphold}
	if early != nil {
		early(s)
		return s
	}
	c.jump(time.Hour)
	view, _, err := c.W.Bonds(3).VaultView(ctx)
	must(t, err)
	view.SignerNonce = 3
	seen, err := cert.NewVaultView(uint64(c.W.NowMs()/3_600_000), view)
	must(t, err)
	must(t, c.forge(c.W.Bonds(3), seen, bad...))
	c.jump(31 * 24 * time.Hour)
	third, ok, err := c.W.Bonds(0).Bond(ctx, c.N[2].wallet())
	must(t, err)
	if !ok {
		t.Fatal("no bond")
	}
	clearing, err := cert.NewBondClear(c.N[2].wallet(), uint64(third.ExitNonce), uint64(c.W.NowMs()))
	must(t, err)
	must(t, c.forge(c.W.Bonds(3), clearing, bad...))
	return s
}

// lost says that the bonds of the slashed ids stay gone past the 60 days of the appeal.
func (s shrunk) lost(ids []int, slashes []uint64) {
	s.t.Helper()
	before := make([]units.CS, len(ids))
	for k, i := range ids {
		before[k] = s.csReturn(i)
	}
	s.jump(60 * 24 * time.Hour)
	for k, i := range ids {
		s.refused(s.W.Bonds(i).ReturnSlash(ctx, slashes[k]), "return")
		if !s.W.Slashed(s.N[i].wallet()) || s.csReturn(i) != before[k] {
			s.t.Fatal("returned to", i)
		}
	}
}

// The third leaves its cleared bond where it is: the four uphold two, then, those settled, slash and uphold the third.
// All three honest bonds are gone. Its relayer was told to withdraw.
func TestMajorityShrinkResidual(t *testing.T) {
	t.Parallel()
	s := shrink(t, nil)
	s.run(2)
	if !s.N[2].alarm("bond-withdrawable") {
		s.dump()
		t.Fatal("the third was not told")
	}
	for i, id := range s.slashes {
		must(t, s.uphold(id, uint64(2+i)))
	}
	third := s.slash(2, 3)
	s.do(2, control.Op{Kind: "appeal", ID: third, Value: "0x" + hex32})
	must(t, s.uphold(third, 4))
	s.lost([]int{0, 1, 2}, append(s.slashes, third))
}

// The third withdraws right after its BondClear, with the calls of ctl, and loses nothing: at most floor(4/2) = 2.
func TestMajorityShrinkWithdrawnThird(t *testing.T) {
	t.Parallel()
	s := shrink(t, nil)
	s.run(2)
	if !s.N[2].alarm("bond-withdrawable") {
		s.dump()
		t.Fatal("the third was not told")
	}
	before := s.csReturn(2)
	// Bonds answers `member` until the bond has left; Registry, which expelled it already, refuses its half
	svc := control.NewService(s.N[2].r, control.Options{})
	// An epoch has ended with no participation (the relayers are paused), so it is not closed, and Rewards' copy still
	// holds the third: the contract would still split it with the third if an input arrived before the next epoch ends.
	// The third gives that up: its bond comes first
	for _, kind := range []string{"leave", "withdraw-bond"} {
		p, err := svc.Prepare(ctx, control.Op{Kind: kind, GiveUpEpoch: kind == "leave"})
		must(t, err)
		var sig []byte
		if len(p.TypedData) > 0 {
			var td apitypes.TypedData
			must(t, json.Unmarshal(p.TypedData, &td))
			hash, _, err := apitypes.TypedDataAndHash(td)
			must(t, err)
			signed, err := s.W.Identities[2].Wallet.SignDigest([32]byte(hash))
			must(t, err)
			sig = signed[:]
		}
		_, err = svc.Execute(ctx, p.ID, sig)
		must(t, err)
	}
	if got := s.csReturn(2) - before; got != s.bond {
		t.Fatal("returned", got, "of", s.bond, s.W.LastRefusal())
	}
	for i, id := range s.slashes {
		must(t, s.uphold(id, uint64(2+i)))
	}
	must(t, s.forge(s.W.Bonds(3), s.fabricated(2, 3), span(3, 7)...))
	if s.W.Slashed(s.N[2].wallet()) {
		t.Fatal("slashed")
	}
	s.lost([]int{0, 1}, s.slashes)
}

// Three at once are one too many: with the third slashed before any uphold, the bar is five of four for each.
func TestMajorityShrinkThreeAtOnce(t *testing.T) {
	t.Parallel()
	shrink(t, func(s shrunk) {
		third := s.slash(2, 3)
		s.do(2, control.Op{Kind: "appeal", ID: third, Value: "0x" + hex32})
		for i, id := range append(s.slashes, third) {
			s.refused(s.uphold(id, uint64(2+i)), "5 needed")
		}
	})
}

// Four of ten leave while a reserve decision of all ten waits for Bonds. The bar is two thirds of 6 + 4, which six
// members cannot reach: the decision waits and bond-bar names the leavers. What follows is fail closed: it expires
// after 14 days, before any BondClear can be; Gov counts the departed for 90 days, so a new one passes only after
// them, and Bonds takes it because the BondClears have lowered its own bar.
func TestLeaversRaiseReserveBar(t *testing.T) {
	t.Parallel()
	c := newCluster(t, options{Options: simOptions(11, 4, 0)})
	c.run(2)
	// the reserve holds something: the bond of an eleventh member, slashed for a claim it did sign. 30 days later it is
	// no longer at stake
	c.slashByHand(10)
	c.until("the eleventh out of Bonds' copy", 60, func() bool { return c.W.CopyNonce(cert.TargetBonds) == 1 })
	c.stop(10)
	c.pass(4, 8)
	stay, leavers := span(0, 6), span(6, 10)
	// reserve proposes a reimbursement of 1 CS to the Credits wallet of relayer i's key, with its list, and has ids vote
	reserve := func(i int, ids []int) uint64 {
		t.Helper()
		payload := base58.Encode(c.W.Identities[i].CsReturn[:]) + ":1.000000"
		id, err := c.W.Gov(0).Propose(ctx, "reserve", base58.Encode(c.W.Identities[i].NodeWallet[:]),
			"reimburse|0x"+hex.EncodeToString(crypto.Keccak256([]byte(payload))))
		if err != nil {
			t.Fatal(err, c.W.LastRefusal())
		}
		must(t, c.W.Gov(0).AttachReserveList(ctx, id, payload))
		for _, v := range ids {
			if _, err := c.W.Gov(v).Vote(ctx, id, true); err != nil {
				t.Fatal(err, c.W.LastRefusal())
			}
		}
		return id
	}
	pid := reserve(0, span(0, 10))
	c.pass(3, 5)
	for _, x := range c.N[:10] {
		x.restartWith("withhold=Decision")
	}
	if _, err := c.W.Gov(0).Execute(ctx, pid); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
	for _, i := range leavers {
		c.do(i, control.Op{Kind: "leave"})
		c.run(3)
	}
	c.until("six members in Bonds' copy", 60, func() bool { return c.W.CopyNonce(cert.TargetBonds) == 5 })
	received := func(id uint64) string {
		done, err := c.W.Bonds(0).CertDone(ctx, cert.Decision, strconv.FormatUint(id, 10))
		must(t, err)
		return done.State
	}
	for _, i := range stay {
		c.N[i].restartWith("")
	}
	c.run(10)
	if got := received(pid); got != "none" {
		t.Fatal("Bonds took the decision before the BondClears:", got)
	}
	for _, i := range stay {
		if !c.N[i].alarm("bond-bar") {
			c.dump()
			t.Fatal("no bond-bar at", i)
		}
	}
	named := c.N[0].logs.String()
	named = named[strings.LastIndex(named, "alarm bond-bar"):]
	named, _, _ = strings.Cut(named, "\n")
	for _, i := range leavers {
		w := c.N[i].wallet()
		if !strings.Contains(named, base58.Encode(w[:])) {
			t.Fatal("bond-bar does not name", i, named)
		}
	}
	// the same from the six with today's date: it is the bar, not the signers or the content
	payload := base58.Encode(c.W.Identities[0].CsReturn[:]) + ":1.000000"
	f, err := cert.NewDecision(cert.DecisionValues{ProposalID: pid + 100, Kind: 12, Seq: 100,
		ExecutedAt: uint64(c.W.NowMs()), Targets: []cert.Target{cert.TargetBonds}},
		base58.Encode(c.W.Identities[0].NodeWallet[:]),
		"reimburse|0x"+hex.EncodeToString(crypto.Keccak256([]byte(payload)))+"|"+payload)
	must(t, err)
	c.refused(c.forge(c.W.Bonds(0), f, stay...), "6 of 7")
	left := c.W.NowMs()
	// onDay moves to day d after the departures, in steps of at most a week with a few cycles each
	onDay := func(d int64) {
		t.Helper()
		for at := left + d*86_400_000; c.W.NowMs() < at; {
			c.jump(min(time.Duration(at-c.W.NowMs())*time.Millisecond, 7*24*time.Hour))
			c.run(3)
		}
	}
	onDay(40)
	for _, i := range leavers {
		c.until("the BondClear of a leaver", 100, func() bool {
			b, ok, err := c.W.Bonds(0).Bond(ctx, c.N[i].wallet())
			must(t, err)
			return ok && b.ClearedExitNonce >= 0
		})
	}
	// the bar is 4 of 6 again, and the decision that waited is past its 14 days: it never applies
	if got := received(pid); got != "none" {
		t.Fatal("the expired decision was taken:", got)
	}
	// each leaver is told to withdraw, and can
	for _, i := range leavers {
		c.run(1)
		if !c.N[i].alarm("bond-withdrawable") {
			c.dump()
			t.Fatal("not told", i)
		}
		before := c.csReturn(i)
		c.do(i, control.Op{Kind: "withdraw-bond"})
		if c.csReturn(i) <= before {
			t.Fatal("no bond back", i)
		}
	}
	// a new decision of the six: Gov still counts ten
	early := reserve(1, stay)
	onDay(56)
	_, err = c.W.Gov(0).Execute(ctx, early)
	c.refused(err, "vote")
	onDay(91)
	late := reserve(2, stay)
	onDay(106) // the vote's 14 days
	if _, err := c.W.Gov(0).Execute(ctx, late); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
	c.until("the decision applied", 60, func() bool { return received(late) != "none" })
}

// ---- helpers ------------------------------------------------------------------------------------

// evidenceOf are the files of relayer i's published evidence of check.
func (c *cluster) evidenceOf(i int, check string) (out []string) {
	c.t.Helper()
	must(c.t, filepath.WalkDir(filepath.Join(c.N[i].dir, "pub"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Base(filepath.Dir(path)) != "evidence" {
			return err
		}
		data, err := os.ReadFile(path)
		if strings.Contains(string(data), check) {
			out = append(out, path)
		}
		return err
	}))
	return out
}

// leaveBonds is the Leave of relayer i's bond.
func (c *cluster) leaveBonds(i int) {
	c.t.Helper()
	id := c.W.Identities[i]
	b, ok, err := c.W.Bonds(0).Bond(ctx, id.NodeWallet)
	must(c.t, err)
	if !ok {
		c.t.Fatal("no bond", i)
	}
	chain := new(big.Int).SetUint64(c.W.ChainID())
	sig, err := id.Wallet.SignDigest(eip712.Digest(eip712.BindDomain(chain), eip712.Leave{NodeWallet: id.NodeWallet,
		ChainID: chain, CreditsContract: c.W.Bridge(), Nonce: b.BindNonce + 1}))
	must(c.t, err)
	if err := c.W.Bonds(i).LeaveBond(ctx, id.NodeWallet, b.BindNonce+1, sig); err != nil {
		c.t.Fatal(err, c.W.LastRefusal())
	}
}

// genesisFile gives relayer i the file of the world's genesis.
func (c *cluster) genesisFile(i int) {
	c.t.Helper()
	c.putGenesis(c.N[i].pub, i)
}

func (c *cluster) putGenesis(pub *publish.Publisher, i int) {
	c.t.Helper()
	f := c.W.GenesisFact()
	hash, sig := f.StructHash(c.W.Bridge()), c.W.Sign(f, i).Sigs[0]
	must(c.t, pub.PutCert(publish.CertFile{Type: f.Type.Name(), Key: f.Key(), StructHash: hexutil.Encode(hash[:]),
		Fields: f.FieldsText(), Payload: f.Payload, Signer: c.W.Identities[i].Signer.Address().Hex(),
		Signature: hexutil.Encode(sig[:])}))
}

// ---- keys ---------------------------------------------------------------------------------------

func (c *cluster) newKey() *keys.ECKey {
	c.t.Helper()
	k, err := keys.GenerateECKey(c.t.TempDir() + "/next.key")
	must(c.t, err)
	return k
}

// rotateInRegistry gives relayer i a new signing key in Registry only.
func (c *cluster) rotateInRegistry(i int) *keys.ECKey {
	c.t.Helper()
	id, key := c.W.Identities[i], c.newKey()
	rec, err := c.W.Registry(i).Relayer(ctx, id.RelayerID)
	must(c.t, err)
	b := bindArgs(c, id.NodeWallet, id.Wallet.Address(), key, rec.CsReturn, rec.BindNonce, id.Wallet)
	if err := c.W.Registry(i).RotateSigner(ctx, key.Address(), b.WalletSig, [65]byte(b.SignerSig)); err != nil {
		c.t.Fatal(err, c.W.LastRefusal())
	}
	return key
}

// switchKey is the operator of relayer i starting to sign with key.
func (c *cluster) switchKey(i int, key *keys.ECKey) {
	c.W.Identities[i].Signer = key
	c.N[i].restartWith(c.N[i].faults)
}

// bound says that Bonds holds key for relayer i's node wallet.
func (c *cluster) bound(i int, key *keys.ECKey) bool {
	c.t.Helper()
	k, ok, err := c.W.Bonds(0).Key(ctx, key.Address())
	must(c.t, err)
	return ok && k.NodeWallet == c.N[i].wallet()
}

func copies() []cert.Target { return cert.Targets(cert.Fact{Type: cert.SignerSet}) }

func (c *cluster) anyCopyAt(n uint64) bool {
	for _, t := range copies() {
		if c.W.CopyNonce(t) >= n {
			return true
		}
	}
	return false
}

// setsAt says that every copy and the vault hold set n.
func (c *cluster) setsAt(n uint64) bool {
	c.t.Helper()
	for _, t := range copies() {
		if c.W.CopyNonce(t) != n {
			return false
		}
	}
	number, _ := c.finalBlock()
	nonce, _, err := c.W.VaultReader().Signers(ctx, number)
	must(c.t, err)
	return nonce == n
}
