package loops_test

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

type step func(context.Context, *loops.Env) error

func (e *env) do(t *testing.T, steps ...step) {
	t.Helper()
	e.refresh(t)
	for _, s := range steps {
		must(t, s(ctx, e.L))
	}
}

// atDepth runs steps, lets what they saw become deep and runs them again, in each of envs.
func (c *cluster) atDepth(t *testing.T, envs []*env, steps ...step) {
	t.Helper()
	c.jump(t, 0) // as if every relayer had watched the chain all along
	for _, e := range envs {
		e.do(t, steps...)
	}
	c.W.AdvanceCreditsBlocks(12)
	for _, e := range envs {
		e.do(t, steps...)
	}
}

// signedKey is the certificate this relayer signed under key.
func (e *env) signedKey(t *testing.T, ty cert.Type, key string) (cert.Fact, bool) {
	t.Helper()
	rec, ok, err := e.Store.Cert(ty, key)
	must(t, err)
	if !ok || rec.Sig == ([65]byte{}) {
		return cert.Fact{}, false
	}
	f, err := cert.Parse(rec.Type, rec.Fields, rec.Payload)
	must(t, err)
	return f, true
}

func (c *cluster) done(t *testing.T, target cert.Target, f cert.Fact) string {
	t.Helper()
	cd, err := c.Envs[0].Ten.Target(target).CertDone(ctx, f.Type, f.Key())
	must(t, err)
	return cd.State
}

// spareCluster is n relayers and one identity, index n, that has a bond and runs no relayer.
func spareCluster(t *testing.T, n int) *cluster {
	t.Helper()
	return newClusterOf(t, sim.Options{Relayers: n, Founders: n, Spares: 1})
}

// apply makes identity i an applicant and returns its relayer id.
func (c *cluster) apply(t *testing.T, i int) uint64 {
	t.Helper()
	id := c.W.Identities[i]
	nonce, err := c.W.Registry(i).ApplyNonce(ctx, id.NodeWallet)
	must(t, err)
	walletSig, signerSig := c.bindSigs(t, i, id.Signer, nonce)
	n, err := c.W.Registry(i).ApplyRelayer(ctx, contracts.Application{EvmWallet: id.Wallet.Address(),
		EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, SignatureURL: "https://r.example/s",
		NodeAPI: "https://r.example:9090", Version: version, WalletSig: walletSig, SignerSig: signerSig})
	if err != nil {
		t.Fatalf("apply: %v (%s)", err, c.W.LastRefusal())
	}
	return n
}

func (c *cluster) relayerOf(t *testing.T, i int) contracts.Relayer {
	t.Helper()
	l, err := c.W.Registry(0).Relayers(ctx)
	must(t, err)
	for _, r := range l {
		if r.NodeWallet == c.W.Identities[i].NodeWallet {
			return r
		}
	}
	t.Fatal("no record")
	return contracts.Relayer{}
}

func (c *cluster) statusOf(t *testing.T, i int) cert.StatusValues {
	t.Helper()
	v, ok, err := c.W.Registry(0).RelayerStatus(ctx, c.W.Identities[i].NodeWallet)
	must(t, err)
	if !ok {
		t.Fatal("no status")
	}
	return v
}

func statusKey(c *cluster, i int, seq uint64) string {
	return base58Of(c.W.Identities[i].NodeWallet) + ":" + strconv.FormatUint(seq, 10)
}

var statusTargets = []cert.Target{cert.TargetBonds, cert.TargetAttest, cert.TargetTally, cert.TargetRewards}

func TestStatusSignedPerNodeWalletSeq(t *testing.T) {
	t.Parallel()
	c := spareCluster(t, 3)
	c.apply(t, 3)
	v := c.statusOf(t, 3)
	c.atDepth(t, c.Envs, loops.StatusStep)
	f, ok := c.Envs[0].signedKey(t, cert.RelayerStatus, statusKey(c, 3, v.Seq))
	if !ok || v.Status != contracts.RelayerApplied || !slices.Equal(cert.Targets(f), statusTargetsSorted()) {
		t.Fatal(ok, v, cert.Targets(f))
	}
	c.pipe(t)
	for _, x := range statusTargets {
		if got := c.done(t, x, f); got != "applied" && got != "received" {
			t.Fatal(x, got)
		}
	}
	newReturn := user(9)
	id := c.W.Identities[3]
	r := c.relayerOf(t, 3)
	chain := new(big.Int).SetUint64(c.W.ChainID())
	sig, err := id.Wallet.SignDigest(eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: id.NodeWallet,
		EvmWallet: id.Wallet.Address(), EvmSigner: id.Signer.Address(), CsReturn: newReturn, ChainID: chain,
		CreditsContract: c.W.Bridge(), Nonce: r.BindNonce}))
	must(t, err)
	must(t, c.W.Registry(3).SetRelayerReturn(ctx, newReturn, sig))
	w := c.statusOf(t, 3)
	c.atDepth(t, c.Envs, loops.StatusStep)
	g, ok := c.Envs[0].signedKey(t, cert.RelayerStatus, statusKey(c, 3, w.Seq))
	want, err := cert.NewRelayerStatus(w)
	must(t, err)
	if !ok || w.Seq <= v.Seq || w.CsReturn != newReturn || g.StructHash(c.W.Bridge()) != want.StructHash(c.W.Bridge()) {
		t.Fatal(ok, v, w)
	}
}

func statusTargetsSorted() []cert.Target {
	out := slices.Clone(statusTargets)
	slices.Sort(out)
	return out
}

type otherStatus struct {
	contracts.Registry
	node [32]byte
}

func (o otherStatus) RelayerStatus(ctx context.Context, node [32]byte) (cert.StatusValues, bool, error) {
	v, ok, err := o.Registry.RelayerStatus(ctx, node)
	if node == o.node {
		v.CsReturn = user(99)
	}
	return v, ok, err
}

type brokenStatus struct {
	contracts.Registry
	node [32]byte
}

