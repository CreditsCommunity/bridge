// The process around the steps: hung and panicking steps, the watchdog's gate, the store that is behind, the cost
// of many certificates.
package relayer_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// timers are the relayer's timers: none fires unless the test fires it.
type timers struct {
	mu   sync.Mutex
	list []timer
}

type timer struct {
	d time.Duration
	c chan time.Time
}

func (m *timers) after(d time.Duration) <-chan time.Time {
	c := make(chan time.Time, 1)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.list = append(m.list, timer{d, c})
	return c
}

// expire moves the fake clock past the newest timer and fires it: the time the cycle waited for a step.
func (m *timers) expire(g *rig) time.Duration {
	m.mu.Lock()
	x := m.list[len(m.list)-1]
	m.mu.Unlock()
	g.W.Advance(x.d)
	select {
	case x.c <- g.W.Clock.Now():
	default: // fired already
	}
	return x.d
}

func (m *timers) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.list)
}

// stuck makes the step of name hang, deaf to its context, the first time it runs.
type stuck struct {
	entered, release chan struct{}
	once             sync.Once
}

func newStuck(t *testing.T) *stuck {
	s := &stuck{entered: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(s.release) })
	return s
}

func (s *stuck) block() {
	s.once.Do(func() {
		close(s.entered)
		<-s.release
	})
}

// hungCycle runs one cycle of x in which s hangs; it returns how long the cycle waited for it, in fake time.
func hungCycle(t *testing.T, x *node, m *timers, s *stuck) time.Duration {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- x.r.Cycle(ctx) }()
	select {
	case <-s.entered:
	case err := <-done:
		t.Fatalf("the step never ran: %v %v", err, x.steps())
	case <-time.After(30 * time.Second):
		t.Fatal("stuck before the step", x.steps())
	}
	waited := m.expire(x.rig)
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the cycle still waits", x.steps())
	}
	return waited
}

// plain runs one cycle that must end without any timer.
func plain(t *testing.T, x *node) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- x.r.Cycle(ctx) }()
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the cycle waits", x.steps())
	}
}

func timed(t *testing.T, m *timers) *rig {
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	x.change = func(d *relayer.Deps) { d.After = m.after }
	x.restart(t)
	must(t, x.r.Recover(ctx))
	return g
}

func TestHungStepDoesNotDelayTheWatchdogOrAPause(t *testing.T) {
	t.Parallel()
	m := &timers{}
	g := timed(t, m)
	x, s := g.Nodes[0], newStuck(t)
	x.setOnStep(func(name string) {
		if name == "Sets" {
			s.block()
		}
	})
	if waited := hungCycle(t, x, m, s); waited > 30*time.Second {
		t.Fatalf("waited %s", waited)
	}
	if !slices.Contains(x.steps(), "Slice") || !x.alarm("step-hung") {
		t.Fatal(x.steps(), x.r.Alarms())
	}
}

func TestHungStepIsNotRunTwiceAndThePauseGoesOut(t *testing.T) {
	t.Parallel()
	m := &timers{}
	g := newRig(t, sim.Options{}, 1)
	x, s := g.Nodes[0], newStuck(t)
	wrong := make(chan struct{})
	x.change = func(d *relayer.Deps) {
		d.After = m.after
		d.Ten.Exchange = genesisFrom{d.Ten.Exchange, wrong}
	}
	x.restart(t)
	must(t, x.r.Recover(ctx))
	x.setOnStep(func(name string) {
		if name == "Sets" {
			s.block()
		}
	})
	hungCycle(t, x, m, s)
	close(wrong)
	at := g.W.Clock.Now()
	x.forget()
	plain(t, x)
	if g.W.Clock.Now() != at {
		t.Fatal("time passed")
	}
	if slices.Contains(x.steps(), "Sets") {
		t.Fatal("a second run of a step still alive")
	}
	for _, name := range []string{"Watchdog", "PausePrepare", "Deposit", "Slice"} {
		if !slices.Contains(x.steps(), name) {
			t.Fatal(name, "did not run", x.steps())
		}
	}
	if g.W.PauseState().Kind == 0 {
		t.Fatal("no pause", x.r.Alarms())
	}
}

// genesisFrom answers a wrong genesis once from is closed.
type genesisFrom struct {
	contracts.Exchange
	from chan struct{}
}

