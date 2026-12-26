package pipeline_test

// Several certificates go in one call (spec 5.4, 7.10 "Groups", "After a batch").

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// calls counts the transactions of a method of a contract, of every identity: all of them and the refused ones.
func (r *rig) calls(target cert.Target, method string) (all, refused int) {
	for _, m := range r.w.Calls(0, r.w.NowMs()+1) {
		for c, n := range m {
			if c.Contract == target.String() && c.Method == method {
				all += n
				if c.Refused {
					refused += n
				}
			}
		}
	}
	return all, refused
}

// sent is how many transactions carried certificates of type ty to target, alone or in a batch.
func (r *rig) sent(target cert.Target, ty cert.Type) int {
	one, _ := r.calls(target, "relay "+ty.Name())
	many, _ := r.calls(target, "relayMany "+ty.Name())
	if ty == cert.Mint {
		one, _ = r.calls(target, "mint")
		many, _ = r.calls(target, "mintMany")
	}
	return one + many
}

func (r *rig) turns(d time.Duration) {
	for _, n := range r.nodes {
		n.turn = d
		n.build()
	}
}

// signAll has every relayer sign it and collect.
func (r *rig) signAll(items ...pipeline.Item) {
	r.t.Helper()
	for _, it := range items {
		r.sign(it, seq(len(r.nodes))...)
	}
	for _, n := range r.nodes {
		n.collect()
	}
}

func burnItems(facts []cert.Fact) (out []pipeline.Item) {
	for _, f := range facts {
		out = append(out, burnItem(f))
	}
	return out
}

func (r *rig) nextWithdrawal() uint64 {
	r.t.Helper()
	n, err := r.w.Custody(0).NextWithdrawalID(ctx)
	must(r.t, err)
	return n
}

func (r *rig) noAlarms() {
	r.t.Helper()
	for _, n := range r.nodes {
		if a := n.p.Alarms(); len(a) != 0 {
			r.t.Fatal(n.i, a)
		}
	}
}

// orders are n mint orders of 1 csUSDC to user(1), ids 0..n-1; the id bad has more than any order may.
func orders(t *testing.T, n, bad int) (out []cert.Fact) {
	t.Helper()
	for i := range n {
		net := usd
		if i == bad {
			net = 1_000_000_000 * usd
		}
		f, err := cert.NewMintOrder(uint64(i), user(1), net, 0, 0, 0)
		must(t, err)
		out = append(out, f)
	}
	return out
}

func orderItems(facts []cert.Fact) (out []pipeline.Item) {
	for _, f := range facts {
		out = append(out, pipeline.Item{Fact: f})
	}
	return out
}

func TestBurnsGoInBatches(t *testing.T) {
	t.Parallel()
	r := newRig(t, 7, 0)
	facts := append(r.burns(60), r.burns(60)...)
	r.turns(15 * time.Second)
	r.signAll(burnItems(facts)...)
	for round := 0; round < 40 && r.nextWithdrawal() < 120; round++ {
		for _, n := range r.nodes {
			n.submit()
		}
		r.w.Advance(5 * time.Second)
	}
	if next := r.nextWithdrawal(); next != 120 {
		t.Fatal("next", next)
	}
	if n := r.sent(cert.TargetCustody, cert.Burn); n > 20 {
		t.Fatal(n, "Burn calls")
	}
	r.noAlarms()
}

// Nothing waits to fill a batch: one burn goes alone, with relay, in its first turn; three go at once.
func TestNoWaitingForABatch(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, 3} {
		r := newRig(t, 5, 0)
		facts := r.burns(n)
		r.turns(15 * time.Second)
		r.signAll(burnItems(facts)...)
		for _, x := range r.nodes {
			x.submit()
		}
		if next := r.nextWithdrawal(); next != uint64(n) {
			t.Fatal(n, "next", next)
		}
		one, _ := r.calls(cert.TargetCustody, "relay Burn")
		many, _ := r.calls(cert.TargetCustody, "relayMany Burn")
		if want := min(n-1, 1); many != want || one != 1-want {
			t.Fatal(n, one, many)
		}
	}
}