func (o brokenStatus) RelayerStatus(ctx context.Context, node [32]byte) (cert.StatusValues, bool, error) {
	if node == o.node {
		return cert.StatusValues{}, false, errors.New("unreadable")
	}
	return o.Registry.RelayerStatus(ctx, node)
}

func TestStatusNotSignedWhenRecordDisagrees(t *testing.T) {
	t.Parallel()
	c := spareCluster(t, 3)
	c.apply(t, 3)
	v := c.statusOf(t, 3)
	e := c.Envs[0]
	e.L.Ten.Registry = otherStatus{e.L.Ten.Registry, c.W.Identities[3].NodeWallet}
	c.atDepth(t, []*env{e}, loops.StatusStep)
	if _, ok := e.signedKey(t, cert.RelayerStatus, statusKey(c, 3, v.Seq)); ok || !e.alarm(loops.AlarmStatusDiffers) {
		t.Fatal(ok, e.L.Alarms)
	}
	// the others are signed all the same, and so they are past one that cannot be read
	o := c.Envs[1]
	o.L.Ten.Registry = brokenStatus{o.L.Ten.Registry, c.W.Identities[0].NodeWallet}
	c.atDepth(t, []*env{o}, loops.StatusStep)
	if _, ok := o.signedKey(t, cert.RelayerStatus, statusKey(c, 3, v.Seq)); !ok || !o.alarm(loops.AlarmSourceUnreadable) {
		t.Fatal(ok, o.L.Alarms)
	}
}

// ---- flags ------------------------------------------------------------------------------------

// unfoundedPause is a pause by relayer 1 that all the relayers see and that relayers 0 and 2 declare unfounded; it
// returns once Token has raised the flag of relayer 1.
func (c *cluster) unfoundedPause(t *testing.T) contracts.Flag {
	t.Helper()
	must(t, c.W.Token(1).PauseCall(ctx, "look"))
	for _, e := range c.Envs {
		e.do(t, loops.FlagStep)
	}
	p, err := c.W.Token(0).Pause(ctx)
	must(t, err)
	for _, i := range []int{0, 2, 0} { // the third call runs the lazy step that raises the flag
		must(t, c.W.Token(i).ApproveUnpause(ctx, p.Nonce, true))
	}
	return c.tokenFlag(t)
}

func (c *cluster) tokenFlag(t *testing.T) contracts.Flag {
	t.Helper()
	f, err := c.W.Token(0).Flag(ctx, c.W.Identities[1].NodeWallet, 16)
	must(t, err)
	return f
}

// endFlag lets the 30 days of the unfounded flag pass.
func (c *cluster) endFlag(t *testing.T) contracts.Flag {
	t.Helper()
	c.jump(t, 30*24*time.Hour+time.Minute)
	p, err := c.W.Token(0).Pause(ctx)
	must(t, err)
	must(t, c.W.Token(0).ApproveUnpause(ctx, p.Nonce, false))
	return c.tokenFlag(t)
}

func (c *cluster) flagFact(t *testing.T, source cert.Target, i int, reason uint8, f contracts.Flag) cert.Fact {
	t.Helper()
	x, err := cert.NewRelayerFlag(source, f.Seq, c.W.Identities[i].NodeWallet, reason, f.On, uint64(f.AtMs))
	must(t, err)
	return x
}

func (c *cluster) channel(t *testing.T, target cert.Target, name string) uint64 {
	t.Helper()
	ends, err := c.Envs[0].Ten.Target(target).Channels(ctx)
	must(t, err)
	for _, x := range ends {
		if x.Channel == name {
			return x.Counter
		}
	}
	t.Fatal("no channel", name)
	return 0
}

func TestEveryFlagChangeRelayedInSeqOrder(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	on := c.unfoundedPause(t)
	if !on.On {
		t.Fatal(on)
	}
	c.atDepth(t, c.Envs, loops.FlagStep)
	off := c.endFlag(t)
	if off.On || off.Seq <= on.Seq {
		t.Fatal(on, off)
	}
	c.atDepth(t, c.Envs, loops.FlagStep)
	first, second := c.flagFact(t, cert.TargetToken, 1, 16, on), c.flagFact(t, cert.TargetToken, 1, 16, off)
	c.pipe(t)
	for _, f := range []cert.Fact{first, second} {
		if got := c.done(t, cert.TargetRegistry, f); got != "applied" {
			t.Fatal(f.Key(), got)
		}
	}
	var order []string
	for _, r := range c.W.Relays(cert.RelayerFlag) {
		if r.Target == cert.TargetRegistry && !strings.HasPrefix(r.Outcome, "refused") {
			order = append(order, r.Key)
		}
	}
	if order = slices.Compact(order); !slices.Equal(order, []string{first.Key(), second.Key()}) {
		t.Fatal(order)
	}
	if got := c.channel(t, cert.TargetRegistry, "flags.token"); got != c.channel(t, cert.TargetToken, "flags.token") {
		t.Fatal(got)
	}
	if r := c.relayerOf(t, 1); r.InactiveReasons != 0 {
		t.Fatal(r.InactiveReasons)
	}
}

func TestFlagOffCarriedAtMajority(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	on := c.unfoundedPause(t)
	c.atDepth(t, c.Envs, loops.FlagStep)
	c.pipe(t)
	if c.done(t, cert.TargetRegistry, c.flagFact(t, cert.TargetToken, 1, 16, on)) != "applied" {
		t.Fatal("on")
	}
	// the flagged relayer 1 is out of the set: the majority is now relayers 0 and 2
	off := c.endFlag(t)
	f := c.flagFact(t, cert.TargetToken, 1, 16, off)
	c.atDepth(t, c.Envs[:1], loops.FlagStep)
	c.pipe(t)
	if got := c.done(t, cert.TargetRegistry, f); got != "none" {
		t.Fatal("applied by one of the two left in the set", got)
	}
	c.atDepth(t, c.Envs[2:], loops.FlagStep)
	if _, ok := c.Envs[2].signedKey(t, cert.RelayerFlag, f.Key()); !ok {
		t.Fatal("env 2 did not sign", c.Envs[2].L.Alarms)
	}
	c.pipe(t)
	c.pipe(t)
	if got := c.done(t, cert.TargetRegistry, f); got != "applied" {
		t.Fatal(got)
	}
}

