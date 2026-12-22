package loops_test

import (
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

func TestOrphanFlag(t *testing.T) {
	t.Parallel()
	// the masks are over the members in signer order: the node wallet with the lowest signer is bit 0
	members := []cert.Member{{Signer: common.Address{19: 2}, NodeWallet: wallet(2)},
		{Signer: common.Address{19: 1}, NodeWallet: wallet(1)}}
	got := loops.MarkedWallets(contracts.MintRecord{Status: 1, Other: [32]byte{1}, OtherMask: 1}, members)
	if !slices.Equal(got, [][32]byte{wallet(1)}) {
		t.Fatal(got)
	}
	if got := loops.MarkedWallets(contracts.MintRecord{Status: 1, OtherMask: 3}, members); len(got) != 0 {
		t.Fatal("no other hash", got)
	}
	const at = 100 * dayMs
	seen := loops.MarkSpan{FromMs: at - dayMs, ToMs: at - 1}
	for i, c := range []struct {
		fourth            loops.MarkSpan
		certain, possible bool
	}{
		{seen, true, true},
		{loops.MarkSpan{FromMs: at - 20*dayMs, ToMs: at - 8*dayMs}, false, false}, // made before
		{loops.MarkSpan{FromMs: at - 20*dayMs, ToMs: at - 1}, false, true},        // when in them: not known
		{loops.MarkSpan{FromMs: at - dayMs, ToMs: at + 3_600_000}, true, true},    // first seen within the lag
		{loops.MarkSpan{FromMs: at - dayMs, ToMs: at + 3_600_001}, false, true},
		{loops.MarkSpan{FromMs: at + 1, ToMs: at + 2}, false, false}, // made after
		{loops.MarkSpan{}, false, false},
	} {
		certain, possible := loops.OrphanFlag([]loops.MarkSpan{seen, seen, seen, c.fourth}, at)
		if certain != c.certain || possible != c.possible {
			t.Fatal(i, certain, possible)
		}
	}
}

func TestUnfoundedAndConditionsFlag(t *testing.T) {
	t.Parallel()
	p := contracts.PauseState{Kind: 1, By: wallet(1), HasBy: true, Second: wallet(2)}
	if !loops.UnfoundedFlag(p, wallet(1)) || loops.UnfoundedFlag(p, wallet(2)) {
		t.Fatal("pauser")
	}
	p.HasSecond = true
	if !loops.UnfoundedFlag(p, wallet(2)) || loops.UnfoundedFlag(p, wallet(3)) {
		t.Fatal("second")
	}
	c := contracts.ConditionsState{FailSinceMs: 10 * dayMs, AcceptedDay: 39}
	if !loops.ConditionsFlag(c) {
		t.Fatal("30 days")
	}
	c.AcceptedDay = 38
	if loops.ConditionsFlag(c) {
		t.Fatal("29 days")
	}
	if loops.ConditionsFlag(contracts.ConditionsState{AcceptedDay: 100}) {
		t.Fatal("no fail run")
	}
}

func TestParticipationFlag(t *testing.T) {
	t.Parallel()
	e := func(done, expected uint64) []cert.PartEntry {
		return []cert.PartEntry{{NodeWallet: wallet(1), Done: done, Expected: expected}}
	}
	for i, c := range []struct {
		last2 [2][]cert.PartEntry
		want  bool
	}{
		{[2][]cert.PartEntry{e(4, 10), e(5, 10)}, true},
		{[2][]cert.PartEntry{e(5, 10), e(5, 10)}, false},
		{[2][]cert.PartEntry{e(0, 10), e(10, 10)}, false},
		{[2][]cert.PartEntry{e(30, 10), e(0, 10)}, false}, // done is clamped to expected: 10 of 20
		{[2][]cert.PartEntry{e(30, 10), e(0, 11)}, true},
		{[2][]cert.PartEntry{}, false},
	} {
		if got := loops.ParticipationFlag(c.last2, wallet(1)); got != c.want {
			t.Fatal(i, got)
		}
	}
}

func TestConditionsDayIDs(t *testing.T) {
	t.Parallel()
	all := [4]cert.Tri{cert.True, cert.True, cert.True, cert.True}
	three := [4]cert.Tri{cert.True, cert.True, cert.True, cert.Unknown}
	cs := []contracts.ConditionsState{{ID: 3, Yesterday: all, AcceptedDay: 9}, {ID: 1, Yesterday: all, AcceptedDay: 10},
		{ID: 2, Yesterday: three, AcceptedDay: 10}, {ID: 4, Today: all, AcceptedDay: 10},
		{ID: 5, Yesterday: all, AcceptedDay: 8}}
	if got := loops.ConditionsDayIDs(cs, 9); !slices.Equal(got, []uint64{1, 3}) {
		t.Fatal(got)
	}
}

func TestVotePassed(t *testing.T) {
	t.Parallel()
	app := contracts.ApplicationVotes{PassedAtMs: 77, YesRelayers: 2, YesTotal: 3}
	if ok, at := loops.VotePassed(app, 6, 9); !ok || at != 77 {
		t.Fatal(ok, at)
	}
	if ok, at := loops.VotePassed(app, 7, 9); ok || at != 0 {
		t.Fatal("a third of 7 relayers is 3")
	}
	if ok, _ := loops.VotePassed(app, 6, 10); ok {
		t.Fatal("a third of 10 is 4")
	}
	app.PassedAtMs = 0
	if ok, _ := loops.VotePassed(app, 6, 9); ok {
		t.Fatal("never passed")
	}
	if ok, _ := loops.VotePassed(contracts.ApplicationVotes{PassedAtMs: 1}, 0, 0); ok {
		t.Fatal("at least one of each")
	}
}

func TestOutcomeConsistent(t *testing.T) {
	t.Parallel()
	passed := contracts.ApplicationVotes{ID: 3, VoteStartMs: 10, VoteEndMs: 20, PassedAtMs: 15, Decided: 1, N: 6, E: 3,
		YesTotal: 1}
	ok := func(a contracts.ApplicationVotes) bool { return loops.OutcomeConsistent(a, 3, 10, true, 15, 16) }
	if !ok(passed) {
		t.Fatal("passed, the relayer votes dropped")
	}
	for i, change := range []func(*contracts.ApplicationVotes){
		func(a *contracts.ApplicationVotes) { a.ID = 4 },
		func(a *contracts.ApplicationVotes) { a.VoteStartMs = 11 },
		func(a *contracts.ApplicationVotes) { a.Decided = 0 },
		func(a *contracts.ApplicationVotes) { a.Decided = 2 },
		func(a *contracts.ApplicationVotes) { a.PassedAtMs = 16 },
		func(a *contracts.ApplicationVotes) { a.VoteEndMs = 15 },
		func(a *contracts.ApplicationVotes) { a.YesRelayers = 1 }, // still shown: a third of 6 is 2
	} {
		a := passed
		change(&a)
		if ok(a) {
			t.Fatal(i)
		}
	}
	rejected := contracts.ApplicationVotes{ID: 3, VoteStartMs: 10, VoteEndMs: 20, Decided: 2}
	if !loops.OutcomeConsistent(rejected, 3, 10, false, 0, 20) {
		t.Fatal("rejected")
	}
	if loops.OutcomeConsistent(rejected, 3, 10, false, 0, 19) {
		t.Fatal("rejected before the vote's end")
	}
	rejected.Decided = 0
	if loops.OutcomeConsistent(rejected, 3, 10, false, 0, 20) {
		t.Fatal("open")
	}
}
