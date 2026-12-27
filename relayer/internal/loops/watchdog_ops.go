package loops

// The checks of the upkeep (spec 7.5): copies, records and channels, and the alarms that never pause.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	// flagOffAge is how old an off flag not relayed may be before its entry is near eviction at 30 days (Decision 15).
	flagOffAge = 25 * 24 * 3_600_000
	// flagsPerRun is how many flags one run of the watchdog reads: an off flag has 5 days left when it is first said.
	flagsPerRun = 20
	// appliedSlots are Registry's applications at once, and appliedFullAfter how long they are all taken before the
	// alarm.
	appliedSlots     = 8
	appliedFullAfter = 24 * time.Hour
	// kindBond and kindReserve are the Decision kinds Bonds wants more signatures for (Decision 33).
	kindBond, kindReserve = 8, 12
	decisionUndelivered   = 10 * 24 * 3_600_000
	// certsPerRun bounds the certificates the records check takes up in one run.
	certsPerRun = 2000
)

// decisionExpiry is the age at which a target refuses a Decision whose subject it never saw (Decision 34).
const decisionExpiry = decisionAge

func lagSettings(e *Env) (copyAlarm, copyPause, relayAlarm, relayPause, decisions time.Duration, channel uint64) {
	c := e.Cfg.Relayer
	or := func(v, d time.Duration) time.Duration {
		if v <= 0 {
			return d
		}
		return v
	}
	if channel = c.ChannelLagAlarm; channel == 0 {
		channel = 64
	}
	return or(c.CopyLagAlarm.Duration, time.Hour), or(c.CopyLagPause.Duration, 24*time.Hour),
		or(c.RelayLagAlarm.Duration, time.Hour), or(c.RelayLagPause.Duration, 24*time.Hour),
		or(c.DecisionAgeAlarm.Duration, decisionUndelivered*time.Millisecond), channel
}

// checkCopies: the vault and the nine copies at the same signer-set nonce.
func (r *wdRun) checkCopies(ctx context.Context) ([]Failure, error) {
	e := r.e
	alarm, pause, _, _, _, _ := lagSettings(e)
	nonces := map[string]uint64{}
	var errs []error
	var newest uint64
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		c := e.Ten.Target(t)
		if c == nil {
			continue
		}
		set, err := r.copySet(ctx, t)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", t, err))
			continue
		}
		nonces[t.String()], newest = set.Nonce, max(newest, set.Nonce)
	}
	if e.Vault != nil {
		if final, err := r.polygon(ctx); err != nil {
			errs = append(errs, err)
		} else if v, err := e.Vault.Values(ctx, final); err != nil {
			errs = append(errs, e.evmError(err))
		} else {
			nonces["vault"], newest = v.SignerNonce, max(newest, v.SignerNonce)
		}
	}
	// Registry is the source of the sets: it counts for the newest, the lag is of the nine copies and the vault
	delete(nonces, cert.TargetRegistry.String())
	now := r.h.HeadTimeMs
	details := map[string]string{}
	for _, name := range sortedKeys(nonces) {
		if nonces[name] >= newest {
			// a copy that could not be read may be newer: the lag stands until all are read
			if len(errs) == 0 {
				delete(r.s.CopyLag, name)
			}
			continue
		}
		since, ok := r.s.CopyLag[name]
		if !ok || since > now {
			since = now
			r.s.CopyLag[name] = now
		}
		lag := time.Duration(now-since) * time.Millisecond
		if lag >= alarm {
			e.alarm(AlarmCopyLag, "target", name, "nonce", nonces[name], "newest", newest, "sinceMs", since)
		}
		if lag >= pause && name == "vault" && !r.finalAfter(since) {
			errs = append(errs, fmt.Errorf("%w: the vault's copy waits for a newer finalized block", errNotYet))
		} else if lag >= pause {
			details[name] = dec(nonces[name]) + " of " + dec(newest)
		}
	}
	var out []Failure
	if len(details) > 0 {
		out = []Failure{{Check: "copies", Details: details}}
	}
	return out, errors.Join(errs...)
}

