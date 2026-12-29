package loops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// The open differing mints: Mint minted a deposit with other data than this relayer reads in the finalized log. Its
// report is the evidence that puts Mint in mismatch (spec 5.5b). They are a list of their own in the store, so that the
// deposit and report cursors move on. While the others do not report, an entry stays, with its alarm and at no fee.

const (
	// maxOpenMints bounds the list, however long its entries stay: each is a record Mint keeps, and Mint keeps 256
	// (an evicted one closes). A full list takes no more and pushes nothing out; the cursor that found the id stays on
	// it.
	maxOpenMints    = 256
	openMintsReport = "openMints"
)

// OpenMint is one entry of the list: the data first seen, and what stops or delays the next send. There is no closed
// state: an entry is in the list until a fact closes it.
type OpenMint struct {
	DepositID uint64   `json:"depositId"`
	Minted    [32]byte `json:"minted"`
	// Own is the struct hash of this relayer's Mint; zero when the deposit gives none (nothing can be reported).
	Own [32]byte `json:"own"`
	// Accepted: Mint took a report under the signer set AcceptedNonce, sent at block AcceptedSeq. No other is sent
	// under that set unless the record loses it or another conflict ends.
	Accepted      bool   `json:"accepted,omitempty"`
	AcceptedNonce uint64 `json:"acceptedNonce,omitempty"`
	AcceptedSeq   int64  `json:"acceptedSeq,omitempty"`
	// Attempts were made under the signer set AttemptNonce; the next may go at NextAttemptMs.
	Attempts      int    `json:"attempts,omitempty"`
	AttemptNonce  uint64 `json:"attemptNonce,omitempty"`
	NextAttemptMs int64  `json:"nextAttemptMs,omitempty"`
	// EndSeq is the newest confirmed end of another conflict the entry has taken into account: a newer one resets the
	// back-off, once.
	EndSeq int64 `json:"endSeq,omitempty"`
	// EvictedMs is when the record was first seen evicted.
	EvictedMs int64 `json:"evictedMs,omitempty"`
}

// reportBackOff is the wait after the n-th report (Decision 36).
func reportBackOff(n int) int64 {
	d := 24 * time.Hour
	switch {
	case n <= 1:
		d = 10 * time.Minute
	case n == 2:
		d = time.Hour
	}
	return d.Milliseconds()
}

func (e *Env) mintList() ([]OpenMint, error) {
	raw, ok, err := e.Store.Report(openMintsReport)
	if err != nil || !ok {
		return nil, err
	}
	var list []OpenMint
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("loops: open mints: %w", errors.Join(store.ErrCorrupt, err))
	}
	return list, nil
}

func (e *Env) saveMintList(list []OpenMint) error {
	data, err := json.Marshal(list)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return e.Store.PutReport(openMintsReport, data)
}

// OpenMints are the differing mints not closed yet; the watchdog reads them (Task 26).
func (e *Env) OpenMints() ([]OpenMint, error) { return e.mintList() }

func listed(list []OpenMint, id uint64) bool {
	return slices.ContainsFunc(list, func(m OpenMint) bool { return m.DepositID == id })
}

// addOpenMint takes a differing mint. held is false only when the list is full: the caller then keeps its cursor on
// the id, which is found again.
func (e *Env) addOpenMint(id uint64, minted, own [32]byte) (held bool, err error) {
	if _, _, final, ok, err := e.Store.Record("mints", id); err != nil || ok && final {
		return err == nil, err // closed, and archived with that
	}
	list, err := e.mintList()
	if err != nil {
		return false, err
	}
	if listed(list, id) {
		return true, nil
	}
	if len(list) >= maxOpenMints {
		e.alarm(AlarmMintListFull, "depositId", id)
		return false, nil
	}
	return true, e.saveMintList(append(list, OpenMint{DepositID: id, Minted: minted, Own: own}))
}

// reportOpenMints works through the list.
func (e *Env) reportOpenMints(ctx context.Context, deepMs int64) error {
	list, err := e.mintList()
	if err != nil || len(list) == 0 {
		return err
	}
	// a scan that fails or is not done holds up no report: the entries go on with what is known
	history, recent, complete, err := e.scanConflicts(ctx)
	var errs []error
	if err != nil {
		errs = append(errs, err)
	}
	if err != nil || !complete {
		e.alarm(AlarmHistoryIncomplete)
	}
	records := e.mintPages()
	var due []dueReport // sent together after the entries are read
	for i := 0; i < len(list); {
		before := list[i]
		closed, err := e.openMint(ctx, records, list, i, deepMs, history, recent, &due)
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: report of differing mint %d: %w", before.DepositID, err))
		}
		changed := closed || list[i] != before
		if closed {
			list = slices.Delete(list, i, i+1)
		} else {
			i++
		}
		if changed {
			if err := e.saveMintList(list); err != nil {
				return errors.Join(append(errs, err)...)
			}
		}
	}
	return errors.Join(append(errs, e.reportDue(ctx, list, due))...)
}

