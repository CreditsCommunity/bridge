// One test for each guard of the cycle and each restart check that the other tests do not reach.
package relayer_test

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/mr-tron/base58"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

type brokenToken struct{ contracts.Token }

func (brokenToken) Pause(context.Context) (contracts.PauseState, error) {
	return contracts.PauseState{}, errors.New("no answer")
}

func ran(x *node, names ...string) (out []string) {
	for _, n := range names {
		if slices.Contains(x.steps(), n) {
			out = append(out, n)
		}
	}
	return out
}

func TestFailedRefreshRunsOnlyWhatNeedsNoValues(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	x.change = func(d *relayer.Deps) { d.GuardTen = d.Ten; d.GuardTen.Token = brokenToken{d.Ten.Token} }
	x.restart(t)
	x.cycle(t)
	if got := ran(x, "Watchdog", "PausePrepare", "Archive"); len(got) != 3 {
		t.Fatal("did not run", got, x.steps())
	}
	if got := ran(x, order[5:]...); len(got) != 0 {
		t.Fatal("ran without the cycle's values", got)
	}
}

func TestStepsWithIntervalsAreNotRunEveryCycle(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	x.cycle(t)
	x.forget()
	g.W.Advance(5 * time.Second)
	x.cycle(t)
	if got := ran(x, "Flags", "Genesis", "Participation", "Prover", "BondClear", "SlashUnbound"); len(got) != 0 ||
		len(ran(x, "Bootstrap", "Deposit", "FalseClaim")) != 3 {
		t.Fatal(got, x.steps())
	}
	x.forget()
	g.W.Advance(time.Minute)
	x.cycle(t)
	if len(ran(x, "Prover", "BondClear")) != 2 || len(ran(x, "SlashUnbound")) != 0 {
		t.Fatal("after a minute", x.steps())
	}
}

func TestWithoutAVaultNothingReadsIt(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	x.change = func(d *relayer.Deps) { d.Vault, d.Submitter = nil, nil }
	x.restart(t)
	x.cycle(t)
	if len(ran(x, "Deposit", "ReportMint")) != 0 || x.alarm("step-panic") || !slices.Contains(x.steps(), "Slice") {
		t.Fatal(x.steps(), x.r.Alarms())
	}
}

// A restart check that cannot be made stops signing and the queue's steps, not the rest.
func TestNothingIsSignedUntilTheRestartChecksPass(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	dir := filepath.Join(x.tree(), "certs", "Mint")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "77.json"), []byte("{"), 0o644))
	g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	x.cycle(t)
	if got := ran(x, append(slices.Clone(signing), "Pipe.Collect", "Pipe.Post", "Pipe.Submit")...); len(got) != 0 {
		t.Fatal("ran", got)
	}
	// nor in a cycle too soon to try the checks again
	x.forget()
	x.cycle(t)
	if got := ran(x, append(slices.Clone(signing), "Pipe.Collect", "Pipe.Post", "Pipe.Submit")...); len(got) != 0 {
		t.Fatal("ran in the next cycle", got)
	}
	if signedRecords(t, x) != 0 || len(ran(x, "Watchdog", "Deliver")) != 2 {
		t.Fatal(x.steps())
	}
	must(t, os.Remove(filepath.Join(dir, "77.json")))
	g.jump(t, time.Minute)
	x.cycle(t)
	if signedRecords(t, x) == 0 {
		t.Fatal("nothing signed once they pass", x.r.Alarms())
	}
}