// channelEnds are the ends of every channel of the ten contracts.
type channelEnds struct {
	source map[string]end
	target map[string][]end
}

type end struct {
	contract cert.Target
	contracts.ChannelEnd
}

func (e *Env) ends(ctx context.Context) (out channelEnds, err error) {
	out = channelEnds{map[string]end{}, map[string][]end{}}
	var errs []error
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		c := e.Ten.Target(t)
		if c == nil {
			continue
		}
		list, err := c.Channels(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", t, err))
			continue
		}
		for _, x := range list {
			if x.Role == "source" {
				out.source[x.Channel] = end{t, x}
			} else {
				out.target[x.Channel] = append(out.target[x.Channel], end{t, x})
			}
		}
	}
	return out, errors.Join(errs...)
}

// walked are the channels whose source records can be listed by id, so that one this relayer never signed is seen.
var walked = map[string]struct {
	ty     cert.Type
	source cert.Target
	target cert.Target
}{
	"burns":       {cert.Burn, cert.TargetToken, cert.TargetCustody},
	"credits":     {cert.ExchangeCredit, cert.TargetToken, cert.TargetExchange},
	"mintOrders":  {cert.MintOrder, cert.TargetMint, cert.TargetToken},
	"falseClaims": {cert.FalseClaim, cert.TargetCustody, cert.TargetBonds},
}

// gapRec is a source record a target shows none for.
type gapRec struct {
	key         string
	atMs        int64 // the record's time, 0 when the source shows none
	late, stale bool
}

// walk lists the records of a walked channel from id low that its target shows none for, or late or stale. next is
// the lowest id that is not received, where the next walk starts. A record that cannot be read holds back none after
// it: out and next are of those read, with the error.
func (e *Env) walk(ctx context.Context, channel string, low uint64) (out []gapRec, next uint64, err error) {
	w, ok := walked[channel]
	if !ok || e.Ten.Target(w.source) == nil || e.Ten.Target(w.target) == nil {
		return nil, low, nil
	}
	var ids []gapRec
	next = low
	var last uint64
	switch channel {
	case "mintOrders":
		orders, err := e.Ten.Mint.OrdersFrom(ctx, low, wdPage)
		if err != nil {
			return nil, low, err
		}
		below, err := e.Ten.Mint.MintedBelow(ctx)
		if err != nil {
			return nil, low, err
		}
		for _, o := range orders {
			ids = append(ids, gapRec{key: dec(o.DepositID)})
		}
		last = min(below, low+wdPage)
		if len(orders) == 0 {
			next = max(low, last)
		}
	default:
		src := e.Ten.Target(w.source)
		count, err := counterOf(ctx, src, channel)
		if err != nil {
			return nil, low, err
		}
		for id := low; id < count && id < low+wdPerRun; id++ {
			ids = append(ids, gapRec{key: dec(id)})
		}
		last = min(count, low+wdPerRun)
		if len(ids) == 0 {
			next = max(low, last)
		}
	}
	open := false // one not received has been passed: next stays on it
	var errs []error
	// unread keeps next on a record that could not be read
	unread := func(key string, err error) {
		errs = append(errs, err)
		if id, _ := strconv.ParseUint(key, 10, 64); !open {
			open, next = true, id
		}
	}
	keys := make([]string, len(ids))
	for i, m := range ids {
		keys[i] = m.key
	}
	done, requests := e.keyDone(w.target, w.ty), e.recordPages()
	for i, m := range ids {
		if ctx.Err() != nil {
			unread(m.key, ctx.Err())
			break
		}
		cd, err := done.of(ctx, keys, i)
		if err != nil {
			unread(m.key, err)
			continue
		}
		id, _ := strconv.ParseUint(m.key, 10, 64)
		received := cd.State != "none" && cd.State != "late" && cd.State != "stale"
		gap := cd.State == "late" || cd.State == "stale" // never to be counted: the walk passes it
		if !received {
			rec, _, err := e.Store.RelayState(w.ty, m.key, w.target)
			if err != nil {
				unread(m.key, err)
				continue
			}
			if cd.State == "none" && rec.State == store.RelayFinal {
				received = true // a final answer: the target takes it no more (Decision 32)
			}
		}
		if received || gap {
			if gap {
				out = append(out, gapRec{key: m.key, late: cd.State == "late", stale: cd.State == "stale"})
			}
			if !open {
				next = id + 1
			}
			continue
		}
		if !open {
			open, next = true, id
		}
		if m.atMs, err = e.recordTime(ctx, requests, channel, id); err != nil {
			errs = append(errs, err) // its age counts from when it was first seen
		}
		out = append(out, m)
		if len(out) >= wdPage {
			break
		}
	}
	return out, next, errors.Join(errs...)
}

