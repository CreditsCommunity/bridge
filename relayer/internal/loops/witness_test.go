package loops_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// reports counts the reportMintSigs calls in Mint's history by relayer i.
func (c *cluster) reports(t *testing.T, i int) (n int) {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetMint), 0, 100)
	must(t, err)
	for _, r := range rows {
		if r.Method == "reportMintSigs" && r.Source == c.W.Identities[i].NodeWallet {
			n++
		}
	}
	return n
}

func report(t *testing.T, e *env) {
	t.Helper()
	e.refresh(t)
	must(t, loops.ReportMintStep(ctx, e.L))
}

// forge is what a colluding threshold does: deposit id minted to another recipient, signed by the relayers ids.
func (c *cluster) forge(t *testing.T, id uint64, ids ...int) cert.Fact {
	t.Helper()
	f := c.W.MintFact(id)
	fields := slices.Clone(f.Fields)
	other := user(9)
	fields[1] = hexutil.Encode(other[:])
	bad, err := cert.Parse(cert.Mint, strings.Join(fields, "|"), "")
	must(t, err)
	s := c.W.Sign(bad, ids...)
	must(t, c.W.Mint(ids[0]).Mint(ctx, s.Fact, s.Sigs))
	return bad
}

// A minted deposit is compared also by a relayer that never signed it: its own data goes to reportMintSigs, which is
// what puts Mint in mismatch.
func TestForgedMintIsWitnessed(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	bad := c.forge(t, 0, 0, 1)
	e := c.Envs[2]
	e.cycle(t)
	if !e.alarm("mint-differs") {
		t.Fatal(e.L.Alarms)
	}
	e.witnessUnpublished(t, 0)
	h, have, err := e.Store.SignedMint(0)
	must(t, err)
	rec, err := c.W.Mint(0).MintRecord(ctx, 0)
	must(t, err)
	if !have || h != c.W.MintFact(0).StructHash(c.W.Bridge()) || rec.Other != h || h == bad.StructHash(c.W.Bridge()) || c.reports(t, 2) != 1 {
		t.Fatalf("%+v %d", rec, c.reports(t, 2))
	}
	e.cycle(t) // signed once, reported once
	c.W.AdvanceCreditsBlocks(2)
	if c.reports(t, 2) != 1 {
		t.Fatal("reported again")
	}
	c.Envs[0].cycle(t)
	m, open, err := c.W.Mint(0).Mismatch(ctx)
	must(t, err)
	if !open || m.DepositID != 0 {
		t.Fatal("no mismatch")
	}
}

// mintAdapter names contracts.Mint so that embedding it does not hide its method Mint.
type mintAdapter = contracts.Mint

// failingReport is a node that does not take reportMintSigs.
type failingReport struct{ mintAdapter }

func (failingReport) ReportMintSigs(context.Context, cert.Fact, [][65]byte) (string, error) {
	return "", errors.New("connection refused")
}

func (e *env) archived(t *testing.T, id uint64) bool {
	t.Helper()
	_, _, final, ok, err := e.Store.Record("mints", id)
	must(t, err)
	return ok && final
}

func TestDifferingMintNotArchivedBeforeItsReport(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	e := c.Envs[2]
	c.forge(t, 0, 0, 1)
	c.jump(t, 11*time.Minute)
	report(t, e)
	if e.archived(t, 0) {
		t.Fatal("archived before the comparison")
	}
	e.refresh(t)
	must(t, loops.DepositStep(ctx, e.L))
	mint := e.L.Ten.Mint
	e.L.Ten.Mint = failingReport{mintAdapter: mint}
	if err := loops.ReportMintStep(ctx, e.L); err == nil || e.archived(t, 0) || e.open(t) != 1 {
		t.Fatal(err, e.L.Alarms)
	}
	e.L.Ten.Mint = mint
	report(t, e)
	if c.reports(t, 2) != 1 || !e.archived(t, 0) || e.open(t) != 0 {
		t.Fatal("not reported and archived", c.reports(t, 2), e.archived(t, 0), e.open(t))
	}
	report(t, e)
	if c.reports(t, 2) != 1 || e.alarm("mint-differs") {
		t.Fatal("still open")
	}
}

// open is the number of open differing mints.
func (e *env) open(t *testing.T) int {
	t.Helper()
	list, err := e.L.OpenMints()
	must(t, err)
	return len(list)
}

// witnessUnpublished checks that the witness signature went nowhere but to reportMintSigs.
func (e *env) witnessUnpublished(t *testing.T, id uint64) {
	t.Helper()
	if _, ok := e.signed(t, cert.Mint, id); ok {
		t.Fatal("the witness signature is in the pipeline's records")
	}
	_, published, err := e.Pub.GetCert(cert.Mint, strconv.FormatUint(id, 10))
	must(t, err)
	if published {
		t.Fatal("the witness signature is published")
	}
}

// reportNode answers reportMintSigs with err without sending, while err is set, and counts the calls.
type reportNode struct {
	mintAdapter
	err   error
	calls int
}

