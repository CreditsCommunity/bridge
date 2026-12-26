package pipeline_test

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// mints signs n deposits' Mints by every relayer and collects them at node 0.
func (r *rig) mints(n int) []cert.Fact {
	r.t.Helper()
	var out []cert.Fact
	for i := range n {
		f := r.w.MintFact(r.w.Deposit(user(byte(i)), 100*usd, 0))
		r.sign(pipeline.Item{Fact: f}, seq(len(r.nodes))...)
		out = append(out, f)
	}
	r.nodes[0].collect()
	return out
}

// traced counts the calls of Mint that are in the air together; a call waits until want are, or for a second.
type traced struct {
	contracts.Mint
	mu             sync.Mutex
	now, peak, all int
	want           int
	full           chan struct{}
	outcome        func(key string) error
	// steps has "r" for each read before a mint (Mint's mismatch) and "s" for each mint
	steps string
}

func newTraced(want int) *traced { return &traced{want: want, full: make(chan struct{})} }

func (m *traced) Mismatch(ctx context.Context) (contracts.Mismatch, bool, error) {
	m.mu.Lock()
	m.steps += "r"
	inner := m.Mint
	m.mu.Unlock()
	return inner.Mismatch(ctx)
}

func (m *traced) run(ctx context.Context, f cert.Fact, sigs [][65]byte) error {
	m.mu.Lock()
	m.steps += "s"
	m.now++
	m.all++
	m.peak = max(m.peak, m.now)
	if m.now == m.want && m.full != nil {
		close(m.full)
		m.full = nil
	}
	// read under the lock: the hook of a later Ten sets it while calls are in the air
	full, outcome, inner := m.full, m.outcome, m.Mint
	m.mu.Unlock()
	if full != nil {
		select {
		case <-full:
		case <-time.After(time.Second):
		}
	}
	defer func() {
		m.mu.Lock()
		m.now--
		m.mu.Unlock()
	}()
	if outcome != nil {
		if err := outcome(f.Key()); err != nil {
			return err
		}
	}
	return inner.Mint(ctx, f, sigs)
}

type tracedMint struct{ *traced }

func (m tracedMint) Mismatch(ctx context.Context) (contracts.Mismatch, bool, error) {
	return m.traced.Mismatch(ctx)
}

func (m tracedMint) Mint(ctx context.Context, f cert.Fact, sigs [][65]byte) error {
	return m.traced.run(ctx, f, sigs)
}

func trace(n *node, want int) *traced {
	m := newTraced(want)
	n.hook = func(ten contracts.Ten) contracts.Ten {
		m.mu.Lock()
		m.Mint = ten.Mint
		m.mu.Unlock()
		ten.Mint = tracedMint{m}
		return ten
	}
	return m
}

func TestReadyCertificatesGoTogether(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	m := trace(n, 8)
	n.single = true // the calls counted are those of single certificates
	n.build()
	facts := r.mints(20)
	n.submit()
	if m.all != 20 || m.peak != 8 {
		t.Fatalf("%d calls, %d together", m.all, m.peak)
	}
	for _, f := range facts {
		if rec := n.state(cert.Mint, f.Key(), cert.TargetMint); rec.State != store.RelayDone || rec.Answer != "applied" {
			t.Fatalf("%s: %+v", f.Key(), rec)
		}
	}
}

func TestOneFailureDoesNotTouchTheOthers(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	m := trace(n, 8)
	n.single = true
	m.outcome = func(key string) error {
		switch key {
		case "3":
			return refused()
		case "5":
			return &credits.OutcomeUnknownError{InnerID: 16, Err: credits.ErrUnreachable}
		case "7":
			return errors.New("not sent")
		}
		return nil
	}
	n.build()
	facts := r.mints(10)
	err := n.p.SubmitStep(ctx)
	if !errors.Is(err, credits.ErrOutcomeUnknown) {
		t.Fatal(err)
	}
	for _, f := range facts {
		rec := n.state(cert.Mint, f.Key(), cert.TargetMint)
		var ok bool
		switch f.Key() {
		case "3":
			ok = rec.State == store.RelayPending && rec.Refusals == 1
		case "5":
			ok = rec.State == store.RelaySent && rec.Answer == "unknown"
		case "7":
			ok = rec.State == store.RelayPending && rec.Refusals == 0
		default:
			ok = rec.State == store.RelayDone && rec.Answer == "applied"
		}
		if !ok {
			t.Fatalf("%s: %+v", f.Key(), rec)
		}
	}
}

