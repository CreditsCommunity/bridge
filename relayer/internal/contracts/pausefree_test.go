package contracts

import (
	"errors"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// getPause, getMarket and getCreditWindow read no block time (spec 9.30): plain getters, nothing paid and nothing counted.
func TestPauseAndMarketAreFreeGetters(t *testing.T) {
	h, n := newStub(t)
	set := answers(t, "token", "getSignerSet")
	h.setFlow(func(tx *api.Transaction) *api.TransactionFlowResult_ {
		switch tx.SmartContract.Method {
		case "getSignerSet":
			return success(str(ret(set[len(set)-1])))
		case "getCreditWindow":
			return success(str("0.000000|200000.000000"))
		case "getMarket":
			return success(str("0.050000|0.047500|0.060000|19675|0.000000|0.000000"))
		}
		return success(str("0|0|-1|-1|-1|-1"))
	})
	st := &memStore{}
	tr := WithTimed(NewTimedReader(n, signer, maxFee(), st, 500, nil))
	if _, err := NewToken(n, signer, address0, maxFee(), tr).Pause(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := NewExchange(n, signer, address0, maxFee(), tr).Market(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := NewExchange(n, signer, address0, maxFee(), tr).CreditWindow(ctx); err != nil {
		t.Fatal(err)
	}
	plain := map[string]bool{}
	for _, tx := range h.readCalls() {
		plain[tx.SmartContract.Method] = tx.SmartContract.ForgetNewState
	}
	if !plain["getPause"] || !plain["getMarket"] || !plain["getCreditWindow"] || len(h.sentCalls()) != 0 || st.count != 0 {
		t.Fatal(plain, len(h.sentCalls()), st.count)
	}
}

// freshWatch has read the state of a history with no call in it; head is the node's last block.
func freshWatch(t *testing.T, state PauseState) (*watched, *PauseWatch) {
	t.Helper()
	w := &watched{downFrom: -1, state: state}
	watch := &PauseWatch{}
	w.transfers(3)
	w.head = 3
	if _, err := watch.State(ctx, w.source()); err != nil {
		t.Fatal(err)
	}
	return w, watch
}

// call adds a succeeded call of source, whose outcome is in the node's last block.
func (w *watched) call(method string, source [32]byte, params ...*general.Variant) {
	w.add(credits.KindCall, method)
	r := &w.rows[len(w.rows)-1]
	r.Source, r.Params = source, params
	w.head = r.StateTx.Seq
}

func notShown(t *testing.T, w *watched, watch *PauseWatch) {
	t.Helper()
	// twice: the reading stays owed, with nothing new in the history
	for range 2 {
		reads := w.reads
		p, err := watch.State(ctx, w.source())
		if !errors.Is(err, ErrPauseNotShown) || w.reads != reads+1 {
			t.Fatalf("an older answer taken: %+v %v, %d reads", p, err, w.reads-reads)
		}
	}
}

func shown(t *testing.T, w *watched, watch *PauseWatch) PauseState {
	t.Helper()
	p, err := watch.State(ctx, w.source())
	if err != nil {
		t.Fatal(err)
	}
	// and it is not read for again
	reads := w.reads
	if _, err := watch.State(ctx, w.source()); err != nil || w.reads != reads {
		t.Fatal("read again", err, w.reads-reads)
	}
	return p
}

var (
	off    = PauseState{SinceMs: -1, FullUntilMs: -1}
	single = PauseState{Kind: 1, Nonce: 1, By: member, HasBy: true, SinceMs: 10, FullUntilMs: -1}
)

func full(until int64) PauseState {
	return PauseState{Kind: 2, Nonce: 1, By: [32]byte{7}, HasBy: true, Second: [32]byte{8}, HasSecond: true,
		SinceMs: 10, FullUntilMs: until}
}

// A plain read may answer from a state older than the call seen in the history: it is not believed.
func TestStalePlainAnswerAfterAPauseIsNotBelieved(t *testing.T) {
	w, watch := freshWatch(t, off)
	w.call(mPauseCall, member)
	notShown(t, w, watch)
	// the answer shows the pauser: it includes the call
	w.state = single
	if p := shown(t, w, watch); p.Kind != 1 {
		t.Fatalf("%+v", p)
	}
}

func TestStalePlainAnswerAfterAnUnpauseIsNotBelieved(t *testing.T) {
	w, watch := freshWatch(t, single)
	w.call(mApproveUnpause, member, credits.VLong(1), credits.VBool(false))
	notShown(t, w, watch)
	w.state = PauseState{Nonce: 1, SinceMs: -1, FullUntilMs: -1}
	if p := shown(t, w, watch); p.Kind != 0 {
		t.Fatalf("%+v", p)
	}
}

// A third pauser and an approval short of U succeed with nothing in the answer that names them: it is believed once
// the node's last block is past the call's outcome.
func TestCallsTheAnswerCannotShowWaitForTheNextBlock(t *testing.T) {
	for _, c := range []struct {
		name  string
		after PauseState
		call  func(w *watched)
	}{
		{"a third pauser", full(2000), func(w *watched) { w.call(mPauseCall, member) }},
		{"an approval short of U", full(1000), func(w *watched) {
			w.call(mApproveUnpause, member, credits.VLong(1), credits.VBool(false))
		}},
	} {
		w, watch := freshWatch(t, full(1000))
		c.call(w)
		notShown(t, w, watch)
		w.head++
		w.state = c.after
		if p := shown(t, w, watch); p.Kind != 2 || p.FullUntilMs != c.after.FullUntilMs {
			t.Fatalf("%s: %+v", c.name, p)
		}
	}
}

// A watch that has read nothing does not believe an answer without the pause its history shows.
func TestColdWatchDoesNotBelieveAnOlderAnswer(t *testing.T) {
	w := &watched{downFrom: -1, state: off}
	watch := &PauseWatch{}
	w.call(mPauseCall, member)
	notShown(t, w, watch)
	w.head++
	w.state = single
	shown(t, w, watch)
}

// An answer older than one already believed is not taken, whatever the block: a node that went back.
func TestAnswerOlderThanTheBelievedOneIsNotTaken(t *testing.T) {
	second := PauseState{Kind: 2, Nonce: 2, By: [32]byte{7}, HasBy: true, Second: [32]byte{8}, HasSecond: true,
		SinceMs: 10, FullUntilMs: 2000}
	for _, c := range []struct {
		name            string
		believed, older PauseState
	}{
		{"an earlier episode", second, PauseState{Nonce: 1, SinceMs: -1, FullUntilMs: -1}},
		{"the episode before its end", PauseState{Nonce: 2, SinceMs: -1, FullUntilMs: -1}, second},
		{"before the renewal", second, PauseState{Kind: 2, Nonce: 2, By: [32]byte{7}, HasBy: true,
			Second: [32]byte{8}, HasSecond: true, SinceMs: 10, FullUntilMs: 1000}},
	} {
		w, watch := freshWatch(t, c.believed)
		w.call(mApproveUnpause, member, credits.VLong(1), credits.VBool(false))
		w.head++
		w.state = c.older
		notShown(t, w, watch)
		w.state = c.believed
		if p := shown(t, w, watch); p != c.believed {
			t.Fatalf("%s: %+v", c.name, p)
		}
	}
}

// getPause's kind is that of the contract's last call: the full level still ends by the node's time.
func TestFreeAnswerOfAFullPauseEndsByTheBlockTime(t *testing.T) {
	w, watch := freshWatch(t, full(1000))
	w.now = 1000
	if p, err := watch.State(ctx, w.source()); err != nil || p.Kind != 1 {
		t.Fatal(p, err)
	}
}
