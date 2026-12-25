package loops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// The alarms of the signer sets and of the Bind relays.
const (
	// AlarmSetUnboundKey is a recorded set with a member's key that is not bound in Bonds to it, in the bond's current
	// life, and that no later signable set replaced: the set is not signed (H1, N5).
	AlarmSetUnboundKey = "set-unbound-key"
	// AlarmSetWaivedKey is a set signed, or still waited for after being signed, although a member's key in it cannot
	// be slashed: a later set, whose certificate was ready, ends that key.
	AlarmSetWaivedKey = "set-waived-key"
	// AlarmSetLost is a set a copy or the vault still needs that this relayer can no longer read: Registry keeps the
	// last 64 in full and then only their hashes, and the own archive has no final record of that hash. This relayer
	// does not sign it; those that signed it or archived it can still carry it.
	AlarmSetLost    = "set-lost"
	AlarmSetDiffers = "set-differs" // the members the node gives are not those of the recorded set
	AlarmBindBad    = "bind-invalid"
	// AlarmSetGraceKey (critical) is a set signed after SetUnboundGrace although a key in it cannot be slashed.
	AlarmSetGraceKey = "set-grace-key"
)

// SetUnboundGrace is how long after Registry recorded it a set with fewer than T unaccounted keys waits before it is
// signed all the same (SPEC-AMEND of 5.6.3 item 2 and 7.10). Not configurable: it has to end well before the 24 h
// copy lag that pauses the bridge.
const SetUnboundGrace = 6 * time.Hour

const (
	// maxSetsBehind is how far back Registry keeps even the hash of a set (64 in full, then 256 hashes).
	maxSetsBehind = 64 + 256
	// maxRecordKeys is the most keys a relayer record holds.
	maxRecordKeys = 16
	// vaultSignerSet is the kind of the vault signature of a set in the store.
	vaultSignerSet = "signerset"
)

// Lag is how far a copy is behind Registry: Behind sets, the oldest of them recorded at SinceMs (contract time).
type Lag struct {
	Behind  uint64
	SinceMs int64
}

// CopyLags are the contracts whose copy is behind Registry's set, from the copies Refresh read. SinceMs is the record
// time of the first set the copy lacks; until SetsStep has read that set, that of the latest one (a later time, so
// the lag's age is never overstated).
func CopyLags(e *Env) map[cert.Target]Lag {
	out := map[cert.Target]Lag{}
	latest, ok := e.View.Copies[cert.TargetRegistry]
	if !ok {
		return out
	}
	for t, c := range e.View.Copies {
		if t == cert.TargetRegistry || len(c.Members) == 0 || c.Nonce >= e.View.RegistryNonce {
			continue
		}
		lag := Lag{Behind: e.View.RegistryNonce - c.Nonce, SinceMs: latest.AppliedAtMs}
		if s, ok, err := e.seenSet(c.Nonce + 1); err == nil && ok && s.AtMs > 0 {
			lag.SinceMs = s.AtMs
		}
		out[t] = lag
	}
	return out
}

// seenSet is what the relayer keeps of a set when it first reads it.
type seenSet struct {
	Hash [32]byte `json:"hash"`
	// Seq is the node's head after the first reading, not below the block of the state transaction that recorded the
	// set (any Registry call can record one, so that call is not searched for): the depth counts from it.
	Seq  int64 `json:"seq"`
	AtMs int64 `json:"atMs"`
}

func seenReport(nonce uint64) string { return "set-seen/" + strconv.FormatUint(nonce, 10) }

func (e *Env) seenSet(nonce uint64) (seenSet, bool, error) {
	var s seenSet
	data, ok, err := e.Store.Report(seenReport(nonce))
	if err != nil || !ok {
		return s, false, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, false, fmt.Errorf("loops: set %d: %w", nonce, errors.Join(store.ErrCorrupt, err))
	}
	return s, true, nil
}

// recordedSet is a set Registry recorded.
type recordedSet struct {
	fact    cert.Fact
	members []cert.Member
	seq     int64
	atMs    int64 // when Registry recorded it, on the contract clock
}

