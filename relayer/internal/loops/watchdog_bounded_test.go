package loops_test

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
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
	*s.one++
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
	e.L.Ten.Token = countedToken{e.L.Ten.Token, &sent, 1 << 30}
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
