package archive

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

func str(s string) *general.Variant { return credits.VString(s) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(fastDir(t), "db", "store.db"),
		store.Identity{ChainID: 31337, Registry: [32]byte{1}, NodeWallet: [32]byte{2}})
	must(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// fastDir is a temporary directory in memory where there is one: the store and the published files sync each
// write, and these tests write thousands.
func fastDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/dev/shm", "archive-test-")
	if err != nil {
		return t.TempDir()
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func never(ReplayState) bool { return false }

// replayAll replays to the end of the history and returns every burn and credit the final state keeps.
func replayAll(t *testing.T, w *world, r *Replayer) (ReplayState, []contracts.BurnRecord) {
	t.Helper()
	st, err := r.Replay(context.Background(), w.contract, never)
	must(t, err)
	t.Cleanup(st.Close)
	burns, err := st.Burns(context.Background(), 0, 100)
	must(t, err)
	return st, burns
}

func TestReplayFailedCallsKeepState(t *testing.T) {
	w := newWorld(cert.TargetToken)
	w.call("burnForEvm", str("1"))
	if w.call("toExchange", str("fail")) {
		t.Fatal("the failing call succeeded")
	}
	w.call("burnForEvm", str("fail"))
	w.call("burnForEvm", str("1"))
	w.call("toExchange", str("1"))
	w.executed = nil
	st, burns := replayAll(t, w, w.replayer())
	if want := []string{"burnForEvm", "toExchange", "burnForEvm", "burnForEvm", "toExchange"}; !slices.Equal(w.executed, want) {
		t.Errorf("executed %v, want %v", w.executed, want)
	}
	if len(burns) != 2 || burns[0].ID != 0 || burns[1].ID != 1 {
		t.Errorf("burns %+v", burns)
	}
	credit, err := st.Credits(context.Background(), 0, 100)
	must(t, err)
	if len(credit) != 1 || credit[0].ID != 0 {
		t.Errorf("credits %+v", credit)
	}
}

// A chain that says a call failed wins over a replay in which it succeeds: the state is kept.
func TestReplayKeepsStateOfACallThatFailedOnlyOnChain(t *testing.T) {
	w := newWorld(cert.TargetToken)
	w.call("burnForEvm", str("1"))
	w.call("burnForEvm", str("1"))
	w.rows[len(w.rows)-1].Success = false // the network refused it (fee, time limit)
	_, burns := replayAll(t, w, w.replayer())
	if len(burns) != 1 {
		t.Errorf("burns %+v", burns)
	}
}

func TestReplayStopsWhenACallSucceededOnChainAndFailsHere(t *testing.T) {
	w := newWorld(cert.TargetToken)
	w.call("burnForEvm", str("1"))
	w.replayOnlyFails = "burnForEvm"
	if _, err := w.replayer().Replay(context.Background(), w.contract, never); !errors.Is(err, ErrRebuildMismatch) {
		t.Fatalf("got %v", err)
	}
}

// A page holds 100 rows: the state row of a call can be on the page before it.
func TestReplayJoinsCallsAndStatesAcrossPages(t *testing.T) {
	w := newWorld(cert.TargetToken)
	for i := range 260 {
		w.call("burnForEvm", str(map[bool]string{true: "fail", false: "1"}[i%7 == 0]))
		if i%11 == 0 {
			w.emit()
		}
	}
	st, err := w.replayer().Replay(context.Background(), w.contract, never)
	must(t, err)
	defer st.Close()
	burns, err := st.Burns(context.Background(), 200, 100)
	must(t, err)
	if want := 260 - 38; len(burns) != want-200 {
		t.Errorf("%d burns from 200, want %d", len(burns), want-200)
	}
}

func TestReplayWhileNewRowsArrive(t *testing.T) {
	w := newWorld(cert.TargetToken)
	for range 150 {
		w.call("burnForEvm", str("1"))
	}
	w.onPage = func(page int) {
		if page < 4 {
			for range 3 {
				w.call("burnForEvm", str("1"))
			}
		}
	}
	st, err := w.replayer().Replay(context.Background(), w.contract, never)
	must(t, err)
	defer st.Close()
	burns, err := st.Burns(context.Background(), 100, 100)
	must(t, err)
	if len(burns) < 50 || burns[0].ID != 100 {
		t.Fatalf("%d burns", len(burns))
	}
	for i, b := range burns {
		if b.ID != 100+uint64(i) {
			t.Fatalf("burn %d where %d belongs", b.ID, 100+i)
		}
	}
}

func TestReplayStopsOnARowItCannotRead(t *testing.T) {
	cases := map[string]func(w *world){
		"malformed call": func(w *world) {
			i := len(w.rows) - 2
			w.rows[i].Kind, w.rows[i].Malformed, w.rows[i].Method, w.rows[i].Params = credits.KindUnknown, true, "", nil
		},
		"unknown kind": func(w *world) { w.rows[len(w.rows)-2].Kind = credits.KindUnknown },
		"unreadable state row": func(w *world) {
			i := len(w.rows) - 1
			w.rows[i].Kind, w.rows[i].Malformed, w.rows[i].StartTx = credits.KindUnknown, true, credits.TxID{}
		},
		"state of a call that is not there": func(w *world) {
			w.rows = append(w.rows[:len(w.rows)-2], w.rows[len(w.rows)-1])
		},
		"two outcomes": func(w *world) {
			st := w.rows[len(w.rows)-1]
			st.ID.Index, st.Success = 1, false
			w.rows = append(w.rows, st)
		},
		"a second deploy": func(w *world) { w.rows[len(w.rows)-2].Kind = credits.KindDeploy },
		"emitted by the contract but not a transfer": func(w *world) {
			w.emit()
			w.rows[len(w.rows)-1].Kind = credits.KindUnknown
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(cert.TargetToken)
			w.call("burnForEvm", str("1"))
			w.call("burnForEvm", str("1"))
			mutate(w)
			st, err := w.replayer().Replay(context.Background(), w.contract, never)
			if err == nil {
				st.Close()
				t.Fatal("replayed")
			}
			if !errors.Is(err, ErrHistory) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

// A malformed row the chain proves to have failed changed nothing; it is reported, never dropped in silence.
func TestReplayReportsAMalformedRowThatFailedOnChain(t *testing.T) {
	w := newWorld(cert.TargetToken)
	w.call("burnForEvm", str("1"))
	w.call("burnForEvm", str("fail"))
	i := len(w.rows) - 2
	w.rows[i].Kind, w.rows[i].Malformed, w.rows[i].Method, w.rows[i].Params = credits.KindUnknown, true, "", nil
	var alarms []string
	r := w.replayer(WithAlarm(func(name string, _ bool, _ string) { alarms = append(alarms, name) }))
	_, burns := replayAll(t, w, r)
	if len(burns) != 1 || !slices.Contains(alarms, AlarmMalformedRow) {
		t.Errorf("burns %d, alarms %v", len(burns), alarms)
	}
}

func TestReplayOfAPrunedHistoryIsAGap(t *testing.T) {
	for name, pruned := range map[string]int{"no deploy": 2, "nothing": 4} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(cert.TargetToken)
			w.call("burnForEvm", str("1"))
			w.pruned = pruned
			_, err := w.replayer().Replay(context.Background(), w.contract, never)
			if !errors.Is(err, ErrArchiveGap) || !strings.Contains(err.Error(), "deploy") {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestReplayRunsOnlyTheExpectedByteCode(t *testing.T) {
	w := newWorld(cert.TargetToken)
	r := w.replayer()
	w.code = []*general.ByteCodeObject{{Name: "Outer", ByteCode: []byte{9}}}
	if _, err := r.Replay(context.Background(), w.contract, never); !errors.Is(err, ErrByteCode) {
		t.Fatalf("got %v", err)
	}
	if w.engines != 0 {
		t.Error("an executor was started for unverified byte code")
	}
}

// A call without a state row that the node does not give as failed may still change the state.
func TestReplayStopsBeforeAnUnresolvedCall(t *testing.T) {
	w := newWorld(cert.TargetToken)
	w.call("burnForEvm", str("1"))
	w.call("burnForEvm", str("1"))
	w.rows = w.rows[:len(w.rows)-1] // not executed yet
	w.call("burnForEvm", str("1"))
	st, err := w.replayer().Replay(context.Background(), w.contract, never)
	if !errors.Is(err, ErrUnresolved) || st == nil {
		t.Fatalf("got %v, %v", st, err)
	}
	defer st.Close()
	burns, err := st.Burns(context.Background(), 0, 100)
	must(t, err)
	if len(burns) != 1 {
		t.Errorf("burns %+v", burns)
	}

	// the node gives it up as failed, long ago: it changed nothing
	w.rows[len(w.rows)-3].State = credits.StateFailed
	w.deepen(failedDepth)
	_, burns = replayAll(t, w, w.replayer())
	if len(burns) != 2 {
		t.Errorf("after the node gave it up: %+v", burns)
	}
}

func TestReplayPassesThePaymentAsTheNodeDoes(t *testing.T) {
	w := newWorld(cert.TargetExchange)
	// the fake refuses an amount without the two decimals csdb::Amount::to_string keeps, and other user data
	if !w.pay("5.00", "bond") {
		t.Fatal("payment refused")
	}
	w.executed = nil
	st, err := w.replayer().Replay(context.Background(), w.contract, never)
	must(t, err)
	st.Close()
	if !slices.Equal(w.executed, []string{"payable"}) {
		t.Errorf("executed %v", w.executed)
	}
}

func TestAmountText(t *testing.T) {
	for in, want := range map[general.Amount]string{
		{Integral: 5}: "5.00",
		{Integral: 0, Fraction: 500_000_000_000_000_000}:   "0.50",
		{Integral: 12, Fraction: 1}:                        "12.000000000000000001",
		{Integral: 7, Fraction: 125_000_000_000_000_000}:   "7.125",
		{Integral: 100, Fraction: 100_000_000_000_000_000}: "100.10",
	} {
		if got := amountText(in); got != want {
			t.Errorf("%+v: %s, want %s", in, got, want)
		}
	}
}

func longHistory(w *world, n int) {
	for i := range n {
		if i%50 == 0 {
			w.hours(1)
		}
		w.call("burnForEvm", str(strconv.Itoa(1+i)))
	}
}

// liveSnapshots remembers each hour the contract showed, as a relayer does.
func liveSnapshots(w *world) (SnapshotSource, func()) {
	seen := map[uint64][][32]byte{}
	read := func() {
		snaps, err := snapshotsOf(w)
		if err != nil {
			panic(err)
		}
		for _, s := range snaps {
			seen[s.Period] = s.Words
		}
	}
	return func(_ context.Context, _ cert.Target, period uint64) ([][32]byte, bool, error) {
		read()
		words, ok := seen[period]
		return words, ok, nil
	}, read
}

func TestReplayResumesFromCheckpoint(t *testing.T) {
	w := newWorld(cert.TargetToken)
	st := openStore(t)
	source, read := liveSnapshots(w)
	for range 3 {
		longHistory(w, 50)
		read() // archived each hour
	}
	r := w.replayer(WithCheckpoints(st), WithSnapshots(source))
	r.every = 100
	first, _ := replayAll(t, w, r)
	total := first.Transactions()
	first.Close() // one replay at a time
	index, _, ok, err := st.Checkpoint(w.contract, total)
	must(t, err)
	if !ok || index != 100 {
		t.Fatalf("checkpoint at %d (%v), history of %d", index, ok, total)
	}

	longHistory(w, 30)
	w.executed = nil
	again, _ := replayAll(t, w, r)
	if want := int(again.Transactions() - index); len(w.executed) != want {
		t.Errorf("executed %d transactions, want the %d after the checkpoint", len(w.executed), want)
	}
	burns, err := again.Burns(context.Background(), 179, 100)
	must(t, err)
	if len(burns) != 1 || burns[0].ID != 179 {
		t.Errorf("burns %+v", burns)
	}
}

func TestCheckpointNeedsTheContractsSnapshot(t *testing.T) {
	w := newWorld(cert.TargetToken)
	longHistory(w, 120)
	st := openStore(t)
	// no snapshot known for the hour of the checkpoint: it is not kept
	r := w.replayer(WithCheckpoints(st), WithSnapshots(func(context.Context, cert.Target, uint64) ([][32]byte, bool, error) {
		return nil, false, nil
	}))
	r.every = 100
	replayAll(t, w, r)
	if _, _, ok, err := st.Checkpoint(w.contract, 1000); err != nil || ok {
		t.Fatalf("checkpoint without a snapshot: %v %v", ok, err)
	}
}

func TestReplayDifferingFromASnapshotIsAMismatch(t *testing.T) {
	w := newWorld(cert.TargetToken)
	longHistory(w, 120)
	source, _ := liveSnapshots(w)
	w.tamperReplay = func(s *fakeState) { s.Words[len(s.Words)-1][0] += 7 }
	var alarms []string
	r := w.replayer(WithSnapshots(source), WithAlarm(func(name string, critical bool, _ string) {
		if critical {
			alarms = append(alarms, name)
		}
	}))
	if _, err := r.Replay(context.Background(), w.contract, never); !errors.Is(err, ErrRebuildMismatch) {
		t.Fatalf("got %v", err)
	}
	if !slices.Contains(alarms, AlarmRebuildMismatch) {
		t.Errorf("alarms %v", alarms)
	}
}

// The value is build.sha256_classes of contracts/credits/tools on the same two classes.
func TestClassesSumIsThatOfTheBuild(t *testing.T) {
	got := classesSum([]*general.ByteCodeObject{{Name: "Outer$A", ByteCode: []byte{2, 3}}, {Name: "Outer", ByteCode: []byte{1}}})
	if got != "951d35e49f097a1c9e9f28ad648b9e1ba24ac87c3423681b6ae09bdb1233f791" {
		t.Error(got)
	}
}

func TestReplayOfADeployWithoutOutcomeGivesNoState(t *testing.T) {
	w := newWorld(cert.TargetToken)
	w.rows = w.rows[:1]
	st, err := w.replayer(WithSnapshots(func(context.Context, cert.Target, uint64) ([][32]byte, bool, error) {
		return nil, false, nil
	})).Replay(context.Background(), w.contract, never)
	if !errors.Is(err, ErrUnresolved) || st != nil {
		t.Fatalf("got %v, %v", st, err)
	}
}

// The executor is killed when its context ends: that context lasts as long as the state does, not only as long
// as Replay runs.
func TestTheExecutorOutlivesReplayUntilTheStateIsClosed(t *testing.T) {
	w := newWorld(cert.TargetToken)
	w.call("burnForEvm", str("1"))
	r := w.replayer()
	start := r.start
	var held context.Context
	r.start = func(ctx context.Context, c [32]byte, code []*general.ByteCodeObject) (engine, error) {
		held = ctx
		return start(ctx, c, code)
	}
	st, err := r.Replay(context.Background(), w.contract, never)
	must(t, err)
	if held.Err() != nil {
		t.Fatalf("ended with Replay: %v", held.Err())
	}
	st.Close()
	if held.Err() == nil {
		t.Error("not ended by Close")
	}
}

// What the executor answered is dropped when the engine finds it may not be trusted: no state, no checkpoint.
func TestAReplayWhoseExecutorFailsItsCheckIsDropped(t *testing.T) {
	w := newWorld(cert.TargetToken)
	w.call("burnForEvm", str("1"))
	w.call("burnForEvm", str("1"))
	st := openStore(t)
	r := w.replayer(WithCheckpoints(st))
	r.every = 1
	w.checkFails = errors.New("another listener")
	s, err := r.Replay(context.Background(), w.contract, func(ReplayState) bool { return false })
	if !errors.Is(err, w.checkFails) || s != nil {
		t.Fatalf("got %v, %v", s, err)
	}
	if _, _, ok, err := st.Checkpoint(w.contract, 1<<62); err != nil || ok {
		t.Errorf("a checkpoint was kept: %v %v", ok, err)
	}
	// also for what is read from a state that was handed out
	w.checkFails = nil
	s, err = r.Replay(context.Background(), w.contract, func(ReplayState) bool { return false })
	must(t, err)
	defer s.Close()
	w.checkFails = errors.New("another listener")
	if _, err := s.Burns(context.Background(), 0, 10); !errors.Is(err, w.checkFails) {
		t.Errorf("got %v", err)
	}
}
