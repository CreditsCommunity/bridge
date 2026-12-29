package loops_test

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// refusedDebits is three relayers with two debits that Token refuses for a shortfall, and a watchdog that judged it.
func refusedDebits(t *testing.T) *xcluster {
	t.Helper()
	x := newExchange(t, 3)
	x.debits(t, 2)
	x.W.ForceShortfall()
	x.refused(t, 1)
	return x
}

// refused drives the debit channel until Token has counted count shortfalls.
func (x *xcluster) refused(t *testing.T, count int64) {
	t.Helper()
	x.settle(t)
	x.rounds(t, 3)
	s, err := x.W.Token(0).Shortfalls(ctx)
	must(t, err)
	if s.Count != count {
		t.Fatalf("%+v (%s)", s, x.W.LastRefusal())
	}
}

// unpause lifts Token's pause, as the relayers do by hand once nothing is open.
func (x *xcluster) unpause(t *testing.T) {
	t.Helper()
	p := x.W.PauseState()
	for i := range x.Envs {
		if x.pauseKind() != 0 {
			must(t, x.W.Token(i).ApproveUnpause(ctx, p.Nonce, false))
		}
	}
	if x.pauseKind() != 0 {
		t.Fatal("still paused")
	}
}

// anyoneRelays gives Token the range of the next debit again, as anyone can once the bug is repaired: the relayers'
// pipeline waits for a voidShortfall.
func (x *xcluster) anyoneRelays(t *testing.T) {
	t.Helper()
	from := x.tokenDebits(t).Next
	ds, err := x.W.Exchange(0).DebitsFrom(ctx, from, 64)
	must(t, err)
	var debits []cert.Debit
	for _, d := range ds {
		debits = append(debits, cert.Debit{ID: d.ID, CreditID: d.CreditID, Kind: d.Kind, Wallet: d.Wallet,
			Amount: d.Amount})
	}
	f, err := cert.NewExchangeDebits(from, from+uint64(len(debits))-1, debits)
	must(t, err)
	r, err := x.W.Token(0).Relay(ctx, x.W.Sign(f, x.all()...))
	if err != nil || r.Answer != "applied" {
		t.Fatalf("%+v %v (%s)", r, err, x.W.LastRefusal())
	}
}

// open is the shortfall as the watchdog of relayer 0 sees it: the failure, the refusal to unpause and the pause.
func (x *xcluster) open(t *testing.T) {
	t.Helper()
	e := x.Envs[0]
	x.judged(t, e)
	ok, why := loops.MayUnpauseToken(e.L)
	if got := checksOf(t, e); !slices.Contains(got, "shortfalls") || ok || why != "shortfalls" {
		t.Fatalf("%v %v %q", got, ok, why)
	}
}

func (x *xcluster) resolved(t *testing.T, applied uint64) {
	t.Helper()
	x.settle(t)
	x.rounds(t, 3)
	if d := x.tokenDebits(t); d.Next < applied {
		t.Fatalf("the range has not applied: %+v (%s)", d, x.W.LastRefusal())
	}
	e := x.Envs[0]
	e.L.Alarms = nil
	x.judged(t, e)
	ok, why := loops.MayUnpauseToken(e.L)
	if got := checksOf(t, e); slices.Contains(got, "shortfalls") || slices.Contains(got, "i23") || !ok {
		t.Fatalf("%v %v %q", got, ok, why)
	}
	if !slices.Contains(e.L.Alarms, loops.AlarmShortfallPast) {
		t.Fatalf("no alarm of the past shortfall: %v", e.L.Alarms)
	}
}