// readSet reads set nonce: from Registry, or, once Registry keeps only its hash, from the own archive. A set that
// cannot be had is nil with the alarm that says why. It is not dated: seq is 0.
func (e *Env) readSet(ctx context.Context, nonce uint64) (*recordedSet, string, error) {
	v, ok, err := e.Ten.Registry.SignerSetRecord(ctx, int64(nonce))
	if err != nil {
		return nil, "", fmt.Errorf("loops: set %d: %w", nonce, err)
	}
	if !ok {
		return nil, AlarmSetLost, nil
	}
	members, atMs, bad := v.Members, v.RecordedAtMs, AlarmSetDiffers
	if !v.Kept {
		bad = AlarmSetLost
		raw, _, final, ok, err := e.Store.Record("sets", nonce)
		if err != nil {
			return nil, "", fmt.Errorf("loops: %w", err)
		}
		var old contracts.SetRecord
		if !ok || !final || json.Unmarshal(raw, &old) != nil {
			return nil, bad, nil
		}
		members, atMs = old.Members, old.RecordedAtMs
	}
	// the founders are frozen from set 1 on
	f, err := cert.NewSignerSet(nonce, members, true)
	if err != nil || f.StructHash(e.bridge()) != v.Hash {
		return nil, bad, nil
	}
	return &recordedSet{fact: f, members: members, atMs: atMs}, "", nil
}

// loadSet is readSet with the block the set counts as recorded at: the node's head at the first reading, or at the
// first one after that block was found uncertain.
func (e *Env) loadSet(ctx context.Context, nonce uint64) (*recordedSet, string, error) {
	s, alarm, err := e.readSet(ctx, nonce)
	if s == nil || err != nil {
		return nil, alarm, err
	}
	hash := s.fact.StructHash(e.bridge())
	seen, ok, err := e.seenSet(nonce)
	if err != nil {
		return nil, "", err
	}
	if !ok || seen.Hash != hash || seen.Seq <= e.Health.LastUncertain {
		info, err := e.Chain.Sync(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("loops: %w", err)
		}
		seen = seenSet{Hash: hash, Seq: info.LastBlock, AtMs: s.atMs}
		data, err := json.Marshal(seen)
		if err != nil {
			return nil, "", fmt.Errorf("loops: %w", err)
		}
		if err := e.Store.PutReport(seenReport(nonce), data); err != nil {
			return nil, "", fmt.Errorf("loops: %w", err)
		}
	}
	s.seq = seen.Seq
	return s, "", nil
}

// setsRun is what one SetsStep works with.
type setsRun struct {
	last uint64 // Registry's nonce
	sets map[uint64]*recordedSet
	// older are sets below the lowest one needed, read for the grace of the keys they hold.
	older map[uint64]*recordedSet
	// missing is, of each deep set that may not be signed, a member that keeps it so.
	missing map[uint64]*cert.Member
	// first is, of each deep set with unaccounted keys, the first member that has one, signable or not.
	first map[uint64]*cert.Member
	// graced are the deep sets with unaccounted keys whose SetUnboundGrace is over.
	graced map[uint64]bool
	// waived is, of each deep set that may be signed although keys of it are unaccounted, the set that ends them;
	// bad are those keys, of all the sets.
	waived map[uint64]uint64
	bad    map[common.Address]bool
	// copyKey and unbound are Bonds' copy and its unboundKeys, read at the same nonce of the copy.
	copyKey map[[32]byte]common.Address
	unbound [][32]byte
	bound   map[boundKey]bool
	// unread are the keys of which Bonds could not be read: unaccounted, but no ground for the grace.
	unread map[boundKey]bool
	errs   []error
	// wanted are the histories the last judging needed and had no answer of; tried, answers, pages and deadline are of
	// the whole step (see advanceScans). quiet are the deep sets whose unaccounted keys are all still being read.
	wanted   map[historyOf]bool
	tried    map[historyOf]bool
	answers  map[historyOf]scanAnswer
	pages    int
	deadline time.Time
	scanning map[boundKey]bool
	quiet    map[uint64]bool
}

