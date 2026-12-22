package loops

import (
	"bytes"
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

// OrphanFlag reports whether Mint's records give nodeWallet more than 3 orphan marks in the 7 days before nowMs.
// copyMembers is Mint's copy the masks are over; a record's mark is counted at its mint time.
func OrphanFlag(records []contracts.MintRecord, copyMembers []cert.Member, nodeWallet [32]byte, nowMs int64) bool {
	members := slices.Clone(copyMembers)
	slices.SortFunc(members, func(a, b cert.Member) int { return bytes.Compare(a.Signer[:], b.Signer[:]) })
	i := slices.IndexFunc(members, func(m cert.Member) bool { return m.NodeWallet == nodeWallet })
	if i < 0 || i >= 64 {
		return false
	}
	marks := 0
	for _, r := range records {
		if r.Other != ([32]byte{}) && r.OtherMask>>i&1 != 0 && r.TimeMs > nowMs-weekDays*dayMillis && r.TimeMs <= nowMs {
			marks++
		}
	}
	return marks > orphanMarks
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
