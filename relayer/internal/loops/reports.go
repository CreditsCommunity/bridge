package loops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/attest"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

const (
	// reportDays is how far back Attest takes a participation report (spec 5.9.1).
	reportDays = 30
	// Of one ReportsStep: a day is computed from thousands of blocks, and a send waits for consensus.
	maxDaysComputed = 2
	maxReportSends  = 8
	// scanSaveEvery is after how many pages of blocks the progress of a day is written, besides when the step ends:
	// a write waits for the disk, and a day is some 700 pages.
	scanSaveEvery = 50
	// resendAfterMs is how often an attestation may be sent again.
	resendAfterMs = 3_600_000
	// kindParticipation and kindConditions are Attest's kinds.
	kindParticipation = "participation"
	kindConditions    = "conditions"

	stateAcceptedDays = "attest/days"
	stateSlot         = "attest/slot"
	stateReport       = "attest/report/"
)

// reportState is the report of one day: the wallets once computed, and what was done with its chunks.
type reportState struct {
	Computed bool
	Scan     attest.DayScan // while the day is read
	// Uncertain is the last uncertain block when the scan began.
	Uncertain int64
	Wallets   [][32]byte
	Sent      []bool // a call for the chunk was answered pending or accepted
	LastMs    int64  // of the last try, block time
	Done      bool   // every chunk is counted
	// DoneHead is the head when it was found counted; a block replaced from there on makes it be read once more.
	DoneHead  int64
	Rechecked bool
}

// acceptedDays is the last reading of getReportDays.
type acceptedDays struct {
	Day   uint64
	OK    bool
	Days  []uint64
	TryMs int64
}

// ownSlot is this relayer's slot in Attest's mirror, read once a day.
type ownSlot struct {
	Day  uint64
	OK   bool
	Slot uint8
}

// loadState reads the JSON record key into v; a missing or unreadable one leaves v as it is.
func (e *Env) loadState(key string, v any) error {
	b, ok, err := e.Store.Report(key)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if ok {
		if err := json.Unmarshal(b, v); err != nil {
			e.log().Warn("attest: unreadable state, read again", "key", key, "error", err)
		}
	}
	return nil
}

func (e *Env) saveState(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if err := e.Store.PutReport(key, b); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return nil
}

// memberOf reports that this relayer's node wallet is in t's copy of the signer set.
func (e *Env) memberOf(t cert.Target) bool {
	return slices.ContainsFunc(e.View.Copies[t].Members, func(m cert.Member) bool {
		return m.NodeWallet == e.Self.NodeWallet
	})
}

// mirrorHolds reports whether the copy at t has this relayer's current status in its mirror of Registry's records:
// being a member is not enough, a copy refuses the calls of a member it has no record of, and the record follows by a
// RelayerStatus. Asked with plain getters; true when it cannot be told, and after mirrorWait for the same status: a
// contract takes a relayer whose record of any sequence it holds, so it decides.
func (e *Env) mirrorHolds(ctx context.Context, t cert.Target) bool {
	if e.Ten.Registry == nil {
		return true
	}
	s, ok, err := e.Ten.Registry.RelayerStatus(ctx, e.Self.NodeWallet)
	if err != nil || !ok {
		return true
	}
	f, err := cert.NewRelayerStatus(s)
	if err != nil {
		return true
	}
	cd, err := e.Ten.Target(t).CertDone(ctx, cert.RelayerStatus, f.Key())
	if err != nil || cd.State != "none" {
		return true
	}
	return e.waitedFor(t, f.Key())
}

// mirrorWait is how long a status is waited for in a mirror before the calls are made anyway.
const mirrorWait = time.Hour

// waited is since when the status key has been missing from one copy's mirror.
type waited struct {
	Key     string `json:"key"`
	SinceMs int64  `json:"sinceMs"`
}

// waitedFor says whether the status key has been missing at t for mirrorWait; a store that fails waits on.
func (e *Env) waitedFor(t cert.Target, key string) bool {
	name := "mirror/" + t.String()
	var w waited
	if err := e.loadReport(name, &w); err != nil {
		e.log().Warn("mirror wait", "error", err)
		return false
	}
	if w.Key != key {
		if err := e.saveReport(name, waited{key, e.View.NowMs}); err != nil {
			e.log().Warn("mirror wait", "error", err)
		}
		return false
	}
	return e.View.NowMs-w.SinceMs >= mirrorWait.Milliseconds()
}

