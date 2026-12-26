package loops_test

import (
	"context"
	"errors"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// The honest situations applied-differs must not fail in, what it keeps between runs, and what it reads.

// tap sees every read the check makes, before it is answered, and may answer part of them itself.
type tap struct {
	before func(read string)
	reads  map[string]int
	// lie changes Token's end of mintOrders; unseen hides Rewards' parts; closed answers stale for every Payout.
	lie, unseen, closed bool
	// equal makes Exchange's end of payouts Rewards'. ghost 1 is Rewards with a part 0:1 of a block that will be
	// replaced, shown and counted at its end; ghost 2 is Rewards after it: the part neither shown nor counted at the
	// end, while the epoch still counts it.
	equal bool
	ghost int
	w     *sim.World
	// altered flips the hash getApplied gives for an id; forged makes a target's sum of a channel the source's; gone
	// hides an order of Mint and goneCredit a credit of Token, as records they no longer keep.
	altered    map[uint64]bool
	forged     string
	gone       map[uint64]bool
	goneCredit map[uint64]bool
	// broken fails every reading of Token's ends.
	broken bool
	// dropped makes getApplied no longer hold an id. copySalt, when not 0, gives Token's copy a member of its own, and
	// copyBroken fails Exchange's copy.
	dropped    map[uint64]bool
	copySalt   byte
	copyBroken bool
}

// hashes is a getApplied answer as the tap gives it.
func (t *tap) hashes(id uint64, out []contracts.AppliedHash) []contracts.AppliedHash {
	out = slices.Clone(out)
	for i := range out {
		if t.dropped[id+uint64(i)] {
			out[i] = contracts.AppliedHash{}
		}
		if out[i].Held && t.altered[id+uint64(i)] {
			out[i].Hash[0]++
		}
	}
	return out
}

// forge gives a target's ends with the sum of its source for the channel forged.
func (t *tap) forge(ends []contracts.ChannelEnd, from func(context.Context) ([]contracts.ChannelEnd, error),
	ctx context.Context) ([]contracts.ChannelEnd, error) {
	src, err := from(ctx)
	if err != nil {
		return nil, err
	}
	ends = slices.Clone(ends)
	for _, s := range src {
		for i := range ends {
			if s.Channel == t.forged && s.Role == "source" && ends[i].Channel == t.forged && ends[i].Role == "target" {
				ends[i].Acc = s.Acc
			}
		}
	}
	return ends, nil
}

func (t *tap) read(name string) {
	if t.reads == nil {
		t.reads = map[string]int{}
	}
	t.reads[name]++
	if t.before != nil {
		t.before(name)
	}
}

func (t *tap) total() (n int) {
	for _, x := range t.reads {
		n += x
	}
	return n
}

// install puts the tap between e's watchdog and the four contracts the check reads more of than the others.
func (t *tap) install(e *env) {
	ten := &e.L.Ten
	ten.Token, ten.Mint = tapToken{ten.Token, t}, tapMint{ten.Mint, t}
	ten.Exchange, ten.Rewards = tapExchange{ten.Exchange, t}, tapRewards{ten.Rewards, t}
}

type tapToken struct {
	contracts.Token
	t *tap
}

func (x tapToken) Channels(ctx context.Context) ([]contracts.ChannelEnd, error) {
	x.t.read("Token.Channels")
	if x.t.broken {
		return nil, errors.New("the node does not answer")
	}
	out, err := x.Token.Channels(ctx)
	if x.t.forged == "mintOrders" && err == nil {
		return x.t.forge(out, x.t.w.Mint(0).Channels, ctx)
	}
	if x.t.lie {
		out = slices.Clone(out)
		for i := range out {
			if out[i].Channel == "mintOrders" {
				out[i].Acc[0]++
			}
		}
	}
	return out, err
}

func (x tapToken) CopySet(ctx context.Context, n int64) (contracts.CopySet, error) {
	x.t.read("Token.CopySet")
	out, err := x.Token.CopySet(ctx, n)
	if x.t.copySalt != 0 && len(out.Members) > 0 {
		out.Members = slices.Clone(out.Members)
		out.Members[0].EvmWallet[0] ^= x.t.copySalt
	}
	return out, err
}

func (x tapToken) OrdersApplied(ctx context.Context) (contracts.Window, error) {
	x.t.read("Token.OrdersApplied")
	return x.Token.OrdersApplied(ctx)
}

func (x tapToken) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	x.t.read("Token.CertsDone")
	return x.Token.CertsDone(ctx, t, keys)
}