func TestShortfallClosesWhenTheRepairedRangeApplies(t *testing.T) {
	t.Parallel()
	x := refusedDebits(t)
	x.open(t)
	if x.pauseKind() == 0 {
		t.Fatal("not paused")
	}
	x.W.RepairShortfall(1)
	x.anyoneRelays(t)
	x.resolved(t, 2)

	// a second range refused later is open again
	x.unpause(t)
	x.debits(t, 1)
	x.W.ForceShortfall()
	x.refused(t, 2)
	x.open(t)
	x.W.RepairShortfall(1)
	x.anyoneRelays(t)
	x.resolved(t, 3)

	// the alarm ends 7 days after the last one was seen resolved
	e := x.Envs[0]
	x.jump(t, 7*dayDur)
	e.L.Alarms = nil
	x.judged(t, e)
	if slices.Contains(e.L.Alarms, loops.AlarmShortfallPast) {
		t.Fatalf("%v", e.L.Alarms)
	}
}

func TestShortfallClosesWithVoidShortfall(t *testing.T) {
	t.Parallel()
	x := refusedDebits(t)
	x.open(t)
	d, err := cert.NewDecision(cert.DecisionValues{ProposalID: 1, Kind: 13, Seq: 1, ExecutedAt: uint64(x.W.NowMs()),
		Targets: []cert.Target{cert.TargetToken}}, "", "0,1")
	must(t, err)
	_, err = x.W.Token(0).Relay(ctx, x.W.Sign(d, 0, 1, 2))
	must(t, err)
	x.jump(t, 7*dayDur+time.Hour)
	// a voidShortfall raises what is at risk: Token applies it only unpaused, so the relayers lift the pause by hand
	// while the watchdog still refuses (spec 3.3 item 28: relayer policy)
	x.unpause(t)
	must(t, x.W.Token(0).Register(ctx))
	x.resolved(t, 2)
}

// manyQueued shows the vault's queue as n entries of one claim.
type manyQueued struct {
	evm.VaultReader
	claim evm.QueuedClaim
	n     uint64
	read  *int // entries read, each one call of the chain
}

func (q manyQueued) QueueRange(_ context.Context, from uint64, n int, _ uint64) (out []evm.QueuedClaim, tail uint64,
	err error) {
	for i := from; i < q.n && len(out) < n; i++ {
		c := q.claim
		c.Index = i
		out = append(out, c)
	}
	*q.read += len(out)
	return out, q.n, nil
}

func TestLongHonestQueueIsComparedOnce(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	id := c.recorded(t, 10*usd)
	w, ok := c.W.Record(id)
	if !ok {
		t.Fatal("no record")
	}
	claim := w.Claim()
	e := c.Envs[0]
	read := 0
	e.L.Vault = manyQueued{e.L.Vault, evm.QueuedClaim{ID: claim.WithdrawalID, Kind: claim.Kind, To: claim.To,
		Fallback: claim.Fallback, Amount: claim.Amount, CreditsTo: claim.CreditsTo}, 2000, &read}
	c.judged(t, e)
	for range 4 {
		before := read
		watch(t, e)
		if read-before > 500 {
			t.Fatalf("%d entries in one run", read-before)
		}
	}
	before := read
	watch(t, e)
	if !e.L.WatchdogOK || read != before || read != 2000 {
		t.Fatalf("%v, %d entries read, %d in the last run: %v", e.L.WatchdogOK, read, read-before, checksOf(t, e))
	}
}

// bounded counts what a run reads of the certificate store.
type boundedStore struct {
	loops.StoreAPI
	listed, one *int
}

func (s boundedStore) CertsAfter(seq uint64, n int) ([]store.SeqCert, error) {
	out, err := s.StoreAPI.CertsAfter(seq, n)
	*s.listed += len(out)
	return out, err
}

func (s boundedStore) CertsBefore(seq uint64, n int) ([]store.SeqCert, error) {
	out, err := s.StoreAPI.CertsBefore(seq, n)
	*s.listed += len(out)
	return out, err
}

func (s boundedStore) Cert(ty cert.Type, key string) (store.CertRecord, bool, error) {
	if ty != cert.Genesis { // Refresh looks for the genesis file each cycle while it has none: one read, not the watchdog's
		*s.one++
	}
	return s.StoreAPI.Cert(ty, key)
}