// ReportsStep sends Attest the participation reports of the last 30 days, the newest first: every day nobody had
// accepted yet, and yesterday's in any case, whose submission counts for participation. A chunk goes again, at most
// hourly, while getAttestation does not count this relayer's slot (spec 5.9.1). A day's blocks may take longer than the
// step: what was read is kept and the next one goes on.
func (e *Env) ReportsStep(ctx context.Context) error {
	if e.Ten.Attest == nil || e.Ten.Registry == nil || !e.memberOf(cert.TargetAttest) {
		return nil
	}
	deep, ok := e.deepSeq()
	if !ok || !e.mirrorHolds(ctx, cert.TargetAttest) {
		return nil
	}
	now := e.View.NowMs
	today := uint64(now / dayMillis)
	accepted, err := e.acceptedReportDays(ctx, today, now)
	if err != nil {
		return err
	}
	computed, sends := 0, 0
	for d := today - 1; d+reportDays >= today && d < today; d-- {
		// an older day is left alone when it is accepted, or while that cannot be told
		if d != today-1 && (!accepted.OK || slices.Contains(accepted.Days, d)) {
			continue
		}
		key := stateReport + strconv.FormatUint(d, 10)
		var st reportState
		if err := e.loadState(key, &st); err != nil {
			return err
		}
		read := ctx
		if st.Done && !st.Rechecked && e.Health.Uncertain() >= st.DoneHead {
			read = credits.NoRound(ctx) // the one look back takes nothing from the read cache
			// a report lost with its block is sent again, once: it affects only the score
			st.Done, st.Rechecked, st.LastMs = false, true, 0
		}
		if st.Done || st.LastMs != 0 && now-st.LastMs < resendAfterMs {
			continue
		}
		if !st.Computed {
			if computed >= maxDaysComputed {
				continue
			}
			computed++
			// blocks already read were replaced: what was read may mix two chains
			u := e.Health.Uncertain()
			if st.Scan.First != 0 && u > st.Uncertain && u > st.Scan.Next {
				e.log().Warn("reports: a block of a day being read was replaced: it is read again", "day", d, "block", u)
				st.Scan = attest.DayScan{}
			}
			if st.Scan.First == 0 {
				st.Uncertain = u
			}
			pages := 0
			r, err := st.Scan.Read(ctx, e.Chain, uint32(d), deep, func() error {
				if pages++; pages%scanSaveEvery != 0 {
					return nil
				}
				return e.saveState(key, st)
			})
			if err != nil {
				if ctx.Err() != nil {
					if err := e.saveState(key, st); err != nil {
						return err
					}
					return fmt.Errorf("loops: %w", ctx.Err())
				}
				if errors.Is(err, attest.ErrNotOver) { // right after midnight: the next step looks again
					computed--
					continue
				}
				// that day only: the others are computed
				e.log().Warn("attest: day not computed", "day", d, "error", err)
				st.LastMs = now
				if err := e.saveState(key, st); err != nil {
					return err
				}
				continue
			}
			st.Computed, st.Wallets, st.Scan = true, r.Wallets, attest.DayScan{}
			if err := e.saveState(key, st); err != nil {
				return err
			}
		}
		chunks, _, err := attest.ParticipationChunks(d, st.Wallets)
		if err != nil {
			e.log().Error("attest: no report of the day", "day", d, "error", err)
			st.LastMs = now
			if err := e.saveState(key, st); err != nil {
				return err
			}
			continue
		}
		if sends+len(chunks) > maxReportSends || !e.verdictOK() { // computing may have outlived the cycle
			break
		}
		n, err := e.sendReport(read, key, d, today, now, chunks, &st)
		sends += n
		if err != nil {
			return err
		}
	}
	return nil
}