// fourOrphans is a Mint flag on for relayer 4 (R5), with 4 marks on 4 minted ids.
func fourOrphans(t *testing.T) (c *cluster, f contracts.Flag) {
	t.Helper()
	c = newCluster(t, 7)
	return c, c.orphans(t)
}

// emptyMint is Mint before any mint, answered without the simulator's cost per id.
type emptyMint struct{ mintTen }

func (emptyMint) MintRecord(_ context.Context, id uint64) (contracts.MintRecord, error) {
	return contracts.MintRecord{ID: id}, nil
}

// watch runs FlagStep in e every hour for a week, before any mint: it has then seen Mint's records over a whole window.
func (c *cluster) watch(t *testing.T, e *env) {
	t.Helper()
	mint := e.L.Ten.Mint
	e.L.Ten.Mint = emptyMint{mint}
	defer func() { e.L.Ten.Mint = mint }()
	for range 7*24 + 6 {
		c.W.Advance(59 * time.Minute)
		must(t, c.W.PrimeStore(e.Store, 200))
		e.do(t, loops.FlagStep)
	}
}

func (c *cluster) orphans(t *testing.T) contracts.Flag {
	t.Helper()
	for range 5 {
		c.W.Deposit(user(1), 100*usd, 0)
	}
	c.finalize()
	for id := range uint64(5) {
		c.mintDirect(t, id, 0, 1, 2, 3)
		if id == 4 {
			break // its mint runs the lazy step that raises the flag
		}
		other, err := cert.NewMint(id, user(2), 1*usd, 0, [32]byte{1})
		must(t, err)
		s := c.W.Sign(other, 4)
		if _, err := c.W.Mint(4).ReportMintSigs(ctx, s.Fact, s.Sigs); err != nil {
			t.Fatalf("%v (%s)", err, c.W.LastRefusal())
		}
	}
	f, err := c.W.Mint(0).Flag(ctx, c.W.Identities[4].NodeWallet, 8)
	must(t, err)
	if !f.On {
		t.Fatal(f)
	}
	return f
}

// mintTen keeps the embedded field from hiding Mint's method of the same name.
type (
	mintTen   = contracts.Mint
	attestTen = contracts.Attest
	tallyTen  = contracts.Tally
)

type hiddenMark struct{ mintTen }

func (h hiddenMark) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	r, err := h.mintTen.MintRecord(ctx, id)
	if id == 0 {
		r.Other, r.OtherMask = [32]byte{}, 0
	}
	return r, err
}

func TestOrphanFlagRederived(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	three := c.Envs[1]
	three.L.Ten.Mint = hiddenMark{three.L.Ten.Mint}
	c.watch(t, three)
	f := c.orphans(t)
	fact := c.flagFact(t, cert.TargetMint, 4, 8, f)
	c.jump(t, 0)
	three.do(t, loops.FlagStep)
	if !three.alarm(loops.AlarmFlagUnderived) {
		t.Fatal("3 marks over a whole window", three.L.Alarms)
	}
	c.atDepth(t, c.Envs[:2], loops.FlagStep)
	if _, ok := c.Envs[0].signedKey(t, cert.RelayerFlag, fact.Key()); !ok {
		t.Fatal("4 marks: not signed", c.Envs[0].L.Alarms)
	}
	if _, ok := three.signedKey(t, cert.RelayerFlag, fact.Key()); ok {
		t.Fatal("3 marks: signed")
	}
}

type askedFlags struct {
	asked *[]string
}

func (a askedFlags) note(source cert.Target, reason uint8) {
	*a.asked = append(*a.asked, source.String()+":"+strconv.Itoa(int(reason)))
}

type tokenAsked struct {
	contracts.Token
	askedFlags
}

func (a tokenAsked) Flag(ctx context.Context, n [32]byte, r uint8) (contracts.Flag, error) {
	a.note(cert.TargetToken, r)
	return a.Token.Flag(ctx, n, r)
}

type mintAsked struct {
	mintTen
	askedFlags
}

func (a mintAsked) Flag(ctx context.Context, n [32]byte, r uint8) (contracts.Flag, error) {
	a.note(cert.TargetMint, r)
	return a.mintTen.Flag(ctx, n, r)
}

type attestAsked struct {
	attestTen
	askedFlags
}

func (a attestAsked) Flag(ctx context.Context, n [32]byte, r uint8) (contracts.Flag, error) {
	a.note(cert.TargetAttest, r)
	return a.attestTen.Flag(ctx, n, r)
}

type tallyAsked struct {
	contracts.Tally
	askedFlags
}

func (a tallyAsked) Flag(ctx context.Context, n [32]byte, r uint8) (contracts.Flag, error) {
	a.note(cert.TargetTally, r)
	return a.Tally.Flag(ctx, n, r)
}

type rewardsAsked struct {
	contracts.Rewards
	askedFlags
}

func (a rewardsAsked) Flag(ctx context.Context, n [32]byte, r uint8) (contracts.Flag, error) {
	a.note(cert.TargetRewards, r)
	return a.Rewards.Flag(ctx, n, r)
}

// Custody and Bonds have no getFlag at all: their adapters have no such method.
func TestFlagSourceReasonPairsOnly(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	a := askedFlags{new([]string)}
	ten := &e.L.Ten
	ten.Token, ten.Mint = tokenAsked{ten.Token, a}, mintAsked{ten.Mint, a}
	ten.Attest, ten.Tally, ten.Rewards = attestAsked{ten.Attest, a}, tallyAsked{ten.Tally, a}, rewardsAsked{ten.Rewards, a}
	e.do(t, loops.FlagStep)
	got := slices.Clone(*a.asked)
	slices.Sort(got)
	got = slices.Compact(got)
	if want := []string{"Attest:2", "Mint:8", "Rewards:1", "Tally:4", "Token:16"}; !slices.Equal(got, want) {
		t.Fatal(got)
	}
	if len(*a.asked) != 15 {
		t.Fatal(len(*a.asked), "asked, one per pair and relayer")
	}
}