// sourcePages are the records of Token a walk dates.
type sourcePages struct {
	burns   *paged[contracts.BurnRecord]
	credits *paged[contracts.CreditRecord]
}

func (e *Env) recordPages() sourcePages { return sourcePages{e.burnPages(), e.creditPages()} }

// recordTime is when the source made the record, 0 when it shows none.
func (e *Env) recordTime(ctx context.Context, pages sourcePages, channel string, id uint64) (int64, error) {
	switch channel {
	case "burns":
		b, ok, err := e.shownBurn(ctx, pages.burns, id, nil)
		if err != nil || ok || e.Records == nil {
			return b.TimeMs, err
		}
		if rec, err := e.Records.Get(ctx, archive.Burns, id); err == nil && rec.Burn != nil {
			return rec.Burn.TimeMs, nil
		}
	case "credits":
		c, _, err := pages.credits.get(ctx, id)
		return c.TimeMs, err
	case "falseClaims":
		f, _, err := e.Ten.Custody.FalseClaim(ctx, id)
		return int64(f.ProvedAt), err
	}
	return 0, nil
}

// MissingKeys are the keys of channel's records that a target has none of and that no final answer settles: those of
// this relayer's certificates and, where the source lists its records, those it never signed. The debit ranges are
// those archived, as signed.
func MissingKeys(ctx context.Context, e *Env, channel string) ([]string, error) {
	var keys []string
	walkedKeys, _, err := e.walk(ctx, channel, 0)
	if err != nil {
		return nil, err
	}
	for _, m := range walkedKeys {
		if !m.late && !m.stale {
			keys = append(keys, m.key)
		}
	}
	if e.Pipe != nil {
		signed, err := e.Pipe.MissingKeys(ctx, channel)
		if err != nil {
			return nil, err
		}
		for _, k := range signed {
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
	}
	return keys, nil
}

// Alignment is one source end of a channel against one target end (spec 7.11).
type Alignment struct {
	Channel         string
	Source, Target  string
	SourceCounter   uint64
	TargetCounter   uint64
	Lag             uint64
	AccMatch        *bool // nil when the counters differ
	Missing         []string
	Late            []string
	Stale           []string
	OldestMissingMs int64
}

// AlignmentReport is every channel's ends compared; the CLI shares it (Task 34).
func AlignmentReport(ctx context.Context, e *Env) ([]Alignment, error) {
	ends, err := e.ends(ctx)
	errs := []error{err}
	var out []Alignment
	for _, channel := range sortedKeys(ends.source) {
		src := ends.source[channel]
		walkedKeys, _, err := e.walk(ctx, channel, 0)
		errs = append(errs, err)
		keys, err := MissingKeys(ctx, e, channel)
		if err != nil && !strings.Contains(err.Error(), "unknown channel") {
			errs = append(errs, err)
		}
		for _, dst := range ends.target[channel] {
			a := Alignment{Channel: channel, Source: src.contract.String(), Target: dst.contract.String(),
				SourceCounter: src.Counter, TargetCounter: dst.Counter}
			if src.Counter > dst.Counter {
				a.Lag = src.Counter - dst.Counter
			}
			if src.Counter == dst.Counter {
				same := src.Acc == dst.Acc
				a.AccMatch = &same
			}
			for _, m := range walkedKeys {
				switch {
				case m.late:
					a.Late = append(a.Late, m.key)
				case m.stale:
					a.Stale = append(a.Stale, m.key)
				}
				if !m.late && !m.stale && m.atMs != 0 && (a.OldestMissingMs == 0 || m.atMs < a.OldestMissingMs) {
					a.OldestMissingMs = m.atMs
				}
			}
			a.Missing = keys
			out = append(out, a)
		}
	}
	return out, errors.Join(errs...)
}

// checkChannels alarms a channel whose ends differ: it never pauses (I29).
func (r *wdRun) checkChannels(ctx context.Context) ([]Failure, error) {
	e := r.e
	_, _, relayAlarm, _, _, limit := lagSettings(e)
	ends, err := e.ends(ctx)
	errs := []error{err}
	for _, channel := range sortedKeys(ends.source) {
		src := ends.source[channel]
		for _, dst := range ends.target[channel] {
			id := channel + ">" + dst.contract.String()
			if src.Counter != dst.Counter {
				delete(r.s.Flagged, id)
				if src.Counter > dst.Counter && src.Counter-dst.Counter > limit {
					e.alarm(AlarmChannelLag, "channel", channel, "target", dst.contract.String(),
						"lag", src.Counter-dst.Counter)
				}
				continue
			}
			if src.Acc == dst.Acc {
				delete(r.s.Flagged, id)
				continue
			}
			details := map[string]string{"channel": channel, "source": src.contract.String(),
				"target": dst.contract.String(), "count": dec(src.Counter), "sourceAcc": hexHash(src.Acc),
				"targetAcc": hexHash(dst.Acc)}
			e.alarm(AlarmChannelMismatch, "details", details)
			if !r.s.Flagged[id] {
				if err := r.publish(Failure{Check: AlarmChannelMismatch, Details: details}); err != nil {
					errs = append(errs, err)
				} else {
					r.s.Flagged[id] = true
				}
			}
		}
	}
	// the oldest record not delivered, from the ages the records check keeps
	now := r.h.HeadTimeMs
	for k, at := range r.s.Missing {
		if channel, key, _ := strings.Cut(k, "/"); time.Duration(now-at)*time.Millisecond > relayAlarm {
			e.alarm(AlarmChannelLag, "channel", channel, "oldestMissing", key, "sinceMs", at)
		}
	}
	return nil, errors.Join(errs...)
}

// recordChannels are the channels of the records check (spec 7.5: a source record not relayed for the SLA is an
// alarm, critical after a day; lateness loses no money, a pause does not cure it and outsiders can cause it).
var recordChannels = []struct {
	name string
	ty   cert.Type // of the channels not walked
}{
	{"burns", cert.Burn}, {"credits", cert.ExchangeCredit}, {"debits", cert.ExchangeDebits},
	{"mintOrders", cert.MintOrder}, {"falseClaims", cert.FalseClaim}, {"slashes", cert.Slashed},
	{"statuses", cert.RelayerStatus}, {"voteOutcomes", cert.VoteOutcome}, {"payouts", cert.Payout},
	{"mints", cert.Mint}, {"conditionsDays", cert.ConditionsDay},
}

// takeCerts puts the certificates recorded since the last run, of the channels not walked, under watch. behind says
// that some are left for the next run.
func (r *wdRun) takeCerts() (behind bool, err error) {
	certs, err := r.e.Store.CertsAfter(r.s.CertSeq, certsPerRun)
	if err != nil {
		return false, err
	}
	for _, c := range certs {
		for _, ch := range recordChannels {
			if _, listed := walked[ch.name]; !listed && ch.ty == c.Type {
				r.s.Tracked[ch.name+"/"+c.Key] = true
			}
		}
		r.s.CertSeq = c.Seq
	}
	return len(certs) == certsPerRun, nil
}

// signedMissing are the keys of a channel that is known only by this relayer's certificates, of those under watch.
// Its work does not grow with the store: a certificate is under watch from when it is recorded until it was received,
// or has a final answer or a confirmed delivery. Those found missing before are asked first, the oldest first.
func (r *wdRun) signedMissing(ctx context.Context, channel string, ty cert.Type) (out []string, err error) {
	e := r.e
	var again, fresh []string
	for id := range r.s.Tracked {
		name, key, _ := strings.Cut(id, "/")
		switch _, found := r.s.Missing[id]; {
		case name != channel:
		case found:
			again = append(again, key)
		default:
			fresh = append(fresh, key)
		}
	}
	slices.SortFunc(again, func(a, b string) int {
		return cmp.Or(cmp.Compare(r.s.Missing[channel+"/"+a], r.s.Missing[channel+"/"+b]), strings.Compare(a, b))
	})
	slices.Sort(fresh)
	calls := 0
	asked := append(again, fresh...)
	// one page of getCertsDone for the keys that follow, at each target
	answers := map[cert.Target]*keyDone{}
	ask := func(c store.CertRecord, i int) (missing bool, err error) {
		for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
			target := e.Ten.Target(t)
			if c.Targets&(1<<t) == 0 || target == nil {
				continue
			}
			rec, _, err := e.Store.RelayState(c.Type, c.Key, t)
			if err != nil {
				return false, err
			}
			if rec.State == store.RelayFinal || rec.State == store.RelayDone && rec.Deep {
				continue
			}
			calls++
			if answers[t] == nil {
				answers[t] = e.keyDone(t, c.Type)
			}
			cd, err := answers[t].of(ctx, asked, i)
			if err != nil || cd.State == "none" {
				return true, err
			}
		}
		return false, nil
	}
	// half of the calls at most go to those found before, so that new ones are reached too
	unasked := 0
	var errs []error
	for i, key := range asked {
		due := calls < wdPerRun && (i >= len(again) || calls < wdPerRun/2)
		known := i < len(again)
		if !due {
			if !known {
				break
			}
			unasked++
			continue // it stays under watch, as it was found
		}
		c, ok, err := e.Store.Cert(ty, key)
		if err != nil {
			return out, err
		}
		missing := false
		if ok {
			if missing, err = ask(c, i); err != nil {
				errs = append(errs, err) // it stays under watch, as it was found
				continue
			}
		}
		if !ok || !missing {
			delete(r.s.Tracked, channel+"/"+key)
			continue
		}
		// one recorded and never signed is watched and not counted
		if c.Sig != ([65]byte{}) {
			out = append(out, key)
		}
	}
	if unasked > 0 {
		errs = append(errs, fmt.Errorf("%w: %d records found missing are not asked", errNotYet, unasked))
	}
	return out, errors.Join(errs...)
}

