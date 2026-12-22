// Regression tests of review gate G3, Part A.
package loops_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/merkle"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// ---- C-1: an unaccounted key delays a set, it does not stop the sets ------------------------------------------

// badRotation makes member i rotate to a key Bonds holds for member holder's wallet, so Bonds never binds it to i.
func (c *cluster) badRotation(t *testing.T, i, holder int) {
	t.Helper()
	bad := newKey(t)
	c.bindInBondsOnly(t, holder, bad)
	c.rotate(t, i, bad)
}

// wait moves the time on by d and runs the cycles that follow.
func (c *cluster) wait(t *testing.T, d time.Duration) {
	t.Helper()
	c.jump(t, d)
	c.waivedSets(t)
}

func (c *cluster) signedBy(t *testing.T, want bool, sets ...uint64) {
	t.Helper()
	for i, e := range c.Envs {
		for _, n := range sets {
			if e.setSigned(t, n) != want {
				t.Fatalf("relayer %d: set %d signed %v, want %v (%v)", i, n, !want, want, e.L.Alarms)
			}
		}
	}
}

func TestOneMemberDoesNotStallSets(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.badRotation(t, 1, 3)
	c.rotate(t, 2, newKey(t))
	c.waivedSets(t)
	c.wait(t, loops.SetUnboundGrace-time.Hour)
	c.signedBy(t, false, 1, 2)
	if !c.Envs[0].alarm(loops.AlarmSetUnboundKey) {
		t.Fatal(c.Envs[0].L.Alarms)
	}
	c.wait(t, time.Hour)
	c.signedBy(t, true, 1, 2)
	if !c.Envs[0].alarm(loops.AlarmSetGraceKey) {
		t.Fatal(c.Envs[0].L.Alarms)
	}
	for range 3 {
		c.pipe(t)
	}
	if got := c.W.CopyNonce(copyTargets[0]); got != 2 {
		t.Fatal("Token's copy", got)
	}
}

// A pair held since an earlier set does not wait again, however the sets are applied in between; a new one does.
func TestGraceCountsFromTheFirstSetOfThePair(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.badRotation(t, 1, 3)
	c.waivedSets(t)
	c.wait(t, loops.SetUnboundGrace)
	c.signedBy(t, true, 1)
	for range 3 {
		c.pipe(t)
	}
	if got := c.W.CopyNonce(copyTargets[0]); got != 1 {
		t.Fatal("Token's copy", got)
	}
	c.jump(t, 0) // the watches saw the blocks of the pipelines' waits
	c.rotate(t, 2, newKey(t))
	c.waivedSets(t)
	c.signedBy(t, true, 2)
	c.badRotation(t, 0, 3)
	c.waivedSets(t)
	c.signedBy(t, false, 3)
	c.wait(t, loops.SetUnboundGrace)
	c.signedBy(t, true, 3)
}

func TestSetWithTUnaccountedKeysNeverSigned(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4) // T is 3
	for i := range 3 {
		c.badRotation(t, i, 3)
	}
	c.waivedSets(t)
	for range 3 {
		c.wait(t, loops.SetUnboundGrace)
	}
	c.signedBy(t, true, 1, 2)
	c.signedBy(t, false, 3)
	if !c.Envs[0].alarm(loops.AlarmSetUnboundKey) {
		t.Fatal(c.Envs[0].L.Alarms)
	}
}

// noHistory cannot read one contract's history.
type noHistory struct {
	credits.Chain
	of   [32]byte
	fail *bool
}