func (w genesisFrom) Genesis(ctx context.Context) ([32]byte, bool, error) {
	select {
	case <-w.from:
		return [32]byte{1}, true, nil
	default:
		return w.Exchange.Genesis(ctx)
	}
}

// hungRelay is a Mint whose mint call hangs, deaf to its context: the pipeline is held by its SubmitStep.
type mintGetters = contracts.Mint // contracts.Mint has a method Mint

type hungRelay struct {
	mintGetters
	s *stuck
}

func (h hungRelay) Mint(context.Context, cert.Fact, [][65]byte) error {
	h.s.block()
	return context.Canceled
}

func TestHungPipelineDoesNotDelayTheWatchdog(t *testing.T) {
	t.Parallel()
	m := &timers{}
	g := newRig(t, sim.Options{}, 3)
	x, s := g.Nodes[0], newStuck(t)
	wrong := make(chan struct{})
	x.change = func(d *relayer.Deps) {
		d.After = m.after
		d.Ten.Mint = hungRelay{d.Ten.Mint, s}
		d.Ten.Exchange = genesisFrom{d.Ten.Exchange, wrong}
	}
	x.restart(t)
	g.W.Deposit(user(1), 100_000_000, 0)
	// the others sign and, their wallets held, send nothing
	for _, y := range g.Nodes[1:] {
		y.change = holdWallet
		y.restart(t)
	}
	g.jump(t, 30*time.Second)
	// the others sign, x collects and submits in its turn
	for _, y := range g.Nodes[1:] {
		y.cycle(t)
	}
	done := make(chan error, 1)
	deadline := time.After(60 * time.Second)
	for hung := false; !hung; {
		go func() { done <- x.r.Cycle(ctx) }()
		select {
		case <-s.entered:
			m.expire(g)
			must(t, <-done)
			hung = true
		case err := <-done:
			must(t, err)
			g.W.Advance(31 * time.Second)
		case <-deadline:
			t.Fatal("never submitted", x.r.Alarms())
		}
	}
	close(wrong)
	// the signing steps wait for the pipeline, each at most once
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		go func() { done <- x.r.Cycle(ctx) }()
		// a timer is fired only when the cycle waits for a step that does not come: no new one for a while
		for seen := -1; ; {
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
				return
			case <-time.After(2 * time.Second):
				if n := m.count(); n == seen {
					m.expire(g)
				} else {
					seen = n
				}
			}
		}
	}()
	wg.Wait()
	if g.W.PauseState().Kind == 0 {
		t.Fatal("no pause while the pipeline is held", x.r.Alarms())
	}
}

func TestPanickingStepIsRecovered(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	x.setOnStep(func(name string) {
		if name == "Sets" {
			panic("boom")
		}
	})
	x.cycle(t)
	if got := x.steps(); !slices.Equal(got, order) {
		t.Fatalf("the cycle stopped: %v", got)
	}
	if !x.alarm("step-panic") || !strings.Contains(x.logs.String(), "boom") {
		t.Fatal(x.r.Alarms())
	}
}

func TestWatchdogThatFailsStopsSigning(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 3)
	for _, x := range g.Nodes {
		x.change = failing
		x.restart(t)
	}
	g.W.Deposit(user(1), 100_000_000, 0)
	g.run(t, 4)
	for _, x := range g.Nodes {
		if _, ok, err := x.st.Cert(cert.Mint, "0"); err != nil || ok {
			t.Fatal("a Mint was signed with a failing watchdog", err)
		}
	}
}

func TestWatchdogThatPanicsOrHangsStopsSigning(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"panics", "hangs"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			m := &timers{}
			g := timed(t, m)
			x := g.Nodes[0]
			g.W.Deposit(user(1), 100_000_000, 0)
			g.jump(t, 30*time.Second)
			s := newStuck(t)
			x.setOnStep(func(name string) {
				switch {
				case name != "Watchdog":
				case how == "panics":
					panic("boom")
				default:
					s.block()
				}
			})
			x.forget()
			if how == "panics" {
				plain(t, x)
			} else {
				hungCycle(t, x, m, s)
			}
			nothing := func() {
				t.Helper()
				for _, name := range signing {
					if slices.Contains(x.steps(), name) {
						t.Fatal(name, "ran")
					}
				}
				if signedRecords(t, x) != 0 {
					t.Fatal("signed")
				}
				if !slices.Contains(x.steps(), "PausePrepare") || !slices.Contains(x.steps(), "Archive") {
					t.Fatal("the rest stopped", x.steps())
				}
				st, _, err := x.pub.GetStatus()
				must(t, err)
				if st.Watchdog != "unknown" {
					t.Fatal("status", st.Watchdog)
				}
			}
			nothing()
			x.forget()
			if how == "hangs" {
				plain(t, x) // and no second watchdog
				nothing()
				return
			}
			x.setOnStep(nil)
			plain(t, x)
			if signedRecords(t, x) == 0 {
				t.Fatal("still nothing signed once the watchdog passes", x.r.Alarms())
			}
		})
	}
}