// The ids of a group share their turns, and the group's turn starts when the first of them can be taken. What comes
// after everything ready was sent takes a new turn.
func TestGroupTurns(t *testing.T) {
	t.Parallel()
	members := make([]cert.Member, 7)
	for i := range members {
		members[i] = cert.Member{Signer: [20]byte{19: byte(i + 1)}}
	}
	for _, c := range []struct {
		ty     cert.Type
		target cert.Target
	}{{cert.Mint, cert.TargetMint}, {cert.MintOrder, cert.TargetToken}, {cert.Burn, cert.TargetCustody},
		{cert.ExchangeCredit, cert.TargetExchange}, {cert.ExchangeDebits, cert.TargetToken}} {
		differ := false
		for _, m := range members {
			d := func(key string) int { return pipeline.Distance(members, m.Signer, c.ty, key, c.target, 0) }
			if d("32") != d("47") || d("32") != d("40") {
				t.Fatal(c.ty.Name(), "one group, two turns")
			}
			for g := range 8 {
				differ = differ || d("32") != d(strconv.Itoa(48+16*g))
			}
		}
		if !differ {
			t.Fatal(c.ty.Name(), "every group has the same turns")
		}
	}

	r := newRig(t, 5, 0)
	r.turns(15 * time.Second)
	f := orders(t, 12, -1)
	r.signAll(orderItems(f[:10])...)
	var order []int
	signers := make([]cert.Member, 5)
	for i, id := range r.w.Identities {
		signers[i] = cert.Member{Signer: id.Signer.Address()}
	}
	for d := range 5 {
		for i := range 5 {
			if pipeline.Distance(signers, signers[i].Signer, cert.MintOrder, "0", cert.TargetToken, 0) == d {
				order = append(order, i)
			}
		}
	}
	first, second := r.nodes[order[0]], r.nodes[order[1]]
	second.submit()
	if r.sent(cert.TargetToken, cert.MintOrder) != 0 {
		t.Fatal("not in turn")
	}
	first.submit()
	if n, _ := r.calls(cert.TargetToken, "relayMany MintOrder"); n != 1 || !r.w.Credited(9) {
		t.Fatal(n, "the group goes in one call")
	}
	// later ones of the same group: everyone counts from now
	for range 3 {
		for _, x := range r.nodes {
			x.submit()
		}
		r.w.Advance(20 * time.Second)
	}
	before := r.sent(cert.TargetToken, cert.MintOrder)
	r.signAll(orderItems(f[10:])...)
	second.submit()
	if r.sent(cert.TargetToken, cert.MintOrder) != before {
		t.Fatal("the old turn of the group still counts")
	}
	first.submit()
	if !r.w.Credited(11) {
		t.Fatal("the first did not send")
	}
}

// One entry that Token refuses with `cap` fails the whole call: the others go alone in the round after.
func TestOneBadEntryDoesNotHoldTheOthers(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	r.signAll(orderItems(orders(t, 16, 5))...)
	n := r.nodes[0]
	n.submit()
	if all, refused := r.calls(cert.TargetToken, "relayMany MintOrder"); all != 1 || refused != 1 || r.w.Credited(0) {
		t.Fatal(all, refused)
	}
	n.submit()
	for i := range 16 {
		if r.w.Credited(uint64(i)) != (i != 5) {
			t.Fatal("order", i, r.w.Credited(uint64(i)))
		}
	}
	if all, refused := r.calls(cert.TargetToken, "relay MintOrder"); all != 16 || refused != 1 {
		t.Fatal("singles", all, refused)
	}
	// the bad one backs off and then goes alone
	n.submit()
	r.w.Advance(11 * time.Minute)
	n.submit()
	if all, _ := r.calls(cert.TargetToken, "relay MintOrder"); all != 17 {
		t.Fatal(all)
	}
	if rec := n.state(cert.MintOrder, "5", cert.TargetToken); rec.Refusals != 2 {
		t.Fatalf("%+v", rec)
	}
}

// manyHook replaces RelayMany of Custody or Token.
type manyHook func(ctx context.Context, ty cert.Type, list []cert.Signed,
	inner func() ([]contracts.EntryAnswer, error)) ([]contracts.EntryAnswer, error)

type custodyMany struct {
	contracts.Custody
	fn manyHook
}

func (h custodyMany) RelayMany(ctx context.Context, ty cert.Type, list []cert.Signed) ([]contracts.EntryAnswer, error) {
	return h.fn(ctx, ty, list, func() ([]contracts.EntryAnswer, error) { return h.Custody.RelayMany(ctx, ty, list) })
}

type tokenMany struct {
	contracts.Token
	fn manyHook
}

