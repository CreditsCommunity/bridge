package contracts

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// setMembers replaces the copy that getSignerSet answers with one of the given node wallets.
func (p *pauseStub) setMembers(wallets ...[32]byte) {
	set := "2|1700000000000|"
	for i, w := range wallets {
		if i > 0 {
			set += ","
		}
		set += "0x00000000000000000000000000000000000000" + string("0123456789abcdef"[i]) + "1:" + b58(w) +
			":0x00000000000000000000000000000000000000" + string("0123456789abcdef"[i]) + "2"
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.copySet = set
}

func (p *pauseStub) later(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nowMs += d.Milliseconds()
}

// state puts the state row of a call at the head of the history.
func (p *pauseStub) stateRow(call *api.SealedTransaction, success bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.id++
	p.history = append([]*api.SealedTransaction{{
		ID: &api.TransactionId{PoolSeq: p.id},
		Trxn: &api.Transaction{Source: address0[:], Target: address0[:], Amount: &general.Amount{},
			Balance: &general.Amount{}, Fee: &api.AmountCommission{}, Type: api.TransactionType_TT_ContractState,
			SmartInfo: &api.SmartTransInfo{VSmartState: &api.SmartStateTransInfo{Success: success,
				StartTransaction: call.ID, ExecutionFee: &general.Amount{}}}},
	}}, p.history...)
}

func (p *pauseStub) pausedBy(w [32]byte) {
	p.set("1|1|" + hexutil.Encode(w[:]) + "|-1|1700000000000|-1")
}

func wantPause(t *testing.T, p *pauseStub, token Token, reads int, kind uint8) {
	t.Helper()
	got, err := token.Pause(ctx)
	if err != nil || got.Kind != kind || p.timedReads() != reads {
		t.Fatalf("kind %d reads %d err %v, want kind %d reads %d", got.Kind, p.timedReads(), err, kind, reads)
	}
}

// G2 I-5: the pause of a member that left the copy before the next cycle is still a pause.
func TestPauseThenRemovedFromCopy(t *testing.T) {
	p, token, _ := newPauseStub(t)
	wantPause(t, p, token, 1, 0)
	p.add("pause", p.member, api.SmartOperationState_SOS_Success)
	p.pausedBy(p.member)
	p.setMembers([32]byte{21}, [32]byte{22})
	wantPause(t, p, token, 2, 1)
	wantPause(t, p, token, 2, 1)
	// and the unpause of a member that has left ends it
	p.add("approveUnpause", p.member, api.SmartOperationState_SOS_Success)
	p.set("0|1|-1|-1|-1|-1")
	wantPause(t, p, token, 3, 0)
}

// A call still without outcome when its caller leaves the copy holds the mark: it was a member at the last cycle.
func TestPausePendingCallOfALeaver(t *testing.T) {
	p, token, _ := newPauseStub(t)
	wantPause(t, p, token, 1, 0)
	row := p.add("pause", p.member, api.SmartOperationState_SOS_Pending)
	wantPause(t, p, token, 1, 0)
	p.setMembers([32]byte{21}, [32]byte{22})
	p.add("transfer", p.other, api.SmartOperationState_SOS_Success)
	wantPause(t, p, token, 1, 0)
	p.mu.Lock()
	row.Trxn.SmartInfo.VSmartExecution.State = api.SmartOperationState_SOS_Success
	p.mu.Unlock()
	p.pausedBy(p.member)
	wantPause(t, p, token, 2, 1)
}

// A stranger's calls (which the contract refuses) cause no paid read, whatever the node says of them on the way.
func TestPauseStrangerCausesNoRead(t *testing.T) {
	p, token, _ := newPauseStub(t)
	wantPause(t, p, token, 1, 0)
	for range 3 {
		row := p.add("pause", p.other, api.SmartOperationState_SOS_Pending)
		wantPause(t, p, token, 1, 0)
		p.mu.Lock()
		row.Trxn.SmartInfo.VSmartExecution.State = api.SmartOperationState_SOS_Failed
		p.mu.Unlock()
		p.stateRow(row, false)
		wantPause(t, p, token, 1, 0)
		p.add("approveUnpause", p.other, api.SmartOperationState_SOS_Failed)
		wantPause(t, p, token, 1, 0)
	}
}

// G2 M-5: a call the node's memory reports failed before its state row is seen is not passed for good.
func TestPauseFailedInMemoryThenStateRowSucceeds(t *testing.T) {
	p, token, _ := newPauseStub(t)
	wantPause(t, p, token, 1, 0)
	row := p.add("pause", p.member, api.SmartOperationState_SOS_Failed)
	wantPause(t, p, token, 1, 0)
	p.add("transfer", p.other, api.SmartOperationState_SOS_Success)
	wantPause(t, p, token, 1, 0)
	p.stateRow(row, true)
	p.pausedBy(p.member)
	wantPause(t, p, token, 2, 1)
	wantPause(t, p, token, 2, 1)
}

// The state row of a call may be on another page than the call (ContractTxs joins them within one page only).
func TestPauseStateRowOnAnotherPage(t *testing.T) {
	p, token, _ := newPauseStub(t)
	wantPause(t, p, token, 1, 0)
	row := p.add("pause", p.member, api.SmartOperationState_SOS_Pending)
	wantPause(t, p, token, 1, 0)
	for range 150 {
		p.add("transfer", p.other, api.SmartOperationState_SOS_Success)
	}
	p.stateRow(row, true)
	p.pausedBy(p.member)
	wantPause(t, p, token, 2, 1)
	wantPause(t, p, token, 2, 1)
}

// A call reported failed with no state row is given up after 1,000 blocks, without a read.
func TestPauseFailedCallGivenUp(t *testing.T) {
	p, token, _ := newPauseStub(t)
	wantPause(t, p, token, 1, 0)
	row := p.add("pause", p.member, api.SmartOperationState_SOS_Failed)
	wantPause(t, p, token, 1, 0)
	p.mu.Lock()
	p.id += 2000
	p.mu.Unlock()
	p.add("transfer", p.other, api.SmartOperationState_SOS_Success)
	wantPause(t, p, token, 1, 0)
	p.stateRow(row, true) // later than the node ever takes
	p.pausedBy(p.member)
	wantPause(t, p, token, 1, 0)
}

// A pause older than the first page, still pending at start, is followed too.
func TestPausePendingBeyondTheFirstPage(t *testing.T) {
	p, token, _ := newPauseStub(t)
	row := p.add("pause", p.member, api.SmartOperationState_SOS_Pending)
	for range 150 {
		p.add("transfer", p.other, api.SmartOperationState_SOS_Success)
	}
	wantPause(t, p, token, 1, 0)
	p.stateRow(row, true)
	p.pausedBy(p.member)
	wantPause(t, p, token, 2, 1)
}

// G2 M-1: a paid read that keeps failing is tried again after a growing wait, not at every cycle.
func TestPauseBacksOffAfterFailedRead(t *testing.T) {
	p, token, _ := newPauseStub(t)
	p.set("not a state")
	reads := 0
	fail := func(paid bool) {
		t.Helper()
		if paid {
			reads++
		}
		if _, err := token.Pause(ctx); err == nil {
			t.Fatal("a failed read taken as a state")
		}
		if p.timedReads() != reads {
			t.Fatalf("%d paid reads, want %d", p.timedReads(), reads)
		}
	}
	fail(true)
	fail(false)
	for _, wait := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute,
		15 * time.Minute, 15 * time.Minute} {
		p.later(wait - time.Millisecond)
		fail(false)
		p.later(time.Millisecond)
		fail(true)
	}
	if _, err := token.Pause(ctx); !errors.Is(err, ErrPauseBackoff) || !errors.Is(err, ErrAnswer) {
		t.Fatal(err)
	}
	// a new call of a member is news: one read at once
	p.add("pause", p.member, api.SmartOperationState_SOS_Success)
	fail(true)
	fail(false)
	// a success ends the back-off
	p.later(time.Hour)
	p.pausedBy(p.member)
	wantPause(t, p, token, reads+1, 1)
	p.add("approveUnpause", p.member, api.SmartOperationState_SOS_Success)
	p.set("not a state")
	reads++
	fail(true)
	p.later(time.Minute)
	fail(true)
}

