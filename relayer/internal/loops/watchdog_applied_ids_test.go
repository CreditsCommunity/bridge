package loops_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// Applied against issued, id by id (spec 7.5): the sums can be forged when many records are chosen together, and do not
// say which id.

// allCredits relays to Exchange every credit Token made from id on, altered as change says, and gives the next id.
func (c *cluster) allCredits(t *testing.T, id uint64, change func(*contracts.CreditRecord)) uint64 {
	t.Helper()
	for ; ; id++ {
		r, ok, err := c.W.Token(0).Credit(ctx, id)
		must(t, err)
		if !ok {
			return id
		}
		if change != nil {
			change(&r)
		}
		if _, err := c.W.Exchange(0).Relay(ctx, c.W.Sign(r.Fact(), 0, 1)); err != nil {
			t.Fatalf("relay: %v (%s)", err, c.W.LastRefusal())
		}
	}
}

// converted are n conversions of user 9.
func (c *cluster) converted(t *testing.T, n int) (ids []uint64) {
	t.Helper()
	c.applies(t, n)
	for range n {
		id, err := c.W.ToExchange(user(9), 2*usd, 0)
		if err != nil {
			t.Fatal(err, c.W.LastRefusal())
		}
		ids = append(ids, id)
	}
	return ids
}

// tapped is a started cluster with a tap on the honest relayer.
func tapped(t *testing.T) (*cluster, *env, *tap) {
	t.Helper()
	c, e := started(t)
	tp := &tap{w: c.W}
	tp.install(e)
	return c, e, tp
}

// named wants the listed finding of the channel to name exactly ids.
func named(t *testing.T, e *env, channel uint64, ids string) {
	t.Helper()
	i, err := loops.FindIncident(e.L, "applied-differs", channel)
	must(t, err)
	if i.Values["ids"] != ids {
		t.Fatal(i.Values, "want ids", ids)
	}
}

func alter(ids ...uint64) func(*contracts.CreditRecord) {
	return func(r *contracts.CreditRecord) {
		for _, id := range ids {
			if r.ID == id {
				r.Amount *= 3
			}
		}
	}
}

// Two false credits whose sum is the true one: only the comparison id by id sees them.
func TestForgedSumOfTwoFalseCreditsIsSeenByID(t *testing.T) {
	t.Parallel()
	c, e, tp := tapped(t)
	ids := c.converted(t, 3)
	tp.forged = "credits"
	c.allCredits(t, 0, alter(ids[0], ids[2]))
	c.wantDiffers(t, e)
	named(t, e, 2, dec(ids[0])+","+dec(ids[2]))
}

func TestForgedSumOfAFalseOrderIsSeenByID(t *testing.T) {
	t.Parallel()
	c, e, tp := tapped(t)
	c.applies(t, 2)
	tp.forged = "mintOrders"
	victim := c.W.Deposit(user(1), 1000*usd, 0)
	c.finalize()
	o := c.mintAll(t, c.mintSigned([]uint64{victim}, 0, 1), []uint64{victim})[victim]
	o.To = user(9)
	c.relayOrders(t, []contracts.OrderRecord{o}, 0, 1)
	c.wantDiffers(t, e)
	named(t, e, 1, dec(victim))
}

// An id Token never made is named too.
func TestCreditNeverMadeIsNamed(t *testing.T) {
	t.Parallel()
	c, e, _ := tapped(t)
	ids := c.converted(t, 1)
	next := c.allCredits(t, 0, nil)
	r, _, err := c.W.Token(0).Credit(ctx, ids[0])
	must(t, err)
	f, err := cert.NewExchangeCredit(next+7, r.Kind, user(8), r.Amount, r.Price)
	must(t, err)
	if _, err := c.W.Exchange(0).Relay(ctx, c.W.Sign(f, 0, 1)); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
	c.wantDiffers(t, e)
	named(t, e, 2, dec(next+7))
}

// quietRun runs the check once with its alarms cleared, and wants no failure; it says whether ids went unverified.
func (c *cluster) quietRun(t *testing.T, e *env) bool {
	t.Helper()
	e.L.Alarms = nil
	deepen(c.W)
	if _, err := c.appliedRun(t, e, false); err != nil && strings.Contains(err.Error(), "applied") {
		t.Fatal(err)
	}
	return e.alarm(loops.AlarmAppliedUnverified)
}