func (h tokenMany) RelayMany(ctx context.Context, ty cert.Type, list []cert.Signed) ([]contracts.EntryAnswer, error) {
	return h.fn(ctx, ty, list, func() ([]contracts.EntryAnswer, error) { return h.Token.RelayMany(ctx, ty, list) })
}

func (n *node) hookBurns(fn manyHook) {
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Custody = custodyMany{ten.Custody, fn}
		return ten
	}
}

// Two relayers send overlapping batches: all applied once, the second gets `done`, no error and no alarm.
func TestTwoBatchesOfTheSameBurns(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	r.signAll(burnItems(r.burns(10))...)
	a, b := r.nodes[0], r.nodes[1]
	var got []contracts.EntryAnswer
	b.hookBurns(func(_ context.Context, _ cert.Type, _ []cert.Signed,
		inner func() ([]contracts.EntryAnswer, error)) ([]contracts.EntryAnswer, error) {
		a.submit()
		out, err := inner()
		got = out
		return out, err
	})
	must(t, b.p.SubmitStep(ctx))
	if len(got) != 10 || got[0].Word != "done" || got[9].Word != "done" {
		t.Fatal(got)
	}
	if r.nextWithdrawal() != 10 || r.sent(cert.TargetCustody, cert.Burn) != 2 {
		t.Fatal(r.nextWithdrawal(), r.sent(cert.TargetCustody, cert.Burn))
	}
	for i := range 10 {
		for _, n := range []*node{a, b} {
			if rec := n.state(cert.Burn, strconv.Itoa(i), cert.TargetCustody); rec.State != store.RelayDone ||
				rec.Refusals != 0 {
				t.Fatalf("%d %d: %+v", n.i, i, rec)
			}
		}
	}
	r.noAlarms()
}

// A signer set reaches Custody while a batch is in flight: `signature`, and the certificates are sent again with the
// signatures of members of the new set.
func TestSignerSetWhileABatchIsInFlight(t *testing.T) {
	t.Parallel()
	r := newRig(t, 5, 0)
	facts := r.burns(5)
	for _, f := range facts {
		r.sign(burnItem(f), 0, 1, 2)
	}
	n := r.nodes[0]
	n.collect()
	var answers []string
	var sigs []int
	n.hookBurns(func(_ context.Context, _ cert.Type, list []cert.Signed,
		inner func() ([]contracts.EntryAnswer, error)) ([]contracts.EntryAnswer, error) {
		if len(sigs) == 0 {
			_, err := r.w.Custody(1).Relay(ctx, r.w.Sign(r.w.SignerSetFact(1, []int{0, 3, 4}, true), 0, 1, 2))
			must(t, err)
		}
		sigs = append(sigs, len(list[0].Sigs))
		out, err := inner()
		for _, a := range out {
			answers = append(answers, a.Word)
		}
		return out, err
	})
	n.run() // from distance 4 on a turn has a random part
	if len(answers) != 5 || answers[0] != "signature" || r.nextWithdrawal() != 0 {
		t.Fatal(answers)
	}
	for _, f := range facts {
		r.sign(burnItem(f), 3, 4)
	}
	n.collect()
	n.run()
	if r.nextWithdrawal() != 5 || len(sigs) != 2 || sigs[1] != 2 {
		t.Fatal(r.nextWithdrawal(), sigs, answers)
	}
}

// The words that send an entry back to the queue, and what each costs.
func TestAnswersOfABatch(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	r.signAll(orderItems(orders(t, 7, -1))...)
	n := r.nodes[0]
	words := []string{"applied", "done", "later", "order", "limit", "blocked", "signature"}
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Token = tokenMany{ten.Token, func(_ context.Context, _ cert.Type, list []cert.Signed,
			_ func() ([]contracts.EntryAnswer, error)) ([]contracts.EntryAnswer, error) {
			var out []contracts.EntryAnswer
			for _, s := range list {
				i, _ := strconv.Atoi(s.Fact.Key())
				out = append(out, contracts.EntryAnswer{Word: words[i]})
			}
			return out, nil
		}}
		return ten
	}
	n.submit()
	now := r.w.NowMs()
	for i, w := range words {
		rec := n.state(cert.MintOrder, strconv.Itoa(i), cert.TargetToken)
		var ok bool
		switch w {
		case "applied", "done": // wait to be read at depth
			ok = rec.State == store.RelayDone && !rec.Deep && rec.Answer == w
		case "later", "order": // go again when they can be taken
			ok = rec.State == store.RelayPending && rec.Refusals == 0 && rec.RetryAtMs == 0
		default: // paid for nothing: back off, and a new signature or set shortens the wait
			ok = rec.State == store.RelayPending && rec.Refusals == 1 && rec.RetryAtMs > now && rec.Answer == w
		}
		if !ok {
			t.Fatalf("%s: %+v", w, rec)
		}
	}
}