func (x tapToken) CreditsFrom(ctx context.Context, id uint64, n int) ([]contracts.CreditRecord, error) {
	x.t.read("Token.CreditsFrom")
	out, err := x.Token.CreditsFrom(ctx, id, n)
	return slices.DeleteFunc(out, func(c contracts.CreditRecord) bool { return x.t.goneCredit[c.ID] }), err
}

func (x tapToken) Credit(ctx context.Context, id uint64) (contracts.CreditRecord, bool, error) {
	x.t.read("Token.Credit")
	if x.t.goneCredit[id] {
		return contracts.CreditRecord{}, false, nil
	}
	return x.Token.Credit(ctx, id)
}

// tappedMint is contracts.Mint under a name its method Mint does not hide.
type tappedMint = contracts.Mint

type tapMint struct {
	tappedMint
	t *tap
}

func (x tapMint) Channels(ctx context.Context) ([]contracts.ChannelEnd, error) {
	x.t.read("Mint.Channels")
	return x.tappedMint.Channels(ctx)
}

func (x tapMint) CopySet(ctx context.Context, n int64) (contracts.CopySet, error) {
	x.t.read("Mint.CopySet")
	return x.tappedMint.CopySet(ctx, n)
}

func (x tapMint) Window(ctx context.Context) (contracts.Window, error) {
	x.t.read("Mint.Window")
	return x.tappedMint.Window(ctx)
}

func (x tapMint) OrdersFrom(ctx context.Context, id uint64, n int) ([]contracts.OrderRecord, error) {
	x.t.read("Mint.OrdersFrom")
	out, err := x.tappedMint.OrdersFrom(ctx, id, n)
	return slices.DeleteFunc(out, func(o contracts.OrderRecord) bool { return x.t.gone[o.DepositID] }), err
}

func (x tapMint) Order(ctx context.Context, id uint64) (contracts.OrderRecord, bool, error) {
	x.t.read("Mint.Order")
	if x.t.gone[id] {
		return contracts.OrderRecord{}, false, nil
	}
	return x.tappedMint.Order(ctx, id)
}

func (x tapToken) Applied(ctx context.Context, id uint64, n int) ([]contracts.AppliedHash, error) {
	x.t.read("Token.Applied")
	out, err := x.Token.Applied(ctx, id, n)
	return x.t.hashes(id, out), err
}

func (x tapExchange) Applied(ctx context.Context, id uint64, n int) ([]contracts.AppliedHash, error) {
	x.t.read("Exchange.Applied")
	out, err := x.Exchange.Applied(ctx, id, n)
	return x.t.hashes(id, out), err
}

type tapExchange struct {
	contracts.Exchange
	t *tap
}

func (x tapExchange) Channels(ctx context.Context) ([]contracts.ChannelEnd, error) {
	x.t.read("Exchange.Channels")
	out, err := x.Exchange.Channels(ctx)
	if x.t.forged == "credits" && err == nil {
		return x.t.forge(out, x.t.w.Token(0).Channels, ctx)
	}
	if x.t.equal && err == nil {
		from, ferr := x.t.w.Rewards(0).Channels(ctx)
		if ferr != nil {
			return nil, ferr
		}
		out = slices.Clone(out)
		for _, src := range from {
			for i := range out {
				if src.Channel == "payouts" && out[i].Channel == "payouts" {
					out[i].Counter, out[i].Acc = src.Counter, src.Acc
				}
			}
		}
	}
	return out, err
}

func (x tapExchange) CopySet(ctx context.Context, n int64) (contracts.CopySet, error) {
	x.t.read("Exchange.CopySet")
	if x.t.copyBroken {
		return contracts.CopySet{}, errors.New("the node does not answer")
	}
	return x.Exchange.CopySet(ctx, n)
}

func (x tapExchange) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	x.t.read("Exchange.CertsDone")
	out, err := x.Exchange.CertsDone(ctx, t, keys)
	if x.t.closed && t == cert.Payout {
		for i := range out {
			out[i] = contracts.CertDone{State: "stale"}
		}
	}
	return out, err
}

type tapRewards struct {
	contracts.Rewards
	t *tap
}

