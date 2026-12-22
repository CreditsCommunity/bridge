package sim

import (
	"context"
	"fmt"
	"math/bits"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// Tally as an identity calls it.

type tallyView struct{ contractView }

var _ contracts.Tally = (*tallyView)(nil)

// Tally is CsUsdcTally as identity i calls it; its node wallet is the caller.
func (w *World) Tally(i int) contracts.Tally { return &tallyView{contractView{w, i, cert.TargetTally}} }

func (v *tallyView) read(fn func(m *tallyModel)) {
	defer v.lock()()
	fn(v.w.tally())
}

func (v *tallyView) call(method string, params []*general.Variant, fn func(c *callCtx, m *tallyModel)) error {
	defer v.lock()()
	return v.send(method, params, func(c *callCtx, x model) {
		x.begin(c)
		m := x.(*tallyModel)
		m.gate(method)
		fn(c, m)
	})
}

// RegisterVoter registers the caller; anyone may, see World.RegisterVoter.
func (v *tallyView) RegisterVoter(context.Context) (out uint64, err error) {
	err = v.call("registerVoter", nil, func(c *callCtx, m *tallyModel) { out = m.register(c) })
	if err != nil {
		return 0, err
	}
	return out, nil
}

// RegisterVoter is a community wallet's registerVoter on Tally; it returns the voter slot.
func (w *World) RegisterVoter(wallet [32]byte) (slot uint64, err error) {
	err = w.userCall(cert.TargetTally, wallet, txInfo{method: "registerVoter"}, func(c *callCtx, x model) {
		x.begin(c)
		slot = x.(*tallyModel).register(c)
	})
	return slot, err
}

// VoteApplication is a community wallet's voteApplication on Tally.
func (w *World) VoteApplication(wallet [32]byte, relayerID uint64, yes bool) error {
	n, err := longArg(relayerID)
	if err != nil {
		return err
	}
	params := []*general.Variant{n, credits.VBool(yes)}
	return w.userCall(cert.TargetTally, wallet, txInfo{method: "voteApplication", params: params}, func(c *callCtx, x model) {
		x.begin(c)
		m := x.(*tallyModel)
		m.gate("voteApplication")
		m.vote(c, relayerID, yes)
	})
}

func (v *tallyView) SubmitVoters(_ context.Context, day uint64, chunk int, payload, version string) (out string, err error) {
	d, err := longArg(day)
	if err != nil {
		return "", err
	}
	if chunk < 0 || chunk >= maxVoterSlots/voterChunk {
		return "", fmt.Errorf("sim: chunk %d", chunk)
	}
	params := []*general.Variant{d, credits.VInt(int32(chunk)), credits.VString(payload), credits.VString(version)}
	err = v.call("submitVoters", params, func(c *callCtx, m *tallyModel) {
		out = m.submitVoters(c, day, chunk, payload, version)
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

func (v *tallyView) VoteApplication(_ context.Context, id uint64, yes bool) error {
	n, err := longArg(id)
	if err != nil {
		return err
	}
	return v.call("voteApplication", []*general.Variant{n, credits.VBool(yes)}, func(c *callCtx, m *tallyModel) {
		m.vote(c, id, yes)
	})
}

func (v *tallyView) SubmitDigest(_ context.Context, period uint64, digest [32]byte, version string) error {
	p, err := longArg(period)
	if err != nil {
		return err
	}
	params := []*general.Variant{p, credits.VString(hexWord(digest)), credits.VString(version)}
	return v.call("submitDigest", params, func(c *callCtx, m *tallyModel) { m.submitDigest(c, period, digest, version) })
}

func voterState(s int, r voterRec) contracts.VoterState {
	return contracts.VoterState{Slot: uint64(s), Wallet: r.wallet, RegisteredAtMs: r.registeredAt, Eligible: int8(r.eligible),
		LastPositiveDay: -1}
}

func (v *tallyView) Voter(_ context.Context, wallet [32]byte) (out contracts.VoterState, err error) {
	v.read(func(m *tallyModel) {
		s := m.voterSlot(wallet)
		if s < 0 {
			err = fmt.Errorf("%w: not a voter", contracts.ErrNoRecord)
			return
		}
		out = voterState(s, m.voters[s])
		out.LastPositiveDay = m.voters[s].lastPositive
	})
	return out, err
}

func (v *tallyView) Voters(_ context.Context, from, count int) (out []contracts.VoterState, err error) {
	if from < 0 {
		return nil, fmt.Errorf("sim: voters from %d", from)
	}
	if err := listRange(count); err != nil {
		return nil, err
	}
	v.read(func(m *tallyModel) {
		out = []contracts.VoterState{}
		for s := from; s < len(m.voters) && len(out) < count; s++ {
			if m.voters[s].used {
				out = append(out, voterState(s, m.voters[s]))
			}
		}
	})
	return out, nil
}

func (v *tallyView) Application(_ context.Context, id uint64) (out contracts.ApplicationVotes, ok bool, err error) {
	defer v.lock()()
	if err := v.timed("getApplication", false); err != nil {
		return out, false, err
	}
	m := v.w.tally()
	s := m.mirror.slotOfID(id)
	if s < 0 {
		return out, false, nil
	}
	r := m.mirror.recs[s]
	var a *application
	if m.current(s) {
		a = m.apps[s]
	}
	var t [4]int
	if m.linked {
		t = m.count(r, a, v.w.headTimeMs())
	}
	out = contracts.ApplicationVotes{ID: id, Status: r.status, VoteStartMs: r.voteStart, VoteEndMs: r.voteEnd,
		YesRelayers: uint64(t[0]), N: uint64(t[1]), YesTotal: uint64(t[2]), E: uint64(t[3]),
		NeedRelayers: uint64(need3(t[1])), NeedTotal: uint64(need3(t[3])), Passes: m.linked && passes(t)}
	if a != nil {
		out.PassedAtMs, out.Decided, out.YesVoters, out.No = a.passedAt, uint8(a.out), uint64(a.yesVoters), uint64(a.no)
	}
	return out, true, nil
}

func (v *tallyView) VoteOutcome(_ context.Context, id uint64) (out cert.Fact, ok bool, err error) {
	v.read(func(m *tallyModel) {
		s := m.outcome(id)
		if ok = s != ""; !ok {
			return
		}
		var rid, start, passed, at uint64
		if _, e := fmt.Sscanf(s, "%d|%d|%d|%d", &rid, &start, &passed, &at); e != nil {
			err = e
			return
		}
		out, err = cert.NewVoteOutcome(rid, start, passed == 1, at)
	})
	return out, ok, err
}

func (v *tallyView) Digests(context.Context) (out contracts.DigestsState, err error) {
	v.read(func(m *tallyModel) {
		var counted uint64
		if m.linked {
			counted = m.counted()
		}
		for _, p := range sortedIDs(m.digests) {
			e := m.digests[p]
			d := contracts.DigestPeriod{Period: p, Marked: maskSlots(e.marked)}
			if e.accepted >= 0 {
				d.Accepted, d.HasAccepted = e.hashes[e.accepted].hash, true
			}
			for _, h := range e.hashes {
				d.Hashes = append(d.Hashes, contracts.DigestHash{Hash: h.hash, Count: bits.OnesCount64(h.mask & counted),
					Slots: maskSlots(h.mask)})
			}
			out.Periods = append(out.Periods, d)
		}
	})
	return out, nil
}

func (v *tallyView) Participation(_ context.Context, epoch uint64) (out string, err error) {
	v.read(func(m *tallyModel) { out = m.closed[epoch] })
	return out, nil
}

func (v *tallyView) Flag(_ context.Context, node [32]byte, reason uint8) (out contracts.Flag, err error) {
	v.read(func(m *tallyModel) { out = m.flags.get(node, reason) })
	return out, nil
}

// VotersAttestation is ErrNoGetter, as for the contract.
func (v *tallyView) VotersAttestation(context.Context, uint64, int) (contracts.AttestationState, error) {
	return contracts.AttestationState{}, contracts.ErrNoGetter
}