// fixedFlag is a source showing one flag of relayer node, and nothing else.
var onFlag = contracts.Flag{Seq: 3, On: true}

type attestFlag struct {
	attestTen
	node  [32]byte
	at    int64
	state contracts.ConditionsState
	reads *int
	err   error
}

func (a attestFlag) Flag(_ context.Context, n [32]byte, _ uint8) (contracts.Flag, error) {
	if n != a.node {
		return contracts.Flag{}, nil
	}
	f := onFlag
	f.AtMs = a.at
	return f, nil
}

func (a attestFlag) Conditions(context.Context, uint64) (contracts.ConditionsState, error) {
	*a.reads++
	return a.state, a.err
}

func TestConditionsFlagReadOncePerDay(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	node := c.W.Identities[2].NodeWallet
	day := uint64(c.W.NowMs() / dayMs)
	reads := [2]int{}
	states := []contracts.ConditionsState{{FailSinceMs: int64(day-40) * dayMs, AcceptedDay: day, NodeWallet: node},
		{FailSinceMs: int64(day-3) * dayMs, AcceptedDay: day, NodeWallet: node}}
	for i, e := range c.Envs[:2] {
		e.L.Ten.Attest = attestFlag{e.L.Ten.Attest, node, c.W.NowMs(), states[i], &reads[i], nil}
	}
	spent := c.Envs[2]
	none := 0
	spent.L.Ten.Attest = attestFlag{spent.L.Ten.Attest, node, c.W.NowMs(), states[1], &none, contracts.ErrTimedBudget}
	spent.do(t, loops.FlagStep)
	spent.do(t, loops.FlagStep)
	if spent.alarm(loops.AlarmFlagUnderived) || none != 2 {
		t.Fatal("budget spent: asked again, no alarm", none, spent.L.Alarms)
	}
	c.Envs[1].do(t, loops.FlagStep)
	if !c.Envs[1].alarm(loops.AlarmFlagUnderived) {
		t.Fatal("3 days: contradicts", c.Envs[1].L.Alarms)
	}
	reads[1] = 0 // asked today: not again
	c.atDepth(t, c.Envs[:2], loops.FlagStep)
	key := c.flagFact(t, cert.TargetAttest, 2, 2, onFlag).Key()
	if _, ok := c.Envs[0].signedKey(t, cert.RelayerFlag, key); !ok || reads[0] != 1 {
		t.Fatal(ok, reads)
	}
	if _, ok := c.Envs[1].signedKey(t, cert.RelayerFlag, key); ok || reads[1] != 0 {
		t.Fatal(ok, reads)
	}
}

type rewardsFlag struct {
	contracts.Rewards
	node [32]byte
	at   int64
}

func (r rewardsFlag) Flag(_ context.Context, n [32]byte, _ uint8) (contracts.Flag, error) {
	if n != r.node {
		return contracts.Flag{}, nil
	}
	f := onFlag
	f.AtMs = r.at
	return f, nil
}

type partMint struct {
	mintTen
	entries func(epoch uint64) []cert.PartEntry
}

func (p partMint) Participation(_ context.Context, epoch uint64) (string, error) {
	f, err := cert.NewParticipation(epoch, cert.TargetMint, p.entries(epoch))
	if err != nil {
		return "", nil
	}
	return strings.Join(f.Fields[len(f.Fields)-3:], "|") + "|" + f.Payload, nil
}

func TestParticipationFlagFromTheLastTwoEpochs(t *testing.T) {
	t.Parallel()
	const week = 7 * 24 * time.Hour
	c := newCluster(t, 3)
	t0 := c.W.NowMs()
	c.jump(t, 3*week+time.Hour)
	node := c.W.Identities[2].NodeWallet
	at := c.W.NowMs()
	for i, done := range []uint64{4, 6} {
		e := c.Envs[i]
		e.L.Ten.Rewards = rewardsFlag{e.L.Ten.Rewards, node, at}
		e.L.Ten.Mint = partMint{e.L.Ten.Mint, func(epoch uint64) []cert.PartEntry {
			if epoch != 1 && epoch != 2 {
				return nil
			}
			return []cert.PartEntry{{NodeWallet: node, Done: done, Expected: 10}}
		}}
		withT0 := func(ctx context.Context, l *loops.Env) error {
			l.View.Genesis = &cert.GenesisValues{T0: uint64(t0)}
			return loops.FlagStep(ctx, l)
		}
		c.atDepth(t, []*env{e}, withT0)
	}
	key := c.flagFact(t, cert.TargetRewards, 2, 1, onFlag).Key()
	if _, ok := c.Envs[0].signedKey(t, cert.RelayerFlag, key); !ok {
		t.Fatal("40 %: not signed", c.Envs[0].L.Alarms)
	}
	if _, ok := c.Envs[1].signedKey(t, cert.RelayerFlag, key); ok {
		t.Fatal("60 %: signed")
	}
}

type noFlag struct{ mintTen }

func (noFlag) Flag(context.Context, [32]byte, uint8) (contracts.Flag, error) {
	return contracts.Flag{}, nil
}

// A mark counts from when it is seen and stays counted when the signer set changes.
func TestOrphanFlagAcrossASignerSetChange(t *testing.T) {
	t.Parallel()
	c, f := fourOrphans(t)
	e := c.Envs[0]
	mint := e.L.Ten.Mint
	e.L.Ten.Mint = noFlag{mint}
	e.do(t, loops.FlagStep)
	before, err := c.W.Mint(0).CopySet(ctx, -1)
	must(t, err)
	c.rotate(t, 6, newKey(t))
	c.relaySet(t, 1, []cert.Target{cert.TargetMint}, 0, 1, 2, 3, 4)
	after, err := c.W.Mint(0).CopySet(ctx, -1)
	must(t, err)
	if after.Nonce <= before.Nonce {
		t.Fatal("Mint's set did not change")
	}
	e.L.Ten.Mint = mint
	c.atDepth(t, []*env{e}, loops.FlagStep)
	if _, ok := e.signedKey(t, cert.RelayerFlag, c.flagFact(t, cert.TargetMint, 4, 8, f).Key()); !ok {
		t.Fatal("not signed", e.L.Alarms)
	}
}