func (x tapRewards) Channels(ctx context.Context) ([]contracts.ChannelEnd, error) {
	x.t.read("Rewards.Channels")
	out, err := x.Rewards.Channels(ctx)
	if x.t.ghost != 1 || err != nil {
		return out, err
	}
	payload, ok, err := alterRewards{x.Rewards}.Payout(ctx, 0, 0)
	if !ok || err != nil {
		return out, err
	}
	rows, err := payoutShares(payload)
	if err != nil {
		return nil, err
	}
	f, err := cert.NewPayout(0, 1, rows)
	if err != nil {
		return nil, err
	}
	hash := f.StructHash(x.t.w.Bridge())
	out = slices.Clone(out)
	for i := range out {
		if out[i].Channel == "payouts" {
			sum := new(big.Int).SetBytes(out[i].Acc[:])
			sum.Add(sum, new(big.Int).SetBytes(crypto.Keccak256(crypto.Keccak256([]byte("payouts")),
				crypto.Keccak256([]byte(f.Key())), hash[:])))
			sum.SetBit(sum, 256, 0).FillBytes(out[i].Acc[:])
			out[i].Counter++
		}
	}
	return out, nil
}

func (x tapRewards) Accounting(ctx context.Context, ep uint64) (contracts.Accounting, error) {
	x.t.read("Rewards.Accounting")
	out, err := x.Rewards.Accounting(ctx, ep)
	if x.t.ghost > 0 && out.Parts > 0 {
		out.Parts++
	}
	return out, err
}

func (x tapRewards) Payout(ctx context.Context, ep uint64, n uint32) (string, bool, error) {
	x.t.read("Rewards.Payout")
	if x.t.unseen {
		return "", false, nil
	}
	if x.t.ghost > 0 && n == 1 {
		if x.t.ghost == 2 {
			return "", false, nil
		}
		return alterRewards{x.Rewards}.Payout(ctx, ep, 0)
	}
	return x.Rewards.Payout(ctx, ep, n)
}

// run is one run of the watchdog of e, 20 s after the last: no applied difference may fail in it, and none may be
// suspected unless suspected is true. It returns whether the run was complete with nothing failed.
func (c *cluster) appliedRun(t *testing.T, e *env, suspected bool) (clean bool, err error) {
	t.Helper()
	c.jump(t, 20*time.Second)
	must(t, e.L.Refresh(ctx))
	// the genesis time comes from the genesis command
	e.L.View.Genesis = &cert.GenesisValues{T0: uint64(genesisT0(t, e.W))}
	found, err := loops.RunWatchdog(ctx, e.L)
	for _, f := range found {
		t.Fatalf("failed %s: %v", f.Check, f.Details)
	}
	if !suspected && err != nil && strings.Contains(err.Error(), "applied-differs") {
		t.Fatal("suspected:", err)
	}
	return err == nil, err
}

// honestWork is a world with records on their way at both ends and gaps in the ids of both targets, and the things
// that can happen between two reads: orders issued and applied, credits made and applied, the next set reaching the
// copies one by one.
type honestWork struct {
	c       *cluster
	t       *testing.T
	spare   []uint64 // deposits not yet minted
	orders  []contracts.OrderRecord
	credits []uint64
	set     cert.Signed
	copies  []contracts.Common
	did     int
	made    int // credits, each wallet's eight at most
}

func newHonestWork(t *testing.T) (*honestWork, *env) {
	t.Helper()
	c, e := started(t)
	w := &honestWork{c: c, t: t}
	big := c.W.Deposit(user(9), 5000*usd, 0)
	c.finalize()
	w.relay(c.mintAll(t, c.mintSigned([]uint64{big}, 0, 1), []uint64{big})[big])
	// an ask smaller than a credit: the first is filled in part, the rest buy nothing
	seller := wallet(1)
	c.W.SetBalance(seller, 100*cs)
	if _, err := c.W.Ask(seller, 10*cs, 100_000); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
	// wallets that convert: one has 8 open credits at most
	for n := range 12 {
		id := c.W.Deposit(user(byte(20+n)), 50*usd, 0)
		c.finalize()
		w.relay(c.mintAll(t, c.mintSigned([]uint64{id}, 0, 1), []uint64{id})[id])
	}
	w.spare = c.deposited(200)
	for range 6 {
		w.issue()
	}
	for range 4 {
		w.convert()
	}
	// gaps: the second and fourth of each
	for _, i := range []int{3, 1} {
		w.relay(w.orders[i])
		w.orders = slices.Delete(w.orders, i, i+1)
		w.apply(w.credits[i])
		w.credits = slices.Delete(w.credits, i, i+1)
	}
	w.set = c.W.Sign(c.W.SignerSetFact(1, []int{0, 1, 2}, false), 0, 1)
	x := c.W.Ten(0)
	w.copies = []contracts.Common{x.Token, x.Mint, x.Custody, x.Bonds, x.Exchange, x.Attest, x.Tally, x.Rewards,
		x.Gov}
	return w, e
}

