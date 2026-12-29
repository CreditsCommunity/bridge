package loops_test

// The mints check reads no id at or past Mint's `above`, the highest one first, and does not read again a record it
// judged good at a safe depth: on a slow node it still ends.

import (
	"context"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// slowMint answers the watchdog's reads of records after delay, and counts them by id. With gap, id 0 is not minted,
// so that mintedBelow stays 0 and every later mint stays above it. forged, when set, is one more record.
type slowMint struct {
	wdMint
	delay  time.Duration
	gap    bool
	forged *uint64
	above  uint64              // when set, ids up to it have been opened, with no record
	change map[uint64][32]byte // records with another hash
	reads  map[uint64]int
	young  uint64 // this id's record was written just now
}

func newSlowMint(m wdMint, delay time.Duration) *slowMint {
	return &slowMint{wdMint: m, delay: delay, change: map[uint64][32]byte{}, reads: map[uint64]int{}}
}

func (m *slowMint) Window(ctx context.Context) (contracts.Window, error) {
	w, err := m.wdMint.Window(ctx)
	if m.gap {
		w.MintedBelow = 0
	}
	w.MintedAbove = max(w.MintedAbove, m.above)
	if m.forged != nil {
		w.MintedAbove = max(w.MintedAbove, *m.forged+1)
	}
	return w, err
}

func (m *slowMint) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	if !calledBy(".checkMints") {
		return m.wdMint.MintRecord(ctx, id)
	}
	m.reads[id]++
	time.Sleep(m.delay)
	switch {
	case m.gap && id == 0:
		return contracts.MintRecord{}, nil
	case m.forged != nil && id == *m.forged:
		return contracts.MintRecord{ID: id, Status: 1, Hash: [32]byte{9}}, nil
	}
	r, err := m.wdMint.MintRecord(ctx, id)
	if h, ok := m.change[id]; ok {
		r.Hash = h
	}
	if m.young != 0 && id == m.young {
		r.TimeMs = math.MaxInt64 / 2
	}
	return r, err
}

func (m *slowMint) read() (n int) {
	for _, k := range m.reads {
		n += k
	}
	clear(m.reads)
	return n
}

func (e *env) waitsFor(check string) bool {
	return slices.ContainsFunc(e.L.Waits, func(w loops.Wait) bool { return w.Check == check })
}

// slowMints is a funded cluster with n mints after the first, its first relayer reading Mint slowly from a clean ledger.
func slowMints(t *testing.T, n int, delay time.Duration) (*wdCluster, *env, *slowMint) {
	t.Helper()
	c := funded(t, 3)
	for range n {
		c.W.Deposit(user(1), 10*usd, 0)
	}
	c.finalize()
	if n > 0 {
		c.run(t, 8)
	}
	w, err := c.W.Ten(0).Mint.Window(ctx)
	must(t, err)
	if w.MintedBelow != uint64(n+1) || w.MintedAbove != uint64(n+1) {
		t.Fatalf("minted %+v, want %d", w, n+1)
	}
	c.jump(t, 2*time.Minute) // the records are deep
	e := c.Envs[0]
	must(t, e.Store.PutReport("watchdog/ledger", []byte(`{}`)))
	m := newSlowMint(e.L.Ten.Mint, delay)
	e.L.Ten.Mint = m
	return c, e, m
}

func TestMintsCheckEndsWithNothingPending(t *testing.T) {
	t.Parallel()
	_, e, _ := slowMints(t, 0, 100*time.Millisecond)
	watch(t, e)
	if e.waitsFor("mints") || !e.L.WatchdogOK {
		t.Fatalf("%+v %v", e.L.Waits, e.L.Alarms)
	}
}

func TestMintsCheckEndsAfterSomeRunsOnASlowNode(t *testing.T) {
	t.Parallel()
	c, e, m := slowMints(t, 40, 200*time.Millisecond)
	m.gap = true
	runs := 0
	for ; runs == 0 || e.waitsFor("mints"); runs++ {
		if runs == 5 {
			t.Fatalf("not complete after %d runs: %+v", runs, e.L.Waits)
		}
		c.jump(t, 20*time.Second)
		watch(t, e)
	}
	if runs != 1 { // 40 records are one page, one read of 200 ms
		t.Fatal("not one page", runs)
	}
	m.read()
	for range 2 {
		c.jump(t, 20*time.Second)
		watch(t, e)
		if n := m.read(); e.waitsFor("mints") || !e.L.WatchdogOK {
			t.Fatalf("%d reads, %+v", n, e.L.Waits)
		}
	}
}