// More applications between two runs than a target keeps: the lost ids are told of once, and nothing fails.
func TestIDsOverrunAreUnverifiedOnce(t *testing.T) {
	t.Parallel()
	c, e, _ := tapped(t)
	c.applies(t, 10)
	if c.quietRun(t, e) {
		t.Fatal("nothing was lost", e.L.Alarms)
	}
	c.applies(t, 300)
	if !c.quietRun(t, e) {
		t.Fatal("silent")
	}
	// a replaced block sends the comparison back over the same stretch, which was told already
	c.W.ReplaceCreditsBlock(e.L.Health.Head)
	// seen before a jump primes the store, which would hide it
	deepen(c.W)
	must(t, e.L.Refresh(ctx))
	if e.L.Health.LastUncertain == 0 {
		t.Fatal(e.L.Health)
	}
	for range 3 {
		if c.quietRun(t, e) {
			t.Fatal("told twice")
		}
	}
	c.applies(t, 2)
	if c.quietRun(t, e) {
		t.Fatal("told again")
	}
}

// A source record no longer kept is read from the archive; without one the id is unverified, never a failure.
func TestAppliedIDWhoseSourceIsGone(t *testing.T) {
	t.Parallel()
	for name, archived := range map[string]bool{"archive": true, "no archive": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, e, tp := tapped(t)
			ids := c.deposited(3)
			orders := c.mintAll(t, c.mintSigned(ids, 0, 1), ids)
			for _, id := range ids {
				c.relayOrders(t, []contracts.OrderRecord{orders[id]}, 0, 1)
			}
			tp.gone = map[uint64]bool{ids[1]: true}
			if archived {
				e.L.Records = &orderHistory{orders: orders}
			}
			if c.quietRun(t, e) == archived {
				t.Fatal(e.L.Alarms)
			}
			if c.quietRun(t, e) {
				t.Fatal("told twice")
			}
		})
	}
}

// The archive's record is the one compared with.
func TestFalseOrderAgainstTheArchive(t *testing.T) {
	t.Parallel()
	c, e, tp := tapped(t)
	ids := c.deposited(2)
	orders := c.mintAll(t, c.mintSigned(ids, 0, 1), ids)
	for _, id := range ids {
		c.relayOrders(t, []contracts.OrderRecord{orders[id]}, 0, 1)
	}
	e.L.Records = &orderHistory{orders: orders}
	tp.gone = map[uint64]bool{ids[1]: true}
	tp.altered = map[uint64]bool{ids[1]: true}
	c.wantDiffers(t, e)
	named(t, e, 1, dec(ids[1]))
}

// Verified ids are not read again, unless a block that may have held them was replaced.
func TestReplacedBlockReadsTheIDsAgain(t *testing.T) {
	t.Parallel()
	for name, changed := range map[string]bool{"same": false, "changed": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, e, tp := tapped(t)
			ids := c.deposited(3)
			orders := c.mintAll(t, c.mintSigned(ids, 0, 1), ids)
			for _, id := range ids[:2] {
				c.relayOrders(t, []contracts.OrderRecord{orders[id]}, 0, 1)
			}
			// past the first mark of this relayer
			for range 6 {
				c.quietRun(t, e)
			}
			c.relayOrders(t, []contracts.OrderRecord{orders[ids[2]]}, 0, 1)
			c.quietRun(t, e)
			if changed {
				tp.altered = map[uint64]bool{ids[2]: true}
			}
			before := tp.reads["Token.Applied"]
			c.quietRun(t, e)
			if tp.reads["Token.Applied"] != before {
				t.Fatal("read again with nothing new")
			}
			c.W.ReplaceCreditsBlock(e.L.Health.Head)
			deepen(c.W)
			if !changed {
				must(t, e.L.Refresh(ctx))
				if found, _ := loops.RunWatchdog(ctx, e.L); len(found) != 0 || e.L.Health.LastUncertain == 0 {
					t.Fatal(found, e.L.Health)
				}
				if tp.reads["Token.Applied"] == before {
					t.Fatal("not read again")
				}
				return
			}
			must(t, e.L.Refresh(ctx))
			_, _ = loops.RunWatchdog(ctx, e.L)
			c.wantDiffers(t, e)
			named(t, e, 1, dec(ids[2]))
		})
	}
}

// An acceptance covers the ids found: a later false one fails again.
func TestSecondFalseIDAfterAnAcceptance(t *testing.T) {
	t.Parallel()
	c, e, tp := tapped(t)
	ids := c.converted(t, 2)
	tp.forged = "credits"
	next := c.allCredits(t, 0, alter(ids[0]))
	c.honest(t, e, 8)
	accept(t, e, "applied-differs", 2)
	if w := c.honest(t, e, 4); w.seen[appliedFailure] || w.err != nil {
		t.Fatal(w.seen, w.err)
	}
	more := c.converted(t, 1)
	c.allCredits(t, next, alter(more[0]))
	if w := c.honest(t, e, 8); !w.seen[appliedFailure] {
		t.Fatal(w.seen, w.err)
	}
	named(t, e, 2, dec(ids[0])+","+dec(more[0]))
}