// G2 M-6: reportMintSigs answers "mismatch" or "ok <joined> <orphans>".
func TestReportMintSigsAnswers(t *testing.T) {
	h, n := newStub(t)
	m := NewMint(n, signer, address0, maxFee())
	s := mintFact(t)
	for _, good := range []string{"mismatch", "ok 0 0", "ok 1 0", "ok 64 64"} {
		answerGetter(h, good)
		got, err := m.ReportMintSigs(ctx, s.Fact, s.Sigs)
		if err != nil || got != good {
			t.Fatal(good, got, err)
		}
	}
	for _, bad := range []string{"", "applied", "ok", "ok 1", "ok 1 0 0", "ok -1 0", "ok 01 0", "ok 65 0", "ok  1 0",
		"mismatch 1", "Mismatch"} {
		answerGetter(h, bad)
		_, err := m.ReportMintSigs(ctx, s.Fact, s.Sigs)
		if !errors.Is(err, ErrAnswer) || !errors.Is(err, credits.ErrOutcomeUnknown) {
			t.Fatal(bad, err)
		}
	}
}

// The reading ahead of the first question pays the one read that question would have paid; one that fails leaves the
// reader as it was: the question after it reads at once.
func TestWarmPause(t *testing.T) {
	p, token, _ := newPauseStub(t)
	w := token.(interface{ WarmPause(context.Context) error })
	p.set("not a pause")
	if err := w.WarmPause(ctx); err == nil || p.timedReads() != 1 {
		t.Fatal("a read that fails:", p.timedReads(), err)
	}
	p.set("0|0|-1|-1|-1|-1")
	wantPause(t, p, token, 2, 0)

	p, token, _ = newPauseStub(t)
	w = token.(interface{ WarmPause(context.Context) error })
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(w.WarmPause(ctx))
	if p.timedReads() != 1 {
		t.Fatal("reads", p.timedReads())
	}
	wantPause(t, p, token, 1, 0)
	// with the pause read, what the history then shows is left to the question itself
	p.add("pause", p.member, api.SmartOperationState_SOS_Success)
	p.pausedBy(p.member)
	must(w.WarmPause(ctx))
	if p.timedReads() != 1 {
		t.Fatal("read again", p.timedReads())
	}
	wantPause(t, p, token, 2, 1)
}
