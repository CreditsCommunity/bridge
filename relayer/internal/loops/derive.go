package loops

import (
	"bytes"
	"math"
	"slices"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// The re-derivations of plan Decision 14: what a contract computed is computed again from its inputs before it is
// signed. They are pure; the steps read the inputs.

const (
	// orphanMarks is how many orphan marks within a week Mint tolerates.
	orphanMarks = 3
	// failRunDays are the days of a failing run that raise Attest's flag.
	failRunDays = 30
)

// MarkedWallets are the node wallets an orphan record's mask names, copyMembers being Mint's copy the mask is over:
// bit i is the member with the i-th lowest signer.
func MarkedWallets(r contracts.MintRecord, copyMembers []cert.Member) [][32]byte {
	if r.Other == ([32]byte{}) {
		return nil
	}
	members := slices.Clone(copyMembers)
	slices.SortFunc(members, func(a, b cert.Member) int { return bytes.Compare(a.Signer[:], b.Signer[:]) })
	var out [][32]byte
	for i, m := range members {
		if i < 64 && r.OtherMask>>i&1 != 0 {
			out = append(out, m.NodeWallet)
		}
	}
	return out
}

// MarkSpan bounds the time of an orphan mark: a report comes after its mint (FromMs), and before the pass that first
// showed it (ToMs).
type MarkSpan struct{ FromMs, ToMs int64 }

// OrphanFlag judges the marks of a wallet against Mint's rule, more than 3 in the 7 days before atMs: certain when
// more than 3 lie in them whatever their time within the bounds, possible when more than 3 may.
func OrphanFlag(marks []MarkSpan, atMs int64) (certain, possible bool) {
	from := atMs - weekDays*dayMillis
	sure, may := 0, 0
	for _, m := range marks {
		if m.FromMs > from && m.FromMs <= atMs && m.ToMs <= atMs+markLagMs {
			sure++
		}
		if m.ToMs > from && m.FromMs <= atMs {
			may++
		}
	}
	return sure > orphanMarks, may > orphanMarks
}

// UnfoundedFlag reports whether nodeWallet is a pauser of the pause episode p.
func UnfoundedFlag(p contracts.PauseState, nodeWallet [32]byte) bool {
	return p.HasBy && p.By == nodeWallet || p.HasSecond && p.Second == nodeWallet
}

// ConditionsFlag reports a failing run that covers 30 days. The getter does not show how many of them were decided,
// so this is a necessary condition of Attest's flag, not its whole rule.
func ConditionsFlag(c contracts.ConditionsState) bool {
	return c.FailSinceMs > 0 && int64(c.AcceptedDay)-c.FailSinceMs/dayMillis+1 >= failRunDays
}

// ParticipationFlag reports that over the two epochs nodeWallet did less than 50 % of what was expected; done counts up
// to expected, entry by entry, as Rewards counts it.
func ParticipationFlag(last2 [2][]cert.PartEntry, nodeWallet [32]byte) bool {
	var done, expected uint64
	for _, epoch := range last2 {
		for _, x := range epoch {
			if x.NodeWallet == nodeWallet {
				done, expected = done+min(x.Done, x.Expected), expected+x.Expected
			}
		}
	}
	return expected > 0 && 2*done < expected
}

// ConditionsDayIDs are the ids, ascending, whose four conditions of day are accepted true, from states read on the day
// after: their Yesterday is that of day.
func ConditionsDayIDs(cs []contracts.ConditionsState, day uint64) []uint64 {
	all := [4]cert.Tri{cert.True, cert.True, cert.True, cert.True}
	var out []uint64
	for _, c := range cs {
		if c.Yesterday == all && c.AcceptedDay >= day {
			out = append(out, c.ID)
		}
	}
	slices.Sort(out)
	return out
}

// VotePassed is the thirds rule of spec 5.9.2 over an application that passed: at least one and a third of the n
// relayers, and at least one and a third of the e eligible, said yes.
func VotePassed(app contracts.ApplicationVotes, n, e int) (passed bool, passedAt uint64) {
	third := func(v int) uint64 { return uint64(max(1, (v+2)/3)) }
	if app.PassedAtMs <= 0 || app.YesRelayers < third(n) || app.YesTotal < third(e) {
		return false, 0
	}
	return true, uint64(app.PassedAtMs)
}

// OutcomeConsistent reports that the application shows the decided outcome (passed, passedAt) of the vote of relayer id
// begun at voteStart, at block time blockMs. Tally drops the relayer votes when it decides: the thirds rule is checked
// only while they are still shown.
func OutcomeConsistent(app contracts.ApplicationVotes, id uint64, voteStart int64, passed bool, passedAt uint64,
	blockMs int64) bool {
	if app.ID != id || app.VoteStartMs != voteStart {
		return false
	}
	if !passed {
		return app.Decided == 2 && app.PassedAtMs == 0 && passedAt == 0 && blockMs >= app.VoteEndMs
	}
	if app.Decided != 1 || app.PassedAtMs < app.VoteStartMs || app.PassedAtMs >= app.VoteEndMs ||
		uint64(app.PassedAtMs) != passedAt {
		return false
	}
	if app.YesRelayers == 0 {
		return true
	}
	ok, _ := VotePassed(app, int(min(app.N, math.MaxInt32)), int(min(app.E, math.MaxInt32)))
	return ok
}
