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
	"strconv"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// AlarmIncidentAccepted stands while an acceptance does.
const AlarmIncidentAccepted = "incident-accepted"

const (
	incidentsReport = "incidents"
	maxReason       = 500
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
	if _, ok := acceptable[check]; !ok {
		return out
	}
	s, err := loadIncidents(r.e.Store)
	if err != nil {
		return out
	}
	for id, f := range r.l.findings(check) {
		a, ok := s.Accepted[incidentKey(check, id)]
		if ok && f.blocked == "" && a.Hash == findingHash(check, id, f.values) {
			out[id] = true
		}
	}
	return out
}

// findings are the listed findings of an acceptable check; none can be accepted once one did not fit the list.
func (l *wdLedger) findings(check string) map[uint64]finding {
	out := acceptable[check](l)
	if why := l.overflowText(check); why != "" {
		for id, f := range out {
			f.blocked = why
			out[id] = f
		}
	}
	return out
}

// unaccepted is what check fails for: its listed bad records that no acceptance covers, and the first one that did
// not fit the list.
func unaccepted[V any](r *wdRun, check string, list map[uint64]V) map[uint64]bool {
	accepted := r.accepted(check)
	out := map[uint64]bool{}
	for id := range list {
		if !accepted[id] {
			out[id] = true
		}
	}
	if o, ok := r.l.Overflow[check]; ok {
		out[o.First] = true
	}
	return out
}

// overflow marks an acceptable check whose list of bad entries was too short, for a finding at depth.
type overflow struct {
	// First is the first id that did not fit; Uncertain is the newest uncertain block known when the mark was made.
	First     uint64 `json:"first"`
	Uncertain int64  `json:"uncertain"`
	// IDs are all that did not fit, and Claims what was seen of those that are claims: both are judged again if the
	// mark is dropped. Beyond wdAged of them the next one is held, so that none is forgotten.
	IDs    map[uint64]bool     `json:"ids"`
	Claims map[uint64]claimBad `json:"claims,omitempty"`
}

// recheck is what a dropped mark leaves to judge again.
type recheck struct {
	Burns  map[uint64]bool     `json:"burns,omitempty"`
	Claims map[uint64]claimBad `json:"claims,omitempty"`
}

// keep is the only way into the list of bad entries of an acceptable check. A list holds wdBad, the accepted ones
// among them. What does not fit is held until it is at depth: held, and the caller passes it not, so that it is read
// again. At depth the check is marked, and fails while the mark stands.
func keep[V any](r *wdRun, check string, list map[uint64]V, key, id uint64, v V) (held bool) {
	if _, ok := list[key]; ok || len(list) < wdBad {
		list[key] = v
		return false
	}
	name := "overflow/" + check
	o, marked := r.l.Overflow[check]
	if !marked {
		a, ok := r.sight(name, id)
		if !ok || r.h.Head-a.Head < r.e.Cfg.Credits.Confirmations {
			return true
		}
		o = overflow{First: id, Uncertain: r.h.LastUncertain, IDs: map[uint64]bool{}}
	}
	if !o.IDs[id] && len(o.IDs) >= wdAged {
		return true
	}
	delete(r.s.Aged[name], id)
	o.IDs[id] = true
	if c, ok := any(v).(claimBad); ok {
		if o.Claims == nil {
			o.Claims = map[uint64]claimBad{}
		}
		o.Claims[id] = c
	}
	r.l.Overflow[check] = o
	return false
}

// dropReplaced drops every mark made before the newest uncertain block, and has what it held judged again. A replaced
// block changes the ones above it too, so where the newest one is says nothing of how deep the change went.
func (r *wdRun) dropReplaced() {
	for _, check := range sortedKeys(r.l.Overflow) {
		o := r.l.Overflow[check]
		if r.h.LastUncertain <= o.Uncertain {
			continue
		}
		delete(r.l.Overflow, check)
		switch check {
		case "burn-record-differs":
			for id := range o.IDs {
				r.l.Recheck.Burns[id] = true
			}
		case "unknown-claim":
			for id, c := range o.Claims {
				r.l.Recheck.Claims[id] = c
			}
		case "mint-hash": // read again from the first of them; the slashes are still watched
			for id := range o.IDs {
				r.l.MintCursor = min(r.l.MintCursor, id)
			}
		}
	}
}

// heldError is the check's answer while a finding waits for depth beyond a full list.
func heldError(check string, id uint64) error {
	return fmt.Errorf("%w: %s %d does not fit the list and is not yet at depth", errNotYet, check, id)
}

// overflowText says what the mark of check says, "" when there is none.
func (l *wdLedger) overflowText(check string) string {
	o, ok := l.Overflow[check]
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d findings did not fit the list of %d, the first %d", len(o.IDs), wdBad, o.First)
}

// noteIncidents keeps when each finding was first seen and raises the alarm of every acceptance that stands.
func (r *wdRun) noteIncidents() error {
	s, err := loadIncidents(r.e.Store)
	if err != nil {
		return err
	}
	seen := map[string]int64{}
	for check := range acceptable {
		for id := range r.l.findings(check) {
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
	s.Seen = seen
	return r.e.saveReport(incidentsReport, s)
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
	// Overflow is how many findings of the check did not fit its list; ID is then the first of them.
	Overflow int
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
		found := l.findings(check)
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
	for _, check := range sortedKeys(l.Overflow) {
		o := l.Overflow[check]
		out = append(out, Incident{Check: check, ID: o.First, Overflow: len(o.IDs), Blocked: l.overflowText(check)})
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
	for _, i := range list {
		if i.Check == check && i.Overflow != 0 {
			return Incident{}, fmt.Errorf("loops: %s lists no %d: %s", check, id, i.Blocked)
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
