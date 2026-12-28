package contracts

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// approval adds a succeeded approveUnpause of episode nonce by source, in the node's last block.
func (w *watched) approval(source [32]byte, nonce int64) {
	w.call(mApproveUnpause, source, credits.VLong(nonce), credits.VBool(false))
}

// reads is a State that is known, and that was asked of the node.
func readNow(t *testing.T, w *watched, watch *PauseWatch) PauseState {
	t.Helper()
	before := w.reads
	p, err := watch.State(ctx, w.source())
	if err != nil || w.reads != before+1 {
		t.Fatalf("state %+v, %v, %d reads", p, err, w.reads-before)
	}
	return p
}

// A repeated approval succeeds and changes nothing, and members can send one in every block. An approval only makes the
// pause less strict: the state of its episode, still open, is believed and read again; the reading stays known.
func TestApprovalsInEveryBlockLeaveTheStateKnown(t *testing.T) {
	w, watch := freshWatch(t, single)
	for i := range 300 {
		w.approval([32]byte{byte(5 + i%3)}, 1)
		if p := readNow(t, w, watch); p.Kind != 1 {
			t.Fatalf("block %d: %+v", i, p)
		}
		if len(watch.approvals) > 1 || len(watch.awaited) > 0 {
			t.Fatalf("block %d: %d approvals, %d calls awaited", i, len(watch.approvals), len(watch.awaited))
		}
	}
	// the last one ends the episode; the answer is still the old one, then shows it
	w.approval(member, 1)
	if p := readNow(t, w, watch); p.Kind != 1 {
		t.Fatalf("%+v", p)
	}
	// nothing new in the history: the reading is still owed
	w.state = PauseState{Nonce: 1, SinceMs: -1, FullUntilMs: -1}
	if p := readNow(t, w, watch); p.Kind != 0 {
		t.Fatalf("the end of the episode not seen: %+v", p)
	}
	reads := w.reads
	if _, err := watch.State(ctx, w.source()); err != nil || w.reads != reads || len(watch.approvals) != 0 {
		t.Fatal("read on after the end", err, w.reads-reads, len(watch.approvals))
	}
}

// An approval of an episode the answer does not reach yet: the answer is older.
func TestApprovalOfANewerEpisodeRefusesAnOlderAnswer(t *testing.T) {
	w, watch := freshWatch(t, PauseState{Nonce: 1, SinceMs: -1, FullUntilMs: -1})
	w.approval(member, 2)
	notShown(t, w, watch)
}

// A pause call among a flood of approvals is as strict as alone: the answer without it is not believed.
func TestAPauseInAFloodOfApprovalsIsNotReadAsNotPaused(t *testing.T) {
	w, watch := freshWatch(t, PauseState{Nonce: 1, SinceMs: -1, FullUntilMs: -1})
	for range 20 {
		w.approval(member, 1) // "done": the episode is over
		readNow(t, w, watch)
	}
	// a new pause, approvals of its episode behind it; the node still answers from before it
	w.call(mPauseCall, [32]byte{6})
	w.approval(member, 2)
	for range 20 {
		w.approval(member, 2)
		if p, err := watch.State(ctx, w.source()); err == nil {
			t.Fatalf("read as not paused: %+v", p)
		}
	}
	w.state = PauseState{Kind: 1, Nonce: 2, By: [32]byte{6}, HasBy: true, SinceMs: 20, FullUntilMs: -1}
	if p := readNow(t, w, watch); p.Kind != 1 {
		t.Fatalf("%+v", p)
	}
}