func dec(n uint64) string { return strconv.FormatUint(n, 10) }

// creditHistory is an archive that has the credits of rows.
type creditHistory struct {
	loops.Records
	rows map[uint64]contracts.CreditRecord
}

func (a creditHistory) Get(_ context.Context, src archive.Source, id uint64) (archive.Record, error) {
	r, ok := a.rows[id]
	if src != archive.Credits || !ok {
		return archive.Record{}, archive.ErrNotFound
	}
	return archive.Record{Source: src, ID: id, Final: true, Credit: &r}, nil
}

func TestAppliedCreditWhoseSourceIsGone(t *testing.T) {
	t.Parallel()
	for name, archived := range map[string]bool{"archive": true, "no archive": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, e, tp := tapped(t)
			ids := c.converted(t, 2)
			rows := map[uint64]contracts.CreditRecord{}
			c.allCredits(t, 0, func(r *contracts.CreditRecord) { rows[r.ID] = *r })
			tp.goneCredit = map[uint64]bool{ids[0]: true}
			if archived {
				e.L.Records = creditHistory{e.L.Records, rows}
			}
			if c.quietRun(t, e) == archived {
				t.Fatal(e.L.Alarms)
			}
			if c.quietRun(t, e) {
				t.Fatal("told twice")
			}
		})
	}
}

// Parts a relayer never saw are unverified while Exchange may still receive them; four epochs after, none of them can
// be any more: what the ends differ by then is set aside, said once, and everything after it is judged.
func TestPartsNeverSeenAreSetAsideOnceTheyCannotArrive(t *testing.T) {
	t.Parallel()
	c, e, tp := paidEpoch(t)
	tp.unseen = true
	run := func() (told bool) {
		e.L.Alarms = nil
		return c.payoutRun(t, e)
	}
	for range 2 {
		if !run() {
			t.Fatal("not told")
		}
		deepen(c.W)
	}
	advanceTo(t, c.W, 3, time.Hour)
	if !run() {
		t.Fatal("set aside while Exchange may still receive it")
	}
	advanceTo(t, c.W, 6, time.Hour)
	at := tp.reads["Rewards.Channels"]
	if !run() {
		t.Fatal("set aside without a word")
	}
	t.Log("reads of Rewards' ends before", tp.reads["Rewards.Channels"]-at)
	// one reading of the ends and one again after the parts, no further tries
	// set aside, and told of until the operator has seen how much: one reading of the ends and one again after the
	// parts, no further tries
	before := tp.reads["Rewards.Channels"]
	deepen(c.W)
	if !run() {
		t.Fatal("set aside and no more said")
	}
	if got := tp.reads["Rewards.Channels"] - before; got > 3 {
		t.Fatal("still read again", got)
	}
	accept(t, e, "payouts-unverified", 1)
	for range 2 {
		deepen(c.W)
		if run() {
			t.Fatal("accepted and still said", e.L.Alarms)
		}
	}
	f, err := cert.NewPayout(5, 0, []cert.Share{{Wallet: user(9), Ppb: 1_000_000_000}})
	must(t, err)
	if _, err := c.W.Exchange(0).Relay(ctx, c.W.Sign(f, 0, 1)); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
	c.wantDiffers(t, e)
}

func TestOrderNeverIssuedIsNamed(t *testing.T) {
	t.Parallel()
	c, e, _ := tapped(t)
	c.applies(t, 2)
	f, err := cert.NewMintOrder(77, user(9), 5*usd, 0, 0, 0)
	must(t, err)
	if _, err := c.W.Token(0).Relay(ctx, c.W.Sign(f, 0, 1)); err != nil {
		t.Fatal(err, c.W.LastRefusal())
	}
	c.wantDiffers(t, e)
	named(t, e, 1, "77")
}

// A run with no clock of the epochs neither judges parts never seen nor stores anything about them.
func TestPartsNeverSeenWithoutAClock(t *testing.T) {
	t.Parallel()
	c, e, tp := paidEpoch(t)
	tp.unseen = true
	// long past the four epochs
	advanceTo(t, c.W, 6, time.Hour)
	c.jump(t, 20*time.Second)
	must(t, e.L.Refresh(ctx))
	e.L.View.Genesis = nil
	if found, _ := loops.RunWatchdog(ctx, e.L); len(found) != 0 || !e.alarm(loops.AlarmPayoutsUnverified) {
		t.Fatal(found, e.L.Alarms)
	}
	for range 2 {
		e.L.Alarms = nil
		deepen(c.W)
		if !c.payoutRun(t, e) {
			t.Fatal("set aside from a run without a clock")
		}
	}
	if _, err := loops.FindIncident(e.L, "payouts-unverified", 1); err == nil {
		t.Fatal("set aside")
	}
}