// An unknown outcome is up to 16 lost certificates: nothing goes again before getCertsDone was read, and a batch that
// landed is not sent twice.
func TestUnknownOutcomeOfABatch(t *testing.T) {
	t.Parallel()
	for _, lost := range []bool{false, true} {
		r := newRig(t, 3, 0)
		r.signAll(burnItems(r.burns(5))...)
		n := r.nodes[0]
		sends := 0
		r.w.SetFate(func(_ int, method string) sim.Fate {
			if method != "relayMany" {
				return sim.Fate{}
			}
			if sends++; sends > 1 {
				return sim.Fate{}
			}
			if lost {
				return sim.Fate{Kind: sim.Lose}
			}
			return sim.Fate{Kind: sim.LandUnknown}
		})
		n.submit()
		for i := range 5 {
			if rec := n.state(cert.Burn, strconv.Itoa(i), cert.TargetCustody); rec.State != store.RelaySent ||
				rec.Answer != "unknown" || rec.RetryAtMs <= r.w.NowMs() {
				t.Fatalf("%v %d: %+v", lost, i, rec)
			}
		}
		n.submit()
		if sends != 1 {
			t.Fatal(lost, "sent again at once")
		}
		r.w.Advance(11 * time.Minute)
		n.submit()
		if want := map[bool]int{false: 1, true: 2}[lost]; sends != want {
			t.Fatal(lost, "sends", sends)
		}
		if r.nextWithdrawal() != 5 {
			t.Fatal(lost, r.nextWithdrawal())
		}
	}
}

// The relayer dies after the states are stored and before the call leaves, or after it left and before the answer:
// nothing is applied twice and nothing is forgotten.
func TestCrashAroundABatch(t *testing.T) {
	t.Parallel()
	for _, sentFirst := range []bool{false, true} {
		r := newRig(t, 3, 0)
		n := r.nodes[0]
		n.inFlight = 1
		n.build()
		r.signAll(burnItems(r.burns(5))...)
		n.hookBurns(func(_ context.Context, _ cert.Type, list []cert.Signed,
			inner func() ([]contracts.EntryAnswer, error)) ([]contracts.EntryAnswer, error) {
			for _, s := range list {
				if rec := n.state(cert.Burn, s.Fact.Key(), cert.TargetCustody); rec.State != store.RelaySent {
					t.Errorf("%s not stored before the call: %+v", s.Fact.Key(), rec)
				}
			}
			if sentFirst {
				_, err := inner()
				must(t, err)
			}
			panic("died")
		})
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("no crash")
				}
			}()
			n.submit()
		}()
		n.hook = nil
		n.open()
		must(t, n.p.Restore(ctx))
		must(t, n.p.RecheckSent(ctx))
		n.collect()
		n.submit()
		if want := map[bool]uint64{false: 0, true: 5}[sentFirst]; r.nextWithdrawal() != want {
			t.Fatal(sentFirst, "at once", r.nextWithdrawal())
		}
		r.w.Advance(11 * time.Minute)
		n.submit()
		if r.nextWithdrawal() != 5 || r.sent(cert.TargetCustody, cert.Burn) != 1 {
			t.Fatal(sentFirst, r.nextWithdrawal(), r.sent(cert.TargetCustody, cert.Burn))
		}
	}
}