func (w *honestWork) issue() {
	id := w.spare[0]
	w.spare = w.spare[1:]
	w.orders = append(w.orders, w.c.mintAll(w.t, w.c.mintSigned([]uint64{id}, 0, 1), []uint64{id})[id])
}

func (w *honestWork) relay(o contracts.OrderRecord) {
	w.c.relayOrders(w.t, []contracts.OrderRecord{o}, 0, 1)
}

func (w *honestWork) convert() {
	payer := user(byte(20 + w.made%12))
	w.made++
	id, err := w.c.W.ToExchange(payer, 2*usd, 0)
	if err != nil {
		w.t.Fatal(err, w.c.W.LastRefusal())
	}
	w.credits = append(w.credits, id)
}

func (w *honestWork) apply(id uint64) {
	r, ok, err := w.c.W.Token(0).Credit(ctx, id)
	must(w.t, err)
	if !ok {
		w.t.Fatal("no credit", id)
	}
	if _, err := w.c.W.Exchange(0).Relay(ctx, w.c.W.Sign(r.Fact(), 0, 1)); err != nil {
		w.t.Fatal(err, w.c.W.LastRefusal())
	}
}

// next is the i-th thing that happens.
func (w *honestWork) next() {
	switch w.did++; w.did % 5 {
	case 0:
		w.issue()
	case 1:
		// the newest first, which leaves a gap below it
		if n := len(w.orders); n > 0 {
			w.relay(w.orders[n-1])
			w.orders = w.orders[:n-1]
		}
	case 2:
		w.convert()
		if len(w.credits) > 6 {
			w.apply(w.credits[0])
			w.credits = w.credits[1:]
		}
	case 3:
		if n := len(w.credits); n > 0 {
			w.apply(w.credits[n-1])
			w.credits = w.credits[:n-1]
		}
	case 4:
		if len(w.copies) > 0 {
			if _, err := w.copies[0].Relay(ctx, w.set); err != nil {
				w.t.Fatal(err, w.c.W.LastRefusal())
			}
			w.copies = w.copies[1:]
		}
	}
}

func TestHonestBacklogDoesNotFail(t *testing.T) {
	t.Parallel()
	w, e := newHonestWork(t)
	tp := &tap{}
	tp.install(e)
	for range 4 {
		if clean, err := w.c.appliedRun(t, e, false); !clean {
			t.Fatal("not complete:", err)
		}
		deepen(w.c.W)
	}
}

// One thing happens before the k-th read of a run, for every k: a block between any two reads.
func TestAThingBetweenAnyTwoReadsDoesNotFail(t *testing.T) {
	t.Parallel()
	w, e := newHonestWork(t)
	tp := &tap{}
	tp.install(e)
	_, err := w.c.appliedRun(t, e, false)
	must(t, err)
	reads := tp.total()
	for k := 1; k <= reads+2; k++ {
		n := 0
		tp.before = func(string) {
			if n++; n == k {
				w.next()
			}
		}
		if clean, err := w.c.appliedRun(t, e, false); !clean {
			t.Fatalf("one thing before read %d: %v", k, err)
		}
	}
}

// A record is issued and applied between two reads, while an older one waits: reading the source first would find the
// counts equal and the sums not.
func TestIssuedAndAppliedBetweenTwoReadsDoesNotFail(t *testing.T) {
	t.Parallel()
	w, e := newHonestWork(t)
	tp := &tap{}
	tp.install(e)
	_, err := w.c.appliedRun(t, e, false)
	must(t, err)
	reads := tp.total()
	for name, both := range map[string]func(){
		"order": func() {
			w.issue()
			w.relay(w.orders[len(w.orders)-1])
			w.orders = w.orders[:len(w.orders)-1]
		},
		"credit": func() {
			w.convert()
			w.apply(w.credits[len(w.credits)-1])
			w.credits = w.credits[:len(w.credits)-1]
		},
	} {
		for k := 1; k <= reads; k++ {
			n := 0
			tp.before = func(string) {
				if n++; n == k {
					both()
				}
			}
			if clean, err := w.c.appliedRun(t, e, false); !clean {
				t.Fatalf("an %s before read %d: %v", name, k, err)
			}
		}
	}
}

// Something happens before every read: no run need be complete, none fails or suspects, and the first quiet one passes.
func TestThingsBetweenEveryTwoReadsDoNotFail(t *testing.T) {
	t.Parallel()
	w, e := newHonestWork(t)
	tp := &tap{before: func(string) { w.next() }}
	tp.install(e)
	for range 4 {
		w.c.appliedRun(t, e, false)
	}
	tp.before = nil
	if clean, err := w.c.appliedRun(t, e, false); !clean {
		t.Fatal(err)
	}
	if w.did < 30 {
		t.Fatal("little happened", w.did)
	}
}