// dueReport is one entry's report to send: before is the entry as it was, for a send that never left.
type dueReport struct {
	before OpenMint
	nonce  uint64
	signed cert.Signed
}

// reportDue sends the reports of the entries that are due and keeps what Mint answered in the list.
func (e *Env) reportDue(ctx context.Context, list []OpenMint, due []dueReport) error {
	sends := make([]cert.Signed, len(due))
	for i, d := range due {
		sends[i] = d.signed
	}
	var errs []error
	e.sendReports(ctx, sends, func(i int, answer string, err error) {
		d := due[i]
		j := slices.IndexFunc(list, func(m OpenMint) bool { return m.DepositID == d.before.DepositID })
		m := &list[j]
		before := *m
		switch {
		case err == nil && contracts.TookEffect(true, answer):
			m.Accepted, m.AcceptedNonce, m.AcceptedSeq = true, d.nonce, e.Health.Head
		case err != nil && !errors.Is(err, contracts.ErrRefused) && !outcomeUnknown(err):
			*m = d.before // nothing was sent: again next cycle
		}
		// a refusal or an unknown outcome: again after the back-off
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: report of differing mint %d: %w", d.before.DepositID, err))
		}
		if *m != before {
			if err := e.saveMintList(list); err != nil {
				errs = append(errs, err)
			}
		}
	})
	return errors.Join(errs...)
}

// openMint handles entry i. It closes only on a fact that is itself deep: the record was evicted (alarm), it holds
// this relayer's own data (the block was replaced), or Mint's mismatch for the id was opened or resolved. A bit in a
// mask or an accepted answer never closes it: they only keep it from being sent again under the same signer set.
func (e *Env) openMint(ctx context.Context, records *mintPages, list []OpenMint, i int, deepMs int64,
	history mintHistory,
	recent map[uint64]bool, due *[]dueReport) (closed bool, err error) {
	m := &list[i]
	rec, err := records.record(ctx, m.DepositID)
	if err != nil {
		return false, err
	}
	if rec.Status == 2 {
		// no time says when: deep once it has been seen for that long
		if m.EvictedMs == 0 {
			m.EvictedMs = e.View.NowMs
		}
		if m.EvictedMs > deepMs {
			return false, nil
		}
		e.alarm(AlarmMintUnreported, "depositId", m.DepositID, "minted", hexHash(m.Minted), "own", hexHash(m.Own),
			"reportAccepted", m.Accepted)
		return true, nil
	}
	m.EvictedMs = 0
	if rec.Status != 1 {
		return false, nil // the mint's block was replaced, no mint yet
	}
	if rec.Hash != m.Minted && rec.Hash != m.Own {
		// another mint took the place of the one reported
		*m = OpenMint{DepositID: m.DepositID, Minted: rec.Hash, Own: m.Own}
	}
	// archive closes the entry, once the record's mask is complete
	archive := func() (bool, error) {
		if e.View.NowMs-rec.TimeMs <= reportWindowMs || rec.TimeMs > deepMs {
			return false, nil
		}
		data, err := json.Marshal(rec)
		if err != nil {
			return false, err
		}
		if _, _, final, ok, err := e.Store.Record("mints", m.DepositID); err != nil || ok && final {
			return err == nil, err
		}
		err = e.Store.PutRecord("mints", m.DepositID, data, 0, true)
		return err == nil, err
	}
	if rec.Hash == m.Own {
		if rec.TimeMs > deepMs {
			return false, nil
		}
		return archive()
	}
	mismatch, open, err := e.Ten.Mint.Mismatch(ctx)
	if err != nil {
		return false, err
	}
	// the id Mint is in mismatch for, if any
	conflictID, inConflict := mismatch.DepositID, open
	open = open && conflictID == m.DepositID
	deepSeq, _ := e.deepSeq()
	_, resolved := history.Resolved[m.DepositID]
	switch {
	case resolved || open && mismatch.SinceMs <= deepMs:
		return archive()
	case open || recent[m.DepositID]:
		return false, nil // the evidence is in: wait for depth
	}
	// the witness signature only of a mint that is deep, and only a member's
	index, member := e.Self.MemberIndex[cert.TargetMint]
	if !member || rec.TimeMs > deepMs {
		return false, nil
	}
	nonce := e.View.Copies[cert.TargetMint].Nonce
	// Mint opens one mismatch at a time and looks at this id again only at a new report. Its own field counts the ends:
	// however far strangers' unknown relays have run the back-off up, a confirmed end resets it.
	ended := newestEnd(history.Resolved, m.DepositID)
	if ended > m.EndSeq && (!m.Accepted || ended >= m.AcceptedSeq) {
		m.Accepted, m.Attempts, m.EndSeq = false, 0, ended
	}
	if m.Accepted && m.AcceptedNonce == nonce {
		switch {
		case otherEnded(history.Unsure, m.DepositID, m.AcceptedSeq, inConflict, conflictID):
			// maybe an end: Mint does not show that conflict, so once more, at the pace of the back-off
			m.Accepted = false
		case m.AcceptedSeq+e.Cfg.Credits.Confirmations <= deepSeq && rec.OtherMask&(1<<index) == 0:
			m.Accepted = false // the report's block was replaced: again, after the back-off
		default:
			return false, nil
		}
	}
	if m.Attempts > 0 && m.AttemptNonce == nonce && e.View.NowMs < m.NextAttemptMs {
		return false, nil
	}
	if m.AttemptNonce != nonce {
		m.Attempts = 0 // a new set: due at once
	}
	f, sig, ok, err := e.witnessSig(m.DepositID, m.Own)
	if err != nil || !ok {
		return false, err
	}
	before := *m
	m.Attempts, m.AttemptNonce = m.Attempts+1, nonce
	m.NextAttemptMs, m.EndSeq = e.View.NowMs+reportBackOff(m.Attempts), max(m.EndSeq, ended)
	if err := e.saveMintList(list); err != nil {
		return false, err
	}
	*due = append(*due, dueReport{before, nonce, cert.Signed{Fact: f, Sigs: [][65]byte{sig}}})
	return false, nil
}