func TestStrictChannelsGoOneByOne(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	n.single = true
	var mu sync.Mutex
	var keys []string
	var now, peak int
	unknown := ""
	n.hook = func(ten contracts.Ten) contracts.Ten {
		inner := ten.Custody
		ten.Custody = custodyHook{inner, hooks{relay: func(ctx context.Context, s cert.Signed) (contracts.RelayResult, error) {
			mu.Lock()
			now++
			peak = max(peak, now)
			keys = append(keys, s.Fact.Key())
			lost := s.Fact.Key() == unknown
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			defer func() { mu.Lock(); now--; mu.Unlock() }()
			if lost {
				return contracts.RelayResult{}, &credits.OutcomeUnknownError{InnerID: 16, Err: credits.ErrUnreachable}
			}
			return inner.Relay(ctx, s)
		}}}
		return ten
	}
	n.build()
	facts := r.burns(3)
	for _, f := range facts {
		r.sign(burnItem(f), 0, 1, 2)
	}
	n.collect()
	// nothing follows one that the chain does not show
	unknown = facts[0].Key()
	n.submit()
	if fmt.Sprint(keys) != "["+unknown+"]" {
		t.Fatal(keys)
	}
	unknown = ""
	r.w.Advance(11 * time.Minute)
	n.submit()
	if len(keys) != 4 || peak != 1 || keys[1] != facts[0].Key() || keys[2] != facts[1].Key() || keys[3] != facts[2].Key() {
		t.Fatal(keys, peak)
	}
}

func TestNothingGoesWithASignerSet(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	n.build()
	facts := r.burns(1)
	set := pipeline.Item{Fact: r.w.SignerSetFact(1, seq(3), true)}
	r.sign(set, 0, 1, 2)
	r.sign(burnItem(facts[0]), 0, 1, 2)
	n.collect()
	n.submit()
	if r.relays(cert.SignerSet) == 0 || r.relays(cert.Burn) != 0 {
		t.Fatal(r.relays(cert.SignerSet), r.relays(cert.Burn))
	}
	n.submit()
	if r.relays(cert.Burn) != 1 {
		t.Fatal(r.relays(cert.Burn))
	}
}

// turnRig has n relayers, one mint signed and collected by each, and who sends it first.
func turnRig(t *testing.T, size int) (r *rig, f cert.Fact, order []int) {
	r = newRig(t, size, 0)
	for _, x := range r.nodes {
		x.turn = 15 * time.Second
		x.build()
	}
	f = r.mints(1)[0]
	for _, x := range r.nodes[1:] {
		x.collect()
	}
	members := make([]cert.Member, size)
	for i, id := range r.w.Identities {
		members[i] = cert.Member{Signer: id.Signer.Address()}
	}
	for d := range size {
		for i := range size {
			if pipeline.Distance(members, members[i].Signer, cert.Mint, f.Key(), cert.TargetMint, 0) == d {
				order = append(order, i)
			}
		}
	}
	if len(order) != size {
		t.Fatal(order)
	}
	return r, f, order
}

func TestFirstInTurnSendsAtOnce(t *testing.T) {
	t.Parallel()
	r, _, order := turnRig(t, 5)
	for _, i := range order[1:] {
		r.nodes[i].submit()
	}
	if r.relays(cert.Mint) != 0 {
		t.Fatal("one not in turn sent at once")
	}
	r.nodes[order[0]].submit()
	if r.relays(cert.Mint) != 1 {
		t.Fatal("the first did not send")
	}
	r.w.Advance(2 * time.Minute)
	for _, i := range order[1:] {
		r.nodes[i].submit()
	}
	if r.relays(cert.Mint) != 1 {
		t.Fatal("sent again what is done")
	}
}