// With 64 relayers a burn takes 33 signatures and goes one a call; a mint takes 7, nine go in a call, and what is left
// of the 64 signatures goes to them, one more an entry in turn.
func TestSixtyFourRelayers(t *testing.T) {
	t.Parallel()
	// a genesis payload holds fewer than 64 founders: the set of 64 follows one of 30
	r := newRig(t, 30, 34)
	burns := r.burns(3)
	set := r.w.Sign(r.w.SignerSetFact(1, seq(64), false), seq(16)...)
	for _, c := range []contracts.Common{r.w.Custody(0), r.w.Mint(0)} {
		_, err := c.Relay(ctx, set)
		must(t, err)
	}
	for _, f := range burns {
		r.sign(burnItem(f), seq(33)...)
	}
	var mints []cert.Fact
	for i := range 12 {
		f := r.w.MintFact(r.w.Deposit(user(byte(i+2)), 100*usd, 0))
		r.sign(pipeline.Item{Fact: f}, seq(20)...)
		mints = append(mints, f)
	}
	n := r.nodes[0]
	n.collect()
	var mu sync.Mutex // two calls are made together
	var sigs [][]int
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Mint = batchSpy{ten.Mint, func(list []cert.Signed) {
			var c []int
			for _, s := range list {
				c = append(c, len(s.Sigs))
			}
			mu.Lock()
			defer mu.Unlock()
			sigs = append(sigs, c)
		}}
		return ten
	}
	// from distance 4 on a turn has a random part, drawn when an id can be taken
	for range 4 {
		n.submit()
		r.w.Advance(2 * time.Minute)
	}
	if r.nextWithdrawal() != 3 {
		t.Fatal(r.nextWithdrawal())
	}
	if all, _ := r.calls(cert.TargetCustody, "relay Burn"); all != 3 {
		t.Fatal(all, "single burns")
	}
	slices.SortFunc(sigs, func(a, b []int) int { return len(b) - len(a) })
	want := [][]int{{8, 7, 7, 7, 7, 7, 7, 7, 7}, {20, 20, 20}}
	if len(sigs) != 2 || !slices.Equal(sigs[0], want[0]) || !slices.Equal(sigs[1], want[1]) {
		t.Fatal(sigs)
	}
}

// mintInner is embedded under a name of its own: Mint is one of its methods.
type mintInner = contracts.Mint

type batchSpy struct {
	mintInner
	saw func([]cert.Signed)
}

func (m batchSpy) MintMany(ctx context.Context, list []cert.Signed) ([]contracts.EntryAnswer, error) {
	m.saw(list)
	return m.mintInner.MintMany(ctx, list)
}

// One relayer that only sends single calls among six that send batches.
func TestSingleCallerAmongBatchers(t *testing.T) {
	t.Parallel()
	r := newRig(t, 7, 0)
	facts := r.burns(40)
	r.turns(15 * time.Second)
	r.signAll(burnItems(facts)...)
	singles := 0
	for round := 0; round < 40 && r.nextWithdrawal() < 40; round++ {
		if next := r.nextWithdrawal(); round%2 == 1 && next < 40 {
			_, err := r.w.Custody(6).Relay(ctx, r.w.Sign(facts[next], 0, 1, 2, 3))
			must(t, err)
			singles++
		}
		for _, n := range r.nodes[:6] {
			n.submit()
		}
		r.w.Advance(5 * time.Second)
	}
	if r.nextWithdrawal() != 40 || singles == 0 {
		t.Fatal(r.nextWithdrawal(), singles)
	}
	for _, n := range r.nodes[:6] {
		if strings.Contains(n.logs.String(), "level=ERROR") {
			t.Fatal(n.logs.String())
		}
	}
	r.noAlarms()
}

// An error of a batch that never left is as that of a single call: the states go back.
func TestBatchNotSent(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	r.signAll(burnItems(r.burns(3))...)
	n := r.nodes[0]
	n.hookBurns(func(context.Context, cert.Type, []cert.Signed,
		func() ([]contracts.EntryAnswer, error)) ([]contracts.EntryAnswer, error) {
		return nil, errors.New("no node")
	})
	if err := n.p.SubmitStep(ctx); err == nil {
		t.Fatal("no error")
	}
	for i := range 3 {
		if rec := n.state(cert.Burn, strconv.Itoa(i), cert.TargetCustody); rec.State != store.RelayPending ||
			rec.RetryAtMs != 0 || rec.Refusals != 0 {
			t.Fatalf("%d: %+v", i, rec)
		}
	}
	n.hook = nil
	n.submit()
	if r.nextWithdrawal() != 3 {
		t.Fatal(r.nextWithdrawal())
	}
}