// checkRecords is the relay SLA of the source records. It only alarms.
func (r *wdRun) checkRecords(ctx context.Context) ([]Failure, error) {
	e := r.e
	_, _, alarm, critical, _, _ := lagSettings(e)
	now := r.h.HeadTimeMs
	lag := func(channel, key string, at int64, args ...any) bool {
		age := time.Duration(now-at) * time.Millisecond
		if age <= alarm {
			return false
		}
		e.alarm(AlarmRelayLag, append([]any{"critical", age >= critical, "channel", channel, "key", key, "age", age,
			"sinceMs", at}, args...)...)
		return true
	}
	seen := map[string]bool{}
	complete := map[string]bool{}
	var errs []error
	behind, err := r.takeCerts()
	if err != nil {
		errs = append(errs, err)
	}
	if behind {
		errs = append(errs, fmt.Errorf("%w: certificates at %d", errNotYet, r.s.CertSeq))
	}
	for _, c := range recordChannels {
		var list []gapRec
		partial := false // some could not be read: what is not listed is not known to be delivered
		if _, listed := walked[c.name]; listed {
			walkedKeys, next, err := e.walk(ctx, c.name, r.s.Low[c.name])
			if err != nil {
				errs, partial = append(errs, fmt.Errorf("%s: %w", c.name, err)), true
			}
			r.s.Low[c.name] = next
			for _, m := range walkedKeys {
				if !m.late && !m.stale {
					list = append(list, m)
				}
			}
		} else {
			keys, err := r.signedMissing(ctx, c.name, c.ty)
			if err != nil {
				errs, partial = append(errs, fmt.Errorf("%s: %w", c.name, err)), true
			}
			for _, k := range keys {
				list = append(list, gapRec{key: k})
			}
		}
		complete[c.name] = !partial
		for _, m := range list {
			id := c.name + "/" + m.key
			seen[id] = true
			at, ok := r.s.Missing[id]
			if !ok || at > now {
				at = now
			}
			if m.atMs != 0 && m.atMs <= now {
				at = m.atMs
			}
			r.s.Missing[id] = at
			if lag(c.name, m.key, at) && c.name == "falseClaims" {
				e.alarm(AlarmSlashWithheld, r.falseRecord(ctx, m.key)...)
			}
		}
	}
	for _, id := range sortedKeys(r.s.Missing) {
		channel, key, _ := strings.Cut(id, "/")
		switch {
		case seen[id]:
		case complete[channel]:
			delete(r.s.Missing, id)
		default: // not answered in this run: it keeps its first time and alarms
			lag(channel, key, r.s.Missing[id], "unanswered", true)
		}
	}
	return nil, errors.Join(errs...)
}

