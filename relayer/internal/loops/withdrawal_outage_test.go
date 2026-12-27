package loops_test

// After an outage: many withdrawals behind, the oldest compacted by Custody and partly evicted by Token, and every
// chain read slow (spec 7.4).

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

const (
	backlogged  = 600
	evicted     = backlogged - 512 // Token keeps the last 512 requests
	oldIDs      = 256              // Custody keeps from the second bucket on
	readTime    = 350 * time.Millisecond
	outageBurns = 5*usd + 50_000
)

// owClock is a clock that moves with every chain read; singles counts Token's getBurn.
type owClock struct {
	clock.Clock
	extra   atomic.Int64
	singles map[uint64]int
	each    time.Duration // one read
}

func (s *owClock) Now() time.Time { return s.Clock.Now().Add(time.Duration(s.extra.Load())) }

func (s *owClock) read() { s.extra.Add(int64(s.each)) }

type owToken struct {
	contracts.Token
	s *owClock
}

func (t owToken) Burn(c context.Context, id uint64) (contracts.BurnRecord, bool, error) {
	t.s.read()
	t.s.singles[id]++
	return t.Token.Burn(c, id)
}

func (t owToken) BurnsFrom(c context.Context, from uint64, n int) ([]contracts.BurnRecord, error) {
	t.s.read()
	return t.Token.BurnsFrom(c, from, n)
}

type owCustody struct {
	contracts.Custody
	s *owClock
}

func (t owCustody) WithdrawalsFrom(c context.Context, from uint64, n int) ([]contracts.Withdrawal, error) {
	t.s.read()
	return t.Custody.WithdrawalsFrom(c, from, n)
}

func (t owCustody) WithdrawalRoot(c context.Context, b uint64) ([32]byte, bool, error) {
	t.s.read()
	return t.Custody.WithdrawalRoot(c, b)
}

type owChain struct {
	credits.Chain
	s *owClock
}

func (t owChain) Block(c context.Context, seq int64) (credits.Block, error) {
	t.s.read()
	return t.Chain.Block(c, seq)
}

func (e *env) slow() *owClock {
	s := &owClock{Clock: e.L.Clock, singles: map[uint64]int{}, each: readTime}
	e.L.Clock = s
	e.L.Ten.Token = owToken{e.L.Ten.Token, s}
	e.L.Ten.Custody = owCustody{e.L.Ten.Custody, s}
	e.L.Chain = owChain{e.L.Chain, s}
	return s
}

// backlog is a world with that many withdrawals recorded in Custody, all of them archived.
func backlog(t *testing.T) *wcluster {
	t.Helper()
	c := burnt(t, true)
	if _, ok := c.W.Record(0); ok {
		t.Fatal("record 0 is still kept")
	}
	return c
}

// burnt is a world with that many burns, archived, recorded in Custody or not.
func burnt(t *testing.T, recorded bool) *wcluster {
	t.Helper()
	c := newWithdrawals(t, 3, 4000*usd)
	for i := range backlogged {
		if id := c.burn(t, outageBurns); recorded {
			c.record(t, id)
		}
		if i%100 == 99 {
			c.deep(t)
		}
	}
	c.deep(t)
	return c
}

// signedIn counts the claims published in [from, to).
func (e *env) signedIn(t *testing.T, from, to uint64) (n int) {
	t.Helper()
	for id := from; id < to; id++ {
		if e.claimed(t, id) {
			n++
		}
	}
	return n
}

func (c *wcluster) steps(t *testing.T, e *env, n int) {
	t.Helper()
	for range n {
		e.withdraw(t)
		c.W.AdvanceCreditsBlocks(10)
	}
}

func TestOldWithdrawalsSignedWhileReadsAreSlow(t *testing.T) {
	t.Parallel()
	c := backlog(t)
	e := c.Envs[0]
	s := e.slow()
	c.steps(t, e, 3)
	old, kept := e.signedIn(t, 0, oldIDs), e.signedIn(t, oldIDs, backlogged)
	// each side has its half of the budget, not one claim a step
	if !e.claimed(t, 0) || old < 10 || kept < 10 {
		t.Fatalf("after 3 steps: %d old, %d kept, claim 0 %v; getBurn %d", old, kept, e.claimed(t, 0), len(s.singles))
	}
	c.steps(t, e, 2)
	if o, k := e.signedIn(t, 0, oldIDs), e.signedIn(t, oldIDs, backlogged); o <= old || k <= kept {
		t.Fatalf("no progress on both sides: %d to %d old, %d to %d kept", old, o, kept, k)
	}
	if len(s.singles) != 0 {
		t.Fatalf("getBurn of %d archived ids", len(s.singles))
	}
}