func TestManyStoredCertificatesCostABoundedRead(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	at := e.L.Clock.Now().UnixMilli()
	for i := range 20_000 {
		must(t, e.Store.RecordCert(cert.Mint, "x"+strconv.Itoa(i), [32]byte{1}, [65]byte{1}, at))
	}
	listed, one := 0, 0
	e.L.Store = boundedStore{e.L.Store, &listed, &one}
	for i := range 12 {
		l, o := listed, one
		watch(t, e)
		if listed-l > 2400 || one-o > 2100 {
			t.Fatalf("run %d listed %d and read %d certificates", i, listed-l, one-o)
		}
	}
	l, o := listed, one
	watch(t, e)
	if !e.L.WatchdogOK || listed-l > 400 || one != o {
		t.Fatalf("%v: listed %d, read %d: %v", e.L.WatchdogOK, listed-l, one-o, checksOf(t, e))
	}
}

// Without the node's time the retry of a pause still backs off, by the process clock.
func TestPauseWithoutNodeTimeBacksOff(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	e.refresh(t)
	sent := 0
	e.L.Ten.Token = countedPauses{e.L.Ten.Token, &sent, 1 << 30}
	e.L.Watch, e.L.Health.HeadTimeMs, e.L.View.NowMs = nil, 0, 0
	pause := func() { _ = loops.PauseFor(ctx, e.L, []loops.Failure{{Check: "i23", Critical: true}}) }
	pause()
	pause()
	c.W.Advance(9 * time.Minute)
	pause()
	if sent != 1 {
		t.Fatalf("%d sent within the back-off", sent)
	}
	c.W.Advance(time.Minute)
	pause()
	if sent != 2 {
		t.Fatalf("%d sent after the back-off", sent)
	}
}

// calledBy says whether a function of the name is on the stack.
func calledBy(name string) bool {
	pc := make([]uintptr, 32)
	frames := runtime.CallersFrames(pc[:runtime.Callers(2, pc)])
	for {
		f, more := frames.Next()
		if strings.HasSuffix(f.Function, name) {
			return true
		}
		if !more {
			return false
		}
	}
}

// scarce is a node that answers only left more reads of the callers of one function.
type scarce struct {
	of   string
	left int
}

func (s *scarce) read() error {
	if !calledBy(s.of) {
		return nil
	}
	if s.left == 0 {
		return errors.New("the node does not answer")
	}
	s.left--
	return nil
}

type scarceToken struct {
	contracts.Token
	node *scarce
	seen map[uint64]bool // the burns that were read
}

func (c scarceToken) Burn(ctx context.Context, id uint64) (contracts.BurnRecord, bool, error) {
	if err := c.node.read(); err != nil {
		return contracts.BurnRecord{}, false, err
	}
	b, ok, err := c.Token.Burn(ctx, id)
	if ok && calledBy(c.node.of) {
		c.seen[id] = true
	}
	return b, ok, err
}

func (c scarceToken) BurnsFrom(ctx context.Context, id uint64, n int) ([]contracts.BurnRecord, error) {
	if err := c.node.read(); err != nil {
		return nil, err
	}
	out, err := c.Token.BurnsFrom(ctx, id, n)
	if calledBy(c.node.of) {
		for _, b := range out {
			c.seen[b.ID] = true
		}
	}
	return out, err
}

// manyBurns is a clean watchdog over n burns that this relayer signed, the one of id wrong with another hash.
func manyBurns(t *testing.T, n int, wrong int) (*wdCluster, *env) {
	t.Helper()
	c := newWithdrawals(t, 3, 6000*usd)
	c.credits(t)
	for range n {
		c.burn(t, 10*usd)
	}
	e := c.Envs[0]
	at := e.L.Clock.Now().UnixMilli()
	for i := range n {
		b, ok, err := c.W.Token(0).Burn(ctx, uint64(i))
		must(t, err)
		if !ok {
			t.Fatal("no burn", i)
		}
		h := b.Fact().StructHash(c.W.Bridge())
		if i == wrong {
			h = [32]byte{1}
		}
		must(t, e.Store.RecordCert(cert.Burn, strconv.Itoa(i), h, [65]byte{1}, at))
	}
	return c, e
}