func (n noHistory) ContractTxs(ctx context.Context, c [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if c == n.of && *n.fail {
		return nil, errors.New("connection refused")
	}
	return n.Chain.ContractTxs(ctx, c, offset, limit)
}

// M-6, and a failed read starts no grace: set 2's new key cannot be judged without Bonds' history.
func TestUnreadableHistoryStopsOnlyItsSets(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.badRotation(t, 1, 3)
	c.rotate(t, 2, newKey(t))
	fail := true
	e := c.Envs[0]
	e.L.Chain = noHistory{e.L.Chain, c.W.Address(cert.TargetBonds), &fail}
	step := func() error {
		e.refresh(t)
		return loops.SetsStep(ctx, e.L)
	}
	_ = step()
	c.jump(t, loops.SetUnboundGrace+time.Hour)
	_ = step()
	c.W.AdvanceCreditsBlocks(10)
	err := step()
	if err == nil || !e.setSigned(t, 1) || e.setSigned(t, 2) {
		t.Fatal(err, e.setSigned(t, 1), e.setSigned(t, 2), e.L.Alarms)
	}
	fail = false
	for range 2 {
		for _, x := range c.Envs[1:] {
			x.sets(t)
		}
		c.W.AdvanceCreditsBlocks(10)
	}
	c.collectAndSet(t, c.Envs...)
	c.collectAndSet(t, c.Envs...)
	if !e.setSigned(t, 2) {
		t.Fatal(e.L.Alarms)
	}
}

// longHistory answers every read of one contract's history with rows nobody asked about, without end. With lost, the
// rows after the first page are gone, which restarts the pass.
type longHistory struct {
	credits.Chain
	of    [32]byte
	lost  bool
	reads *int
}

func (l longHistory) ContractTxs(ctx context.Context, c [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if c != l.of {
		return l.Chain.ContractTxs(ctx, c, offset, limit)
	}
	*l.reads++
	if l.lost && offset > 0 {
		return nil, nil
	}
	rows := make([]credits.ContractTx, limit)
	for i := range rows {
		rows[i] = credits.ContractTx{ID: credits.TxID{Seq: 1 << 40, Index: int32(1<<30 - offset - int64(i))},
			Kind: credits.KindTransfer}
	}
	return rows, nil
}

// A history longer than a scan reads is a definite answer, so the grace runs; a history that loses rows is a failed
// read, so it does not. Anyone can lengthen Bonds' history: that must not stop the sets.
func TestHistoryBeyondTheLimit(t *testing.T) {
	t.Parallel()
	for name, lost := range map[string]bool{"too long": false, "rows lost": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t, 4)
			c.rotate(t, 2, newKey(t))
			e := c.Envs[0]
			reads := 0
			e.L.Chain = longHistory{e.L.Chain, c.W.Address(cert.TargetBonds), lost, &reads}
			e.L.SetMaxPages(30)
			step := func() {
				e.refresh(t)
				_ = loops.SetsStep(ctx, e.L)
			}
			step()
			c.W.AdvanceCreditsBlocks(10)
			step()
			if e.setSigned(t, 1) {
				t.Fatal("signed before the grace")
			}
			c.jump(t, loops.SetUnboundGrace)
			step()
			c.W.AdvanceCreditsBlocks(10)
			step()
			if e.setSigned(t, 1) == lost || e.alarm(loops.AlarmSetGraceKey) == lost {
				t.Fatal(e.setSigned(t, 1), e.L.Alarms)
			}
			// the answer is kept: a longer history stays longer, and is not read again each cycle
			before := reads
			step()
			if !lost && reads != before {
				t.Fatal("read again", reads-before)
			}
		})
	}
}

// ---- I-3: a set first seen at or before an uncertain block is dated again ------------------------------------

func TestSetDatedAgainAfterAReplacedBlock(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 4)
	c.rotate(t, 1, newKey(t))
	e := c.Envs[0]
	e.sets(t)
	c.W.AdvanceCreditsBlocks(1)
	c.W.ReplaceCreditsBlock(e.L.Health.Head)
	e.refresh(t)
	c.jump(t, 10*time.Minute) // far past proofDepth, every block watched
	e.sets(t)
	if e.setSigned(t, 1) {
		t.Fatal("signed on the date of a replaced block", e.L.Health.LastUncertain)
	}
	if e.L.Health.LastUncertain == 0 {
		t.Fatal("no uncertain block")
	}
	c.W.AdvanceCreditsBlocks(10)
	e.sets(t)
	if !e.setSigned(t, 1) {
		t.Fatal(e.L.Alarms)
	}
}

// ---- I-2: old withdrawals --------------------------------------------------------------------------------------

// foldedCustody has folded the first n buckets; fold is what it gives for fold 0, none when zero.
type foldedCustody struct {
	contracts.Custody
	n    uint64
	fold [32]byte
}

func (f foldedCustody) WithdrawalRoot(ctx context.Context, b uint64) ([32]byte, bool, error) {
	if b < f.n {
		return [32]byte{}, false, nil
	}
	return f.Custody.WithdrawalRoot(ctx, b)
}