func (n *reportNode) ReportMintSigs(ctx context.Context, f cert.Fact, sigs [][65]byte) (string, error) {
	n.calls++
	if n.err != nil {
		return "", n.err
	}
	return n.mintAdapter.ReportMintSigs(ctx, f, sigs)
}

// faulty puts a reportNode over the relayer's Mint adapter.
func (e *env) faulty(err error) *reportNode {
	n := &reportNode{mintAdapter: e.Ten.Mint, err: err}
	e.L.Ten.Mint = n
	return n
}

// witness is a cycle's comparison and report, the watchdog passing or not.
func witness(t *testing.T, e *env, watchdog bool) error {
	t.Helper()
	must(t, e.L.Refresh(ctx))
	e.L.WatchdogOK = watchdog
	must(t, loops.DepositStep(ctx, e.L))
	return loops.ReportMintStep(ctx, e.L)
}

// forged is a cluster whose deposit 0 was minted to another recipient by relayers 0 and 1.
func forged(t *testing.T) *cluster {
	t.Helper()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	c.forge(t, 0, 0, 1)
	return c
}

// The evidence cannot mint: it is given also while the watchdog fails and while Token is paused.
func TestWitnessWhileWatchdogFails(t *testing.T) {
	t.Parallel()
	c := forged(t)
	must(t, c.W.Token(0).PauseCall(ctx, "forged"))
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	e := c.Envs[2]
	must(t, witness(t, e, false))
	e.witnessUnpublished(t, 0)
	rec, err := c.W.Mint(0).MintRecord(ctx, 0)
	must(t, err)
	if c.reports(t, 2) != 1 || rec.Other != c.W.MintFact(0).StructHash(c.W.Bridge()) {
		t.Fatal(c.reports(t, 2))
	}
	// nothing else is signed
	if _, ok := e.signed(t, cert.Mint, 1); ok {
		t.Fatal("signed a mint while the watchdog fails")
	}
	if _, ok, _ := e.Store.SignedMint(1); ok {
		t.Fatal("recorded a mint while the watchdog fails")
	}
}

// A refused report and one that never landed stay open and are sent again after the back-off, also after a restart.
func TestReportRefusedOrLostIsSentAgain(t *testing.T) {
	t.Parallel()
	for _, failure := range []error{&contracts.CallError{NodeCode: 1, NodeMessage: "call to contract failed"},
		credits.ErrOutcomeUnknown} {
		c := forged(t)
		e := c.Envs[2]
		must(t, e.L.Refresh(ctx))
		n := e.faulty(failure)
		if err := witness(t, e, false); err == nil || n.calls != 1 || e.open(t) != 1 {
			t.Fatal(err, n.calls)
		}
		c.jump(t, 9*time.Minute)
		e.start(t) // restart in the middle
		must(t, e.Pipe.Restore(ctx))
		n = e.faulty(failure)
		must(t, witness(t, e, false))
		if n.calls != 0 || e.open(t) != 1 || !e.alarm("mint-differs") {
			t.Fatal("resent within the back-off", n.calls, e.L.Alarms)
		}
		c.jump(t, 2*time.Minute)
		n.err = nil
		must(t, witness(t, e, false))
		if n.calls != 1 || e.open(t) != 0 || c.reports(t, 2) != 1 {
			t.Fatal(n.calls, c.reports(t, 2))
		}
	}
}

// An outcome unknown for a report that did land is settled by reading the record.
func TestReportLandedWithUnknownOutcome(t *testing.T) {
	t.Parallel()
	c := forged(t)
	c.W.OutcomeUnknown(2, 1)
	e := c.Envs[2]
	if err := witness(t, e, true); !errors.Is(err, credits.ErrOutcomeUnknown) {
		t.Fatal(err)
	}
	if e.open(t) != 0 || c.reports(t, 2) != 1 {
		t.Fatal(e.open(t), c.reports(t, 2))
	}
}

// setTo relays set nonce of the identities ids to Mint, signed by two members of the one before.
func (c *cluster) setTo(t *testing.T, nonce uint64, ids []int, by ...int) {
	t.Helper()
	c.W.AdvanceCreditsBlocks(3)
	f := c.W.SignerSetFact(nonce, ids, false)
	if _, err := c.W.Mint(by[0]).Relay(ctx, c.W.Sign(f, by...)); err != nil {
		t.Fatalf("set %d: %v (%s)", nonce, err, c.W.LastRefusal())
	}
	c.W.AdvanceCreditsBlocks(3)
}

// After a set change Mint restarts its masks: an open report is sent once more, without waiting out the back-off.
func TestReportSentAgainAfterSetChange(t *testing.T) {
	t.Parallel()
	c := forged(t)
	e := c.Envs[2]
	must(t, e.L.Refresh(ctx))
	n := e.faulty(credits.ErrOutcomeUnknown)
	if err := witness(t, e, true); err == nil {
		t.Fatal("no error")
	}
	c.setTo(t, 1, []int{0, 2}, 0, 1)
	n.err = nil
	must(t, witness(t, e, true))
	if n.calls != 2 || e.open(t) != 0 || c.reports(t, 2) != 1 {
		t.Fatal(n.calls, e.open(t))
	}
}