func TestBudgetLeavesNoStepOutForGood(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	x.cycle(t)
	x.forget()
	x.setOnStep(func(name string) {
		if name == "Sets" {
			g.W.Advance(2 * time.Minute) // more than a cycle's budget
		}
	})
	x.cycle(t)
	first := x.steps()
	if slices.Contains(first, "Deposit") || !slices.Contains(first, "Watchdog") {
		t.Fatal("no budget", first)
	}
	x.forget()
	x.setOnStep(nil)
	x.cycle(t)
	second := x.steps()
	if i := slices.Index(second, "PausePrepare"); i < 0 || second[i+1] != "Deposit" {
		t.Fatal("the steps left out do not come first", second)
	}
}

func TestLockedExcludesTheCycle(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	done := make(chan error, 1)
	must(t, x.r.Locked(func() error {
		go func() { done <- x.r.Cycle(ctx) }()
		select {
		case <-done:
			t.Fatal("a cycle ran under the lock")
		case <-time.After(200 * time.Millisecond):
		}
		return nil
	}))
	must(t, <-done)
}

func TestClosedStoreIsFatal(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	x.cycle(t)
	must(t, x.st.Close())
	if err := x.r.Cycle(ctx); err == nil {
		t.Fatal("a cycle on a closed store")
	}
	bounded, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := x.r.Run(bounded); err == nil {
		t.Fatal("run goes on")
	}
}

// ---- the store that is behind -------------------------------------------------------------------

func (x *node) dropStore(t *testing.T, alsoFiles bool) {
	t.Helper()
	x.r.Close()
	must(t, x.st.Close())
	must(t, os.RemoveAll(filepath.Dir(x.storePath())))
	if alsoFiles {
		must(t, os.RemoveAll(x.pubDir()))
	}
	x.rig.W.Restart(x.i)
	x.open(t)
	x.start(t)
}

func TestEmptyStoreTakesBackItsPublishedSignatures(t *testing.T) {
	t.Parallel()
	g := three(t)
	id, d := claimed(t, g)
	key := strconv.FormatUint(d, 10)
	x := g.Nodes[0]
	before := files(t, x.tree())
	mint, _, err := x.st.Cert(cert.Mint, key)
	must(t, err)
	claim, _, err := x.st.SignedWithdrawal(id)
	must(t, err)
	x.dropStore(t, false)
	must(t, x.r.Recover(ctx))
	if !x.alarm("store-lost") || x.alarm(loops.AlarmCertConflict) {
		t.Fatal(x.r.Alarms(), x.logs.String())
	}
	got, ok, err := x.st.Cert(cert.Mint, key)
	must(t, err)
	if !ok || got.Hash != mint.Hash || got.Sig != mint.Sig {
		t.Fatalf("Mint not imported: %v %+v", ok, got)
	}
	w, ok, err := x.st.SignedWithdrawal(id)
	must(t, err)
	// without the file's block, which is found again on this node
	if !ok || w.ClaimHash != claim.ClaimHash || w.Seq != 0 {
		t.Fatalf("claim not imported: %v %+v", ok, w)
	}
	g.run(t, 2)
	after := files(t, x.tree())
	for p, data := range before {
		if (strings.HasPrefix(p, "certs/") || strings.HasPrefix(p, "claims/")) && after[p] != data {
			t.Errorf("%s differs", p)
		}
	}
}