// tamperedRecords gives one burn another amount than the chain's.
type tamperedRecords struct {
	*archive.Archive
	id uint64
}

func (r tamperedRecords) alter(rec archive.Record) archive.Record {
	if rec.Source == archive.Burns && rec.ID == r.id && rec.Burn != nil {
		b := *rec.Burn
		b.Amount++
		rec.Burn = &b
	}
	return rec
}

func (r tamperedRecords) Get(c context.Context, src archive.Source, id uint64) (archive.Record, error) {
	rec, err := r.Archive.Get(c, src, id)
	return r.alter(rec), err
}

func (r tamperedRecords) Final(src archive.Source, id uint64) (archive.Record, bool, error) {
	rec, ok, err := r.Archive.Final(src, id)
	return r.alter(rec), ok, err
}

// An archived record that is not what was burnt does not give the bucket's root: nothing of it is signed.
func TestArchivedRecordThatDiffersIsNotSigned(t *testing.T) {
	t.Parallel()
	c := backlog(t)
	e := c.Envs[0]
	e.L.Records = tamperedRecords{c.arch[0], 5}
	c.steps(t, e, 3)
	if !e.alarm("burn-record-differs") || e.signedIn(t, 0, oldIDs) != 0 {
		t.Fatalf("%d signed, %v", e.signedIn(t, 0, oldIDs), e.L.Alarms)
	}
}

// The watchdog reads the evicted requests from the archive, not one getBurn each.
func TestWatchdogReadsEvictedRequestsFromTheArchive(t *testing.T) {
	t.Parallel()
	// recorded: the watchdog compares Custody's records; waiting: I1 adds up the requests Custody has not recorded
	for name, recorded := range map[string]bool{"recorded": true, "waiting": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			watchdogReadsTheArchive(t, burnt(t, recorded))
		})
	}
}

func watchdogReadsTheArchive(t *testing.T, c *wcluster) {
	t.Helper()
	e := c.Envs[0]
	s := e.slow()
	for range 3 {
		watch(t, e)
		c.W.AdvanceCreditsBlocks(10)
	}
	for id := range s.singles {
		if id < evicted {
			t.Fatalf("getBurn of %d archived ids, as %d", len(s.singles), id)
		}
	}
}

// However long a read takes, a step signs on both sides.
func TestBothSidesSignOnEveryStepHoweverSlow(t *testing.T) {
	t.Parallel()
	c := backlog(t)
	e := c.Envs[0]
	e.slow().each = 20 * time.Second // more than the whole budget
	c.steps(t, e, 2)
	for range 3 {
		old, kept := e.signedIn(t, 0, oldIDs), e.signedIn(t, oldIDs, backlogged)
		c.steps(t, e, 1)
		if o, k := e.signedIn(t, 0, oldIDs), e.signedIn(t, oldIDs, backlogged); o <= old || k <= kept {
			t.Fatalf("old %d to %d, kept %d to %d", old, o, kept, k)
		}
	}
}

// laterPageFails answers no page of kept records past the first.
type laterPageFails struct{ contracts.Custody }

func (f laterPageFails) WithdrawalsFrom(c context.Context, from uint64, n int) ([]contracts.Withdrawal, error) {
	if from >= 64 {
		return nil, errors.New("the node does not answer")
	}
	return f.Custody.WithdrawalsFrom(c, from, n)
}

// A page that cannot be read does not hold back the records read before it.
func TestKeptRecordsBeforeAnUnreadablePageAreSigned(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	for range 70 {
		c.record(t, c.burn(t, outageBurns))
	}
	e := c.Envs[0]
	e.L.Ten.Custody = laterPageFails{e.L.Ten.Custody}
	for range 2 {
		e.refresh(t)
		if err := loops.WithdrawalStep(ctx, e.L); err == nil || !strings.Contains(err.Error(), "does not answer") {
			t.Fatal("the read error:", err)
		}
		c.W.AdvanceCreditsBlocks(10)
	}
	if n := e.signedIn(t, 0, 70); n != 64 {
		t.Fatal("signed", n)
	}
}