func (f foldedCustody) WithdrawalFoldRoot(context.Context, uint64) ([32]byte, bool, error) {
	return f.fold, f.fold != [32]byte{}, nil
}

// compactedWithdrawals is 520 records, of which Custody has compacted the first 256.
func compactedWithdrawals(t *testing.T) *wcluster {
	t.Helper()
	c := newWithdrawals(t, 3, 3000*usd)
	for i := range 520 {
		c.record(t, c.burn(t, 5*usd+50_000))
		if i%100 == 99 {
			c.deep(t)
		}
	}
	c.deep(t)
	return c
}

func TestLateRelayerPassesAFold(t *testing.T) {
	t.Parallel()
	c := compactedWithdrawals(t)
	e := c.Envs[0]
	e.L.Ten.Custody = foldedCustody{Custody: e.L.Ten.Custody, n: 1}
	gone := 0
	for range 3 {
		c.sign(t, e)
		if e.alarm(loops.AlarmWithdrawalGone) {
			gone++
		}
		c.deep(t)
	}
	if got := e.cursor(t, store.CurNextWithdrawalToSign); got != 520 || !e.claimed(t, 519) || !e.claimed(t, 256) {
		t.Fatal(got, e.L.Alarms)
	}
	if e.claimed(t, 0) || e.claimed(t, 255) || gone > 1 {
		t.Fatal("unverified signed, or alarm repeated", gone)
	}
}

// claimedVault shows the ids below n as claimed.
type claimedVault struct {
	evm.VaultReader
	n uint64
}

func (v claimedVault) Claimed(_ context.Context, id, _ uint64) (bool, error) { return id < v.n, nil }

// noTokenBelow fails the test when an old request is read.
type noTokenBelow struct {
	contracts.Token
	t *testing.T
	n uint64
}

func (k noTokenBelow) Burn(ctx context.Context, id uint64) (contracts.BurnRecord, bool, error) {
	if id < k.n {
		k.t.Error("read the request of a claimed withdrawal", id)
	}
	return k.Token.Burn(ctx, id)
}

func TestClaimedWithdrawalsSkipped(t *testing.T) {
	t.Parallel()
	c := compactedWithdrawals(t)
	e := c.Envs[0]
	e.L.Vault = claimedVault{e.L.Vault, 300}
	e.L.Ten.Token = noTokenBelow{e.L.Ten.Token, t, 300}
	e.L.Ten.Custody = foldedCustody{Custody: e.L.Ten.Custody, n: 1}
	c.sign(t, e)
	c.sign(t, e)
	if got := e.cursor(t, store.CurNextWithdrawalToSign); got != 520 || !e.claimed(t, 300) || !e.claimed(t, 519) {
		t.Fatal(got, e.L.Alarms)
	}
	for _, id := range []uint64{0, 255, 256, 299} {
		if e.claimed(t, id) {
			t.Fatal("signed a claimed one", id)
		}
	}
	if e.alarm(loops.AlarmWithdrawalGone) {
		t.Fatal(e.L.Alarms)
	}
}

// An unclaimed id of a folded bucket is signed once the archive's requests give the fold root, and only then.
func TestFoldedWithdrawalVerifiedUnderTheFoldRoot(t *testing.T) {
	t.Parallel()
	c := compactedWithdrawals(t)
	var roots [][32]byte
	for b := range uint64(2) {
		r, ok, err := c.W.Custody(0).WithdrawalRoot(ctx, b)
		must(t, err)
		if !ok {
			t.Fatal("no root", b)
		}
		roots = append(roots, r)
	}
	for i, fold := range [][32]byte{merkle.Fold(roots), {1}} {
		e := c.Envs[i]
		e.L.SetFoldBuckets(2)
		e.L.Ten.Custody = foldedCustody{Custody: e.L.Ten.Custody, n: 2, fold: fold}
		for range 40 { // the list is retried some ids a step
			c.sign(t, e)
			c.deep(t)
		}
		want := i == 0
		for _, id := range []uint64{0, 100, 255} {
			if e.claimed(t, id) != want {
				t.Fatal(i, fmt.Sprint("claim ", id, " signed ", !want), e.L.Alarms)
			}
		}
		if !e.claimed(t, 519) {
			t.Fatal(e.L.Alarms)
		}
	}
}