func TestForgedMintFoundInTheFirstRun(t *testing.T) {
	t.Parallel()
	c, e, m := slowMints(t, 0, 200*time.Millisecond)
	forged := uint64(1 + 255)
	m.forged = &forged
	watch(t, e)
	if m.reads[forged] != 1 || !e.alarm(loops.AlarmWithdrawalsHeld) {
		t.Fatalf("%v %v", m.reads, e.L.Alarms)
	}
	c.pausedFor(t, e, "mint-beyond-deposits")
}

func TestForgedHashAmongTheMintsIsFound(t *testing.T) {
	t.Parallel()
	c, e, m := slowMints(t, 6, 0)
	m.gap = true
	m.change[3] = [32]byte{1}
	c.pausedFor(t, e, "mint-hash")
}

func TestRememberedMintIsReadAgainAfterAReplacedBlock(t *testing.T) {
	t.Parallel()
	c, e, m := slowMints(t, 6, 0)
	m.gap = true
	watch(t, e) // the records are read and remembered at this head
	m.read()
	m.change[3] = [32]byte{1}
	watch(t, e)
	// the page holds the good record too; what was judged good stays so
	if e.alarm(loops.AlarmWatchdogFailure) || !e.L.WatchdogOK {
		t.Fatal("a record judged good was judged again", e.L.Alarms)
	}
	// a block the readings rest on is replaced
	seq, err := c.W.Chain().Sync(ctx)
	must(t, err)
	c.W.ReplaceCreditsBlock(seq.LastBlock - 1)
	watch(t, e)
	if m.reads[3] == 0 {
		t.Fatal("not read again", m.reads)
	}
}

func TestNewMintIsRead(t *testing.T) {
	t.Parallel()
	c, e, m := slowMints(t, 2, 0)
	m.gap = true
	c.judged(t, e)
	e.L.Ten.Mint = m.wdMint
	c.W.Deposit(user(1), 10*usd, 0)
	c.finalize()
	c.run(t, 4)
	e.L.Ten.Mint = m
	m.read()
	c.jump(t, 20*time.Second)
	watch(t, e)
	if m.reads[3] == 0 {
		t.Fatal(m.reads)
	}
}

// M-2: more ids without a record than a run can read do not keep the check from ending, and none is left unread for
// more than 2 minutes.
func TestManyAbsentIDsDoNotKeepTheCheckFromEnding(t *testing.T) {
	t.Parallel()
	c, e, m := slowMints(t, 0, 200*time.Millisecond)
	m.above = 61
	runs := 0
	for ; runs == 0 || e.waitsFor("mints"); runs++ {
		if runs == 5 {
			t.Fatalf("not complete after %d runs: %+v", runs, e.L.Waits)
		}
		c.jump(t, 20*time.Second)
		watch(t, e)
	}
	for range 3 {
		c.jump(t, 20*time.Second)
		watch(t, e)
		if e.waitsFor("mints") || !e.L.WatchdogOK {
			t.Fatalf("%+v", e.L.Waits)
		}
	}
	forged := uint64(30)
	m.forged = &forged
	for i := 0; !e.alarm(loops.AlarmWithdrawalsHeld); i++ {
		if i == 7 { // 2 minutes and a run
			t.Fatal("a forged mint among the absent ids is not found", e.L.Alarms)
		}
		c.jump(t, 20*time.Second)
		watch(t, e)
	}
}

// M-3 of the mints walk: a record not yet deep is not passed by the cursor: a replaced block can still change it.
func TestMintCursorWaitsForDepth(t *testing.T) {
	t.Parallel()
	c, e, m := slowMints(t, 0, 0)
	e.L.Ten.Mint = m.wdMint
	c.W.Deposit(user(1), 10*usd, 0)
	c.finalize()
	c.run(t, 4)
	e.L.Ten.Mint = m
	m.young = 1
	watch(t, e) // the new record is not deep yet
	var ledger struct{ MintCursor uint64 }
	e.report(t, "watchdog/ledger", &ledger)
	if ledger.MintCursor > 1 {
		t.Fatal("passed a record that is not deep", ledger.MintCursor)
	}
	m.young = 0
	c.jump(t, 2*time.Minute)
	watch(t, e)
	e.report(t, "watchdog/ledger", &ledger)
	if ledger.MintCursor != 2 {
		t.Fatal(ledger.MintCursor)
	}
}

// An absence counts only for an age from 0 up to 2 minutes: not one from a clock or a head that has gone back.
func TestAbsenceCoversOnlyARecentReading(t *testing.T) {
	const at = 1_800_000_000_000
	for age, want := range map[int64]bool{-1: false, -3_600_000: false, 0: true, 119_999: true, 120_000: false} {
		if got := loops.AbsenceCovers(at, at+age); got != want {
			t.Errorf("age %d ms: %v, want %v", age, got, want)
		}
	}
}