// A part this relayer signed a certificate for is known from its store, though Rewards no longer shows it.
func TestSignedPartIsKnownFromTheStore(t *testing.T) {
	t.Parallel()
	c, e, tp := paidEpoch(t)
	e.twice(t, loops.PayoutStep)
	if _, ok := e.signedKey(t, cert.Payout, "0:0"); !ok {
		t.Fatal("this relayer signed no part", e.L.Alarms)
	}
	tp.unseen = true
	e.L.Alarms = nil
	deepen(c.W)
	if c.payoutRun(t, e) {
		t.Fatal("unverified", e.L.Alarms)
	}
}

// blocked says why the finding of channel cannot be accepted yet.
func blocked(t *testing.T, e *env, channel uint64) string {
	t.Helper()
	i, err := loops.FindIncident(e.L, "applied-differs", channel)
	must(t, err)
	return i.Blocked
}

// One reading of a difference, then runs that cannot read: nothing fails, however deep the first sight gets; read
// again, it fails. A difference that has failed stays failed while it cannot be read.
func TestOnlyADifferenceSeenAgainIsConfirmed(t *testing.T) {
	t.Parallel()
	c, e, tp := tapped(t)
	c.falseOrder(t)
	if w := c.honest(t, e, 1); w.seen[appliedFailure] {
		t.Fatal(w.seen)
	}
	tp.broken = true
	if w := c.honest(t, e, 8); w.seen[appliedFailure] || w.err == nil {
		t.Fatal("confirmed unread", w.seen, w.err)
	}
	tp.broken = false
	if w := c.honest(t, e, 3); !w.seen[appliedFailure] {
		t.Fatal(w.seen, w.err)
	}
	tp.broken = true
	if w := c.honest(t, e, 3); !w.seen[appliedFailure] {
		t.Fatal("a failure lapsed", w.seen, w.err)
	}
}

// The channel fails once it has differed a depth, whatever the value does; the operator accepts a value only once
// that value itself is at depth.
func TestADifferenceThatKeepsChangingFails(t *testing.T) {
	t.Parallel()
	c, e := started(t)
	advanceTo(t, c.W, 1, 20*time.Minute)
	part := func(n uint32) {
		f, err := cert.NewPayout(0, n, []cert.Share{{Wallet: user(9), Ppb: 100_000_000}})
		must(t, err)
		if _, err := c.W.Exchange(0).Relay(ctx, c.W.Sign(f, 0, 1)); err != nil {
			t.Fatal(err, c.W.LastRefusal())
		}
	}
	part(0)
	if w := c.clocked(t, e, 1); w.seen[appliedFailure] {
		t.Fatal(w.seen)
	}
	deepen(c.W)
	part(1)
	if w := c.clocked(t, e, 1); !w.seen[appliedFailure] {
		t.Fatal("another value started the wait again", w.seen, w.err)
	}
	if blocked(t, e, 3) == "" {
		t.Fatal("a value seen once can be accepted")
	}
	for n := uint32(2); n < 6; n++ {
		part(n)
		if w := c.clocked(t, e, 1); !w.seen[appliedFailure] {
			t.Fatal("lapsed", w.seen, w.err)
		}
	}
	c.clocked(t, e, 3)
	if got := blocked(t, e, 3); got != "" {
		t.Fatal(got)
	}
}

// Without the clock of the epochs a comparison of parts on their way is not made, and the run is not complete.
func TestPayoutsWithoutAClockAreNotComplete(t *testing.T) {
	t.Parallel()
	c, e, _ := paidEpoch(t)
	c.jump(t, 20*time.Second)
	must(t, e.L.Refresh(ctx))
	e.L.View.Genesis = nil
	found, err := loops.RunWatchdog(ctx, e.L)
	if len(found) != 0 || err == nil || !strings.Contains(err.Error(), "payouts") {
		t.Fatal(found, err)
	}
}