// While this relayer is no member the report waits.
func TestReportWaitsForMembership(t *testing.T) {
	t.Parallel()
	c := forged(t)
	e := c.Envs[2]
	c.setTo(t, 1, []int{0, 1}, 0, 1)
	for range 2 {
		must(t, witness(t, e, true))
		c.jump(t, 25*time.Hour)
	}
	e.start(t)
	must(t, witness(t, e, true))
	if c.reports(t, 2) != 0 || e.open(t) != 1 || !e.alarm("mint-differs") {
		t.Fatal(c.reports(t, 2), e.L.Alarms)
	}
	c.setTo(t, 2, []int{0, 1, 2}, 0, 1)
	must(t, witness(t, e, true))
	if c.reports(t, 2) != 1 || e.open(t) != 0 {
		t.Fatal(c.reports(t, 2), e.open(t))
	}
}

// Once Mint is in mismatch for the id the evidence is in.
func TestOpenMintClosedByMismatch(t *testing.T) {
	t.Parallel()
	c := forged(t)
	e := c.Envs[2]
	must(t, e.L.Refresh(ctx))
	e.faulty(credits.ErrOutcomeUnknown)
	if err := witness(t, e, true); err == nil || e.open(t) != 1 {
		t.Fatal(err)
	}
	for _, i := range []int{0, 1} {
		must(t, witness(t, c.Envs[i], false))
	}
	if _, open, _ := c.W.Mint(0).Mismatch(ctx); !open {
		t.Fatal("no mismatch")
	}
	must(t, witness(t, e, true))
	if e.open(t) != 0 {
		t.Fatal("still open")
	}
}

// A record evicted before the report took place is told, not forgotten in silence.
func TestOpenMintEvictedUnreported(t *testing.T) {
	t.Parallel()
	c := forged(t)
	e := c.Envs[2]
	c.setTo(t, 1, []int{0, 1}, 0, 1)
	must(t, witness(t, e, true))
	c.jump(t, time.Hour)
	c.view(t, cert.VaultValues{NextDepositID: 300}, c.W.Mint(0))
	for i := 1; i <= 256; i++ {
		c.W.Deposit(user(2), 5*usd, 0)
		c.mintDirect(t, uint64(i), 0, 1)
	}
	c.jump(t, time.Minute)
	e.refresh(t)
	must(t, loops.ReportMintStep(ctx, e.L))
	if !e.alarm("mint-unreported") || e.open(t) != 0 {
		t.Fatal(e.L.Alarms, e.open(t))
	}
}

// bySigner are the identities in signer order: the bits of a mint record's mask.
func (c *cluster) bySigner() []int {
	ids := seq(len(c.Envs))
	slices.SortFunc(ids, func(a, b int) int {
		x, y := c.W.Identities[a].Signer.Address(), c.W.Identities[b].Signer.Address()
		return bytes.Compare(x[:], y[:])
	})
	return ids
}

// After a set change a mint record's mask speaks of other members: it keeps no report back.
func TestReportAfterSetChange(t *testing.T) {
	t.Parallel()
	for _, forged := range []bool{true, false} {
		c := newCluster(t, 3)
		c.W.Deposit(user(1), 100*usd, 0)
		c.finalize()
		order := c.bySigner()
		first, second, last := order[0], order[1], order[2]
		e := c.Envs[last]
		if forged {
			c.forge(t, 0, first, second)
		}
		e.refresh(t)
		must(t, loops.DepositStep(ctx, e.L))
		if !forged {
			c.mintDirect(t, 0, first, second)
		}
		c.W.AdvanceCreditsBlocks(5)
		set := c.W.SignerSetFact(1, []int{second, last}, false)
		if _, err := c.W.Mint(first).Relay(ctx, c.W.Sign(set, first, second)); err != nil {
			t.Fatalf("set: %v (%s)", err, c.W.LastRefusal())
		}
		c.W.AdvanceCreditsBlocks(5)
		e.refresh(t)
		rec, err := c.W.Mint(0).MintRecord(ctx, 0)
		must(t, err)
		if i := e.L.Self.MemberIndex[cert.TargetMint]; i != 1 || rec.Mask&(1<<i) == 0 {
			t.Fatal("the test needs the bit of another member", i, rec.Mask)
		}
		must(t, loops.ReportMintStep(ctx, e.L))
		report(t, e)
		c.W.AdvanceCreditsBlocks(2)
		if c.reports(t, last) != 1 {
			t.Fatal(forged, c.reports(t, last))
		}
	}
}

// Under a set that has not changed the mask still spares the fee.
func TestReportSparedWhenInTheMask(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	e := c.Envs[0]
	e.refresh(t)
	must(t, loops.DepositStep(ctx, e.L))
	c.mintDirect(t, 0, 0, 1)
	c.W.AdvanceCreditsBlocks(2)
	report(t, e)
	c.W.AdvanceCreditsBlocks(2)
	if c.reports(t, 0) != 0 {
		t.Fatal("paid for a signature already there")
	}
}

func seq(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}