// paidEpoch is epoch 0 closed with one Payout part on its way, and relayer 2 with a tap.
func paidEpoch(t *testing.T) (*cluster, *env, *tap) {
	t.Helper()
	c := closed(t)
	tp := &tap{}
	tp.install(c.Envs[2])
	return c, c.Envs[2], tp
}

func (c *cluster) payPart(t *testing.T) {
	t.Helper()
	p, ok, err := c.W.Rewards(0).Payout(ctx, 0, 0)
	must(t, err)
	if !ok {
		t.Fatal("no part")
	}
	rows, err := payoutShares(p)
	must(t, err)
	f, err := cert.NewPayout(0, 0, rows)
	must(t, err)
	if _, err := c.W.Exchange(0).Relay(ctx, c.W.Sign(f, 0, 1)); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
}

func payoutShares(payload string) (out []cert.Share, err error) {
	for _, row := range strings.Split(payload, ",") {
		w, a, _ := strings.Cut(row, ":")
		wallet, err := base58.Decode(w)
		if err != nil {
			return nil, err
		}
		ppb, err := strconv.ParseUint(a, 10, 64)
		if err != nil {
			return nil, err
		}
		out = append(out, cert.Share{Wallet: [32]byte(wallet), Ppb: ppb})
	}
	return out, nil
}

// payoutRun is an appliedRun; it says whether a part could not be verified.
func (c *cluster) payoutRun(t *testing.T, e *env) (unverified bool) {
	t.Helper()
	c.appliedRun(t, e, false)
	return slices.Contains(e.L.Alarms, loops.AlarmPayoutsUnverified)
}

func TestHonestPayoutDoesNotFail(t *testing.T) {
	t.Parallel()
	for name, k := range map[string]int{"on its way": 0, "before the target": 1, "after the target": 2,
		"after the source": 3, "after the part": 6, "before the source again": 8} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, e, tp := paidEpoch(t)
			n := 0
			tp.before = func(read string) {
				if strings.HasPrefix(read, "Rewards") || read == "Exchange.Channels" || read == "Exchange.CertsDone" {
					if n++; n == k {
						c.payPart(t)
					}
				}
			}
			for range 3 {
				if c.payoutRun(t, e) {
					t.Fatal("unverified")
				}
				deepen(c.W)
			}
		})
	}
}

// A part this relayer never saw alarms and stops nothing; one it saw is kept when Rewards no longer shows it, and one
// of an epoch Exchange closed, its record there and showing no part, is still on its way.
func TestUndeliveredPayout(t *testing.T) {
	t.Parallel()
	c, e, tp := paidEpoch(t)
	tp.unseen = true
	for range 2 {
		clean, err := c.appliedRun(t, e, false)
		if !clean || !e.alarm(loops.AlarmPayoutsUnverified) {
			t.Fatal(err, e.L.Alarms)
		}
		deepen(c.W)
	}
	tp.unseen = false
	for range 2 {
		if c.payoutRun(t, e) {
			t.Fatal("seen, and still unverified")
		}
		deepen(c.W)
	}
	tp.unseen = true
	e.restart()
	tp.install(e)
	if c.payoutRun(t, e) {
		t.Fatal("the term was not kept")
	}
	// with the record of the epoch gone nobody can say whether it was paid: unknown, never on its way
	tp.closed = true
	if !c.payoutRun(t, e) {
		t.Fatal("closed with no record, and still known")
	}
}

// A relayer that never ran judges a long history in its first run.
func TestNewRelayerJudgesAtOnce(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.jump(t, time.Hour)
	c.view(t, cert.VaultValues{}, c.W.Mint(0))
	c.applies(t, 300)
	for range 40 {
		id, err := c.W.ToExchange(user(9), 2*usd, 0)
		if err != nil {
			break // a wallet has 8 open credits at most
		}
		r, _, err := c.W.Token(0).Credit(ctx, id)
		must(t, err)
		if id%2 == 0 {
			_, err = c.W.Exchange(0).Relay(ctx, c.W.Sign(r.Fact(), 0, 1))
			must(t, err)
		}
	}
	ids := c.deposited(3)
	c.mintAll(t, c.mintSigned(ids, 0, 1), ids)
	e := c.Envs[2]
	e.L.Cfg.Polygon.ChainID = c.W.ChainID()
	c.jump(t, 20*time.Second)
	watch(t, e)
	if _, err := loops.RunWatchdog(ctx, e.L); err != nil && strings.Contains(err.Error(), "applied") {
		t.Fatal(err)
	}
}