type unreadableMint struct{ mintTen }

// there is a record to read: nothing at or past above has one
func (u unreadableMint) Window(ctx context.Context) (contracts.Window, error) {
	w, err := u.mintTen.Window(ctx)
	w.MintedAbove = max(w.MintedAbove, 1)
	return w, err
}

func (u unreadableMint) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	if id == 0 {
		return contracts.MintRecord{}, errors.New("unreadable")
	}
	return u.mintTen.MintRecord(ctx, id)
}

func TestOrphanFlagNotAtHandWithAnUnreadableRecord(t *testing.T) {
	t.Parallel()
	c, f := fourOrphans(t)
	e := c.Envs[0]
	e.L.Ten.Mint = unreadableMint{e.L.Ten.Mint}
	c.atDepth(t, []*env{e}, loops.FlagStep)
	if _, ok := e.signedKey(t, cert.RelayerFlag, c.flagFact(t, cert.TargetMint, 4, 8, f).Key()); ok ||
		e.alarm(loops.AlarmFlagUnderived) {
		t.Fatal(ok, e.L.Alarms)
	}
}

// Marks first seen long after they were made may be weeks old: they prove nothing.
func TestOrphanFlagAfterARestart(t *testing.T) {
	t.Parallel()
	c, f := fourOrphans(t)
	c.jump(t, 10*24*time.Hour)
	e := c.Envs[0]
	c.atDepth(t, []*env{e}, loops.FlagStep)
	if _, ok := e.signedKey(t, cert.RelayerFlag, c.flagFact(t, cert.TargetMint, 4, 8, f).Key()); ok ||
		e.alarm(loops.AlarmFlagUnderived) {
		t.Fatal(ok, e.L.Alarms)
	}
}

// A report on an old mint is dated by the last complete pass before it: a relayer that was watching can tell.
func TestOrphanMarksOnOldMints(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	for range 5 {
		c.W.Deposit(user(1), 100*usd, 0)
	}
	c.finalize()
	for id := range uint64(4) {
		c.mintDirect(t, id, 0, 1, 2, 3)
	}
	c.jump(t, 10*24*time.Hour)
	e := c.Envs[0]
	e.do(t, loops.FlagStep) // a complete pass, before any report
	c.W.Advance(time.Minute)
	for id := range uint64(4) {
		other, err := cert.NewMint(id, user(2), 1*usd, 0, [32]byte{1})
		must(t, err)
		s := c.W.Sign(other, 4)
		if _, err := c.W.Mint(4).ReportMintSigs(ctx, s.Fact, s.Sigs); err != nil {
			t.Fatalf("%v (%s)", err, c.W.LastRefusal())
		}
	}
	c.mintDirect(t, 4, 0, 1, 2, 3) // runs the lazy step that raises the flag
	f, err := c.W.Mint(0).Flag(ctx, c.W.Identities[4].NodeWallet, 8)
	must(t, err)
	if !f.On {
		t.Fatal(f)
	}
	must(t, c.W.PrimeStore(e.Store, watched))
	e.do(t, loops.FlagStep)
	c.W.AdvanceCreditsBlocks(12)
	e.do(t, loops.FlagStep)
	if _, ok := e.signedKey(t, cert.RelayerFlag, c.flagFact(t, cert.TargetMint, 4, 8, f).Key()); !ok {
		t.Fatal("not signed", e.L.Alarms)
	}
}

// watchedSince is where the unbroken watch of Mint's records began, as the flag step keeps it.
func (e *env) watchedSince(t *testing.T) int64 {
	t.Helper()
	raw, ok, err := e.Store.Report("facts/flag")
	must(t, err)
	var b struct{ MarksSince int64 }
	if ok {
		must(t, json.Unmarshal(raw, &b))
	}
	return b.MarksSince
}

func TestFailedReadsBreakTheWatch(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	mint := e.L.Ten.Mint
	step := func(d time.Duration) {
		c.W.Advance(d)
		must(t, c.W.PrimeStore(e.Store, 200))
		e.do(t, loops.FlagStep)
	}
	step(time.Minute)
	first := e.watchedSince(t)
	step(30 * time.Minute)
	if first == 0 || e.watchedSince(t) != first {
		t.Fatal("two passes", first, e.watchedSince(t))
	}
	e.L.Ten.Mint = unreadableMint{mint}
	for range 3 {
		step(30 * time.Minute)
	}
	e.L.Ten.Mint = mint
	step(time.Minute)
	if got := e.watchedSince(t); got <= first {
		t.Fatal("the watch did not start again", first, got)
	}
}