// A compacted bucket that cannot be proven holds back its own ids, not the records Custody keeps in full.
func TestOldBucketDoesNotHoldBackKeptRecords(t *testing.T) {
	t.Parallel()
	c := compactedWithdrawals(t)
	e := c.Envs[0]
	e.L.Ten.Token = otherToken{e.L.Ten.Token, map[uint64]func(*contracts.BurnRecord){
		100: func(b *contracts.BurnRecord) { b.Amount++ }}}
	c.sign(t, e)
	if !e.claimed(t, 256) || !e.claimed(t, 519) || e.claimed(t, 0) ||
		e.cursor(t, store.CurNextWithdrawalToSign) != 0 || !e.alarm("burn-record-differs") {
		t.Fatal(e.L.Alarms)
	}
}

// A full list takes no more: the cursor stays on the id, and the kept records are signed all the same.
func TestFullOldListHoldsTheCursor(t *testing.T) {
	t.Parallel()
	c := compactedWithdrawals(t)
	e := c.Envs[0]
	var old []uint64
	for i := range uint64(256) {
		old = append(old, 1_000_000+i)
	}
	data, err := json.Marshal(old)
	must(t, err)
	must(t, e.Store.PutReport("oldWithdrawals", data))
	e.L.Ten.Custody = foldedCustody{Custody: e.L.Ten.Custody, n: 1}
	e.L.Vault = claimedVault{e.L.Vault, 10}
	c.sign(t, e)
	if e.cursor(t, store.CurNextWithdrawalToSign) != 10 || !e.claimed(t, 519) || !e.alarm(loops.AlarmWithdrawalGone) {
		t.Fatal(e.cursor(t, store.CurNextWithdrawalToSign), e.L.Alarms)
	}
}

// blockPublish makes publishing the withdrawal file of id fail until the returned function is called.
func (e *env) blockPublish(t *testing.T, id uint64) func() {
	t.Helper()
	bridge := e.W.Bridge()
	path := filepath.Join(e.PubDir, strconv.FormatUint(e.W.ChainID(), 10), base58.Encode(bridge[:]), "withdrawals",
		strconv.FormatUint(id, 10)+".json")
	must(t, os.MkdirAll(filepath.Join(path, "in-the-way"), 0o755))
	return func() { must(t, os.RemoveAll(path)) }
}

// failedStep is the two runs of the step that reach the publish of a record seen for the first time.
func (c *wcluster) failedStep(t *testing.T, e *env) {
	t.Helper()
	e.withdraw(t)
	c.W.AdvanceCreditsBlocks(10)
	e.refresh(t)
	if err := loops.WithdrawalStep(ctx, e.L); err == nil {
		t.Fatal("the publish did not fail")
	}
}

func TestFailedPublishIsTriedAgain(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.burn(t, 10*usd)
	c.record(t, id)
	e := c.Envs[0]
	unblock := e.blockPublish(t, id)
	c.failedStep(t, e)
	if e.claimed(t, id) || e.cursor(t, store.CurNextWithdrawalToSign) != 0 {
		t.Fatal("passed an unpublished one")
	}
	unblock()
	e.withdraw(t)
	if !e.claimed(t, id) || e.cursor(t, store.CurNextWithdrawalToSign) != 1 {
		t.Fatal(e.L.Alarms)
	}
}

func TestFailedPublishKeepsAnOldWithdrawal(t *testing.T) {
	t.Parallel()
	c := compactedWithdrawals(t)
	e := c.Envs[0]
	must(t, e.Store.PutReport("oldWithdrawals", []byte("[0]")))
	must(t, e.Store.SetCursor(store.CurNextWithdrawalToSign, 520))
	unblock := e.blockPublish(t, 0)
	c.failedStep(t, e)
	if raw, _, err := e.Store.Report("oldWithdrawals"); err != nil || string(raw) != "[0]" {
		t.Fatal("dropped from the list", string(raw), err)
	}
	unblock()
	e.withdraw(t)
	if raw, _, err := e.Store.Report("oldWithdrawals"); err != nil || !e.claimed(t, 0) || string(raw) == "[0]" {
		t.Fatal(string(raw), err, e.L.Alarms)
	}
}

// ---- I-5: a late relayer is credited for a mint it verifies ----------------------------------------------------