func TestSignedItemsAreReachedByAScarceNode(t *testing.T) {
	t.Parallel()
	c, e := manyBurns(t, 500, -1)
	c.judged(t, e)
	node := &scarce{of: ".checkSigned"}
	seen := map[uint64]bool{}
	e.L.Ten.Token = scarceToken{e.L.Ten.Token, node, seen}
	for run := range 40 {
		node.left = 30
		watch(t, e)
		e.L.Ten.Token = scarceToken{e.L.Ten.Token.(scarceToken).Token, node, seen}
		if !e.L.WatchdogOK {
			t.Fatalf("run %d: %v %v", run, checksOf(t, e), e.L.Alarms)
		}
		if len(seen) == 500 {
			return
		}
	}
	t.Fatalf("%d of 500 read", len(seen))
}

// A page larger than what the node answers must not keep the walk where it is.
func TestSignedWalkKeepsItsPlaceWhenReadsFail(t *testing.T) {
	t.Parallel()
	c, e := manyBurns(t, 500, 0)
	c.judged(t, e)
	node := &scarce{of: ".checkSigned"}
	e.L.Ten.Token = scarceToken{e.L.Ten.Token, node, map[uint64]bool{}}
	for range 60 {
		c.jump(t, 20*time.Second)
		node.left = 2 // the newest, and one more
		watch(t, e)
		if slices.Contains(e.L.Alarms, loops.AlarmWatchdogFailure) {
			node.left = 30
			if got := checksOf(t, e); !slices.Contains(got, "signed-burn-removed") {
				t.Fatal(got)
			}
			return
		}
	}
	t.Fatalf("the removed burn was not found: %v", e.L.Alarms)
}

type scarceMint struct {
	wdMint
	node *scarce
}

func (c scarceMint) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	if err := c.node.read(); err != nil {
		return contracts.MintRecord{}, err
	}
	return c.wdMint.MintRecord(ctx, id)
}

type scarceCerts struct {
	contracts.Custody
	node *scarce
}

func (c scarceCerts) CertDone(ctx context.Context, ty cert.Type, key string) (contracts.CertDone, error) {
	if err := c.node.read(); err != nil {
		return contracts.CertDone{}, err
	}
	return c.Custody.CertDone(ctx, ty, key)
}

func (e *env) report(t *testing.T, name string, into any) {
	t.Helper()
	raw, ok, err := e.Store.Report(name)
	must(t, err)
	if !ok {
		t.Fatal("no report", name)
	}
	must(t, json.Unmarshal(raw, into))
}

// The walks of mints and of records keep what they have read when a later read fails.
func TestMintAndRecordWalksKeepTheirPlaceWhenReadsFail(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	for range 4 {
		c.W.Deposit(user(1), 10*usd, 0)
	}
	c.finalize()
	c.run(t, 4)
	for range 4 {
		c.recorded(t, 10*usd)
	}
	e := c.Envs[0]
	mints, records := &scarce{of: ".checkMints"}, &scarce{of: ".checkRecords"}
	e.L.Ten.Mint = scarceMint{e.L.Ten.Mint, mints}
	e.L.Ten.Custody = scarceCerts{e.L.Ten.Custody, records}
	var ledger struct{ MintCursor uint64 }
	var state struct{ Low map[string]uint64 }
	for range 8 {
		c.jump(t, 20*time.Second)
		mints.left, records.left = 2, 2
		watch(t, e)
		e.report(t, "watchdog/ledger", &ledger)
		e.report(t, "watchdog/state", &state)
	}
	if ledger.MintCursor < 5 || state.Low["burns"] < 4 {
		t.Fatalf("mints at %d, burns at %d", ledger.MintCursor, state.Low["burns"])
	}
}