type boundKey struct {
	signer     common.Address
	nodeWallet [32]byte
}

func (e *Env) isDeep(s *recordedSet) bool {
	deep, ok := e.deepSeq()
	return ok && s.seq <= deep && e.Health.SafeToSign(s.seq)
}

// SetsStep signs, at depth, each set Registry recorded that a copy or the vault has not applied (spec 7.10), when each
// member's key is bound in Bonds to it (H1, N5), relaying the missing Binds first. A set with another key is signed
// only when a later signable set ends that key and the certificates up to it are ready, so that they follow at once.
// The pipeline relays it to the copies behind at a majority of their set; the signature is also recorded for the
// vault (Task 30 submits it). The watchdog and a pause do not stop it (spec 7.5).
func SetsStep(ctx context.Context, e *Env) error {
	if e.Ten.Registry == nil {
		return nil
	}
	last := e.View.RegistryNonce
	low := last
	for t, c := range e.View.Copies {
		if t != cert.TargetRegistry && len(c.Members) > 0 {
			low = min(low, c.Nonce)
		}
	}
	var errs []error
	if e.Vault != nil && e.Finalized != nil && e.Cfg.Polygon.Vault != "" {
		v, err := e.Vault.Values(ctx, e.Finalized.Number.Uint64())
		if err != nil {
			errs = append(errs, e.evmError(err))
		} else {
			low = min(low, v.SignerNonce)
		}
	}
	e.scanStep++
	e.watchScans()
	if low >= last {
		e.scans = nil
		return errors.Join(errs...)
	}
	if last-low > maxSetsBehind {
		e.alarm(AlarmSetLost, "from", low+1, "to", last-maxSetsBehind)
		low = last - maxSetsBehind
	}
	run := &setsRun{last: last, sets: map[uint64]*recordedSet{}, older: map[uint64]*recordedSet{},
		tried: map[historyOf]bool{}, answers: map[historyOf]scanAnswer{}}
	why := map[uint64]string{}
	for n := low + 1; n <= last; n++ {
		s, alarm, err := e.loadSet(ctx, n)
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		run.sets[n], why[n] = s, alarm
	}
	if e.Ten.Bonds == nil {
		return errors.Join(append(errs, errors.New("loops: no Bonds to check a signer set against"))...)
	}
	e.dropScans(run.sets)
	err := e.readBonds(ctx, run)
	if err == nil {
		err = e.judgeScanning(ctx, run, low)
	}
	if err == nil && len(run.bad) > 0 {
		// the missing Binds first, then judged again
		if err := BindRelayStep(ctx, e); err != nil {
			errs = append(errs, err)
		}
		if err = e.readBonds(ctx, run); err == nil {
			err = e.judgeScanning(ctx, run, low)
		}
	}
	errs = append(errs, run.errs...)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	// oldest first: the pipeline takes them in the order the copies apply them
	for n := low + 1; n <= last; n++ {
		rec, signed, err := e.signed(cert.SignerSet, strconv.FormatUint(n, 10))
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		s := run.sets[n]
		var f cert.Fact
		var seq int64
		switch {
		case signed:
			if s != nil && s.fact.StructHash(e.bridge()) != rec.Hash || why[n] == AlarmSetDiffers {
				e.alarm(AlarmSetDiffers, "nonce", n)
				continue
			}
			if f, err = cert.Parse(rec.Type, rec.Fields, rec.Payload); err != nil {
				return errors.Join(append(errs, fmt.Errorf("loops: set %d: %w", n, errors.Join(store.ErrCorrupt, err)))...)
			}
			seq = rec.Seq
			if _, waived := run.waived[n]; !waived && run.graced[n] {
				e.alarm(AlarmSetGraceKey, "critical", true, "nonce", n)
			} else if (waived || run.missing[n] != nil) && !run.quiet[n] {
				e.alarm(AlarmSetWaivedKey, "nonce", n)
			}
		case s == nil:
			e.alarm(why[n], "nonce", n)
			continue
		case !e.isDeep(s):
			continue
		default:
			if m := run.missing[n]; m != nil {
				if run.quiet[n] {
					e.alarmQuiet(run, n, s)
					continue
				}
				e.alarm(AlarmSetUnboundKey, "critical", run.atThreshold(s), "nonce", n,
					"nodeWallet", base58.Encode(m.NodeWallet[:]), "signer", m.Signer,
					"reason", "no later set that may be signed ends this key, and its grace is not over")
				continue
			}
			by, waived := run.waived[n]
			why := ""
			if waived {
				why = e.notReady(run, n)
			}
			// today's rule first: the later set follows at once; else the grace, if it is over
			switch {
			case waived && why == "":
				e.alarm(AlarmSetWaivedKey, "nonce", n, "endedBy", by)
			case run.graced[n]:
				e.alarm(AlarmSetGraceKey, "critical", true, "nonce", n)
			case waived:
				if run.quiet[n] {
					e.alarmQuiet(run, n, s)
				} else {
					e.alarm(AlarmSetUnboundKey, "nonce", n, "endedBy", by, "reason", why)
				}
				continue
			}
			f, seq = s.fact, s.seq
		}
		if err := e.signSet(ctx, n, f, seq, signed, e.setMembers(run, n-1)); err != nil {
			return errors.Join(append(errs, err)...)
		}
	}
	return errors.Join(errs...)
}