// Token's flag: on needs the episode seen, off the flag seen on and 30 days.
func TestPauseFlagThreeAnswers(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	must(t, c.W.Token(1).PauseCall(ctx, "look"))
	saw := c.Envs[0]
	saw.do(t, loops.FlagStep)
	p, err := c.W.Token(0).Pause(ctx)
	must(t, err)
	for _, i := range []int{0, 2, 0} {
		must(t, c.W.Token(i).ApproveUnpause(ctx, p.Nonce, true))
	}
	on := c.tokenFlag(t)
	key := c.flagFact(t, cert.TargetToken, 1, 16, on).Key()
	late := c.Envs[2]
	c.atDepth(t, []*env{saw, late}, loops.FlagStep)
	if _, ok := saw.signedKey(t, cert.RelayerFlag, key); !ok {
		t.Fatal("episode seen: not signed", saw.L.Alarms)
	}
	if _, ok := late.signedKey(t, cert.RelayerFlag, key); ok || late.alarm(loops.AlarmFlagUnderived) {
		t.Fatal("no episode", ok, late.L.Alarms)
	}
	// an off too early contradicts
	early := saw.L.Ten.Token
	saw.L.Ten.Token = offEarly{early, c.W.Identities[1].NodeWallet, on}
	c.jump(t, time.Hour)
	saw.do(t, loops.FlagStep)
	if !saw.alarm(loops.AlarmFlagUnderived) {
		t.Fatal("early off", saw.L.Alarms)
	}
	saw.L.Ten.Token = early
	off := c.endFlag(t)
	key = c.flagFact(t, cert.TargetToken, 1, 16, off).Key()
	fresh := c.Envs[1]
	c.atDepth(t, []*env{saw, fresh}, loops.FlagStep)
	if _, ok := saw.signedKey(t, cert.RelayerFlag, key); !ok {
		t.Fatal("off not signed", saw.L.Alarms)
	}
	if _, ok := fresh.signedKey(t, cert.RelayerFlag, key); ok || fresh.alarm(loops.AlarmFlagUnderived) {
		t.Fatal("the on was never seen", ok, fresh.L.Alarms)
	}
}

// The 30 days of the flag run from the pause, not from its late raising.
func TestPauseFlagOffAfterALateRaising(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	must(t, c.W.Token(1).PauseCall(ctx, "look"))
	for _, e := range c.Envs {
		e.do(t, loops.FlagStep)
	}
	p, err := c.W.Token(0).Pause(ctx)
	must(t, err)
	must(t, c.W.Token(0).ApproveUnpause(ctx, p.Nonce, true))
	must(t, c.W.Token(2).ApproveUnpause(ctx, p.Nonce, true))
	c.jump(t, 24*time.Hour)
	must(t, c.W.Token(0).ApproveUnpause(ctx, p.Nonce, true)) // the first call since: it raises the flag
	on := c.tokenFlag(t)
	c.atDepth(t, c.Envs, loops.FlagStep)
	c.jump(t, 29*24*time.Hour+time.Minute)
	must(t, c.W.Token(0).ApproveUnpause(ctx, p.Nonce, false))
	off := c.tokenFlag(t)
	if !on.On || off.On || off.AtMs-on.AtMs >= 30*dayMs {
		t.Fatal(on, off)
	}
	c.atDepth(t, c.Envs[:1], loops.FlagStep)
	if _, ok := c.Envs[0].signedKey(t, cert.RelayerFlag, c.flagFact(t, cert.TargetToken, 1, 16, off).Key()); !ok {
		t.Fatal("not signed", c.Envs[0].L.Alarms)
	}
}

type offEarly struct {
	contracts.Token
	node [32]byte
	on   contracts.Flag
}

func (o offEarly) Flag(_ context.Context, n [32]byte, _ uint8) (contracts.Flag, error) {
	if n != o.node {
		return contracts.Flag{}, nil
	}
	return contracts.Flag{Seq: o.on.Seq + 1, AtMs: o.on.AtMs + 1000}, nil
}

type tallyFlag struct {
	tallyTen
	node [32]byte
	f    contracts.Flag
}

func (a tallyFlag) Flag(_ context.Context, n [32]byte, _ uint8) (contracts.Flag, error) {
	if n != a.node {
		return contracts.Flag{}, nil
	}
	return a.f, nil
}

// Tally's flag has nothing to re-derive it from: the source record at depth is enough, on and off.
func TestTallyFlagSignedFromTheSourceRecord(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	real := e.L.Ten.Tally
	for _, f := range []contracts.Flag{{Seq: 1, On: true, AtMs: c.W.NowMs()}, {Seq: 2, AtMs: c.W.NowMs()}} {
		e.L.Ten.Tally = tallyFlag{real, c.W.Identities[2].NodeWallet, f}
		c.atDepth(t, []*env{e}, loops.FlagStep)
		if _, ok := e.signedKey(t, cert.RelayerFlag, c.flagFact(t, cert.TargetTally, 2, 4, f).Key()); !ok ||
			e.alarm(loops.AlarmFlagUnderived) {
			t.Fatal(f.On, ok, e.L.Alarms)
		}
	}
}

// Rewards lifts the flag of a wallet still under 50 % to keep 3 Active: the off is signed all the same.
func TestRewardsOffForASparedWallet(t *testing.T) {
	t.Parallel()
	const week = 7 * 24 * time.Hour
	c := newCluster(t, 3)
	t0 := c.W.NowMs()
	c.jump(t, 3*week+time.Hour)
	node := c.W.Identities[2].NodeWallet
	low := func(uint64) []cert.PartEntry { return []cert.PartEntry{{NodeWallet: node, Done: 1, Expected: 10}} }
	rewards := make([]contracts.Rewards, len(c.Envs))
	for i, e := range c.Envs {
		rewards[i] = e.L.Ten.Rewards
		e.L.Ten.Mint = partMint{e.L.Ten.Mint, low}
	}
	flags := func(f contracts.Flag) cert.Fact {
		for i, e := range c.Envs {
			e.L.Ten.Rewards = shownFlag{rewards[i], node, f}
		}
		c.atDepth(t, c.Envs, func(ctx context.Context, l *loops.Env) error {
			l.View.Genesis = &cert.GenesisValues{T0: uint64(t0)}
			return loops.FlagStep(ctx, l)
		})
		c.pipe(t)
		c.pipe(t)
		return c.flagFact(t, cert.TargetRewards, 2, 1, f)
	}
	on := flags(contracts.Flag{Seq: 1, On: true, AtMs: c.W.NowMs()})
	if got := c.done(t, cert.TargetRegistry, on); got != "applied" || c.relayerOf(t, 2).InactiveReasons != 1 {
		t.Fatal("on", got, c.relayerOf(t, 2).InactiveReasons)
	}
	off := flags(contracts.Flag{Seq: 2, AtMs: c.W.NowMs()})
	if got := c.done(t, cert.TargetRegistry, off); got != "applied" || c.relayerOf(t, 2).InactiveReasons != 0 {
		t.Fatal("off", got, c.relayerOf(t, 2).InactiveReasons, c.Envs[0].L.Alarms)
	}
}