// falseRecord is the false claim of a withheld slash, for the alarm.
func (r *wdRun) falseRecord(ctx context.Context, key string) []any {
	out := []any{"falseId", key}
	id, err := strconv.ParseUint(key, 10, 64)
	if err != nil || r.e.Ten.Custody == nil {
		return out
	}
	f, ok, err := r.e.Ten.Custody.FalseClaim(ctx, id)
	if err != nil || !ok {
		return out
	}
	return append(out, "signer", f.Signer.Hex(), "withdrawalId", f.WithdrawalID, "claimHash", hexHash(f.ClaimHash),
		"prover", base58.Encode(f.Prover[:]), "provedAt", f.ProvedAt)
}

// checkFlags: an off flag that the Registry has not received and whose entry is about to be evicted (Decision 15). A
// run reads flagsPerRun flags and the next one goes on from there: with many relayers or a slow node the whole list
// does not fit in a check's budget, and begun anew each time it never came to its end. What was found is said in every
// run until its flag is read again and found settled.
func (r *wdRun) checkFlags(ctx context.Context) ([]Failure, error) {
	e := r.e
	if e.Ten.Registry == nil {
		return nil, nil
	}
	for _, id := range sortedKeys(r.s.FlagsOff) {
		e.alarm(AlarmFlagOffUnrelayed, "key", r.s.FlagsOff[id].Key, "atMs", r.s.FlagsOff[id].AtMs)
	}
	list, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return nil, err
	}
	getters := e.flagGetters()
	all := len(list) * len(getters)
	for n := 0; n < min(all, flagsPerRun); n++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if r.s.FlagNext >= all {
			r.s.FlagNext = 0
		}
		rel, g := list[r.s.FlagNext/len(getters)], getters[r.s.FlagNext%len(getters)]
		found, err := r.flagOff(ctx, rel.NodeWallet, g)
		if err != nil {
			return nil, err
		}
		r.s.FlagNext++
		id := g.source.String() + "/" + base58.Encode(rel.NodeWallet[:])
		if found == nil {
			delete(r.s.FlagsOff, id)
			continue
		}
		if _, said := r.s.FlagsOff[id]; !said {
			e.alarm(AlarmFlagOffUnrelayed, "key", found.Key, "atMs", found.AtMs)
		}
		if r.s.FlagsOff == nil {
			r.s.FlagsOff = map[string]flagOff{}
		}
		r.s.FlagsOff[id] = *found
	}
	return nil, nil
}