// forged publishes this relayer's own signature of another Mint than the deposit's under key 0.
func forged(t *testing.T, x *node) publish.CertFile {
	t.Helper()
	w, id := x.rig.W, x.rig.W.Identities[x.i]
	f := w.MintFact(0)
	fields := strings.Split(f.FieldsText(), "|")
	fields[2] = "99000000"
	other, err := cert.Parse(cert.Mint, strings.Join(fields, "|"), f.Payload)
	must(t, err)
	digest := cert.Digest(w.ChainID(), other, w.Bridge(), w.VaultAddress())
	sig, err := id.Signer.SignDigest(digest)
	must(t, err)
	hash := other.StructHash(w.Bridge())
	file := publish.CertFile{Type: "Mint", Key: "0", StructHash: hexutil.Encode(hash[:]), Fields: other.FieldsText(),
		Payload: other.Payload, Signer: id.Signer.Address().Hex(), Signature: hexutil.Encode(sig[:])}
	must(t, x.pub.PutCert(file))
	return file
}

// noDifferent runs the cluster and fails if x has another signature of Mint 0 than want.
func noDifferent(t *testing.T, g *rig, x *node, want publish.CertFile) {
	t.Helper()
	g.run(t, 4)
	got, ok, err := x.pub.GetCert(cert.Mint, "0")
	must(t, err)
	if ok && got.StructHash != want.StructHash {
		t.Fatalf("published another Mint 0: %+v", got)
	}
	rec, ok, err := x.st.Cert(cert.Mint, "0")
	must(t, err)
	if ok && hexutil.Encode(rec.Hash[:]) != want.StructHash {
		t.Fatalf("recorded another Mint 0")
	}
}

func TestOwnPublishedSignatureIsNeverContradicted(t *testing.T) {
	t.Parallel()
	g := three(t)
	g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	x := g.Nodes[0]
	file := forged(t, x)
	noDifferent(t, g, x, file)
	if !x.alarm(loops.AlarmCertConflict) {
		t.Fatal("no alarm", x.r.Alarms())
	}
}

