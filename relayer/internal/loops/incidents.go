package loops

// A false record that was once proven stays on chain for good, and with it the check that found it. An operator may
// accept one such finding: exactly the check, the id and what was found. It is kept in this relayer's store only;
// nothing is sent, no pause ends, and a change of the finding or a new one fails the check again.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// AlarmIncidentAccepted stands while an acceptance does.
const AlarmIncidentAccepted = "incident-accepted"

const (
	incidentsReport = "incidents"
	// incidentsSeenReport is when each finding was first seen. Only the watchdog writes it, and only the operator's
	// commands write incidentsReport: a watchdog step that outlived its cycle and a command could each save the whole
	// of one report over the other's change, and an acceptance taken back could return (review F3-8).
	incidentsSeenReport = "incidents/seen"
	maxReason           = 500
)

// acceptedCheck is a check whose findings stay on chain for good: its findings in the ledger.
type acceptedCheck func(l *wdLedger) map[uint64]finding

// finding is one listed bad record: what was found and what it should be, and why it cannot be accepted now.
type finding struct {
	values  map[string]string
	blocked string
}

// acceptable are the checks whose findings can be accepted. A check of the same kind is one line more.
var acceptable = map[string]acceptedCheck{
	"burn-record-differs": func(l *wdLedger) map[uint64]finding { return findingsOf(l.BadBurns, burnFinding) },
	"mint-hash":           func(l *wdLedger) map[uint64]finding { return findingsOf(l.BadMints, mintFinding) },
	"fabricated-slash":    func(l *wdLedger) map[uint64]finding { return findingsOf(l.BadSlash, slashFinding) },
	"unknown-claim":       claimFindings,
	// the id is the channel's number
	"applied-differs": appliedFindings,
	// payout parts never seen and set aside; the id is 1
	AlarmPayoutsUnverified: func(l *wdLedger) map[uint64]finding {
		out := map[uint64]finding{}
		if x := l.PayoutsBase; x.Count > 0 {
			out[1] = finding{values: map[string]string{"parts": dec(x.Count), "sum": hexHash(x.Sum)}}
		}
		return out
	},
	// the id is the first of the range
	"debit-record-differs": debitFindings,
}

// refusedChecks say why a check can never be accepted.
var refusedChecks = map[string]string{
	"i1":                   "money of users is missing now",
	"shortfalls":           "csUSDC is owed to a user now; a voidShortfall decision clears it",
	"mint-beyond-deposits": "a mint without its deposit is money that is not backed",
	"mint-mismatch":        "a decision closes it",
	"unbonded":             "it clears once the bond is locked or the relayer leaves",
	"copies":               "it clears once the copies catch up",
	"i23":                  "Token's balances do not add up now",
	"queue":                "the claim can still be paid; once paid it leaves this check and only unknown-claim holds it",
}

// CheckAcceptable is nil when findings of check can be accepted, and says why otherwise.
func CheckAcceptable(check string) error {
	if _, ok := acceptable[check]; ok {
		return nil
	}
	why, ok := refusedChecks[check]
	if !ok {
		why = "it is not one of the checks whose findings stay for good"
	}
	return fmt.Errorf("loops: %s cannot be accepted: %s (only %s)", check, why,
		strings.Join(sortedKeys(acceptable), ", "))
}

func findingsOf[V any](m map[uint64]V, f func(uint64, V) finding) map[uint64]finding {
	out := map[uint64]finding{}
	for id, v := range m {
		out[id] = f(id, v)
	}
	return out
}

func burnFinding(_ uint64, why string) finding {
	return finding{values: map[string]string{"found": why}}
}

func mintFinding(_ uint64, m badMint) finding {
	return finding{values: map[string]string{"minted": hexHash(m.Minted), "own": hexHash(m.Own)}}
}

func slashFinding(_ uint64, why string) finding {
	return finding{values: map[string]string{"found": why}}
}

// debitFindings are the listed ranges. Exchange's next id is left out of them: it grows with every debit.
func debitFindings(l *wdLedger) map[uint64]finding {
	return findingsOf(l.BadDebits, func(first uint64, x badRange) finding {
		f := finding{values: map[string]string{"to": dec(x.To), "tokenAcc": hexHash(x.Token),
			"exchangeAcc": hexHash(x.Own)}}
		if first >= l.DebitFrom {
			f.blocked = "the range is only suspected: it is not at depth, or is being compared again"
		}
		return f
	})
}