type shownFlag struct {
	contracts.Rewards
	node [32]byte
	f    contracts.Flag
}

func (s shownFlag) Flag(_ context.Context, n [32]byte, _ uint8) (contracts.Flag, error) {
	if n != s.node {
		return contracts.Flag{}, nil
	}
	return s.f, nil
}

// ---- slashes ----------------------------------------------------------------------------------

func TestSlashedOnlyIfBondsHoldsIt(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.atDepth(t, c.Envs, loops.SlashedStep)
	if _, ok := c.Envs[0].signed(t, cert.Slashed, 0); ok || c.Envs[0].cursor(t, "nextSlashToCertify") != 0 {
		t.Fatal("signed with no slash")
	}
	victim := c.W.Identities[2]
	fc, err := cert.NewFalseClaim(0, victim.Signer.Address(), 5, [32]byte{1}, c.W.Identities[0].NodeWallet,
		uint64(c.W.NowMs()))
	must(t, err)
	if _, err := c.W.Bonds(0).Relay(ctx, c.W.Sign(fc, 0, 1)); err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
	c.atDepth(t, c.Envs, loops.SlashedStep)
	rec, ok, err := c.W.Bonds(0).Slash(ctx, 0)
	must(t, err)
	f, signed := c.Envs[0].signed(t, cert.Slashed, 0)
	if !ok || !signed || f.StructHash(c.W.Bridge()) != rec.Fact().StructHash(c.W.Bridge()) {
		t.Fatal(ok, signed)
	}
	if _, ok := c.Envs[0].signed(t, cert.Slashed, 1); ok {
		t.Fatal("a slash Bonds does not hold")
	}
	if got := c.Envs[0].cursor(t, "nextSlashToCertify"); got != 1 {
		t.Fatal(got)
	}
	c.pipe(t)
	for _, x := range []cert.Target{cert.TargetRegistry, cert.TargetGov} {
		if got := c.done(t, x, f); got != "applied" && got != "received" {
			t.Fatal(x, got)
		}
	}
	if c.relayerOf(t, 2).Status != contracts.RelayerSlashed {
		t.Fatal("not slashed")
	}
}

// ---- admission --------------------------------------------------------------------------------

// attestAll is relayers 0..n-1 saying that every one of ids 0..subjects-1 meets the four conditions today.
func (c *cluster) attestAll(t *testing.T, n, subjects int) {
	t.Helper()
	for i := range n {
		var entries []string
		for j := range subjects {
			v := "1111"
			if i == j {
				v = "uuuu"
			}
			entries = append(entries, strconv.Itoa(j)+":"+v)
		}
		_, err := c.W.Attest(i).Attest(ctx, uint64(c.W.NowMs()/dayMs), "conditions", strings.Join(entries, ","), version)
		if err != nil {
			t.Fatalf("%d: %v (%s)", i, err, c.W.LastRefusal())
		}
	}
}

func (c *cluster) nextDay(t *testing.T) {
	t.Helper()
	c.jump(t, time.Duration((c.W.NowMs()/dayMs+1)*dayMs-c.W.NowMs())*time.Millisecond+time.Hour)
}

// applicant is a cluster of 3 with spare 3 applied and its status relayed to the mirrors.
func applicant(t *testing.T) (*cluster, uint64) {
	t.Helper()
	c := spareCluster(t, 3)
	id := c.apply(t, 3)
	c.atDepth(t, c.Envs, loops.StatusStep)
	c.pipe(t)
	return c, id
}

// conditionsDay records, at Attest, a day with the four of every one of the 4 relayers true, and returns it.
func (c *cluster) conditionsDay(t *testing.T) uint64 {
	t.Helper()
	day := uint64(c.W.NowMs() / dayMs)
	c.attestAll(t, 3, 4)
	c.nextDay(t)
	c.attestAll(t, 3, 4) // the first call of the day records the day before
	return day
}

type notTrue struct {
	attestTen
	id uint64
}

func (n notTrue) Conditions(ctx context.Context, id uint64) (contracts.ConditionsState, error) {
	s, err := n.attestTen.Conditions(ctx, id)
	if id == n.id {
		s.Yesterday[0] = cert.False
	}
	return s, err
}

func TestConditionsDayRederived(t *testing.T) {
	t.Parallel()
	c, id := applicant(t)
	day := c.conditionsDay(t)
	wrong := c.Envs[1]
	wrong.L.Ten.Attest = notTrue{wrong.L.Ten.Attest, id}
	wrong.do(t, loops.AdmissionStep)
	if !wrong.alarm(loops.AlarmConditionsDiffer) {
		t.Fatal("no alarm", wrong.L.Alarms)
	}
	c.atDepth(t, c.Envs[:2], loops.AdmissionStep)
	key := strconv.FormatUint(day, 10)
	f, ok := c.Envs[0].signedKey(t, cert.ConditionsDay, key)
	if !ok || f.Payload != "0,1,2,3" {
		t.Fatal(ok, f.Payload, c.Envs[0].L.Alarms)
	}
	if _, ok := wrong.signedKey(t, cert.ConditionsDay, key); ok {
		t.Fatal("signed against its own reading")
	}
	c.atDepth(t, c.Envs[2:], loops.AdmissionStep)
	c.pipe(t)
	c.pipe(t)
	if got := c.done(t, cert.TargetRegistry, f); got != "applied" {
		t.Fatal(got)
	}
}

func (c *cluster) voteYes(t *testing.T, id uint64) cert.Fact {
	t.Helper()
	must(t, c.W.Tally(0).VoteApplication(ctx, id, true))
	f, ok, err := c.W.Tally(0).VoteOutcome(ctx, id)
	must(t, err)
	if !ok {
		t.Fatal("no outcome")
	}
	return f
}