func TestASilentFirstIsReplacedAfterOneTurn(t *testing.T) {
	t.Parallel()
	for _, d := range []int{1, 2, 3} {
		r, _, order := turnRig(t, 5)
		x := r.nodes[order[d]]
		x.submit()
		r.w.Advance(time.Duration(d)*15*time.Second - time.Millisecond)
		x.submit()
		if r.relays(cert.Mint) != 0 {
			t.Fatal(d, "before its turn")
		}
		r.w.Advance(time.Millisecond)
		x.submit()
		if r.relays(cert.Mint) != 1 {
			t.Fatal(d, "at its turn nothing was sent")
		}
	}
	// from distance 4 on: four turns and up to a minute
	r, _, order := turnRig(t, 7)
	x := r.nodes[order[6]]
	x.submit()
	r.w.Advance(60*time.Second - time.Millisecond)
	x.submit()
	if r.relays(cert.Mint) != 0 {
		t.Fatal("before four turns")
	}
	r.w.Advance(61 * time.Second)
	x.submit()
	if r.relays(cert.Mint) != 1 {
		t.Fatal("never sent")
	}
}

func TestTurnsDifferByKey(t *testing.T) {
	t.Parallel()
	r := newRig(t, 5, 0)
	var members []cert.Member
	for _, id := range r.w.Identities {
		members = append(members, cert.Member{Signer: id.Signer.Address()})
	}
	firsts := map[int]bool{}
	for k := range 40 {
		key := strconv.Itoa(16 * k) // the ids of a group share their turns
		var seen []int
		for i, m := range members {
			d := pipeline.Distance(members, m.Signer, cert.Mint, key, cert.TargetMint, 0)
			seen = append(seen, d)
			if d == 0 {
				firsts[i] = true
			}
			// after a refusal or a loss the start moves on by one
			if moved := pipeline.Distance(members, m.Signer, cert.Mint, key, cert.TargetMint, 1); moved != (d+4)%5 {
				t.Fatal(k, i, d, moved)
			}
		}
		for d := range 5 {
			n := 0
			for _, x := range seen {
				if x == d {
					n++
				}
			}
			if n != 1 {
				t.Fatal(k, seen)
			}
		}
	}
	if len(firsts) != 5 {
		t.Fatal("not every relayer is first of some certificate:", firsts)
	}
	// one that is not of the copy comes last
	if d := pipeline.Distance(members[1:], members[0].Signer, cert.Mint, "1", cert.TargetMint, 0); d != 4 {
		t.Fatal(d)
	}
}

func TestMaxInFlightOneIsTheOldOrder(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	n.inFlight = 1
	m := trace(n, 2)
	var mu sync.Mutex
	var keys []string
	m.outcome = func(key string) error {
		mu.Lock()
		keys = append(keys, key)
		mu.Unlock()
		return nil
	}
	m.full = nil
	n.single = true
	n.build()
	r.mints(5)
	burns := r.burns(2)
	for _, f := range burns {
		r.sign(burnItem(f), 0, 1, 2)
	}
	n.collect()
	n.submit()
	// one at a time, in Order: the burns first and both in the step, then the mints as first seen
	if m.peak != 1 || r.relays(cert.Burn) != 2 || fmt.Sprint(keys) != "[0 1 2 3 4]" || m.steps != "rsrsrsrsrs" {
		t.Fatal(m.peak, r.relays(cert.Burn), keys, m.steps)
	}
}

type heldWallet struct{ until time.Time }

func (w *heldWallet) Held() (time.Time, bool) { return w.until, !w.until.IsZero() }

// During a hold nothing is sent and nothing is recorded as sent; signing and collecting go on.
func TestAHeldWalletSendsNoCertificate(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	w := &heldWallet{until: time.Now().Add(time.Hour)}
	n.wallet = w
	n.build()
	f := r.mints(1)[0]
	n.submit()
	must(t, n.p.PostStep(ctx))
	if r.relays(cert.Mint) != 0 || n.state(cert.Mint, f.Key(), cert.TargetMint) != (store.RelayRec{}) {
		t.Fatal("sent during a hold")
	}
	w.until = time.Time{}
	n.submit()
	if r.relays(cert.Mint) != 1 {
		t.Fatal("not sent after the hold")
	}
}