// flagOff is the flag of wallet at g when it is off, old and not received by the Registry, else nil.
func (r *wdRun) flagOff(ctx context.Context, wallet [32]byte, g flagGetter) (*flagOff, error) {
	v, err := g.get(ctx, wallet, g.reason)
	if err != nil {
		return nil, err
	}
	if v.On || v.Seq == 0 || r.h.HeadTimeMs-v.AtMs < flagOffAge {
		return nil, nil
	}
	f, err := cert.NewRelayerFlag(g.source, v.Seq, wallet, g.reason, v.On, uint64(v.AtMs))
	if err != nil {
		return nil, fmt.Errorf("loops: watchdog: flag: %w", err)
	}
	cd, err := r.e.Ten.Registry.CertDone(ctx, cert.RelayerFlag, f.Key())
	if err != nil || cd.State != "none" {
		return nil, err
	}
	return &flagOff{Key: f.Key(), AtMs: v.AtMs}, nil
}

// checkDecisions: a Decision not applied on a target 10 days after its execution, expired at 14 (Decision 34); and
// while a bond or reserve decision waits on Bonds, the leavers whose BondClear is missing (Decision 33).
func (r *wdRun) checkDecisions(ctx context.Context) ([]Failure, error) {
	e := r.e
	if e.Ten.Gov == nil {
		return nil, nil
	}
	_, _, _, _, age, _ := lagSettings(e)
	raw, err := e.Ten.Gov.StateRaw(ctx)
	if err != nil {
		return nil, err
	}
	state, err := contracts.ParseGovState(raw)
	if err != nil {
		return nil, err
	}
	for n := 0; r.s.GovNext < state.NextID && n < wdPage; n++ {
		r.s.Gov[r.s.GovNext] = true
		r.s.GovNext++
	}
	now := r.h.HeadTimeMs
	for _, id := range sortedKeys(r.s.Gov) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		d, ok, err := e.Ten.Gov.Decision(ctx, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		old := now - int64(d.ExecutedAt)
		if old > govKept {
			delete(r.s.Gov, id)
			continue
		}
		f := d.Fact()
		var waiting []string
		for _, t := range d.Targets {
			c := e.Ten.Target(t)
			if c == nil {
				continue
			}
			cd, err := c.CertDone(ctx, cert.Decision, f.Key())
			if err != nil {
				return nil, err
			}
			if cd.State == "none" {
				waiting = append(waiting, t.String())
			}
		}
		if len(waiting) == 0 {
			delete(r.s.Gov, id)
			continue
		}
		if (d.Kind == kindBond || d.Kind == kindReserve) && slices.Contains(waiting, cert.TargetBonds.String()) {
			if err := r.bondBar(ctx, id); err != nil {
				return nil, err
			}
		}
		switch {
		case old >= decisionExpiry:
			e.alarm(pipeline.AlarmDecisionExpired, "proposalId", id, "targets", strings.Join(waiting, ","))
		case old >= age.Milliseconds():
			e.alarm(AlarmDecisionUndelivered, "proposalId", id, "targets", strings.Join(waiting, ","))
		}
	}
	return nil, nil
}