// A walk cut short by a read error clears no suspicion that waits for depth.
func TestMintSuspicionOutlivesAWalkCutShort(t *testing.T) {
	t.Parallel()
	c, e := changed(t, true, func(id uint64, r contracts.MintRecord) contracts.MintRecord {
		if id == 1 {
			return contracts.MintRecord{ID: 1, Status: 1, Hash: [32]byte{1}}
		}
		return r
	})
	node := &scarce{of: ".checkMints", left: 1000}
	e.L.Ten.Mint = scarceMint{e.L.Ten.Mint, node}
	c.jump(t, 20*time.Second)
	watch(t, e)   // suspected
	node.left = 1 // record 0 and no more
	watch(t, e)
	c.jump(t, 20*time.Second)
	node.left = 0
	watch(t, e)
	if !slices.Contains(e.L.Alarms, loops.AlarmWatchdogFailure) || c.pauseKind() == 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
}

// deaf is a token whose record of one burn cannot be read while on is set.
type deaf struct {
	contracts.Token
	id uint64
	on *bool
}

func (d deaf) Burn(ctx context.Context, id uint64) (contracts.BurnRecord, bool, error) {
	if *d.on && id == d.id && calledBy(".checkSigned") {
		return contracts.BurnRecord{}, false, errors.New("unreadable")
	}
	return d.Token.Burn(ctx, id)
}

func (d deaf) BurnsFrom(ctx context.Context, id uint64, n int) ([]contracts.BurnRecord, error) {
	if *d.on && id <= d.id && d.id-id < uint64(n) && calledBy(".checkSigned") {
		return nil, errors.New("unreadable")
	}
	return d.Token.BurnsFrom(ctx, id, n)
}

func TestSignedItemUnreadForTenMinutesIsIncomplete(t *testing.T) {
	t.Parallel()
	c, e := manyBurns(t, 3, -1)
	c.judged(t, e)
	e.L.SetSignedPerRun(1) // the newest is burn 2: the older ones are walked
	on := true
	e.L.Ten.Token = deaf{e.L.Ten.Token, 0, &on}
	var ledger struct{ SignedRetry map[string]any }
	for range 20 {
		watch(t, e)
		if !e.L.WatchdogOK {
			t.Fatalf("after one failed read: %v %v", checksOf(t, e), e.L.Alarms)
		}
		e.report(t, "watchdog/ledger", &ledger)
		if len(ledger.SignedRetry) > 0 {
			break
		}
	}
	if len(ledger.SignedRetry) != 1 {
		t.Fatalf("%v", ledger.SignedRetry)
	}
	c.jump(t, 11*time.Minute)
	watch(t, e)
	if e.L.WatchdogOK {
		t.Fatal("complete with an item unread for 11 minutes")
	}
	on = false
	watch(t, e)
	if !e.L.WatchdogOK {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
}

// A record not answered keeps its age and alarms; the check only alarms, so signing goes on.
func TestRecordNotAnsweredKeepsItsAge(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	must(t, e.Store.RecordFact(store.CertRecord{Type: cert.Slashed, Key: "7", Hash: [32]byte{1},
		AtMs: e.L.Clock.Now().UnixMilli(), Targets: 1 << cert.TargetRegistry}))
	must(t, e.Store.SetCertSig(cert.Slashed, "7", [32]byte{1}, [65]byte{1}))
	node := &scarce{of: ".signedMissing", left: 1000}
	e.L.Ten.Registry = scarceRegistry{e.L.Ten.Registry, node}
	watch(t, e) // missing
	c.jump(t, 25*time.Hour)
	node.left = 0
	log := e.logged()
	watch(t, e)
	if c.pauseKind() != 0 || !e.L.WatchdogOK || !e.alarm(loops.AlarmRelayLag) ||
		!e.alarm(loops.AlarmWatchdogUnreadable) || !criticalLag(log.String(), "slashes") {
		t.Fatalf("%d %v %v", c.pauseKind(), e.L.WatchdogOK, e.L.Alarms)
	}
}

type scarceRegistry struct {
	contracts.Registry
	node *scarce
}

func (c scarceRegistry) CertDone(ctx context.Context, ty cert.Type, key string) (contracts.CertDone, error) {
	if err := c.node.read(); err != nil {
		return contracts.CertDone{}, err
	}
	return c.Registry.CertDone(ctx, ty, key)
}