// A fact recorded and not signed (a crash between) is not signed by a restart while the watchdog does not finish.
func TestHungWatchdogStopsTheRestartSigning(t *testing.T) {
	t.Parallel()
	m := &timers{}
	g := newRig(t, sim.Options{}, 1)
	x, s := g.Nodes[0], newStuck(t)
	x.change = func(d *relayer.Deps) { d.After = m.after }
	x.restart(t)
	w := g.W
	f := w.MintFact(w.Deposit(user(1), 100_000_000, 0))
	must(t, x.st.RecordFact(store.CertRecord{Type: cert.Mint, Key: f.Key(), Hash: f.StructHash(w.Bridge()),
		AtMs: w.NowMs(), Fields: f.FieldsText(), Payload: f.Payload, Targets: 1 << cert.TargetMint}))
	x.setOnStep(func(name string) {
		if name == "Watchdog" {
			s.block()
		}
	})
	hungCycle(t, x, m, s)
	if signedRecords(t, x) != 0 {
		t.Fatal("signed")
	}
}

func TestPauseIsOfferedAgainWhenAFailingWatchdogStopsEnding(t *testing.T) {
	t.Parallel()
	m := &timers{}
	g := newRig(t, sim.Options{}, 1)
	x, s := g.Nodes[0], newStuck(t)
	x.change = func(d *relayer.Deps) { d.After = m.after; failing(d) }
	x.restart(t)
	x.cycle(t)
	if len(ran(x, "Pause")) != 0 {
		t.Fatal("offered twice", x.steps())
	}
	x.setOnStep(func(name string) {
		if name == "Watchdog" {
			s.block()
		}
	})
	x.forget()
	hungCycle(t, x, m, s)
	if len(ran(x, "Pause")) != 1 {
		t.Fatal("not offered", x.steps(), x.r.Alarms())
	}
}

// published makes a certificate and a claim of each relayer, and returns relayer 0 with its claim's id and the key
// of its Mint.
func published(t *testing.T, g *rig) (x *node, id uint64, mint string) {
	t.Helper()
	id, d := claimed(t, g)
	return g.Nodes[0], id, strconv.FormatUint(d, 10)
}

func TestPublishedSignatureThatDoesNotFitTheStore(t *testing.T) {
	t.Parallel()
	cases := map[string]func(t *testing.T, x *node, id uint64, mint string){
		"the store holds another certificate": func(t *testing.T, x *node, _ uint64, _ string) {
			forged(t, x) // key 0: the deposit's
		},
		"a signature that is not of the file": func(t *testing.T, x *node, _ uint64, mint string) {
			f, _, err := x.pub.GetCert(cert.Mint, mint)
			must(t, err)
			f.Signature = hexutil.Encode(append(make([]byte, 64), 27))
			must(t, x.pub.PutCert(f))
		},
		"a claim signature that is not of the file": func(t *testing.T, x *node, id uint64, _ string) {
			f, _, err := x.pub.GetClaim(id)
			must(t, err)
			f.Signature = hexutil.Encode(append(make([]byte, 64), 27))
			must(t, x.pub.PutClaim(f))
		},
	}
	for name, spoil := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := three(t)
			x, id, mint := published(t, g)
			spoil(t, x, id, mint)
			x.restart(t)
			_ = x.r.Recover(ctx)
			if !x.alarm("store-lost") {
				t.Fatal(x.r.Alarms())
			}
		})
	}
}

func TestEmptyStoreTakesItsClaimsFromItsOwnURL(t *testing.T) {
	t.Parallel()
	g := three(t)
	x, id, _ := published(t, g)
	mirror := x.pub
	want, _, err := x.st.SignedWithdrawal(id)
	must(t, err)
	x.r.Close()
	must(t, x.st.Close())
	must(t, os.RemoveAll(filepath.Dir(x.storePath())))
	x.dir = t.TempDir()
	g.W.Restart(x.i)
	x.open(t)
	x.change = func(d *relayer.Deps) { d.Own = ownCopy{d.Own, mirror} }
	x.start(t)
	g.run(t, 6)
	got, ok, err := x.st.SignedWithdrawal(id)
	must(t, err)
	if !ok || got.ClaimHash != want.ClaimHash {
		t.Fatal("not taken", ok, x.r.Alarms())
	}
	// its block is this node's, so signed-burn-removed covers it
	b, err := g.W.Chain().Block(ctx, got.Seq)
	if err != nil || len(got.BlockHash) == 0 || string(b.Hash) != string(got.BlockHash) {
		t.Fatal("no block", got.Seq, err)
	}
}