// bondBar names the relayers that have left and whose bond Bonds still holds without a BondClear.
func (r *wdRun) bondBar(ctx context.Context, proposal uint64) error {
	list, err := r.e.leavers(ctx)
	if err != nil || r.e.Ten.Registry == nil || r.e.Ten.Bonds == nil {
		return err
	}
	r.e.alarm(AlarmBondBar, "proposalId", proposal, "noBondClear", strings.Join(list, ","))
	return nil
}

// leavers are the relayers that have left and whose bond Bonds still holds without a BondClear.
func (e *Env) leavers(ctx context.Context) ([]string, error) {
	if e.Ten.Registry == nil || e.Ten.Bonds == nil {
		return nil, nil
	}
	list, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, rel := range list {
		b, ok, err := e.Ten.Bonds.Bond(ctx, rel.NodeWallet)
		if err != nil {
			return nil, err
		}
		if ok && b.BondCS > 0 && b.ExitNonce > 0 && b.ClearedExitNonce < b.ExitNonce {
			out = append(out, base58.Encode(rel.NodeWallet[:]))
		}
	}
	return out, nil
}

// checkApplications: every Applied slot of Registry taken for 24 hours, with the applicants and which of them a
// ConditionsDay ever listed.
func (r *wdRun) checkApplications(ctx context.Context) ([]Failure, error) {
	e := r.e
	if e.Ten.Registry == nil {
		return nil, nil
	}
	list, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return nil, err
	}
	var applicants []contracts.Relayer
	for _, rel := range list {
		if rel.Status == contracts.RelayerApplied {
			applicants = append(applicants, rel)
		}
	}
	now := r.h.HeadTimeMs
	if len(applicants) < appliedSlots {
		r.s.FullMs = 0
		return nil, nil
	}
	if r.s.FullMs == 0 || r.s.FullMs > now {
		r.s.FullMs = now
	}
	if time.Duration(now-r.s.FullMs)*time.Millisecond < appliedFullAfter {
		return nil, nil
	}
	ids := make([]uint64, len(applicants))
	wallets := make([][32]byte, len(applicants))
	first := now
	for i, a := range applicants {
		ids[i], wallets[i], first = a.ID, a.NodeWallet, min(first, a.AppliedAtMs)
	}
	listed := map[uint64]bool{}
	if e.Ten.Attest != nil {
		const day = 24 * 3_600_000
		for d := max(first/day, now/day-60); d <= now/day; d++ {
			_, in, _, err := e.dayIDs(ctx, uint64(d))
			if err != nil {
				return nil, err
			}
			for _, id := range in {
				if slices.Contains(ids, id) {
					listed[id] = true
				}
			}
		}
	}
	e.alarm(AlarmApplicationsFull, "sinceMs", r.s.FullMs, "applicants", walletList(wallets), "relayerIds", ids,
		"listed", sortedKeys(listed))
	return nil, nil
}