// Over 1,024 orders wait with Token paused: the oldest have left Mint and are taken from the archive. Without them the
// run is not complete, and fails nothing.
func TestOrdersBeyondWhatMintKeeps(t *testing.T) {
	t.Parallel()
	c, e := started(t)
	c.applies(t, 2)
	must(t, c.W.Token(0).PauseCall(ctx, "test"))
	ids := c.deposited(1100)
	orders := c.mintAll(t, c.mintSigned(ids, 0, 1), ids)
	without := &orderHistory{orders: map[uint64]contracts.OrderRecord{}}
	e.L.Records = without
	applied := func() string {
		c.jump(t, 20*time.Second)
		must(t, e.L.Refresh(ctx))
		e.L.SetCheckHook(func(name string) (bool, []loops.Failure, error) { return name != "applied", nil, nil })
		found, err := loops.RunWatchdog(ctx, e.L)
		if len(found) != 0 {
			t.Fatal(found)
		}
		if err == nil {
			return ""
		}
		return err.Error()
	}
	if got := applied(); !strings.Contains(got, "mintOrders") || strings.Contains(got, "applied-differs") {
		t.Fatal("without the evicted orders:", got)
	}
	without.orders = orders
	if got := applied(); got != "" {
		t.Fatal(got)
	}
}

// What a replaced block held is not carried over: the suspicion starts again, and goes when the record is gone.
func TestReplacedBlockStartsTheSuspicionAgain(t *testing.T) {
	t.Parallel()
	for name, gone := range map[string]bool{"gone": true, "still there": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, e := started(t)
			c.applies(t, 2)
			tp := &tap{lie: true}
			tp.install(e)
			if _, err := c.appliedRun(t, e, true); err == nil || !strings.Contains(err.Error(), "applied-differs") {
				t.Fatal(err)
			}
			c.W.ReplaceCreditsBlock(e.L.Health.Head)
			tp.lie = !gone
			// a depth later, but of the old sight: nothing fails yet. The store is not primed again, which would
			// hide the replacement
			deepen(c.W)
			must(t, e.L.Refresh(ctx))
			found, err := loops.RunWatchdog(ctx, e.L)
			if len(found) != 0 || e.L.Health.LastUncertain == 0 {
				t.Fatal(found, e.L.Health)
			}
			if gone {
				if err != nil && strings.Contains(err.Error(), "applied") {
					t.Fatal(err)
				}
				deepen(c.W)
				c.appliedRun(t, e, false)
				return
			}
			if err == nil || !strings.Contains(err.Error(), "applied-differs") {
				t.Fatal(err)
			}
			if w := c.honest(t, e, 6); !w.seen[appliedFailure] {
				t.Fatal(w.seen, w.err)
			}
		})
	}
}

// A restart while the difference is only suspected forgets nothing.
func TestRestartWhileSuspectedStillFails(t *testing.T) {
	t.Parallel()
	c, e := started(t)
	c.falseOrder(t)
	if w := c.honest(t, e, 1); w.seen[appliedFailure] || w.err == nil {
		t.Fatal("not only suspected:", w.seen, w.err)
	}
	e.restart()
	if w := c.honest(t, e, 2); !w.seen[appliedFailure] {
		t.Fatal(w.seen, w.err)
	}
}

// The operator accepts exactly the difference found: traffic does not change it, a second false record does.
func TestAcceptedDifferenceAndASecondOne(t *testing.T) {
	t.Parallel()
	c, e := started(t)
	c.falseOrder(t)
	c.honest(t, e, 1)
	i, err := loops.FindIncident(e.L, "applied-differs", 1)
	must(t, err)
	if i.Blocked == "" || loops.AcceptIncident(e.L, i, "x") == nil {
		t.Fatal("accepted while only suspected")
	}
	c.honest(t, e, 4)
	accept(t, e, "applied-differs", 1)
	c.applies(t, 2)
	ids := c.deposited(2)
	c.mintAll(t, c.mintSigned(ids, 0, 1), ids)
	w := c.honest(t, e, 4)
	if w.seen[appliedFailure] || w.err != nil {
		t.Fatal(w.seen, w.err)
	}
	c.jump(t, 20*time.Second)
	if watch(t, e); !e.L.WatchdogOK || !e.alarm(loops.AlarmIncidentAccepted) {
		t.Fatal(e.L.WatchdogOK, e.L.Alarms)
	}
	c.falseOrder(t)
	if w = c.honest(t, e, 4); !w.seen[appliedFailure] {
		t.Fatal(w.seen, w.err)
	}
}