func TestWatchOnlyMakesNoRestartCheck(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Spares: 1}, 4)
	x := g.Nodes[3]
	w := g.W
	f := w.MintFact(w.Deposit(user(1), 100_000_000, 0))
	must(t, x.st.RecordFact(store.CertRecord{Type: cert.Mint, Key: f.Key(), Hash: f.StructHash(w.Bridge()),
		AtMs: w.NowMs(), Fields: f.FieldsText(), Payload: f.Payload, Targets: 1 << cert.TargetMint}))
	x.restart(t)
	must(t, x.r.Recover(ctx))
	if signedRecords(t, x) != 0 || len(files(t, x.tree())) != 0 {
		t.Fatal("signed")
	}
}

func TestNoCycleAfterClose(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	x.r.Close()
	if err := x.r.Cycle(ctx); err == nil || len(x.steps()) != 0 {
		t.Fatal("a cycle ran", x.steps())
	}
}

// The signer itself refuses a relayer that only watches, whatever asks it.
func TestWatchOnlySignsNothingItIsAsked(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Spares: 1}, 4)
	x := g.Nodes[3]
	x.cycle(t)
	w := g.W
	f := w.MintFact(w.Deposit(user(1), 100_000_000, 0))
	_ = x.r.Pipeline().Sign(ctx, pipeline.Item{Fact: f, Seq: 1, Targets: cert.Targets(f)})
	if signedRecords(t, x) != 0 {
		t.Fatal("signed")
	}
}

type countPauses struct {
	contracts.Token
	n *atomic.Int32
}

func (c countPauses) PauseCall(ctx context.Context, reason string) error {
	c.n.Add(1)
	return c.Token.PauseCall(ctx, reason)
}

// A relayer that only watches does not even try to pause: its watchdog is given nothing to send with.
func TestWatchOnlyWatchdogSendsNoPause(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Spares: 1}, 4)
	x, sent := g.Nodes[3], new(atomic.Int32)
	x.change = func(d *relayer.Deps) {
		failing(d)
		d.GuardTen = d.Ten
		d.GuardTen.Token = countPauses{d.Ten.Token, sent}
	}
	x.restart(t)
	x.cycles(t, 3)
	if !x.alarm(loops.AlarmWatchdogFailure) || sent.Load() != 0 {
		t.Fatal("pause calls", sent.Load(), x.r.Alarms())
	}
}

// beforeJoin is a Token whose set does not have node until joined.
type beforeJoin struct {
	contracts.Token
	node   [32]byte
	joined *atomic.Bool
}

func (c beforeJoin) CopySet(ctx context.Context, i int64) (contracts.CopySet, error) {
	s, err := c.Token.CopySet(ctx, i)
	if !c.joined.Load() {
		s.Members = slices.DeleteFunc(slices.Clone(s.Members), func(m cert.Member) bool { return m.NodeWallet == c.node })
	}
	return s, err
}

// unreadBonds is a Bonds whose set cannot be read once broken: no Refresh ends then.
type unreadBonds struct {
	contracts.Bonds
	broken *atomic.Bool
}

func (c unreadBonds) CopySet(ctx context.Context, i int64) (contracts.CopySet, error) {
	if c.broken.Load() {
		return contracts.CopySet{}, errors.New("no answer")
	}
	return c.Bonds.CopySet(ctx, i)
}