// sendReport sends the chunks of day d that are not counted; n is how many it sent.
func (e *Env) sendReport(ctx context.Context, key string, d, today uint64, now int64, chunks []string,
	st *reportState) (n int, err error) {
	if len(st.Sent) != len(chunks) {
		st.Sent = make([]bool, len(chunks))
	}
	before := st.LastMs
	st.LastMs = now
	counted, reached, lost := 0, 0, 0
	for i, payload := range chunks {
		att, err := e.Ten.Attest.Attestation(ctx, kindParticipation, d, i)
		if err != nil {
			e.log().Warn("attest: getAttestation", "day", d, "error", err)
			continue
		}
		if att.Pending() {
			slot, known, err := e.attestSlot(ctx, today)
			if err != nil {
				return n, err
			}
			// without the slot: what was answered is counted until somebody is evicted
			if known && att.Counted(slot) || !known && st.Sent[i] && len(att.Evicted) == 0 {
				counted++
				continue
			}
		}
		// recorded before the call: a lost answer does not send it again within the hour
		if err := e.saveState(key, st); err != nil {
			return n, err
		}
		if !e.verdictOK() { // right before the call: the reads above take time, and this step runs behind the cycle
			break
		}
		n++
		answer, err := e.Ten.Attest.Attest(ctx, d, kindParticipation, payload, e.Version)
		if err != nil {
			e.log().Warn("attest: report not taken", "day", d, "chunk", i, "error", err)
			if notSent(err) {
				lost++
			} else {
				reached++
			}
			continue
		}
		reached++
		st.Sent[i] = answer != "evicted"
	}
	if st.Done = counted == len(chunks); st.Done {
		st.DoneHead = e.Health.Head
	} else if reached == 0 && (lost > 0 || ctx.Err() != nil || !e.verdictOK()) {
		st.LastMs = before // nothing left: no wait
	}
	return n, e.saveState(key, st)
}

// acceptedReportDays is getReportDays, a paid read, once a day (and an hour after a failed one).
func (e *Env) acceptedReportDays(ctx context.Context, today uint64, now int64) (acceptedDays, error) {
	var a acceptedDays
	if err := e.loadState(stateAcceptedDays, &a); err != nil {
		return a, err
	}
	if a.Day == today && (a.OK || now-a.TryMs < resendAfterMs) {
		return a, nil
	}
	if a.Day != today {
		// the days that left the window
		for d := today - reportDays - 1; d+reportDays+10 > today && d < today; d-- {
			if err := e.Store.DeleteReport(stateReport + strconv.FormatUint(d, 10)); err != nil {
				return a, fmt.Errorf("loops: %w", err)
			}
		}
	}
	a = acceptedDays{Day: today, TryMs: now}
	days, err := e.Ten.Attest.ReportDays(ctx)
	if err != nil {
		e.log().Warn("attest: getReportDays", "error", err)
	} else {
		a.OK, a.Days = true, days
	}
	return a, e.saveState(stateAcceptedDays, a)
}

// attestSlot is this relayer's slot in Attest (getConditions of its own record, a paid read), once a day.
func (e *Env) attestSlot(ctx context.Context, today uint64) (uint8, bool, error) {
	var s ownSlot
	if err := e.loadState(stateSlot, &s); err != nil {
		return 0, false, err
	}
	if s.Day == today {
		return s.Slot, s.OK, nil
	}
	s = ownSlot{Day: today}
	relayers, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		e.log().Warn("attest: getRelayers", "error", err)
		return 0, false, nil
	}
	i := slices.IndexFunc(relayers, func(r contracts.Relayer) bool {
		return r.NodeWallet == e.Self.NodeWallet && attested(r.Status)
	})
	if i >= 0 {
		c, err := e.Ten.Attest.Conditions(ctx, relayers[i].ID)
		if err != nil {
			e.log().Warn("attest: getConditions", "error", err)
		} else {
			s.OK, s.Slot = c.NodeWallet == e.Self.NodeWallet, c.Slot
		}
	}
	return s.Slot, s.OK, e.saveState(stateSlot, s)
}

// attested reports a status whose conditions Attest takes.
func attested(status uint8) bool {
	return status == contracts.RelayerApplied || status == contracts.RelayerActive || status == contracts.RelayerInactive
}