// An answer with fewer lines than entries says nothing about any of them: the outcome is unknown.
func TestShortAnswerOfABatch(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	r.signAll(burnItems(r.burns(3))...)
	n := r.nodes[0]
	n.hookBurns(func(_ context.Context, _ cert.Type, list []cert.Signed,
		_ func() ([]contracts.EntryAnswer, error)) ([]contracts.EntryAnswer, error) {
		for _, x := range list {
			if rec := n.state(cert.Burn, x.Fact.Key(), cert.TargetCustody); rec.State != store.RelaySent {
				t.Errorf("%s not stored before the call: %+v", x.Fact.Key(), rec)
			}
		}
		return []contracts.EntryAnswer{{Word: "applied"}}, nil
	})
	n.submit()
	for i := range 3 {
		if rec := n.state(cert.Burn, strconv.Itoa(i), cert.TargetCustody); rec.State != store.RelaySent ||
			rec.Answer != "unknown" {
			t.Fatalf("%d: %+v", i, rec)
		}
	}
}

// A group has one turn: what gets its signatures while the turn runs goes with the rest when it comes.
func TestALaterCertificateSharesTheTurnOfItsGroup(t *testing.T) {
	t.Parallel()
	r := newRig(t, 5, 0)
	r.turns(15 * time.Second)
	members := make([]cert.Member, 5)
	for i, id := range r.w.Identities {
		members[i] = cert.Member{Signer: id.Signer.Address()}
	}
	var second *node
	for i, m := range members {
		if pipeline.Distance(members, m.Signer, cert.MintOrder, "0", cert.TargetToken, 0) == 1 {
			second = r.nodes[i]
		}
	}
	f := orders(t, 7, -1)
	r.signAll(orderItems(f[:6])...)
	second.submit()
	r.w.Advance(10 * time.Second)
	r.signAll(orderItems(f[6:])...)
	second.submit()
	if r.sent(cert.TargetToken, cert.MintOrder) != 0 {
		t.Fatal("not in turn")
	}
	r.w.Advance(5 * time.Second)
	second.submit()
	if n := r.sent(cert.TargetToken, cert.MintOrder); n != 1 || !r.w.Credited(6) {
		t.Fatal(n, "the group goes in one call")
	}
}

// cuttingMint ends the step when Mint is asked what it has.
type cuttingMint struct {
	mintInner
	cut func()
}

func (m cuttingMint) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	m.cut()
	return m.mintInner.CertsDone(ctx, t, keys)
}

// Under a lasting backlog no step reads the whole queue, so a turn of a group is still known long after it passed. What
// joins the group then takes a turn of its own: else every relayer that saw the group would send it at once.
func TestALateJoinerUnderABacklogTakesANewTurn(t *testing.T) {
	t.Parallel()
	r := newRig(t, 5, 0)
	r.turns(15 * time.Second)
	members := make([]cert.Member, 5)
	for i, id := range r.w.Identities {
		members[i] = cert.Member{Signer: id.Signer.Address()}
	}
	at := map[int]*node{}
	for i, m := range members {
		at[pipeline.Distance(members, m.Signer, cert.MintOrder, "0", cert.TargetToken, 0)] = r.nodes[i]
	}
	first, second := at[0], at[1]
	f := orders(t, 7, -1)
	r.signAll(orderItems(f[:6])...)
	// two mints short of signatures, behind the orders in the queue
	var short []pipeline.Item
	for i := range 2 {
		short = append(short, pipeline.Item{Fact: r.w.MintFact(r.w.Deposit(user(byte(i+2)), 100*usd, 0))})
		r.sign(short[i], second.i)
	}
	var cancel context.CancelFunc
	cuts := 0
	second.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Mint = cuttingMint{ten.Mint, func() {
			if cancel != nil {
				cuts++
				cancel()
			}
		}}
		return ten
	}
	step := func() {
		var short context.Context
		short, cancel = context.WithCancel(ctx)
		_ = second.p.SubmitStep(short)
		cancel()
		cancel = nil
	}
	step() // its turn for the group is drawn
	first.submit()
	for range 3 {
		r.w.Advance(20 * time.Second)
		step()
	}
	if cuts < 4 {
		t.Fatal("the steps were not cut", cuts)
	}
	before := r.sent(cert.TargetToken, cert.MintOrder)
	if before != 1 {
		t.Fatal(before)
	}
	r.signAll(orderItems(f[6:])...)
	second.submit()
	if r.sent(cert.TargetToken, cert.MintOrder) != before {
		t.Fatal("sent without waiting for its turn")
	}
	first.submit()
	second.submit()
	r.w.Advance(20 * time.Second)
	second.submit()
	if n := r.sent(cert.TargetToken, cert.MintOrder); n != 2 || !r.w.Credited(6) {
		t.Fatal(n, "calls")
	}
}
