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
	const now = 100 * dayMs
	// the masks are over the members in signer order: the node wallet with the lowest signer is bit 0
	members := []cert.Member{{Signer: common.Address{19: 2}, NodeWallet: wallet(2)},
		{Signer: common.Address{19: 1}, NodeWallet: wallet(1)}}
	mark := func(bit int, at int64) contracts.MintRecord {
		return contracts.MintRecord{Status: 1, Other: [32]byte{1}, OtherMask: 1 << bit, TimeMs: at}
	}
	records := []contracts.MintRecord{mark(0, now-1), mark(0, now-2), mark(0, now-3), mark(1, now-4)}
	if loops.OrphanFlag(records, members, wallet(1), now) {
		t.Fatal("3 marks")
	}
	records = append(records, mark(0, now-7*dayMs-1))
	if loops.OrphanFlag(records, members, wallet(1), now) {
		t.Fatal("a mark older than 7 days counted")
	}
	records = append(records, mark(0, now-6*dayMs))
	if !loops.OrphanFlag(records, members, wallet(1), now) {
		t.Fatal("4 marks")
	}
	if loops.OrphanFlag(records, members, wallet(2), now) || loops.OrphanFlag(records, members, wallet(3), now) {
		t.Fatal("another wallet")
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
