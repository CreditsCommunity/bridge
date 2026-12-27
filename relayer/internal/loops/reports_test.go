package loops_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// attestCluster is n relayers on 30 s blocks, so that a day is 2,880 of them.
func attestCluster(t *testing.T, n int) *cluster {
	t.Helper()
	c := newClusterOf(t, sim.Options{Relayers: n, Founders: n, CreditsBlock: 30 * time.Second})
	for _, e := range c.Envs {
		e.L.Version = "0.1.0"
		e.L.Cfg.Relayer.FullNodeMinAge = 50
	}
	return c
}

// advance moves the clock by d in steps every block watch follows: a gap above proofDepth would leave the node
// unsafe to sign for a while.
func (c *cluster) advance(t *testing.T, d time.Duration) {
	t.Helper()
	for d > 0 {
		step := min(d, 40*time.Minute)
		c.W.Advance(step)
		d -= step
		for _, e := range c.Envs {
			_, err := e.L.Watch.Update(ctx)
			must(t, err)
		}
	}
}

// atDayTime advances to the next time of day d as the chain shows it: the head block is at d or up to one block (30 s
// at most here) later. Blocks do not fall on round times, the genesis being inside a day.
func (c *cluster) atDayTime(t *testing.T, d time.Duration) {
	t.Helper()
	const block = 30_000
	now := c.W.NowMs()
	at := now - now%dayMs + d.Milliseconds()
	if at <= now {
		at += dayMs
	}
	to := at + block - 1
	c.advance(t, time.Duration(to-now)*time.Millisecond)
}

// attestCalls are the attest calls of identity i of the kind, oldest first: period and payload.
func (c *cluster) attestCalls(t *testing.T, i int, kind string) (periods []uint64, payloads []string) {
	t.Helper()
	contract := c.W.Address(cert.TargetAttest)
	var all []credits.ContractTx
	for off := int64(0); ; off += 100 {
		rows, err := c.W.Chain().ContractTxs(ctx, contract, off, 100)
		must(t, err)
		all = append(all, rows...)
		if len(rows) < 100 {
			break
		}
	}
	for k := len(all) - 1; k >= 0; k-- {
		x := all[k]
		if x.Kind == credits.KindCall && x.Method == "attest" && x.Source == c.W.Identities[i].NodeWallet &&
			*x.Params[1].VString == kind {
			periods = append(periods, uint64(*x.Params[0].VLong))
			payloads = append(payloads, *x.Params[2].VString)
		}
	}
	return periods, payloads
}

func (e *env) reports(t *testing.T, steps int) {
	t.Helper()
	for range steps {
		e.refresh(t)
		must(t, e.L.ReportsStep(ctx))
		e.W.AdvanceCreditsBlocks(1)
	}
}

func (c *cluster) today() uint64 { return uint64(c.W.NowMs() / dayMs) }

func TestReportSubmittedNextDayAndRetried(t *testing.T) {
	c := attestCluster(t, 4)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	yesterday := c.today() - 1
	// the first call is lost: nothing lands, the report goes again an hour later
	calls := new(int)
	e.L.Ten.Attest = lostAttest{attestAPI: e.L.Ten.Attest, period: yesterday, calls: calls}
	e.reports(t, 3) // not again within the hour
	if p, _ := c.attestCalls(t, 0, "participation"); slices.Contains(p, yesterday) || *calls != 1 {
		t.Fatal(p, *calls)
	}
	c.advance(t, time.Hour)
	e.reports(t, 20)
	periods, payloads := c.attestCalls(t, 0, "participation")
	found := -1
	for i, d := range periods {
		if d == yesterday {
			found = i
		}
	}
	if found < 0 {
		t.Fatalf("%v: no report of day %d", periods, yesterday)
	}
	if !strings.HasPrefix(payloads[found], strconv.FormatUint(yesterday, 10)+"|0|1|0x") {
		t.Fatal(payloads[found])
	}
	for _, id := range c.W.Identities {
		if !strings.Contains(payloads[found], base58Of(id.NodeWallet)) {
			t.Fatal("wallet missing: ", payloads[found])
		}
	}
	// counted: no more submissions
	before := len(periods)
	c.advance(t, 2*time.Hour)
	e.reports(t, 3)
	if after, _ := c.attestCalls(t, 0, "participation"); len(after) != before {
		t.Fatal(before, len(after))
	}
}