// A difference of the copies fails once it has stood, however its words change, and stays failed until every copy is
// read and none differs.
func TestCopiesThatDifferStayFailed(t *testing.T) {
	t.Parallel()
	c, e, tp := tapped(t)
	tp.copySalt = 1
	if w := c.honest(t, e, 1); w.seen[appliedFailure] {
		t.Fatal(w.seen)
	}
	deepen(c.W)
	tp.copySalt = 2
	if w := c.honest(t, e, 1); !w.seen[appliedFailure] {
		t.Fatal("other words started the wait again", w.seen, w.err)
	}
	tp.copySalt = 3
	if w := c.honest(t, e, 1); !w.seen[appliedFailure] {
		t.Fatal("lapsed with other words", w.seen, w.err)
	}
	// the copy that differed is read, the reading is not complete
	tp.copySalt = 0
	// the watchdog alone: the other steps need that copy too
	c.jump(t, 20*time.Second)
	must(t, e.L.Refresh(ctx))
	tp.copyBroken = true
	found, err := loops.RunWatchdog(ctx, e.L)
	if len(found) == 0 || found[0].Check != "applied-differs" || err == nil {
		t.Fatal("lapsed with a copy unread", found, err)
	}
	tp.copyBroken = false
	if w := c.honest(t, e, 2); w.seen[appliedFailure] {
		t.Fatal("still failed with every copy the same", w.seen, w.err)
	}
}

// pendingID is a relayer that has read a false order once, the sums forged so that only the id says it.
func pendingID(t *testing.T) (*cluster, *env, *tap, uint64) {
	t.Helper()
	c, e, tp := tapped(t)
	c.applies(t, 2)
	tp.forged = "mintOrders"
	victim := c.W.Deposit(user(1), 1000*usd, 0)
	c.finalize()
	o := c.mintAll(t, c.mintSigned([]uint64{victim}, 0, 1), []uint64{victim})[victim]
	o.To = user(9)
	c.relayOrders(t, []contracts.OrderRecord{o}, 0, 1)
	// past the first mark of this relayer
	if w := c.honest(t, e, 1); w.seen[appliedFailure] {
		t.Fatal(w.seen)
	}
	return c, e, tp, victim
}

// A differing id that can no longer be read, the target's hash overwritten or the source's record gone, is confirmed
// once its first sight has stood a depth, and can be accepted.
func TestPendingIDThatCannotBeSeenAgain(t *testing.T) {
	t.Parallel()
	for name, lose := range map[string]func(tp *tap, id uint64){
		"overwritten": func(tp *tap, id uint64) { tp.dropped = map[uint64]bool{id: true} },
		"source gone": func(tp *tap, id uint64) { tp.gone = map[uint64]bool{id: true} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, e, tp, id := pendingID(t)
			lose(tp, id)
			// not before its first sight has stood the depth
			if found, err := loops.RunWatchdog(ctx, e.L); len(found) != 0 || err == nil || blocked(t, e, 1) == "" {
				t.Fatal(found, err)
			}
			if w := c.honest(t, e, 3); !w.seen[appliedFailure] {
				t.Fatal(w.seen, w.err, blocked(t, e, 1))
			}
			named(t, e, 1, dec(id))
			accept(t, e, "applied-differs", 1)
			if w := c.honest(t, e, 3); w.seen[appliedFailure] || w.err != nil {
				t.Fatal(w.seen, w.err)
			}
		})
	}
}

// One that a replaced block reached goes to the ids that could not be compared.
func TestPendingIDReachedByAReplacedBlock(t *testing.T) {
	t.Parallel()
	c, e, tp, id := pendingID(t)
	tp.dropped = map[uint64]bool{id: true}
	c.W.ReplaceCreditsBlock(e.L.Health.Head)
	deepen(c.W)
	must(t, e.L.Refresh(ctx))
	e.L.Alarms = nil
	found, _ := loops.RunWatchdog(ctx, e.L)
	if len(found) != 0 || !e.alarm(loops.AlarmAppliedUnverified) {
		t.Fatal(found, e.L.Alarms)
	}
	if w := c.honest(t, e, 4); w.seen[appliedFailure] || w.err != nil {
		t.Fatal(w.seen, w.err)
	}
}

// An id found now is not confirmed on the wait of older ones.
func TestALaterIDWaitsItsOwnDepth(t *testing.T) {
	t.Parallel()
	c, e, _ := tapped(t)
	c.falseOrder(t)
	if w := c.honest(t, e, 6); !w.seen[appliedFailure] {
		t.Fatal(w.seen, w.err)
	}
	if got := blocked(t, e, 1); got != "" {
		t.Fatal(got)
	}
	c.falseOrder(t)
	if w := c.honest(t, e, 1); !w.seen[appliedFailure] {
		t.Fatal("the first no longer fails", w.seen)
	}
	if blocked(t, e, 1) == "" {
		t.Fatal("the later id confirmed at once")
	}
	c.honest(t, e, 4)
	if got := blocked(t, e, 1); got != "" {
		t.Fatal(got)
	}
}