// alarmQuiet reports a set that has been waiting for a history to be read for longer than SetUnboundGrace.
func (e *Env) alarmQuiet(run *setsRun, n uint64, s *recordedSet) {
	m := run.first[n] // set whenever quiet is
	if e.View.NowMs-s.atMs <= SetUnboundGrace.Milliseconds() {
		return
	}
	e.alarm(AlarmSetUnboundKey, "critical", run.atThreshold(s), "nonce", n, "nodeWallet",
		base58.Encode(m.NodeWallet[:]), "signer", m.Signer, "reason", "the history of Bonds is still not read")
}

// judgeScanning judges, reads on in the histories the judging needed, and judges again with what that gave.
func (e *Env) judgeScanning(ctx context.Context, run *setsRun, low uint64) error {
	if err := e.judge(ctx, run, low); err != nil {
		return err
	}
	advanced, err := e.advanceScans(ctx, run)
	if err != nil || !advanced {
		return err
	}
	e.forget(run)
	return e.judge(ctx, run, low)
}

// forget drops what was found of the keys, to judge them again.
func (e *Env) forget(run *setsRun) {
	run.bound, run.unread, run.errs = map[boundKey]bool{}, map[boundKey]bool{}, nil
	run.wanted, run.scanning = map[historyOf]bool{}, map[boundKey]bool{}
}

