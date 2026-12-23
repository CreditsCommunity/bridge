// A store that was lost or replaced by an older copy never signs a second, different fact: it carries the mark
// store-lost, and each new subject is then asked outside before it is signed.
package relayer_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

var errDown = errors.New("connection refused")

// ownURL is this relayer's own URL, which the test takes down (all of it, or its certificates only) or crashes on.
type ownURL struct {
	publish.PeerFetcher
	down, certsDown, crash *atomic.Bool
}

func newOwn(f publish.PeerFetcher) ownURL {
	return ownURL{f, new(atomic.Bool), new(atomic.Bool), new(atomic.Bool)}
}

func (o ownURL) ClaimIndex(ctx context.Context, base string) ([]uint64, error) {
	if o.crash.Load() {
		panic("crash")
	}
	if o.down.Load() {
		return nil, errDown
	}
	return o.PeerFetcher.ClaimIndex(ctx, base)
}

func (o ownURL) Cert(ctx context.Context, base string, t cert.Type, key string) (publish.CertFile, error) {
	if o.down.Load() || o.certsDown.Load() {
		return publish.CertFile{}, errDown
	}
	return o.PeerFetcher.Cert(ctx, base, t, key)
}

func (o ownURL) Claim(ctx context.Context, base string, id uint64) (publish.ClaimFile, error) {
	if o.down.Load() {
		return publish.ClaimFile{}, errDown
	}
	return o.PeerFetcher.Claim(ctx, base, id)
}

// withOwn gives x an own URL the test controls, from its next start on.
func (x *node) withOwn() ownURL {
	own := newOwn(clusterPeers{x.rig})
	x.change = func(d *relayer.Deps) { d.Own = own }
	return own
}

// cycles is n cycles of x, a minute apart, with a deposit that is deep.
func (x *node) cycles(t *testing.T, n int) {
	t.Helper()
	for range n {
		x.cycle(t)
		x.rig.W.Advance(61 * time.Second)
	}
}

func deposited(t *testing.T) (*rig, *node, string) {
	t.Helper()
	g := three(t)
	d := g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	return g, g.Nodes[0], strconv.FormatUint(d, 10)
}

func TestFirstStartOfANewRelayerSigns(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	x.cycle(t)
	if signedRecords(t, x) == 0 || x.alarm("restart-unchecked") || x.alarm("store-lost") {
		t.Fatal("nothing signed, or a new relayer taken for a lost one", x.r.Alarms())
	}
}

func TestOwnURLDownNothingIsSigned(t *testing.T) {
	t.Parallel()
	g, x, _ := deposited(t)
	own := x.withOwn()
	own.down.Store(true)
	x.restart(t)
	x.cycles(t, 3)
	if signedRecords(t, x) != 0 || !x.alarm("store-lost") {
		t.Fatal("signed with the own URL down", x.r.Alarms())
	}
	own.down.Store(false)
	g.jump(t, time.Minute)
	x.cycles(t, 2)
	if signedRecords(t, x) == 0 || !x.alarm("store-lost") {
		t.Fatal("not signed once it answers, or the mark is gone", x.r.Alarms())
	}
}

// An error is no answer: a certificate whose file the own URL does not tell about is not signed.
func TestOwnURLThatErrsOnAKeyDoesNotLetItPass(t *testing.T) {
	t.Parallel()
	g, x, _ := deposited(t)
	own := x.withOwn()
	own.certsDown.Store(true)
	must(t, x.st.SetFlag(relayer.FlagStoreLost, true))
	x.restart(t)
	x.cycles(t, 3)
	if signedRecords(t, x) != 0 {
		t.Fatal("signed though the URL did not answer", x.r.Alarms())
	}
	own.certsDown.Store(false)
	g.jump(t, time.Minute)
	x.cycles(t, 2)
	if signedRecords(t, x) == 0 {
		t.Fatal("not signed once it answers", x.r.Alarms())
	}
}

func crashing(t *testing.T, x *node) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("no crash", x.r.Alarms())
		}
	}()
	_ = x.r.Recover(ctx)
}

func TestCrashInTheMiddleOfTheImportStaysInDoubt(t *testing.T) {
	t.Parallel()
	g := three(t)
	g.W.Deposit(user(1), 100_000_000, 0)
	g.run(t, 2)
	x := g.Nodes[0]
	// the store is lost, the files are not; the process dies after they were imported
	x.r.Close()
	must(t, x.st.Close())
	must(t, os.RemoveAll(filepath.Dir(x.storePath())))
	x.open(t)
	own := x.withOwn()
	own.crash.Store(true)
	x.start(t)
	crashing(t, x)
	if signedRecords(t, x) == 0 {
		t.Fatal("nothing was imported before the crash")
	}
	own.crash.Store(false)
	own.down.Store(true)
	x.restart(t)
	before := signedRecords(t, x)
	g.W.Deposit(user(2), 100_000_000, 0)
	g.jump(t, time.Minute)
	x.cycles(t, 3)
	if signedRecords(t, x) != before || !x.alarm("store-lost") {
		t.Fatal("not in doubt after the restart", before, signedRecords(t, x), x.r.Alarms())
	}
	own.down.Store(false)
	g.jump(t, time.Minute)
	x.cycles(t, 2)
	if signedRecords(t, x) == before {
		t.Fatal("still in doubt after a complete pass", x.r.Alarms())
	}
}

func TestClaimWithAFalseBlockNeitherPausesNorIsSignedAgain(t *testing.T) {
	t.Parallel()
	g := three(t)
	x, id, _ := published(t, g)
	want, _, err := x.st.SignedWithdrawal(id)
	must(t, err)
	f, _, err := x.pub.GetClaim(id)
	must(t, err)
	f.CreditsBlockHash = "0x" + string(make64('1'))
	f.CreditsBlock = 2
	must(t, x.pub.PutClaim(f))
	g.W.PrimeStore(x.st, watched)
	x.r.Close()
	must(t, x.st.Close())
	must(t, os.RemoveAll(filepath.Dir(x.storePath())))
	g.W.Restart(x.i)
	x.open(t)
	x.start(t)
	must(t, x.r.Recover(ctx))
	if x.alarm("signed-burn-removed") || g.W.PauseState().Kind != 0 {
		t.Fatal("a file paused the bridge", x.r.Alarms())
	}
	x.cycles(t, 6)
	got, ok, err := x.st.SignedWithdrawal(id)
	must(t, err)
	if !ok || got.ClaimHash != want.ClaimHash {
		t.Fatal("not the same claim", ok)
	}
	if g.W.PauseState().Kind != 0 {
		t.Fatal("paused", x.r.Alarms())
	}
	// the block is then the chain's, of a height the own node gave
	if got.Seq <= 2 {
		t.Fatal("not verified", got.Seq, x.r.Alarms())
	}
	b, err := g.W.Chain().Block(ctx, got.Seq)
	must(t, err)
	if string(b.Hash) != string(got.BlockHash) {
		t.Fatal("not the chain's hash")
	}
}

func make64(c byte) (b []byte) {
	for range 64 {
		b = append(b, c)
	}
	return b
}