// A relayer that joined Token's set after the last values that could be read sends its critical pause: what an earlier
// cycle read of the set holds nothing back. One that this cycle's set does not have sends none.
func TestCriticalPauseDoesNotGoByAnOldSet(t *testing.T) {
	t.Parallel()
	g := three(t)
	_, d := claimed(t, g)
	x, sent, joined := g.Nodes[0], new(atomic.Int32), new(atomic.Bool)
	x.change = func(d *relayer.Deps) {
		d.GuardTen = d.Ten
		d.GuardTen.Token = beforeJoin{countPauses{d.Ten.Token, sent}, d.NodeWallet, joined}
		d.GuardTen.Bonds = unreadBonds{d.Ten.Bonds, joined}
	}
	x.restart(t)
	g.W.ForceMintConflict(d)
	x.cycles(t, 6)
	if sent.Load() != 0 {
		t.Fatal("a pause Token refuses was sent")
	}
	joined.Store(true)
	x.cycle(t)
	if sent.Load() == 0 {
		t.Fatal("no pause after the join", x.r.Alarms(), x.logs.String())
	}
}

// A post of ours over another fact than the one stored says that the store is not all this relayer signed.
func TestPostOverAnotherFactMarksTheStore(t *testing.T) {
	t.Parallel()
	g := three(t)
	x := g.Nodes[0]
	d := g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	g.run(t, 2)
	if rec, ok, err := x.st.Cert(cert.Mint, "0"); err != nil || !ok || rec.Sig == ([65]byte{}) || x.alarm("store-lost") {
		t.Fatal("not signed", err, x.r.Alarms())
	}
	// only Registry's history keeps the other one
	other := forged(t, x)
	must(t, os.Remove(filepath.Join(x.tree(), "certs", "Mint", "0.json")))
	must(t, g.W.Registry(0).Post(ctx, cert.Mint, strconv.FormatUint(d, 10), [65]byte(hexutil.MustDecode(other.Signature))))
	g.jump(t, time.Minute)
	x.restart(t)
	x.cycle(t)
	if !x.alarm("store-lost") || !x.alarm(loops.AlarmCertConflict) {
		t.Fatal("alarms", x.r.Alarms())
	}
}

// A file of ours that appears in the publish directory while the relayer runs is read before its subject is signed.
func TestOwnFileThatAppearsWhileRunningIsNotContradicted(t *testing.T) {
	t.Parallel()
	g := three(t)
	x := g.Nodes[0]
	g.run(t, 1)
	g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	file := forged(t, x)
	noDifferent(t, g, x, file)
	if !x.alarm("store-lost") {
		t.Fatal("alarms", x.r.Alarms())
	}
}

// With the mark, a signature of ours that only a peer still holds is taken back, not contradicted.
func TestPeerHoldsTheOnlyCopyOfOurSignature(t *testing.T) {
	t.Parallel()
	g := three(t)
	g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	x := g.Nodes[0]
	mirror, err := publish.New(filepath.Join(t.TempDir(), "mirror"), g.W.ChainID(), g.W.Bridge())
	must(t, err)
	old := x.pub
	x.pub = mirror
	file := forged(t, x)
	x.pub = old
	x.change = func(d *relayer.Deps) { d.Peers = ownCopy{d.Peers, mirror} }
	must(t, x.st.SetFlag(relayer.FlagStoreLost, true))
	x.restart(t)
	noDifferent(t, g, x, file)
	if !x.alarm(loops.AlarmCertConflict) {
		t.Fatal("alarms", x.r.Alarms())
	}
}

// With the mark, what every target shows applied is not signed: the store cannot say what was signed for it, and
// nobody needs the signature.
func TestMarkedStoreSignsNothingAlreadyApplied(t *testing.T) {
	t.Parallel()
	g := three(t)
	x := g.Nodes[0]
	d := g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	for range 6 {
		g.Nodes[1].cycle(t)
		g.Nodes[2].cycle(t)
		g.W.Advance(31 * time.Second)
	}
	must(t, x.st.SetFlag(relayer.FlagStoreLost, true))
	x.restart(t)
	must(t, x.r.Recover(ctx))
	f := g.W.MintFact(d)
	err := x.r.Pipeline().Sign(ctx, pipeline.Item{Fact: f, Seq: 1, Targets: cert.Targets(f)})
	if signedRecords(t, x) != 0 || err == nil {
		t.Fatal("signed what is applied", err, x.r.Alarms())
	}
}