func TestVoteOutcomeRederivedAndMajority(t *testing.T) {
	t.Parallel()
	c, id := applicant(t)
	f := c.voteYes(t, id)
	c.atDepth(t, c.Envs[:1], loops.AdmissionStep)
	if _, ok := c.Envs[0].signedKey(t, cert.VoteOutcome, f.Key()); !ok {
		t.Fatal(c.Envs[0].L.Alarms)
	}
	c.pipe(t)
	if got := c.done(t, cert.TargetRegistry, f); got != "none" {
		t.Fatal("applied by one of three", got)
	}
	c.atDepth(t, c.Envs[1:2], loops.AdmissionStep)
	c.pipe(t)
	c.pipe(t)
	if got := c.done(t, cert.TargetRegistry, f); got != "applied" {
		t.Fatal(got)
	}
}

type shownApp struct {
	contracts.Tally
	change func(*contracts.ApplicationVotes)
	err    error
}

func (s shownApp) Application(ctx context.Context, id uint64) (contracts.ApplicationVotes, bool, error) {
	if s.err != nil {
		return contracts.ApplicationVotes{}, false, s.err
	}
	a, ok, err := s.Tally.Application(ctx, id)
	s.change(&a)
	return a, ok, err
}

// A passed outcome the application contradicts is alarmed; one it cannot be read for is not; neither is signed.
func TestPassedOutcomeContradictedOrNotAtHand(t *testing.T) {
	t.Parallel()
	c, id := applicant(t)
	f := c.voteYes(t, id)
	for i, w := range []struct {
		change func(*contracts.ApplicationVotes)
		err    error
		alarm  bool
	}{
		{change: func(a *contracts.ApplicationVotes) { a.Decided = 0 }, alarm: true},
		{change: func(a *contracts.ApplicationVotes) { a.PassedAtMs++ }, alarm: true},
		{err: contracts.ErrTimedBudget},
	} {
		e := c.Envs[i]
		e.L.Ten.Tally = shownApp{e.L.Ten.Tally, w.change, w.err}
		c.jump(t, 0)
		e.do(t, loops.AdmissionStep)
		if got := e.alarm(loops.AlarmOutcomeUnderived); got != w.alarm {
			t.Fatal(i, "alarm", e.L.Alarms)
		}
		c.atDepth(t, []*env{e}, loops.AdmissionStep)
		if _, ok := e.signedKey(t, cert.VoteOutcome, f.Key()); ok {
			t.Fatal(i, "signed")
		}
	}
}

func TestRejectedOutcomeSignedAfterTheVoteEnd(t *testing.T) {
	t.Parallel()
	c, id := applicant(t)
	c.jump(t, 14*24*time.Hour+time.Minute)
	// any call settles the application
	must(t, c.W.Tally(0).SubmitDigest(ctx, uint64(c.W.NowMs()/3_600_000)-1, [32]byte{1}, version))
	f, ok, err := c.W.Tally(0).VoteOutcome(ctx, id)
	must(t, err)
	if !ok || f.Fields[2] != "0" {
		t.Fatal(ok, f.Fields)
	}
	c.atDepth(t, c.Envs, loops.AdmissionStep)
	c.pipe(t)
	if got := c.done(t, cert.TargetRegistry, f); got != "applied" || c.relayerOf(t, 3).Status != contracts.RelayerRejected {
		t.Fatal(got)
	}
}

func (c *cluster) activations(t *testing.T) (n int) {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetRegistry), 0, 100)
	must(t, err)
	for _, r := range rows {
		if r.Method == "activate" {
			n++
		}
	}
	return n
}

func TestActivateAfterOutcomeAndConditionsDay(t *testing.T) {
	t.Parallel()
	c, id := applicant(t)
	c.voteYes(t, id)
	c.atDepth(t, c.Envs, loops.AdmissionStep)
	c.pipe(t)
	c.pipe(t)
	if c.relayerOf(t, 3).Status != contracts.RelayerApplied || c.activations(t) != 0 {
		t.Fatal("activate with no conditions day")
	}
	// a day relayed too late to activate with
	c.conditionsDay(t)
	c.atDepth(t, c.Envs, loops.AdmissionStep)
	c.pipe(t)
	c.pipe(t)
	c.nextDay(t)
	c.nextDay(t)
	e := c.Envs[0]
	e.do(t, loops.AdmissionStep)
	if c.activations(t) != 0 {
		t.Fatal("activate with older conditions")
	}
	c.conditionsDay(t)
	c.atDepth(t, c.Envs, loops.AdmissionStep)
	c.pipe(t)
	c.pipe(t)
	e.do(t, loops.AdmissionStep)
	e.do(t, loops.AdmissionStep)
	if c.relayerOf(t, 3).Status != contracts.RelayerActive || c.activations(t) != 1 {
		t.Fatal(c.relayerOf(t, 3).Status, c.activations(t))
	}
	e.do(t, loops.AdmissionStep)
	if c.activations(t) != 1 {
		t.Fatal("activate of an Active relayer")
	}
}

type heldRecord struct {
	contracts.Registry
	calls *[]uint64
}

func (h heldRecord) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	l, err := h.Registry.Relayers(ctx)
	if len(l) > 0 {
		l[0].InactiveReasons = 8 // applied, and the record not refreshed yet
	}
	return l, err
}

func (h heldRecord) UpdateStatus(_ context.Context, id uint64) (string, error) {
	*h.calls = append(*h.calls, id)
	return "Inactive", nil
}

func TestUpdateStatusAfterFlagApplied(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	calls := new([]uint64)
	e.do(t, loops.FlagStep)
	e.L.Ten.Registry = heldRecord{e.L.Ten.Registry, calls}
	e.do(t, loops.FlagStep)
	e.do(t, loops.FlagStep)
	if !slices.Equal(*calls, []uint64{0}) {
		t.Fatal(*calls)
	}
	c.nextDay(t)
	e.do(t, loops.FlagStep)
	if len(*calls) != 2 {
		t.Fatal(*calls)
	}
}