func claimFindings(l *wdLedger) map[uint64]finding {
	return findingsOf(l.BadClaims, func(id uint64, c claimBad) finding {
		f := finding{values: map[string]string{"claimHash": hexHash(c.Hash), "amount": c.Amount,
			"record": "no open record", "queued": strconv.FormatBool(c.Queued)}}
		if rec, ok := l.Open[id]; ok && !c.Unknown {
			f.values["record"] = "hash " + hexHash(rec.Hash) + " amount " + strconv.FormatInt(rec.Amount, 10)
		}
		if c.Queued {
			f.blocked = "the claim is queued, not paid"
		}
		return f
	})
}

// acceptance is one kept in the store.
type acceptance struct {
	Check  string `json:"check"`
	ID     uint64 `json:"id"`
	Hash   string `json:"hash"`
	Reason string `json:"reason"`
	AtMs   int64  `json:"atMs"`
}

// incidentState is what the store keeps: the acceptances, and when each finding was first seen.
type incidentState struct {
	Accepted map[string]acceptance `json:"accepted,omitempty"`
	Seen     map[string]int64      `json:"seen,omitempty"`
}

func incidentKey(check string, id uint64) string { return check + "/" + dec(id) }

func findingHash(check string, id uint64, values map[string]string) string {
	// JSON of a map has its keys sorted
	raw, _ := json.Marshal([]any{check, dec(id), values})
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func loadIncidents(s StoreAPI) (incidentState, error) {
	var out incidentState
	e := &Env{Store: s}
	err := e.loadReport(incidentsReport, &out)
	if err != nil {
		out = incidentState{} // none stands on what cannot be read
	}
	// what the watchdog saw first has a report of its own (review F3-8); a store from before it has it beside the
	// acceptances
	if raw, ok, rerr := s.Report(incidentsSeenReport); rerr == nil && ok {
		seen := map[string]int64{}
		if json.Unmarshal(raw, &seen) == nil {
			out.Seen = seen
		}
	}
	if out.Accepted == nil {
		out.Accepted = map[string]acceptance{}
	}
	if out.Seen == nil {
		out.Seen = map[string]int64{}
	}
	return out, err
}

// accepted are the ids of check whose acceptance stands: what was found is what was accepted.
func (r *wdRun) accepted(check string) map[uint64]bool {
	out := map[uint64]bool{}
	get, ok := acceptable[check]
	if !ok {
		return out
	}
	s, err := loadIncidents(r.e.Store)
	if err != nil {
		return out
	}
	for id, f := range get(&r.l) {
		a, ok := s.Accepted[incidentKey(check, id)]
		if ok && f.blocked == "" && a.Hash == findingHash(check, id, f.values) {
			out[id] = true
		}
	}
	return out
}

// unaccepted is what check fails for of its listed bad records.
func unaccepted[V any](r *wdRun, check string, list map[uint64]V) map[uint64]bool {
	accepted := r.accepted(check)
	out := map[uint64]bool{}
	for id := range list {
		if !accepted[id] {
			out[id] = true
		}
	}
	return out
}

// summary is what a failure says of ids: the lowest wdBad of them, and how many there are.
func summary(ids map[uint64]bool, details func(map[uint64]bool) map[string]string) map[string]string {
	lowest := map[uint64]bool{}
	for _, id := range sortedKeys(ids)[:min(len(ids), wdBad)] {
		lowest[id] = true
	}
	out := details(lowest)
	out["count"] = strconv.Itoa(len(ids))
	return out
}

// inTurn is the first wdPerRun keys of list from *from on, then from the start: the next run goes on after them.
func inTurn[V any](list map[uint64]V, from *uint64) []uint64 {
	ids := sortedKeys(list)
	first, _ := slices.BinarySearch(ids, *from)
	ids = slices.Concat(ids[first:], ids[:first])
	return ids[:min(len(ids), wdPerRun)]
}

// noteIncidents keeps when each finding was first seen and raises the alarm of every acceptance that stands.
func (r *wdRun) noteIncidents() error {
	s, err := loadIncidents(r.e.Store)
	if err != nil {
		return err
	}
	seen := map[string]int64{}
	for check, get := range acceptable {
		for id := range get(&r.l) {
			k := incidentKey(check, id)
			if seen[k] = s.Seen[k]; seen[k] == 0 {
				seen[k] = r.h.HeadTimeMs
			}
		}
	}
	for _, k := range sortedKeys(s.Accepted) {
		a := s.Accepted[k]
		r.e.alarm(AlarmIncidentAccepted, "check", a.Check, "id", a.ID, "reason", a.Reason)
	}
	if maps.Equal(seen, s.Seen) {
		return nil
	}
	return r.e.saveReport(incidentsSeenReport, seen)
}

// Incident is one listed finding, and its acceptance.
type Incident struct {
	Check string
	ID    uint64
	// Values is what was found and what it should be; Hash names exactly that.
	Values       map[string]string
	Hash         string
	FirstSeenMs  int64
	Accepted     bool
	Reason       string
	AcceptedAtMs int64
	// Blocked says why it cannot be accepted now, "" when it can.
	Blocked string
}

// Incidents are the findings of the acceptable checks, and the acceptances whose finding is no longer as accepted.
func Incidents(e *Env) ([]Incident, error) {
	var l wdLedger
	if err := e.loadReport(watchdogLedger, &l); err != nil {
		return nil, err
	}
	l.init()
	s, err := loadIncidents(e.Store)
	if err != nil {
		return nil, err
	}
	var out []Incident
	shown := map[string]bool{}
	for _, check := range sortedKeys(acceptable) {
		found := acceptable[check](&l)
		for _, id := range sortedKeys(found) {
			f, k := found[id], incidentKey(check, id)
			i := Incident{Check: check, ID: id, Values: f.values, Hash: findingHash(check, id, f.values),
				FirstSeenMs: s.Seen[k], Blocked: f.blocked}
			// a claim paid without backing is a loss: it is accepted only once the vault covers its users again
			if check == "unknown-claim" && i.Blocked == "" && e.Invariant != InvariantHolds {
				i.Blocked = "i1 does not pass: the loss is not covered"
			}
			if a, ok := s.Accepted[k]; ok {
				shown[k] = true
				i.Reason, i.AcceptedAtMs, i.Accepted = a.Reason, a.AtMs, a.Hash == i.Hash && f.blocked == ""
			}
			out = append(out, i)
		}
	}
	for _, k := range sortedKeys(s.Accepted) {
		if a := s.Accepted[k]; !shown[k] {
			out = append(out, Incident{Check: a.Check, ID: a.ID, Reason: a.Reason, AcceptedAtMs: a.AtMs,
				Blocked: "the finding is not listed now"})
		}
	}
	return out, nil
}

// FindIncident is the listed finding of check and id.
func FindIncident(e *Env, check string, id uint64) (Incident, error) {
	if err := CheckAcceptable(check); err != nil {
		return Incident{}, err
	}
	list, err := Incidents(e)
	if err != nil {
		return Incident{}, err
	}
	for _, i := range list {
		if i.Check == check && i.ID == id && i.Values != nil {
			return i, nil
		}
	}
	return Incident{}, fmt.Errorf("loops: %s lists no %d", check, id)
}

// AcceptIncident accepts the finding i, as FindIncident gave it.
func AcceptIncident(e *Env, i Incident, reason string) error {
	reason = strings.TrimSpace(reason)
	switch {
	case reason == "" || len(reason) > maxReason:
		return fmt.Errorf("loops: give a reason of at most %d bytes", maxReason)
	case i.Blocked != "":
		return errors.New("loops: " + i.Blocked)
	}
	s, err := loadIncidents(e.Store)
	if err != nil {
		return err
	}
	s.Accepted[incidentKey(i.Check, i.ID)] = acceptance{Check: i.Check, ID: i.ID, Hash: i.Hash, Reason: reason,
		AtMs: e.Clock.Now().UnixMilli()}
	return e.saveReport(incidentsReport, s)
}

// UnacceptIncident takes an acceptance back.
func UnacceptIncident(e *Env, check string, id uint64) error {
	s, err := loadIncidents(e.Store)
	if err != nil {
		return err
	}
	k := incidentKey(check, id)
	if _, ok := s.Accepted[k]; !ok {
		return fmt.Errorf("loops: %s %d was not accepted", check, id)
	}
	if check == checkBurnRecord {
		if err := e.signAgain(id); err != nil {
			return err
		}
	}
	delete(s.Accepted, k)
	return e.saveReport(incidentsReport, s)
}

// PublishedIncidents is what status.json says of the acceptances: the check and the number only.
func PublishedIncidents(s StoreAPI) (out []publish.StatusIncident) {
	state, err := loadIncidents(s)
	if err != nil {
		return nil
	}
	for _, k := range sortedKeys(state.Accepted) {
		a := state.Accepted[k]
		out = append(out, publish.StatusIncident{Check: a.Check, ID: a.ID})
	}
	return out
}