func TestLateRelayerReportsAMatchingMint(t *testing.T) {
	t.Parallel()
	for name, wait := range map[string]time.Duration{"in time": 0, "late": 11 * time.Minute} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t, 3)
			c.W.Deposit(user(1), 100*usd, 0)
			c.finalize()
			c.mintDirect(t, 0, 0, 1)
			c.W.AdvanceCreditsBlocks(deepBlocks)
			c.jump(t, wait)
			e := c.Envs[2]
			must(t, witness(t, e, true))
			c.W.AdvanceCreditsBlocks(2)
			must(t, witness(t, e, true))
			want := 1
			if wait > 0 {
				want = 0
			}
			if got := c.reports(t, 2); got != want {
				t.Fatal("reports", got)
			}
			if _, ok := e.signed(t, cert.Mint, 0); ok {
				t.Fatal("a certificate was made")
			}
			if _, ok, err := e.Pub.GetCert(cert.Mint, "0"); err != nil || ok {
				t.Fatal("published", err)
			}
			rec, err := c.W.Mint(0).MintRecord(ctx, 0)
			must(t, err)
			e.refresh(t)
			if bit := rec.Mask & (1 << e.L.Self.MemberIndex[cert.TargetMint]); (bit != 0) != (wait == 0) {
				t.Fatalf("mask %b", rec.Mask)
			}
			if e.open(t) != 0 {
				t.Fatal("taken for a differing mint")
			}
		})
	}
}

// ---- parked: a confirmed end of a conflict resets the back-off once --------------------------------------------

func TestConfirmedEndResetsTheBackOffOnce(t *testing.T) {
	t.Parallel()
	c := forged(t)
	e := c.Envs[2]
	refused := &contracts.CallError{NodeCode: 1, NodeMessage: "call to contract failed"}
	must(t, e.L.Refresh(ctx))
	n := e.faulty(refused)
	for _, wait := range []time.Duration{0, 11 * time.Minute, 2 * time.Hour} {
		c.jump(t, wait)
		_ = witness(t, e, false)
	}
	if n.calls != 3 {
		t.Fatal(n.calls)
	}
	// the end of a conflict of another id, as the history scan stores it
	must(t, e.L.Refresh(ctx))
	must(t, e.Store.PutReport("mintHistory", fmt.Appendf(nil, `{"ends":{"7":%d}}`, e.L.Health.Head-30)))
	_ = witness(t, e, false)
	if n.calls != 4 {
		t.Fatal("the back-off was not reset", n.calls)
	}
	_ = witness(t, e, false)
	c.jump(t, 11*time.Minute)
	_ = witness(t, e, false)
	_ = witness(t, e, false)
	if n.calls != 5 {
		t.Fatal("reset more than once", n.calls)
	}
}

// ---- I-1 in the deposit cursors: an evicted record read at the head is not yet a fact -----------------------------

// shownEvicted is a node that shows Mint's records as evicted while on is set.
type shownEvicted struct {
	mintAdapter
	on *bool
}

func (s shownEvicted) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	if *s.on {
		return contracts.MintRecord{Status: 2}, nil
	}
	return s.mintAdapter.MintRecord(ctx, id)
}

func TestEvictedRecordPassesTheCursorsOnlyWhenDeep(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	e := c.Envs[0]
	on := true
	e.L.Ten.Mint = shownEvicted{e.L.Ten.Mint, &on}
	cursors := func() (uint64, uint64) {
		return e.cursor(t, store.CurNextDeposit), e.cursor(t, "nextMintToReport")
	}
	e.cycle(t)
	if d, r := cursors(); d != 0 || r != 0 {
		t.Fatal("passed on a read at the head", d, r)
	}
	// the block is replaced and the record is not there: the id is handled again
	on = false
	e.refresh(t)
	c.W.ReplaceCreditsBlock(e.L.Health.Head)
	e.refresh(t)
	c.jump(t, 10*time.Minute)
	e.cycle(t)
	if _, ok := e.signed(t, cert.Mint, 0); !ok {
		t.Fatal("not signed", e.L.Alarms)
	}
	// evicted again: the first reading of before the replaced block does not count
	on = true
	e.cycle(t)
	if d, r := cursors(); d != 0 || r != 0 {
		t.Fatal("passed on an old reading", d, r)
	}
	c.W.AdvanceCreditsBlocks(10)
	e.cycle(t)
	if d, r := cursors(); d != 1 || r != 1 {
		t.Fatal("never passed", d, r, e.L.Alarms)
	}
}