// newestEnd is the latest block at which a conflict of another id than id ended; 0 for none.
func newestEnd(ends map[uint64]int64, id uint64) (newest int64) {
	for other, at := range ends {
		if other != id {
			newest = max(newest, at)
		}
	}
	return newest
}

// otherEnded reports an entry of ends, at or after block since, for another id than id and, while Mint is in a
// conflict (open), than the one it is in.
func otherEnded(ends map[uint64]int64, id uint64, since int64, open bool, conflict uint64) bool {
	for other, at := range ends {
		if other != id && at >= since && !(open && other == conflict) {
			return true
		}
	}
	return false
}

// witnessSig is this relayer's signature of its own Mint of id, for reportMintSigs only. It is allowed while the
// watchdog fails and Token is paused: the id is minted, so the signature can mint nothing, and it is the evidence
// that puts Mint in mismatch. The first one is made here and goes into no certificate record or published file.
func (e *Env) witnessSig(id uint64, own [32]byte) (f cert.Fact, sig [65]byte, ok bool, err error) {
	if own == ([32]byte{}) || e.Faults.Has(faults.Withhold) &&
		(e.Faults.Arg(faults.Withhold) == "all" || slices.Contains(strings.Split(e.Faults.Arg(faults.Withhold), ","), cert.Mint.Name())) {
		return f, sig, false, nil
	}
	mine, signed, err := e.signed(cert.Mint, strconv.FormatUint(id, 10))
	if err != nil {
		return f, sig, false, err
	}
	if signed && mine.Hash == own {
		if f, err = cert.Parse(cert.Mint, mine.Fields, mine.Payload); err == nil {
			sig, err = e.ownSig(mine, f)
		}
		return f, sig, err == nil, err
	}
	f, ok, err = e.ownMint(id)
	if err != nil || !ok || f.StructHash(e.bridge()) != own {
		return f, sig, false, err
	}
	// never two data for one id
	if err := e.Store.RecordMint(id, own); err != nil {
		if errors.Is(err, store.ErrConflict) {
			e.alarm(AlarmCertConflict, "depositId", id, "error", err)
			return f, sig, false, nil
		}
		return f, sig, false, err
	}
	sig, err = e.SignerFor(ForWitness).SignDigest(cert.Digest(e.Cfg.Polygon.ChainID, f, e.bridge(), vaultAddress(e)))
	return f, sig, err == nil, err
}