// checkBondsWallets: Bonds refuses a new bond wallet when its table is full.
func (r *wdRun) checkBondsWallets(ctx context.Context) ([]Failure, error) {
	if r.e.Ten.Bonds == nil {
		return nil, nil
	}
	used, bound, err := r.e.Ten.Bonds.WalletRows(ctx)
	if err != nil {
		return nil, err
	}
	if bound > 0 && used >= bound-bound/10 {
		r.e.alarm(AlarmBondsWallets, "used", used, "bound", bound)
	}
	return nil, nil
}

// checkOwnBond: this relayer's bond has the BondClear of its exit and is still in Bonds. Held there, a majority can
// still slash it; withdrawing is the operator's own act.
func (r *wdRun) checkOwnBond(ctx context.Context) ([]Failure, error) {
	e := r.e
	if e.Ten.Bonds == nil {
		return nil, nil
	}
	b, ok, err := e.Ten.Bonds.Bond(ctx, e.Self.NodeWallet)
	if err != nil {
		return nil, err
	}
	if !ok || b.BondCS == 0 || b.SlashID >= 0 || b.ExitNonce < 0 || b.ClearedExitNonce != b.ExitNonce {
		r.s.FreeSinceMs = 0
		return nil, nil
	}
	if r.s.FreeSinceMs == 0 {
		r.s.FreeSinceMs = r.h.HeadTimeMs
	}
	e.alarm(AlarmBondWithdrawable, "critical", true, "sinceMs", r.s.FreeSinceMs, "amountCS", b.BondCS,
		"do", "at once: relayer ctl leave, then relayer ctl withdraw-bond (leave already done: withdraw-bond alone)")
	return nil, nil
}

// checkBudgets: the timed reads of the day are used up (Decision 31).
func (r *wdRun) checkBudgets(context.Context) ([]Failure, error) {
	e := r.e
	budget := e.Cfg.Relayer.TimedReadsPerDay
	if budget <= 0 {
		return nil, nil
	}
	n, fee, err := e.Store.TimedReads(uint64(max(r.h.HeadTimeMs, 0) / (24 * 3_600_000)))
	if err != nil {
		return nil, err
	}
	if n >= budget {
		e.alarm(AlarmTimedReads, "reads", n, "budget", budget, "feeCS", fee)
	}
	return nil, nil
}