func TestEmptyStoreWithSignaturesOnlyElsewhereSignsNothing(t *testing.T) {
	t.Parallel()
	g := three(t)
	x := g.Nodes[0]
	d := g.W.Deposit(user(1), 100_000_000, 0)
	// a signature of this relayer over another Mint of that key, which only Registry's history keeps
	other := forged(t, x)
	must(t, os.Remove(filepath.Join(x.tree(), "certs", "Mint", "0.json")))
	sig := [65]byte(hexutil.MustDecode(other.Signature))
	must(t, g.W.Registry(0).Post(ctx, cert.Mint, strconv.FormatUint(d, 10), sig))
	g.W.Deposit(user(2), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	g.run(t, 4)
	if !x.alarm("store-lost") {
		t.Fatal("no alarm", x.r.Alarms())
	}
	rec, ok, err := x.st.Cert(cert.Mint, "0")
	must(t, err)
	if ok && rec.Sig != ([65]byte{}) {
		t.Fatal("signed what this relayer posted otherwise")
	}
	if rec, ok, err = x.st.Cert(cert.Mint, "1"); err != nil || !ok || rec.Sig == ([65]byte{}) {
		t.Fatal("the other subjects did not go on", err, x.r.Alarms())
	}
}

// ownCopy serves this relayer's own files from a copy kept elsewhere (a mirror, a proxy's cache).
type ownCopy struct {
	publish.PeerFetcher
	old *publish.Publisher
}

func (o ownCopy) Cert(_ context.Context, _ string, t cert.Type, key string) (publish.CertFile, error) {
	return found(o.old.GetCert(t, key))
}

func (o ownCopy) ClaimIndex(context.Context, string) ([]uint64, error) { return o.old.ClaimIndex() }

func (o ownCopy) Claim(_ context.Context, _ string, id uint64) (publish.ClaimFile, error) {
	return found(o.old.GetClaim(id))
}

func TestEmptyStoreAsksItsOwnURLBeforeSigning(t *testing.T) {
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
	// only the mirror holds it: the operator says the store is not whole
	x.change = func(d *relayer.Deps) { d.Own = ownCopy{d.Own, mirror} }
	must(t, x.st.SetFlag(relayer.FlagStoreLost, true))
	x.restart(t)
	noDifferent(t, g, x, file)
	if !x.alarm(loops.AlarmCertConflict) {
		t.Fatal("no alarm", x.r.Alarms())
	}
}

// ---- cost ---------------------------------------------------------------------------------------

func TestTwentyThousandCertificatesDoNotSlowACycle(t *testing.T) {
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	if _, err := os.Stat("/dev/shm"); err == nil {
		// in memory: 40,000 synced writes
		dir, err := os.MkdirTemp("/dev/shm", "relayer20k")
		must(t, err)
		t.Cleanup(func() { os.RemoveAll(dir) })
		x.r.Close()
		must(t, x.st.Close())
		x.dir = dir
		x.open(t)
		x.start(t)
	}
	x.cycle(t)
	measure := func() time.Duration {
		start := time.Now()
		for range 5 {
			x.cycle(t)
		}
		return time.Since(start)
	}
	base := measure()
	w := g.W
	f := w.MintFact(w.Deposit(user(1), 100_000_000, 0))
	for i := range 20_000 {
		fields := strings.Split(f.FieldsText(), "|")
		fields[0] = strconv.Itoa(1_000_000 + i)
		other, err := cert.Parse(cert.Mint, strings.Join(fields, "|"), f.Payload)
		must(t, err)
		key, hash := other.Key(), other.StructHash(w.Bridge())
		must(t, x.st.RecordFact(store.CertRecord{Type: cert.Mint, Key: key, Hash: hash, AtMs: w.NowMs(),
			Fields: other.FieldsText(), Payload: other.Payload, Targets: 1 << cert.TargetMint}))
		must(t, x.st.SetCertSig(cert.Mint, key, hash, [65]byte{1}))
		must(t, x.st.SetRelayState(cert.Mint, key, cert.TargetMint,
			store.RelayRec{State: store.RelayFinal, Answer: "applied"}))
	}
	if got := measure(); got > 3*base+500*time.Millisecond {
		t.Fatalf("five cycles: %s with 20,000 certificates, %s without", got, base)
	}
}

// A genesis taken back is kept as genesis-sign keeps it: readable, and never queued by the pipeline.
func TestGenesisIsTakenBackAsItWasSigned(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	w, id := g.W, g.W.Identities[0]
	f := w.GenesisFact()
	digest := cert.Digest(w.ChainID(), f, w.Bridge(), w.VaultAddress())
	sig, err := id.Signer.SignDigest(digest)
	must(t, err)
	hash := f.StructHash(w.Bridge())
	must(t, x.pub.PutCert(publish.CertFile{Type: "Genesis", Key: f.Key(), StructHash: hexutil.Encode(hash[:]),
		Fields: f.FieldsText(), Payload: f.Payload, Signer: id.Signer.Address().Hex(),
		Signature: hexutil.Encode(sig[:])}))
	must(t, x.r.Recover(ctx))
	got, gotSig, ok, err := loops.SignedGenesis(x.st, w.Bridge())
	must(t, err)
	if !ok || gotSig != sig || got.StructHash(w.Bridge()) != hash {
		t.Fatal(ok, x.r.Alarms())
	}
	if len(x.r.Pipeline().Pending()) != 0 {
		t.Fatal("queued", x.r.Pipeline().Pending())
	}
}

func TestLowCSIsAnAlarm(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	g.W.SetBalance(g.W.Identities[0].NodeWallet, 1)
	x.cycle(t)
	st, _, err := x.pub.GetStatus()
	must(t, err)
	if !x.alarm("cs-low") || !slices.Contains(st.Alarms, "cs-low") {
		t.Fatal(x.r.Alarms(), st.Alarms)
	}
}

// deafOwn is an own URL that never answers.
type deafOwn struct {
	publish.PeerFetcher
	s *stuck
}

func (d deafOwn) ClaimIndex(ctx context.Context, _ string) ([]uint64, error) {
	d.s.block()
	return nil, ctx.Err()
}

// The restart checks come after the watchdog and the pause of the first cycle.
func TestRestartCheckThatHangsDoesNotHoldTheWatchdog(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x, s := g.Nodes[0], newStuck(t)
	x.change = func(d *relayer.Deps) {
		d.Own = deafOwn{d.Own, s}
		failing(d)
	}
	x.restart(t)
	done := make(chan error, 1)
	go func() { done <- x.r.Cycle(ctx) }()
	select {
	case <-s.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("no restart check", x.steps())
	}
	if !slices.Contains(x.steps(), "Watchdog") || g.W.PauseState().Kind == 0 {
		t.Fatal("no pause before the restart checks", x.steps())
	}
}