// Reads of a run with and without the check, idle and with 256 orders and 256 credits on their way.
func TestAppliedReads(t *testing.T) {
	t.Parallel()
	c, e := started(t)
	c.applies(t, 3)
	// idle: the credits of the fees too have reached Exchange
	for id := uint64(0); ; id++ {
		r, ok, err := c.W.Token(0).Credit(ctx, id)
		must(t, err)
		if !ok {
			break
		}
		_, err = c.W.Exchange(0).Relay(ctx, c.W.Sign(r.Fact(), 0, 1))
		must(t, err)
	}
	credit := uint64(0)
	for ; ; credit++ {
		if _, ok, err := c.W.Token(0).Credit(ctx, credit); err != nil || !ok {
			must(t, err)
			break
		}
	}
	// as in production, the relayer has an archive: checkDebits reads Token's channels
	e.L.Records = &orderHistory{}
	tp := &tap{}
	tp.install(e)
	// the reads of each check through the tap, by check and read; the alarms are left out
	running := ""
	e.L.SetCheckHook(func(name string) (bool, []loops.Failure, error) {
		running = name
		return slices.Contains(alarmOnlyChecks, name), nil, nil
	})
	of := map[string]int{}
	tp.before = func(read string) { of[running+" "+read]++ }
	count := func() map[string]int {
		c.jump(t, 20*time.Second)
		must(t, e.L.Refresh(ctx))
		clear(of)
		found, err := loops.RunWatchdog(ctx, e.L)
		if err != nil && strings.Contains(err.Error(), "applied") {
			t.Fatal(err)
		}
		for _, f := range found {
			if f.Check == "applied-differs" {
				t.Fatal(f.Details)
			}
		}
		out := map[string]int{}
		for k, n := range of {
			if check, read, _ := strings.Cut(k, " "); check == "applied" {
				out[read] = n
			} else if (check == "debits" || check == "copies") && (strings.HasSuffix(read, ".Channels") ||
				strings.HasSuffix(read, ".CopySet")) {
				t.Fatal("read twice:", k)
			}
		}
		return out
	}
	count()
	// Token's channels were debits' own reading and the copies' sets were copies': added are the other three
	idle := count()
	t.Log("idle, of the check:", idle)
	want := map[string]int{"Exchange.Channels": 1, "Token.Channels": 1, "Mint.Channels": 1, "Rewards.Channels": 1,
		"Exchange.CopySet": 1, "Token.CopySet": 1, "Mint.CopySet": 1}
	if !maps.Equal(idle, want) {
		t.Fatal("idle")
	}
	ids := c.deposited(256)
	minted := c.mintAll(t, c.mintSigned(ids, 0, 1), ids)
	var orders []contracts.OrderRecord
	for _, id := range ids {
		orders = append(orders, minted[id])
	}
	for i := range 32 {
		c.W.ForceMint(wallet(i), 100*usd)
		for range 8 {
			if _, err := c.W.ToExchange(wallet(i), 2*usd, 0); err != nil {
				t.Fatal(err, c.W.LastRefusal())
			}
		}
	}
	count()
	t.Log("256 on their way, of the check:", count())
	// 256 orders and 256 credits applied since the last run
	for _, o := range orders {
		c.relayOrders(t, []contracts.OrderRecord{o}, 0, 1)
	}
	for id := credit; ; id++ {
		r, ok, err := c.W.Token(0).Credit(ctx, id)
		must(t, err)
		if !ok {
			break
		}
		_, err = c.W.Exchange(0).Relay(ctx, c.W.Sign(r.Fact(), 0, 1))
		must(t, err)
	}
	// 256 orders, and the 512 credits of their fees and of the conversions: more than Exchange keeps
	t.Log("256 orders and 512 credits applied since, of the check:", count())
	if got := count(); got["Token.Applied"] != 0 || got["Exchange.Applied"] != 0 {
		t.Fatal("read again", got)
	}
}

// look is a run of the watchdog without priming the store, which would hide a replacement. Nothing may fail.
func (c *cluster) look(t *testing.T, e *env) {
	t.Helper()
	must(t, e.L.Refresh(ctx))
	e.L.View.Genesis = &cert.GenesisValues{T0: uint64(genesisT0(t, e.W))}
	found, _ := loops.RunWatchdog(ctx, e.L)
	if len(found) != 0 {
		t.Fatal(found)
	}
}