// noPosts is a node whose history of one contract cannot be read.
type noPosts struct {
	credits.Chain
	of [32]byte
}

func (n noPosts) ContractTxs(ctx context.Context, c [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if c == n.of {
		return nil, errors.New("cannot be read")
	}
	return n.Chain.ContractTxs(ctx, c, offset, limit)
}

// Nothing is signed while Registry's posts are not read, on a store that holds signatures too.
func TestPostsUnreadNothingIsSigned(t *testing.T) {
	t.Parallel()
	g := three(t)
	x := g.Nodes[0]
	g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	g.run(t, 2)
	n := signedRecords(t, x)
	if n == 0 {
		t.Fatal("nothing signed", x.r.Alarms())
	}
	x.change = func(d *relayer.Deps) {
		var key [32]byte
		b, _ := base58.Decode(d.Cfg.Contracts.Registry)
		copy(key[:], b)
		d.Chain = noPosts{d.Chain, key}
	}
	x.restart(t)
	g.W.Deposit(user(2), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	x.cycles(t, 2)
	if signedRecords(t, x) != n || !x.alarm("restart-unchecked") {
		t.Fatal("signed with the posts not read", x.r.Alarms())
	}
}

// A file signed by another key in this server's publish directory (a key that was changed) holds nothing up.
func TestAnotherKeysFileInOurDirectoryIsNotOurs(t *testing.T) {
	t.Parallel()
	g := three(t)
	x := g.Nodes[0]
	g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	g.Nodes[1].cycle(t)
	theirs, ok, err := g.Nodes[1].pub.GetCert(cert.Mint, "0")
	must(t, err)
	if !ok {
		t.Fatal("no file")
	}
	must(t, x.pub.PutCert(theirs))
	x.restart(t)
	x.cycles(t, 2)
	mine, ok, err := x.st.Cert(cert.Mint, "0")
	must(t, err)
	if !ok || mine.Sig == ([65]byte{}) || x.alarm(loops.AlarmCertConflict) || x.alarm("store-lost") {
		t.Fatal("not signed by itself", ok, x.r.Alarms())
	}
}

// The index that was not read at the start is read in a later cycle, and what it lists marks the store.
func TestIndexReadLaterMarksTheStore(t *testing.T) {
	t.Parallel()
	g := three(t)
	claimed(t, g)
	x := g.Nodes[0]
	own := x.withOwn()
	own.down.Store(true)
	x.restart(t)
	x.cycle(t)
	ids, err := x.pub.ClaimIndex()
	must(t, err)
	file, ok, err := x.pub.GetClaim(ids[0])
	must(t, err)
	if !ok || x.alarm("store-lost") {
		t.Fatal(ok, x.r.Alarms())
	}
	file.WithdrawalID = "77"
	must(t, x.pub.PutClaim(file))
	own.down.Store(false)
	g.jump(t, time.Minute)
	x.cycles(t, 2)
	if !x.alarm("store-lost") {
		t.Fatal("alarms", x.r.Alarms())
	}
}

// A file of ours over another claim than the one stored says that the store is not all this relayer signed.
func TestOwnClaimFileOverAnotherClaimMarksTheStore(t *testing.T) {
	t.Parallel()
	g := three(t)
	id, _ := claimed(t, g)
	x := g.Nodes[0]
	other, err := oldOwnURL{x: x}.Claim(ctx, "", id)
	must(t, err)
	// written past the publisher, which would refuse it
	raw, err := json.Marshal(other)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(x.tree(), "claims", strconv.FormatUint(id, 10)+".json"), raw, 0o644))
	x.restart(t)
	x.cycle(t)
	if !x.alarm("store-lost") || !x.alarm(loops.AlarmCertConflict) {
		t.Fatal("alarms", x.r.Alarms())
	}
}
