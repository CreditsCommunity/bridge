package loops_test

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// reports counts the reports in Mint's history by relayer i.
func (c *cluster) reports(t *testing.T, i int) (n int) {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetMint), 0, 100)
	must(t, err)
	for _, r := range rows {
		if r.Source != c.W.Identities[i].NodeWallet {
			continue
		}
		// every report, one that went alone and one of a reportMany
		for _, x := range contracts.CallEntries(cert.TargetMint, r, "") {
			if x.Report {
				n++
			}
		}
	}
	return n
}

func report(t *testing.T, e *env) {
	t.Helper()
	e.refresh(t)
	must(t, loops.ReportMintStep(ctx, e.L))
}

// deepBlocks is past twice the confirmations: a call made before them is deep.
const deepBlocks = 21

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
	c.W.AdvanceCreditsBlocks(deepBlocks)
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
	e.closesAfter(t, c, 11*time.Minute)
}

// closesAfter checks that the one open entry stays until d has passed, then closes and is archived.
func (e *env) closesAfter(t *testing.T, c *cluster, d time.Duration) {
	t.Helper()
	must(t, witness(t, e, true))
	if e.open(t) != 1 || e.archived(t, 0) {
		t.Fatal("closed early", e.open(t))
	}
	c.jump(t, d)
	must(t, witness(t, e, true))
	if e.open(t) != 0 || !e.archived(t, 0) {
		t.Fatal("not closed", e.open(t), e.archived(t, 0))
	}
	must(t, e.L.Refresh(ctx))
	if e.alarm("mint-differs") {
		t.Fatal("alarm after the close")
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
	// accepted, but nobody else reports: it stays, with its alarm and at no further fee
	for range 3 {
		c.jump(t, 25*time.Hour)
		report(t, e)
	}
	must(t, e.L.Refresh(ctx))
	if c.reports(t, 2) != 1 || e.archived(t, 0) || e.open(t) != 1 || !e.alarm("mint-differs") {
		t.Fatal(c.reports(t, 2), e.archived(t, 0), e.open(t), e.L.Alarms)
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

// A refused report and one that never landed are sent again after the back-off, also after a restart; an accepted one
// is not.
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
		c.jump(t, 25*time.Hour)
		e.start(t)
		n = e.faulty(nil)
		must(t, witness(t, e, false))
		if n.calls != 0 || c.reports(t, 2) != 1 || e.open(t) != 1 {
			t.Fatal(n.calls, c.reports(t, 2), e.open(t))
		}
	}
}

// A report whose outcome is unknown is sent once more after the back-off, though it landed: the bit in the mask alone
// proves nothing.
func TestReportLandedWithUnknownOutcome(t *testing.T) {
	t.Parallel()
	c := forged(t)
	c.W.OutcomeUnknown(2, 1)
	e := c.Envs[2]
	if err := witness(t, e, true); !errors.Is(err, credits.ErrOutcomeUnknown) {
		t.Fatal(err)
	}
	c.jump(t, 11*time.Minute)
	must(t, witness(t, e, true))
	c.jump(t, 25*time.Hour)
	must(t, witness(t, e, true))
	if e.open(t) != 1 || c.reports(t, 2) != 2 {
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

// After a set change Mint restarts its masks: an accepted report is sent once more, and a refused one does not wait
// out its back-off.
func TestReportSentAgainAfterSetChange(t *testing.T) {
	t.Parallel()
	for _, accepted := range []bool{true, false} {
		c := forged(t)
		e := c.Envs[2]
		must(t, e.L.Refresh(ctx))
		var failure error
		if !accepted {
			failure = credits.ErrOutcomeUnknown
		}
		n := e.faulty(failure)
		if err := witness(t, e, true); (err == nil) != accepted || n.calls != 1 {
			t.Fatal(err, n.calls)
		}
		c.setTo(t, 1, []int{0, 2}, 0, 1)
		n.err = nil
		must(t, witness(t, e, true))
		must(t, witness(t, e, true))
		if n.calls != 2 || e.open(t) != 1 {
			t.Fatal(accepted, n.calls, e.open(t))
		}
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
	if c.reports(t, 2) != 1 || e.open(t) != 1 {
		t.Fatal(c.reports(t, 2), e.open(t))
	}
}

// The witness signature is made only once the differing mint is deep.
func TestWitnessSignedOnlyWhenDeep(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	f := c.W.MintFact(0)
	c.forge(t, 0, 0, 1)
	e := c.Envs[2]
	young := e.shownAs(t, c, f.StructHash(c.W.Bridge()), false)
	must(t, witness(t, e, true))
	if _, ok, _ := e.Store.SignedMint(0); ok || c.reports(t, 2) != 0 || e.open(t) != 1 {
		t.Fatal("signed a mint that is not deep", ok, c.reports(t, 2))
	}
	young.on = false
	must(t, witness(t, e, true))
	if _, ok, _ := e.Store.SignedMint(0); !ok || c.reports(t, 2) != 1 {
		t.Fatal("not reported")
	}
}

// otherBlock is a node whose Mint record of deposit 0 is that of another block: made now, with the data of hash
// (replaced), or the same data made now.
type otherBlock struct {
	mintAdapter
	c        *cluster
	hash     [32]byte
	replaced bool
	on       bool
	madeMs   int64
}

func (b *otherBlock) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	r, err := b.mintAdapter.MintRecord(ctx, id)
	if b.on && err == nil && r.Status == 1 {
		r.TimeMs = b.madeMs
		if b.replaced {
			r.Hash = b.hash
		}
	}
	return r, err
}

// shownAs makes the relayer's node show the mint as made now, with hash if replaced. It lasts until a restart.
func (e *env) shownAs(t *testing.T, c *cluster, hash [32]byte, replaced bool) *otherBlock {
	t.Helper()
	must(t, e.L.Refresh(ctx))
	b := &otherBlock{mintAdapter: e.Ten.Mint, c: c, hash: hash, replaced: replaced, on: true, madeMs: c.W.NowMs()}
	e.L.Ten.Mint = b
	return b
}

// A replaced block: a differing mint that turns into the own one closes once that is deep, and no sooner.
func TestOpenMintBlockReplacedByTheRightMint(t *testing.T) {
	t.Parallel()
	c := forged(t)
	e := c.Envs[2]
	must(t, witness(t, e, true))
	c.jump(t, 11*time.Minute)
	e.shownAs(t, c, c.W.MintFact(0).StructHash(c.W.Bridge()), true)
	must(t, witness(t, e, true))
	if e.open(t) != 1 {
		t.Fatal("closed on a record that is not deep")
	}
	c.jump(t, 11*time.Minute)
	must(t, witness(t, e, true))
	if e.open(t) != 0 || !e.archived(t, 0) || c.reports(t, 2) != 1 {
		t.Fatal(e.open(t), c.reports(t, 2))
	}
}

// And the other way: a right mint that a replaced block turns into another is found, kept and reported when deep.
func TestOpenMintBlockReplacedByAnotherMint(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	c.mintDirect(t, 0, 0, 1)
	e := c.Envs[2]
	e.cycle(t)
	if e.open(t) != 0 {
		t.Fatal("a right mint is open")
	}
	b := e.shownAs(t, c, [32]byte{7}, true)
	must(t, witness(t, e, true))
	if e.open(t) != 1 || !e.alarm("mint-differs") || c.reports(t, 2) != 0 {
		t.Fatal(e.open(t), e.L.Alarms, c.reports(t, 2))
	}
	c.jump(t, time.Minute)
	e.L.Ten.Mint = b
	must(t, witness(t, e, true))
	if c.reports(t, 2) != 1 {
		t.Fatal("not reported once deep")
	}
}

// Once Mint is in mismatch for the id, deep, the evidence is in; nothing more is sent. A mismatch just opened closes
// nothing, however old the mint.
func TestOpenMintClosedByMismatch(t *testing.T) {
	t.Parallel()
	c := forged(t)
	c.jump(t, 11*time.Minute)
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
	e.closesAfter(t, c, time.Minute)
	if c.reports(t, 2) != 0 {
		t.Fatal("reported into a mismatch")
	}
}

// A conflict decision resolves the mismatch: a relayer that comes afterwards closes its entry and sends nothing.
func TestOpenMintClosedByResolvedConflict(t *testing.T) {
	t.Parallel()
	c := forged(t)
	own := c.W.MintFact(0).StructHash(c.W.Bridge())
	for _, i := range []int{0, 1} {
		must(t, witness(t, c.Envs[i], false))
	}
	p, err := c.W.Gov(0).Propose(ctx, "conflict", "0", hexutil.Encode(own[:]))
	must(t, err)
	for i := range 3 {
		_, err := c.W.Gov(i).Vote(ctx, p, true)
		must(t, err)
	}
	c.jump(t, 14*24*time.Hour+time.Hour)
	_, err = c.W.Gov(0).Execute(ctx, p)
	must(t, err)
	d, _, err := c.W.Gov(0).Decision(ctx, p)
	must(t, err)
	if _, err := c.W.Mint(0).Relay(ctx, c.W.Sign(d.Fact(), 0, 1)); err != nil {
		t.Fatalf("conflict: %v (%s)", err, c.W.LastRefusal())
	}
	c.W.AdvanceCreditsBlocks(2) // the call has its outcome, not yet deep
	if _, open, _ := c.W.Mint(0).Mismatch(ctx); open {
		t.Fatal("still in mismatch")
	}
	e := c.Envs[2]
	must(t, witness(t, e, true))
	if e.open(t) != 1 || c.reports(t, 2) != 0 {
		t.Fatal("closed on a resolution that is not deep", e.open(t), c.reports(t, 2))
	}
	c.jump(t, time.Minute)
	must(t, witness(t, e, true))
	if e.open(t) != 0 || !e.archived(t, 0) || c.reports(t, 2) != 0 {
		t.Fatal(e.open(t), c.reports(t, 2))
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
	report(t, e)
	if e.open(t) != 1 {
		t.Fatal("closed on an eviction that is not deep")
	}
	c.jump(t, time.Minute)
	report(t, e)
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
		c.W.AdvanceCreditsBlocks(deepBlocks)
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

// resolve settles the mismatch of deposit id for this world's data by a conflict decision of Gov.
func (c *cluster) resolve(t *testing.T, id uint64, after int) {
	t.Helper()
	own := c.W.MintFact(id).StructHash(c.W.Bridge())
	p, err := c.W.Gov(0).Propose(ctx, "conflict", strconv.FormatUint(id, 10), hexutil.Encode(own[:]))
	must(t, err)
	for i := range 3 {
		_, err := c.W.Gov(i).Vote(ctx, p, true)
		must(t, err)
	}
	c.jump(t, 14*24*time.Hour+time.Hour)
	_, err = c.W.Gov(0).Execute(ctx, p)
	must(t, err)
	d, _, err := c.W.Gov(0).Decision(ctx, p)
	must(t, err)
	if _, err := c.W.Mint(0).Relay(ctx, c.W.Sign(d.Fact(), 0, 1)); err != nil {
		t.Fatalf("conflict: %v (%s)", err, c.W.LastRefusal())
	}
	c.W.AdvanceCreditsBlocks(after)
}

// Mint opens one mismatch at a time: the reports taken while another is open raise nothing, and nothing looks at them
// again when it ends. They are sent again then.
func TestSecondForgedMintOpensAfterTheFirstIsResolved(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.W.Deposit(user(2), 100*usd, 0)
	c.finalize()
	c.forge(t, 0, 0, 1)
	c.forge(t, 1, 0, 1)
	for _, i := range []int{0, 1, 0} {
		must(t, witness(t, c.Envs[i], false))
	}
	m, open, err := c.W.Mint(0).Mismatch(ctx)
	must(t, err)
	if !open || m.DepositID != 0 || c.reports(t, 0) != 2 || c.reports(t, 1) != 2 {
		t.Fatal(open, m.DepositID, c.reports(t, 0), c.reports(t, 1))
	}
	// while the first is open, nothing is sent again
	c.jump(t, 25*time.Hour)
	for _, i := range []int{0, 1} {
		must(t, witness(t, c.Envs[i], false))
	}
	if c.reports(t, 0) != 2 || c.reports(t, 1) != 2 {
		t.Fatal(c.reports(t, 0), c.reports(t, 1))
	}
	c.resolve(t, 0, deepBlocks)
	for _, i := range []int{0, 1} {
		c.Envs[i].start(t) // a restart in between
		must(t, witness(t, c.Envs[i], false))
	}
	m, open, err = c.W.Mint(0).Mismatch(ctx)
	must(t, err)
	if !open || m.DepositID != 1 {
		t.Fatal("the second did not open", open, m.DepositID)
	}
	c.W.AdvanceCreditsBlocks(deepBlocks)
	must(t, witness(t, c.Envs[0], false))
	if c.reports(t, 0) != 3 {
		t.Fatal("sent again", c.reports(t, 0))
	}
}

// noBit is a node whose record of a mint carries no member's bit: the block with the report was replaced.
type noBit struct{ mintAdapter }

func (n noBit) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	r, err := n.mintAdapter.MintRecord(ctx, id)
	r.OtherMask = 0
	return r, err
}

// An accepted report that the record does not show once the acceptance is deep is sent again, after the back-off.
func TestAcceptedReportLostWithItsBlock(t *testing.T) {
	t.Parallel()
	c := forged(t)
	e := c.Envs[2]
	must(t, witness(t, e, true))
	lost := func() {
		t.Helper()
		must(t, e.L.Refresh(ctx))
		e.L.Ten.Mint = noBit{e.Ten.Mint}
		must(t, loops.ReportMintStep(ctx, e.L))
	}
	c.W.AdvanceCreditsBlocks(5)
	lost()
	if c.reports(t, 2) != 1 {
		t.Fatal("before the acceptance is deep", c.reports(t, 2))
	}
	c.W.AdvanceCreditsBlocks(deepBlocks)
	lost()
	if c.reports(t, 2) != 1 {
		t.Fatal("within the back-off", c.reports(t, 2))
	}
	c.jump(t, 11*time.Minute)
	lost()
	c.W.AdvanceCreditsBlocks(2)
	if c.reports(t, 2) != 2 {
		t.Fatal(c.reports(t, 2))
	}
}

// history is a node whose Mint history fails (err) or never ends.
type history struct {
	credits.Chain
	err error
}

func (h history) ContractTxs(_ context.Context, _ [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if h.err != nil {
		return nil, h.err
	}
	rows := make([]credits.ContractTx, limit)
	for i := range rows {
		rows[i] = credits.ContractTx{ID: credits.TxID{Seq: 1<<50 - offset - int64(i)}}
	}
	return rows, nil
}

func TestHistoryScanNeverStopsTheReports(t *testing.T) {
	t.Parallel()
	for _, failure := range []error{errors.New("connection refused"), nil} {
		c := forged(t)
		e := c.Envs[2]
		must(t, e.L.Refresh(ctx))
		must(t, loops.DepositStep(ctx, e.L))
		e.L.Chain = history{e.L.Chain, failure}
		err := loops.ReportMintStep(ctx, e.L)
		c.W.AdvanceCreditsBlocks(2)
		if failure != nil && !errors.Is(err, failure) || failure == nil && err != nil || c.reports(t, 2) != 1 || !e.alarm("mint-history-incomplete") {
			t.Fatal(err, c.reports(t, 2), e.L.Alarms)
		}
	}
}

// A scan may end between the block of the resolving call, deep, and the block of its state, not yet: the floor stays
// below the call, so that the next pass reads it again.
func TestResolutionKnownAfterAScanEndingBeforeItsState(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.W.Deposit(user(2), 100*usd, 0)
	c.finalize()
	c.forge(t, 0, 0, 1)
	c.forge(t, 1, 0, 1)
	for _, i := range []int{0, 1, 0} {
		must(t, witness(t, c.Envs[i], false))
	}
	// the confirmations: the call's block is the newest deep one, its state one above
	c.resolve(t, 0, 10)
	for _, i := range []int{0, 1} {
		must(t, witness(t, c.Envs[i], false))
	}
	for range 2 {
		c.W.AdvanceCreditsBlocks(deepBlocks)
		for _, i := range []int{0, 1} {
			must(t, witness(t, c.Envs[i], false))
		}
	}
	m, open, err := c.W.Mint(0).Mismatch(ctx)
	must(t, err)
	if !open || m.DepositID != 1 {
		t.Fatal("the second did not open", open, m.DepositID)
	}
}

// strangers is a node whose Mint history holds relays of a conflict decision that never got a state row: anyone can
// send one that fails and whose outcome the node forgets.
type strangers struct {
	credits.Chain
	rows []credits.ContractTx
}

func (s *strangers) relay(seq int64, id uint64) {
	text := func(v string) *general.Variant { return &general.Variant{VString: &v} }
	s.rows = append(s.rows, credits.ContractTx{ID: credits.TxID{Seq: seq, Index: 1000 + int32(len(s.rows))},
		Kind: credits.KindCall, Method: "relay", Source: [32]byte{66}, State: credits.StatePending,
		Params: []*general.Variant{text("Decision"), text("1|11|1"), text(strconv.FormatUint(id, 10) + "|0x00")}})
}

// later adds a row nobody asked for: a call is given up by the age of the history's newest row.
func (s *strangers) later(seq int64) {
	s.rows = append(s.rows, credits.ContractTx{ID: credits.TxID{Seq: seq, Index: 999}, Kind: credits.KindTransfer})
}

func (s *strangers) ContractTxs(ctx context.Context, c [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	all := slices.Clone(s.rows)
	for from := int64(0); ; from += 100 {
		page, err := s.Chain.ContractTxs(ctx, c, from, 100)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < 100 {
			break
		}
	}
	slices.SortFunc(all, func(a, b credits.ContractTx) int {
		if a.ID.Seq != b.ID.Seq {
			return int(b.ID.Seq - a.ID.Seq)
		}
		return int(b.ID.Index - a.ID.Index)
	})
	n := int64(len(all))
	return all[min(offset, n):min(offset+limit, n)], nil
}

// A relay without outcome is not the end of a conflict: it closes nothing, it resends only what Mint's own state
// allows, and at the pace of the back-off.
func TestStrangersFailedRelaysDoNotEndAConflict(t *testing.T) {
	t.Parallel()
	c := forged(t)
	e := c.Envs[2]
	node := &strangers{}
	step := func() {
		t.Helper()
		must(t, e.L.Refresh(ctx))
		node.Chain = c.W.Chain()
		e.L.Chain = node
		must(t, loops.DepositStep(ctx, e.L))
		must(t, loops.ReportMintStep(ctx, e.L))
		c.W.AdvanceCreditsBlocks(2)
	}
	step()
	// a relay keyed by an id, then long enough for it to be given up
	round := func(id uint64, wait time.Duration) int {
		t.Helper()
		c.W.AdvanceCreditsBlocks(2)
		must(t, e.L.Refresh(ctx))
		node.relay(e.L.Health.Head, id)
		c.jump(t, wait)
		must(t, e.L.Refresh(ctx))
		node.later(e.L.Health.Head)
		step()
		if e.open(t) != 1 {
			t.Fatal("closed by a failed relay")
		}
		return c.reports(t, 2)
	}
	// sent again, then not before an hour, then not before a day: the attempts are kept
	for i, r := range []struct {
		id   uint64
		wait time.Duration
		want int
	}{{5, 25 * time.Minute, 2}, {6, 25 * time.Minute, 2}, {7, 40 * time.Minute, 3}, {8, 2 * time.Hour, 3},
		// the day is over: the one owed since the relay of 8 goes
		{0, 25 * time.Hour, 4},
		// one keyed by the entry's own id says nothing of another conflict
		{0, 25 * time.Hour, 4}} {
		if got := round(r.id, r.wait); got != r.want {
			t.Fatal("round", i, got, "reports, want", r.want)
		}
	}
	// what strangers make stored stays bounded
	must(t, e.L.Refresh(ctx))
	for id := range uint64(60) {
		node.relay(e.L.Health.Head, 100+id)
	}
	c.jump(t, 25*time.Minute)
	must(t, e.L.Refresh(ctx))
	node.later(e.L.Health.Head)
	step()
	raw, ok, err := e.Store.Report("mintHistory")
	must(t, err)
	var h struct {
		Unsure map[string]int64 `json:"unsure"`
	}
	must(t, json.Unmarshal(raw, &h))
	if !ok || len(h.Unsure) == 0 || len(h.Unsure) > 16 {
		t.Fatal(len(h.Unsure))
	}
}

// While Mint is in the conflict a relay without outcome names, it has not ended: nothing is sent.
func TestFailedRelayOfTheOpenConflictResendsNothing(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.W.Deposit(user(2), 100*usd, 0)
	c.finalize()
	c.forge(t, 0, 0, 1)
	c.forge(t, 1, 0, 1)
	for _, i := range []int{0, 1, 0} {
		must(t, witness(t, c.Envs[i], false))
	}
	e := c.Envs[0]
	node := &strangers{}
	c.W.AdvanceCreditsBlocks(2)
	must(t, e.L.Refresh(ctx))
	node.relay(e.L.Health.Head, 0)
	c.jump(t, 25*time.Hour)
	must(t, e.L.Refresh(ctx))
	node.later(e.L.Health.Head)
	node.Chain = c.W.Chain()
	e.L.Chain = node
	must(t, loops.ReportMintStep(ctx, e.L))
	c.W.AdvanceCreditsBlocks(2)
	if c.reports(t, 0) != 2 {
		t.Fatal(c.reports(t, 0))
	}
}