// readBonds reads Bonds' copy and its unboundKeys; if the copy moves in between, the two are not used.
func (e *Env) readBonds(ctx context.Context, run *setsRun) error {
	run.copyKey, run.unbound = map[[32]byte]common.Address{}, nil
	e.forget(run)
	before, err := e.Ten.Bonds.CopySet(ctx, -1)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	health, err := e.Ten.Bonds.Health(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	after, err := e.Ten.Bonds.CopySet(ctx, -1)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if before.Nonce == after.Nonce {
		run.unbound = health.UnboundKeys
		for _, m := range after.Members {
			run.copyKey[m.NodeWallet] = m.Signer
		}
	}
	return nil
}

// isBound reports that the key of m is bound in Bonds to its node wallet in the bond's current life: only then can
// the member be slashed for what the key signs. A key Bonds cannot be read for is not bound, and is noted in unread.
func (e *Env) isBound(ctx context.Context, run *setsRun, m cert.Member) (bool, error) {
	id := boundKey{m.Signer, m.NodeWallet}
	if v, ok := run.bound[id]; ok {
		return v, nil
	}
	v, err := e.readBound(ctx, run, m)
	switch {
	case errors.Is(err, errScanning):
		// no ground for anything, and nothing to report: the next steps read on
		v, run.unread[id], run.scanning[id] = false, true, true
	case errors.Is(err, errHistoryLimit):
		v = false
		e.log().Warn("key cannot be accounted", "signer", m.Signer, "error", err)
	case err != nil:
		if ctx.Err() != nil {
			return false, fmt.Errorf("loops: %w", err)
		}
		v, run.unread[id] = false, true
		run.errs = append(run.errs, fmt.Errorf("loops: key %s in Bonds: %w", m.Signer, err))
	}
	run.bound[id] = v
	return v, nil
}

// readBound tells a key of the current life from one of an ended life. getKey cannot: it shows the life the key was
// bound in, no getter shows the wallet's current one, and the last key of an ended life keeps until = 0. A key of
// Bonds' own copy is settled by unboundKeys. Any other key needs a bond record, and no payment of a bond by the wallet
// since the key was bound: every life starts with a deposit, Bonds takes none while the wallet is bound, and no
// contract can pay it for the wallet.
func (e *Env) readBound(ctx context.Context, run *setsRun, m cert.Member) (bool, error) {
	k, ok, err := e.Ten.Bonds.Key(ctx, m.Signer)
	if err != nil || !ok || k.NodeWallet != m.NodeWallet {
		return false, err
	}
	if run.copyKey[m.NodeWallet] == m.Signer {
		return !slices.Contains(run.unbound, m.NodeWallet), nil
	}
	if _, ok, err := e.Ten.Bonds.Bond(ctx, m.NodeWallet); err != nil || !ok {
		return false, err
	}
	of := historyOf{boundKey{m.Signer, m.NodeWallet}, k.From}
	if e.beyond[of] {
		return false, errHistoryLimit
	}
	answer, ok := run.answers[of]
	if !ok {
		run.wanted[of] = true
		if s := e.scans[of]; s != nil {
			if paid, ok := s.verdict(e.Health, e.Cfg.ProofDepth()); ok {
				return !paid, nil
			}
		}
		return false, errScanning
	}
	return answer.err == nil && !answer.paid, answer.err
}

// atThreshold reports that T or more members of s have a key that cannot be slashed.
func (run *setsRun) atThreshold(s *recordedSet) bool {
	n := 0
	for _, m := range s.members {
		if run.bad[m.Signer] {
			n++
		}
	}
	return n >= cert.ThresholdsOf(len(s.members)).T
}

// graceOver reports that set n, whose unaccounted members are given, has waited long enough: each of them was
// successfully read as such, there are fewer than T, and each pair of node wallet and key has been in the recorded
// sets, without a break up to n, for SetUnboundGrace of the contract clock.
func (e *Env) graceOver(ctx context.Context, run *setsRun, n uint64, unaccounted []cert.Member) bool {
	if len(unaccounted) >= cert.ThresholdsOf(len(run.sets[n].members)).T {
		return false
	}
	since := e.View.NowMs - SetUnboundGrace.Milliseconds()
	for _, m := range unaccounted {
		if run.unread[boundKey{m.Signer, m.NodeWallet}] || !e.heldSince(ctx, run, n, m, since) {
			return false
		}
	}
	return true
}

// heldSince reports that the pair of m is in a set recorded at since or before, and in every set from it to n. A set
// that cannot be read breaks the row, so that the wait is the longer one.
func (e *Env) heldSince(ctx context.Context, run *setsRun, n uint64, m cert.Member, since int64) bool {
	for k := n; k > 0; k-- {
		s := run.sets[k]
		if s == nil {
			var read bool
			if s, read = run.older[k]; !read {
				var err error
				if s, _, err = e.readSet(ctx, k); err != nil {
					run.errs = append(run.errs, err)
				}
				run.older[k] = s
			}
		}
		if s == nil || !slices.ContainsFunc(s.members, func(x cert.Member) bool {
			return x.NodeWallet == m.NodeWallet && x.Signer == m.Signer
		}) {
			return false
		}
		if s.atMs > 0 && s.atMs <= since {
			return true
		}
	}
	return false
}

// judge finds which of the deep sets may be signed, newest first: a key that cannot be slashed is waived only by a
// later set that may itself be signed and ends it, or by the end of the grace.
func (e *Env) judge(ctx context.Context, run *setsRun, low uint64) error {
	run.missing, run.waived, run.bad = map[uint64]*cert.Member{}, map[uint64]uint64{}, map[common.Address]bool{}
	run.graced, run.quiet, run.first = map[uint64]bool{}, map[uint64]bool{}, map[uint64]*cert.Member{}
	signable := map[uint64]bool{}
	for n := run.last; n > low; n-- {
		s := run.sets[n]
		if s == nil {
			continue
		}
		if !e.isDeep(s) {
			// nothing is judged yet, but the histories its keys need are read meanwhile: after a replaced block no set
			// is deep for a while
			for _, m := range s.members {
				if _, err := e.isBound(ctx, run, m); err != nil {
					return err
				}
			}
			continue
		}
		var unaccounted []cert.Member
		for _, m := range s.members {
			ok, err := e.isBound(ctx, run, m)
			if err != nil {
				return err
			}
			if !ok {
				unaccounted = append(unaccounted, m)
				run.bad[m.Signer] = true
			}
		}
		if len(unaccounted) == 0 {
			signable[n] = true
			continue
		}
		run.first[n] = &unaccounted[0]
		run.quiet[n] = !slices.ContainsFunc(unaccounted, func(m cert.Member) bool {
			return !run.scanning[boundKey{m.Signer, m.NodeWallet}]
		})
		by, err := e.endedBy(ctx, run, signable, n, unaccounted)
		if err != nil {
			return err
		}
		if by != 0 {
			run.waived[n] = by
		}
		if e.graceOver(ctx, run, n, unaccounted) {
			run.graced[n] = true
		}
		if by == 0 && !run.graced[n] {
			run.missing[n] = &unaccounted[0]
			continue
		}
		signable[n] = true
	}
	return nil
}

// endedBy is the first later signable set in which each of the members of set n has another key, properly bound, or
// is no member any more; 0 when there is none. A member gone counts, or the sets, applied strictly in order, could
// never pass set n.
func (e *Env) endedBy(ctx context.Context, run *setsRun, signable map[uint64]bool, n uint64,
	members []cert.Member) (uint64, error) {
	for later := n + 1; later <= run.last; later++ {
		if !signable[later] {
			continue
		}
		next := run.sets[later].members
		ended := true
		for _, m := range members {
			i := slices.IndexFunc(next, func(x cert.Member) bool { return x.NodeWallet == m.NodeWallet })
			if i < 0 {
				continue
			}
			ok, err := e.isBound(ctx, run, next[i])
			if err != nil {
				return 0, err
			}
			if next[i].Signer == m.Signer || !ok {
				ended = false
				break
			}
		}
		if ended {
			return later, nil
		}
	}
	return 0, nil
}

// notReady says why the sets after n, up to the one that ends its keys, cannot follow it at once; "" when they can.
// Every contract and the vault count set j on the members of set j-1, so the pipeline must hold the signatures of a
// majority of those, no unaccounted key counting. It collects them over the cycles; nothing is asked here.
func (e *Env) notReady(run *setsRun, n uint64) string {
	for j := n + 1; j <= run.waived[n]; j++ {
		// a set that cannot be read, or whose data are not those of its recorded hash, has no certificate
		before, next := run.sets[j-1], run.sets[j]
		if before == nil || next == nil {
			return fmt.Sprintf("set %d or the one before it cannot be read", j)
		}
		accounted := slices.DeleteFunc(slices.Clone(before.members), func(m cert.Member) bool { return run.bad[m.Signer] })
		need := cert.ThresholdsOf(len(before.members)).Majority
		have := e.Pipe.Signatures(cert.SignerSet, strconv.FormatUint(j, 10), next.fact.StructHash(e.bridge()), accounted)
		if have < need {
			return fmt.Sprintf("set %d has %d of %d signatures", j, have, need)
		}
	}
	return ""
}

// setMembers are the members of set n: as read, or as a copy at that nonce holds them.
func (e *Env) setMembers(run *setsRun, n uint64) []cert.Member {
	if s := run.sets[n]; s != nil {
		return s.members
	}
	for t, c := range e.View.Copies {
		if t != cert.TargetRegistry && c.Nonce == n && len(c.Members) > 0 {
			return c.Members
		}
	}
	return nil
}

// signSet signs set n for the copies behind it and records the signature for the vault. The pipeline's queue bound
// does not apply to signer sets.
func (e *Env) signSet(ctx context.Context, n uint64, f cert.Fact, seq int64, signed bool,
	before []cert.Member) error {
	var targets []cert.Target
	first := cert.Target(0)
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		c, ok := e.View.Copies[t]
		if t == cert.TargetRegistry || !ok || len(c.Members) == 0 {
			continue
		}
		if first == 0 {
			first = t
		}
		if c.Nonce < n {
			targets = append(targets, t)
		}
	}
	published := false
	if signed {
		// one that cannot be read, or of a former key, is written again
		file, ok, err := e.Pub.GetCert(cert.SignerSet, f.Key())
		published = err == nil && ok && common.HexToAddress(file.Signer) == e.Self.Signer
	}
	if len(targets) > 0 || !published {
		// the vault alone waits: one copy that has it settles the certificate at one read
		if len(targets) == 0 && first != 0 {
			targets = []cert.Target{first}
		}
		err := e.Pipe.Sign(ctx, pipeline.Item{Fact: f, Seq: seq, Targets: targets, Extra: before})
		switch {
		case errors.Is(err, store.ErrConflict):
			e.alarm(AlarmCertConflict, "set", n, "error", err)
			return nil
		case err != nil:
			return fmt.Errorf("loops: set %d: %w", n, err)
		}
	}
	rec, ok, err := e.signed(cert.SignerSet, f.Key())
	if err != nil || !ok {
		return err // not ok: withheld by a fault
	}
	// rec.Hash is hashStruct of the vault's message; the signature is over its digest in the vault's domain
	err = e.Store.RecordVaultSig(vaultSignerSet, n, rec.Hash, rec.Sig)
	switch {
	case errors.Is(err, store.ErrConflict):
		e.alarm(AlarmCertConflict, "vaultSet", n, "error", err)
	case err != nil:
		return fmt.Errorf("loops: set %d: %w", n, err)
	}
	_, stored, _, err := e.Store.VaultSig(vaultSignerSet, n)
	if err != nil {
		return fmt.Errorf("loops: set %d: %w", n, err)
	}
	digest := cert.Digest(e.Cfg.Polygon.ChainID, f, e.bridge(), vaultAddress(e))
	_, err = e.ownVaultSig(vaultSignerSet, n, rec.Hash, digest, stored, ForSignerSet)
	return err
}