// pass is n stretches of blocks that the watch of e sees.
func (c *cluster) pass(t *testing.T, e *env, n int) {
	t.Helper()
	for range n {
		deepen(c.W)
		must(t, e.L.Refresh(ctx))
	}
}

// keptGhost is a relayer that keeps the terms of the part on its way and of one that was never issued.
func keptGhost(t *testing.T) (*cluster, *env, *tap) {
	t.Helper()
	c, e, tp := paidEpoch(t)
	tp.w, tp.ghost = c.W, 1
	// past the mark of the first reading of the blocks
	c.pass(t, e, 5)
	for range 3 {
		c.look(t, e)
		c.pass(t, e, 1)
	}
	tp.ghost = 2
	return c, e, tp
}

// A replaced stretch held a part; the counters agree when the mark is seen. Later a real part is on its way.
func TestPayoutTermOfAReplacedStretchIsNoProof(t *testing.T) {
	t.Parallel()
	c, e, tp := keptGhost(t)
	c.W.ReplaceCreditsBlock(e.L.Health.Head)
	tp.equal = true
	c.pass(t, e, 1)
	c.look(t, e)
	tp.equal = false
	c.pass(t, e, 5)
	for range 4 {
		c.look(t, e)
		c.pass(t, e, 1)
	}
}

// Two marks, and no run of the check while the first was the newest.
func TestPayoutTermAndAMissedMark(t *testing.T) {
	t.Parallel()
	c, e, _ := keptGhost(t)
	c.W.ReplaceCreditsBlock(e.L.Health.Head)
	c.pass(t, e, 6)
	first := e.L.Health.LastUncertain
	c.W.ReplaceCreditsBlock(e.L.Health.Head)
	c.pass(t, e, 6)
	if first == 0 || e.L.Health.LastUncertain <= first {
		t.Fatal(first, e.L.Health.LastUncertain)
	}
	for range 4 {
		c.look(t, e)
		c.pass(t, e, 1)
	}
}

// Blocks below a mark that is still within the proof depth are replaced without moving it: nothing read so close to
// it is kept.
func TestPayoutTermReplacedUnderTheMark(t *testing.T) {
	t.Parallel()
	c, e, tp := paidEpoch(t)
	tp.w = c.W
	c.pass(t, e, 5)
	c.W.ReplaceCreditsBlock(e.L.Health.Head)
	must(t, e.L.Refresh(ctx))
	tp.ghost = 1
	c.look(t, e)
	c.pass(t, e, 1)
	c.look(t, e)
	tp.ghost = 2
	for range 5 {
		c.look(t, e)
		c.pass(t, e, 2)
	}
}

// A replaced block takes the terms read within a proof depth before it, and leaves the older ones: they cannot be read
// again.
func TestReplacedBlockAndPayoutTerms(t *testing.T) {
	t.Parallel()
	for name, old := range map[string]bool{"just read": false, "read long before": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, e, tp := paidEpoch(t)
			for range 3 {
				c.look(t, e)
				c.pass(t, e, 1)
			}
			if old {
				c.pass(t, e, 5)
				c.look(t, e)
			}
			c.W.ReplaceCreditsBlock(e.L.Health.Head)
			tp.unseen = true
			// twice: what was dropped or kept once stays so
			for range 2 {
				c.pass(t, e, 1)
				c.look(t, e)
				if e.alarm(loops.AlarmPayoutsUnverified) == old {
					t.Fatal(e.L.Health, e.L.Alarms)
				}
			}
		})
	}
}

// A part read once only is not kept, and a false part is found while a kept one is on its way.
func TestPayoutTermsKeptAndAFalsePart(t *testing.T) {
	t.Parallel()
	c, e, tp := paidEpoch(t)
	// past the mark of the first reading of the blocks, within which nothing is kept
	c.pass(t, e, 5)
	c.look(t, e)
	tp.unseen = true
	c.look(t, e)
	if !e.alarm(loops.AlarmPayoutsUnverified) {
		t.Fatal("kept after one reading", e.L.Alarms)
	}
	tp.unseen = false
	for range 2 {
		c.look(t, e)
		c.pass(t, e, 1)
	}
	tp.unseen = true
	f, err := cert.NewPayout(0, 1, []cert.Share{{Wallet: user(9), Ppb: 1_000_000_000}})
	must(t, err)
	if _, err := c.W.Exchange(0).Relay(ctx, c.W.Sign(f, 0, 1)); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
	c.wantDiffers(t, e)
}