// TestReportSoonAfterMidnight: right after midnight the deep blocks are still yesterday's. The report goes as soon as
// they are not, and does not wait an hour as after a failure.
func TestReportSoonAfterMidnight(t *testing.T) {
	c := attestCluster(t, 4)
	c.atDayTime(t, 0)
	e := c.Envs[0]
	yesterday := c.today() - 1
	e.reports(t, 1)
	if p, _ := c.attestCalls(t, 0, "participation"); slices.Contains(p, yesterday) {
		t.Fatal("reported before the day was over in deep blocks")
	}
	e.reports(t, int(e.L.Cfg.Credits.Confirmations)+5)
	if c.W.NowMs()%dayMs > 30*time.Minute.Milliseconds() {
		t.Fatal("the test itself took longer than half an hour of the day")
	}
	if p, _ := c.attestCalls(t, 0, "participation"); !slices.Contains(p, yesterday) {
		t.Fatalf("no report of day %d: %v", yesterday, p)
	}
}

func TestReportsCoverLast30Days(t *testing.T) {
	c := attestCluster(t, 4)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	today := c.today()
	e.reports(t, 40)
	periods, _ := c.attestCalls(t, 0, "participation")
	seen := map[uint64]int{}
	for _, d := range periods {
		seen[d]++
	}
	for d := today - 30; d < today; d++ {
		if seen[d] != 1 {
			t.Fatalf("day %d submitted %d times", d, seen[d])
		}
	}
	if len(seen) != 30 {
		t.Fatal(len(seen), "days")
	}
}

// A day others have had accepted is left alone, except yesterday, whose submission counts for participation.
func TestAcceptedDaysAreNotRepeated(t *testing.T) {
	c := attestCluster(t, 4)
	c.atDayTime(t, 10*time.Minute)
	for range 40 {
		for _, e := range c.Envs[1:] {
			e.reports(t, 1)
		}
		_, err := c.Envs[0].L.Watch.Update(ctx) // the watch of the fourth goes on
		must(t, err)
	}
	e := c.Envs[0]
	e.reports(t, 10)
	periods, _ := c.attestCalls(t, 0, "participation")
	if len(periods) != 1 || periods[0] != c.today()-1 {
		t.Fatal(periods)
	}
}

// attestAPI is contracts.Attest under a name that does not hide its method Attest.
type attestAPI = contracts.Attest

// lostAttest loses the first call of attest for period: its outcome is unknown and nothing landed.
type lostAttest struct {
	attestAPI
	period uint64
	calls  *int // of attest for period
}

func (a lostAttest) Attest(ctx context.Context, period uint64, kind, payload, version string) (string, error) {
	if period == a.period {
		*a.calls++
		if *a.calls == 1 {
			return "", credits.ErrOutcomeUnknown
		}
	}
	return a.attestAPI.Attest(ctx, period, kind, payload, version)
}

// evictedAttest shows every pending key with slot evicted while on.
type evictedAttest struct {
	attestAPI
	slot uint8
	on   *bool
}

func (a evictedAttest) Attestation(ctx context.Context, kind string, period uint64, chunk int) (contracts.AttestationState, error) {
	s, err := a.attestAPI.Attestation(ctx, kind, period, chunk)
	if err != nil || !*a.on || !s.Pending() {
		return s, err
	}
	for i := range s.Hashes {
		var keep []uint8
		for _, x := range s.Hashes[i].Slots {
			if x != a.slot {
				keep = append(keep, x)
			}
		}
		s.Hashes[i].Slots = keep
	}
	s.Evicted = []uint8{a.slot}
	return s, nil
}

func TestResendWhileEvicted(t *testing.T) {
	c := attestCluster(t, 4)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	e.refresh(t)
	cond, err := e.L.Ten.Attest.Conditions(ctx, c.W.Identities[0].RelayerID)
	must(t, err)
	on := false
	e.L.Ten.Attest = evictedAttest{attestAPI: e.L.Ten.Attest, slot: cond.Slot, on: &on}
	yesterday := c.today() - 1
	count := func() (n int, last string) {
		periods, payloads := c.attestCalls(t, 0, "participation")
		for i, d := range periods {
			if d == yesterday {
				n, last = n+1, payloads[i]
			}
		}
		return n, last
	}
	e.reports(t, 20)
	n, first := count()
	if n != 1 {
		t.Fatal(n)
	}
	on = true
	e.reports(t, 2) // the hour has not passed
	if n, _ := count(); n != 1 {
		t.Fatal("resent within the hour", n)
	}
	c.advance(t, time.Hour)
	e.reports(t, 1)
	n, again := count()
	if n != 2 || again != first {
		t.Fatal(n, again)
	}
	on = false // counted again
	c.advance(t, time.Hour)
	e.reports(t, 2)
	if n, _ := count(); n != 2 {
		t.Fatal(n)
	}
}