// BindRelayStep relays to Bonds each Bind Registry keeps whose key Bonds does not have (H1, N5), so that every member
// of a set can be checked and slashed there. bindUpdate by a third party only records the key: it needs both
// signatures, and Bonds verifies them against the bond's wallet. Both are checked here first, since a refused call is
// paid too.
func BindRelayStep(ctx context.Context, e *Env) error {
	reg, bonds := e.Ten.Registry, e.Ten.Bonds
	if reg == nil || bonds == nil {
		return nil
	}
	relayers, err := reg.Relayers(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	// a pass that is cut goes on from the record it stopped at: from the first one at every pass, the Binds of the
	// records with the highest ids were never relayed on a slow node (review F3-7)
	if i := slices.IndexFunc(relayers, func(r contracts.Relayer) bool { return r.ID >= e.bindFrom }); i > 0 {
		relayers = append(slices.Clone(relayers[i:]), relayers[:i]...)
	}
	e.bindFrom = 0
	var errs []error
	for _, r := range relayers {
		for k := min(r.Keys, maxRecordKeys) - 1; k >= 0; k-- {
			if err := e.relayBind(ctx, r, k); err != nil {
				errs = append(errs, err)
			}
			if ctx.Err() != nil {
				e.bindFrom = r.ID
				return errors.Join(append(errs, ctx.Err())...)
			}
		}
	}
	return errors.Join(errs...)
}

// bindTry is what the store keeps of the last bindUpdate of a key.
type bindTry struct {
	Tries     int   `json:"tries"`
	RetryAtMs int64 `json:"retryAtMs"`
}

// bindBackOff is the wait after the n-th bindUpdate that did not bind the key.
func bindBackOff(n int) time.Duration {
	switch {
	case n <= 1:
		return 10 * time.Minute
	case n == 2:
		return time.Hour
	}
	return 24 * time.Hour
}

// relayBind relays key k of relayer r, when Bonds can take it and does not have it.
func (e *Env) relayBind(ctx context.Context, r contracts.Relayer, k int) error {
	b, ok, err := e.Ten.Registry.Bind(ctx, r.ID, k)
	if err != nil || !ok {
		return err
	}
	if _, bound, err := e.Ten.Bonds.Key(ctx, b.EvmSigner); err != nil || bound {
		return err // a key is bound once: to another wallet it can never be rebound (M1)
	}
	bond, ok, err := e.Ten.Bonds.Bond(ctx, r.NodeWallet)
	if err != nil || !ok || !b.HasSignerSig {
		return err // bindUpdate needs a bond, and both signatures from a third party
	}
	chain := new(big.Int).SetUint64(e.Cfg.Polygon.ChainID)
	digest := eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: r.NodeWallet, EvmWallet: bond.EvmWallet,
		EvmSigner: b.EvmSigner, CsReturn: b.CsReturn, ChainID: chain, CreditsContract: e.bridge(), Nonce: b.Nonce})
	wallet, err1 := eip712.Recover(digest, b.WalletSig)
	signer, err2 := eip712.Recover(digest, b.SignerSig)
	if b.NodeWallet != r.NodeWallet || err1 != nil || err2 != nil || wallet != bond.EvmWallet || signer != b.EvmSigner {
		// a record of another wallet than the bond's is the operator's own affair; signatures that do not fit
		// Registry's own record mean a node that lies
		if b.EvmWallet == bond.EvmWallet {
			e.alarm(AlarmBindBad, "relayerId", r.ID, "key", k)
		}
		return nil
	}
	name := "bind/" + hexutil.Encode(b.EvmSigner[:])
	var try bindTry
	old, found, err := e.Store.Report(name)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if found {
		if err := json.Unmarshal(old, &try); err != nil {
			return fmt.Errorf("loops: %s: %w", name, errors.Join(store.ErrCorrupt, err))
		}
	}
	now := e.Clock.Now().UnixMilli()
	if now < try.RetryAtMs {
		return nil
	}
	if _, err := e.Store.Intent(name, digest, now); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	// stored before the call, so that a crash or an unknown outcome does not pay again at once
	data, err := json.Marshal(bindTry{try.Tries + 1, now + bindBackOff(try.Tries+1).Milliseconds()})
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if err := e.Store.PutReport(name, data); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	err = e.Ten.Bonds.BindUpdate(ctx, contracts.BindArgs{NodeWallet: r.NodeWallet, EvmSigner: b.EvmSigner,
		CsReturn: b.CsReturn, Nonce: b.Nonce, WalletSig: b.WalletSig, SignerSig: b.SignerSig[:]})
	state := store.IntentSent
	switch {
	case err == nil:
		state = store.IntentDone
	case errors.Is(err, contracts.ErrRefused):
		e.log().Warn("bindUpdate refused", "relayerId", r.ID, "key", k, "error", err)
		err = nil
	case !outcomeUnknown(err):
		// nothing was sent
		if data, err2 := json.Marshal(try); err2 == nil {
			err = errors.Join(err, e.Store.PutReport(name, data))
		}
		return fmt.Errorf("loops: bindUpdate: %w", err)
	}
	if serr := e.Store.SetIntentState(name, state); serr != nil {
		return fmt.Errorf("loops: %w", serr)
	}
	if err != nil {
		return fmt.Errorf("loops: bindUpdate: %w", err)
	}
	return nil
}
