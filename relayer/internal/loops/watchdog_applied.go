package loops

// What a target applied against what its source issued (spec 7.5, applied-differs). Both ends of a channel hold a
// count and a sum that does not depend on order (spec 7.11). The source's end, less what the target has not applied,
// must be the target's:
//
//	expected = source.acc - sum of the terms of (issued, not applied) == target.acc
//
// The target's end is read before the source's: all it holds was issued before the source was read, so that equal
// counts need no more reads, and different sums are then a record the source never issued. With different counts the
// records on their way are read and taken off; the counts read along must be those of the two ends, else a block came
// between two reads: three tries, then the run is not complete. No count is ever a failure.

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// AlarmPayoutsUnverified is a Payout part on its way that this relayer never saw at Rewards: what Exchange applied
// cannot be compared. Nothing is paused and signing goes on.
const AlarmPayoutsUnverified = "payouts-unverified"

// AlarmAppliedUnverified is a stretch of applied ids that could not be compared one by one with what the source issued.
// The sums count them still. Nothing is paused and signing goes on.
const AlarmAppliedUnverified = "applied-unverified"

const (
	appliedCheck = "applied-differs"
	// appliedTries is how often a comparison is read again when its counts do not match.
	appliedTries = 3
	// creditSpan is how far an applied credit can lie from Exchange's count: its done window.
	creditSpan = depositWindow
	// backlogMost bounds the records on their way that one comparison reads.
	backlogMost = 8192
)

// setNumbers plus a contract's number is the number of its copy of the signer set, beside the channels'.
const setNumbers = 100

// The numbers of the three channels in `relayer ctl accept-incident applied-differs <n>`.
var appliedChannels = map[string]uint64{"mintOrders": 1, "credits": 2, "payouts": 3}

// appliedBad is what was found on a channel: the target's sum less the expected one, and the mismatched ids. A
// channel fails once it has differed, by whatever amounts, for a confirmation depth from its first sight and is seen
// differing then; one value of the difference may be accepted only once that value has stood the same depth. An id is
// believed likewise (badID).
type appliedBad struct {
	Diff [32]byte `json:"diff"`
	// Head is the first sight of this Diff, and Deep that it was seen again at depth.
	Head int64 `json:"head,omitempty"`
	Deep bool  `json:"deep,omitempty"`
	// Since is the first sight of the channel differing, and Stood that it was seen to differ still at depth. Only a
	// difference of zero, an acceptance or, before it has stood, a replaced block ends them.
	Since int64 `json:"since,omitempty"`
	Stood bool  `json:"stood,omitempty"`
	// Nonce is that of a copy's set, for the operator.
	Nonce uint64 `json:"nonce,omitempty"`
	// Cleared is the difference the operator accepted.
	Cleared [32]byte `json:"cleared"`
	// Records names the mismatches of ids (idsSeen.digest).
	Records [32]byte `json:"records"`
	// Confirmed says that all of the finding is at depth: only then can the operator accept it.
	Confirmed bool `json:"confirmed,omitempty"`
	// Said is the failure's words of the last run that judged it.
	Said string `json:"said,omitempty"`
}

// setsBad is a difference between copies of the signer set at one nonce, beside what each differs from Registry's:
// Since and Stood as in appliedBad, whatever its words say, and the words of the last reading that saw one. Only a
// reading of every copy that shows none ends it.
type setsBad struct {
	Since int64             `json:"since,omitempty"`
	Stood bool              `json:"stood,omitempty"`
	Said  map[string]string `json:"said,omitempty"`
}

// dueTerm is the term of a Payout part Rewards showed and Exchange had not received, for when Rewards no longer
// shows it: it shows only the parts of the epoch it closed last. Head and Mark are the head and the uncertain mark of
// the first reading that gave this term; it is Kept, and may be used, once a reading a confirmation depth later gave
// the same with the same mark.
type dueTerm struct {
	Term [32]byte `json:"term"`
	Head int64    `json:"head"`
	Mark int64    `json:"mark,omitempty"`
	Kept bool     `json:"kept,omitempty"`
}

// payoutsLook is the head and the uncertain mark of the last look at the kept terms.
type payoutsLook struct {
	Head int64 `json:"head"`
	Mark int64 `json:"mark"`
}

func appliedFindings(l *wdLedger) map[uint64]finding {
	return findingsOf(l.Applied, func(n uint64, x appliedBad) finding {
		f := finding{values: map[string]string{"difference": hexHash(x.Diff)}}
		for name, m := range appliedChannels {
			if m != n {
				continue
			}
			f.values["channel"] = name
			if s := l.Ids[name]; s != nil && len(s.Bad) > 0 {
				f.values["ids"], f.values["records"] = idRanges(sortedKeys(s.Bad)), hexHash(x.Records)
			}
		}
		if n > setNumbers {
			f.values["channel"] = "sets " + cert.Target(n-setNumbers).String()
			f.values["nonce"] = dec(x.Nonce)
		}
		if !x.Confirmed {
			f.blocked = "the difference is only suspected: it is not at depth"
		}
		return f
	})
}

// ---- the reads shared with other checks ---------------------------------------------------------------------

// endsRead is one reading of a contract's channel ends and its place among the readings of the run.
type endsRead struct {
	list  []contracts.ChannelEnd
	order int
}

// channelsOf is getChannels of t, read once a run; after says that a reading made no later than that one will not do.
func (r *wdRun) channelsOf(ctx context.Context, t cert.Target, after int) (endsRead, error) {
	if x, ok := r.channels[t]; ok && x.order > after {
		return x, nil
	}
	list, err := r.e.Ten.Target(t).Channels(ctx)
	if err != nil {
		return endsRead{}, fmt.Errorf("loops: watchdog: channels of %s: %w", t, err)
	}
	r.reads++
	if r.channels == nil {
		r.channels = map[cert.Target]endsRead{}
	}
	x := endsRead{list, r.reads}
	r.channels[t] = x
	return x, nil
}

func (x endsRead) end(channel, role string) (contracts.ChannelEnd, error) {
	for _, e := range x.list {
		if e.Channel == channel && e.Role == role {
			return e, nil
		}
	}
	return contracts.ChannelEnd{}, fmt.Errorf("loops: watchdog: no %s end of channel %s", role, channel)
}

// bothEnds are the target's end of channel and then the source's. fresh reads both anew.
func (r *wdRun) bothEnds(ctx context.Context, channel string, target, source cert.Target,
	fresh bool) (dst, src contracts.ChannelEnd, err error) {
	since := 0
	if fresh {
		since = r.reads
	}
	t, err := r.channelsOf(ctx, target, since)
	if err != nil {
		return dst, src, err
	}
	s, err := r.channelsOf(ctx, source, max(since, t.order))
	if err != nil {
		return dst, src, err
	}
	if dst, err = t.end(channel, "target"); err == nil {
		src, err = s.end(channel, "source")
	}
	return dst, src, err
}

// copySet is the current signer set of the contract t, read once a run.
func (r *wdRun) copySet(ctx context.Context, t cert.Target) (contracts.CopySet, error) {
	if s, ok := r.sets[t]; ok {
		return s, nil
	}
	s, err := r.e.Ten.Target(t).CopySet(ctx, -1)
	if err != nil {
		return s, err
	}
	if r.sets == nil {
		r.sets = map[cert.Target]contracts.CopySet{}
	}
	r.sets[t] = s
	return s, nil
}

// ---- the check ----------------------------------------------------------------------------------------------

// compared is what a comparison of one channel found. judged is false when there is nothing to say.
type compared struct {
	judged bool
	// unjudgeable says that no later run can judge it either, as long as what it lacks stays unseen: not a reading
	// that failed, which may succeed next.
	unjudgeable bool
	// set says that it is a copy of the signer set that was compared, applied saying how it differs.
	set bool
	// nonce is that of the copy's set.
	nonce uint64
	diff  [32]byte
	// count is the target's; applied lists the ids applied from about the count of the last agreement on.
	count, issued uint64
	applied       string
}

func (r *wdRun) checkApplied(ctx context.Context) ([]Failure, error) {
	e := r.e
	var errs []error
	found := map[string]string{}
	kept, err := loadIncidents(e.Store)
	if err != nil {
		return nil, err
	}
	// Exchange is read before Token, Token before Mint, Exchange before Rewards: each target before its source
	for _, c := range []struct {
		name           string
		target, source cert.Target
		compare        func(context.Context) (compared, error)
	}{
		{"credits", cert.TargetExchange, cert.TargetToken, r.comparedCredits},
		{"mintOrders", cert.TargetToken, cert.TargetMint, r.comparedOrders},
		{"payouts", cert.TargetExchange, cert.TargetRewards, r.comparedPayouts},
	} {
		if e.Ten.Target(c.target) == nil || e.Ten.Target(c.source) == nil {
			continue
		}
		got, err := c.compare(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
		}
		// after the sum, and whatever it said: the ids are compared one by one
		if err := r.compareIDs(ctx, c.name); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
		}
		if err := r.weigh(c.name, appliedChannels[c.name], got, r.l.Ids[c.name], kept, found); err != nil {
			errs = append(errs, err)
		}
	}
	judged, copies, err := r.comparedSets(ctx)
	if err != nil {
		errs = append(errs, err)
	}
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		if t == cert.TargetRegistry || e.Ten.Target(t) == nil {
			continue
		}
		got := judged[t]
		got.set = true
		if err := r.weigh("sets "+t.String(), setNumbers+uint64(t), got, nil, kept, found); err != nil {
			errs = append(errs, err)
		}
	}
	sets := r.unalike(copies)
	// seen only in a run that read copies which differ, or all of them
	x := r.l.AppliedSets
	switch {
	case sets != nil:
		x.Said = sets
		if !x.Stood {
			x.Since, x.Stood = r.seenAgain(x.Since)
		}
	case err == nil:
		x = setsBad{}
	}
	r.l.AppliedSets = x
	switch {
	case x.Stood:
		maps.Copy(found, x.Said)
	case x.Said != nil:
		errs = append(errs, fmt.Errorf("%w: %s/sets is not yet at depth", errNotYet, appliedCheck))
	}
	var out []Failure
	if len(found) > 0 {
		out = []Failure{{Check: appliedCheck, Critical: true, Details: found}}
	}
	return out, errors.Join(errs...)
}

// weigh takes up what the run found of channel or copy n: when it fails, and what the operator has accepted.
func (r *wdRun) weigh(name string, n uint64, got compared, ids *idsSeen, kept incidentState,
	found map[string]string) error {
	x := r.l.Applied[n]
	if got.judged {
		if got.diff != x.Diff {
			x.Diff, x.Nonce, x.Head, x.Deep = got.diff, got.nonce, r.h.Head, false
		}
		if x.Diff == ([32]byte{}) {
			x.Head, x.Deep, x.Cleared = 0, false, [32]byte{}
		} else if !x.Deep {
			x.Head, x.Deep = r.seenAgain(x.Head)
		}
		switch {
		case x.Diff == ([32]byte{}) || x.Diff == x.Cleared:
			x.Since, x.Stood = 0, false
		case !x.Stood:
			x.Since, x.Stood = r.seenAgain(x.Since)
		}
	}
	// what nobody can read again is judged by its first sight: it stands after its depth unless a replaced block
	// reached it, and then only the channel's own alarm stays
	dropped := false
	if got.unjudgeable && x.Since != 0 && !x.Stood {
		if since, stood := r.seenAgain(x.Since); since != x.Since {
			x.Diff, x.Head, x.Deep, x.Since, dropped = [32]byte{}, 0, false, 0, true
		} else {
			x.Stood = stood
		}
	}
	if got.unjudgeable && x.Diff != ([32]byte{}) && !x.Deep {
		x.Head, x.Deep = r.seenAgain(x.Head)
	}
	x.Records = ids.digest()
	if x.Diff == ([32]byte{}) && x.Records == ([32]byte{}) {
		if dropped {
			delete(r.l.Applied, n)
		}
		if got.judged {
			delete(r.l.Applied, n)
			if !got.set {
				r.l.Agreed[name] = got.count
			}
		}
		return nil
	}
	allDone := true
	if ids != nil {
		for id, b := range ids.Bad {
			if !b.Done && ids.seen[id] {
				b.Head, b.Done = r.seenAgain(b.Head)
				ids.Bad[id] = b
			}
			allDone = allDone && b.Done
		}
	}
	x.Confirmed = (x.Diff == ([32]byte{}) || x.Deep) && allDone
	r.l.Applied[n] = x

	accepted := r.accepted(appliedCheck)[n]
	_, stands := kept.Accepted[incidentKey(appliedCheck, n)]
	switch {
	case accepted:
		x.Cleared, x.Since, x.Stood = x.Diff, 0, false
	case !stands:
		x.Cleared = [32]byte{}
	}
	differs := x.Diff != ([32]byte{}) && x.Diff != x.Cleared
	fails := differs && x.Stood
	waits := differs && !fails
	if ids != nil {
		for id, b := range ids.Bad {
			switch {
			case accepted:
				b.Cleared = true
			case !stands:
				b.Cleared = false
			}
			ids.Bad[id] = b
			fails = fails || b.Done && !b.Cleared
			waits = waits || !b.Done && !b.Cleared
		}
	}
	if got.set {
		if got.judged {
			x.Said = got.applied
		}
	} else if got.judged || x.Said == "" {
		x.Said = fmt.Sprintf("number %d: target %d, source %d, difference %s; applied %s", n, got.count, got.issued,
			hexHash(x.Diff), got.applied)
		if x.Records != ([32]byte{}) {
			x.Said += "; ids that differ " + idRanges(sortedKeys(ids.Bad))
		}
	}
	r.l.Applied[n] = x
	switch {
	case accepted:
	case fails:
		found[name] = x.Said
	case waits:
		return fmt.Errorf("%w: %s/%s is not yet at depth", errNotYet, appliedCheck, name)
	}
	return nil
}

// seenAgain says whether what was first seen at head first, and is seen now, has stood a confirmation depth; a first
// sight that a replaced block reaches starts again.
func (r *wdRun) seenAgain(first int64) (int64, bool) {
	if first <= r.h.LastUncertain || first > r.h.Head {
		return r.h.Head, false
	}
	return first, r.h.Head-first >= r.e.Cfg.Credits.Confirmations
}

// copyMembers is a copy's set: its members whole, in one order.
type copyMembers struct {
	of      cert.Target
	nonce   uint64
	members string
	list    []cert.Member
}

func membersOf(t cert.Target, set contracts.CopySet) copyMembers {
	rows := make([]string, len(set.Members))
	for i, m := range set.Members {
		rows[i] = fmt.Sprintf("%x:%x:%x", m.Signer, m.NodeWallet, m.EvmWallet)
	}
	slices.Sort(rows)
	// compared whole: a shortened hash could be made to match by whoever chooses a key in both sets
	return copyMembers{t, set.Nonce, strings.Join(rows, ","), set.Members}
}

// difference is what names a copy whose set Registry never made: the copy's nonce and members, neither of which
// Registry's moving on changes.
func (c copyMembers) difference() [32]byte {
	return [32]byte(crypto.Keccak256(binary.BigEndian.AppendUint64(nil, c.nonce), []byte(c.members)))
}

func (c copyMembers) hash() string { return fmt.Sprintf("%x", crypto.Keccak256([]byte(c.members))) }

// madeHash is the hash Registry gives set nonce of members (spec 5.3): the founders are frozen from set 1 on and no
// founder is added. ok is false for members no set can hold.
func madeHash(nonce uint64, members []cert.Member, bridge [32]byte) (hash [32]byte, ok bool) {
	f, err := cert.NewSignerSet(nonce, members, nonce > 0)
	if err != nil {
		return hash, false
	}
	return f.StructHash(bridge), true
}

// comparedSets compares every copy of the signer set, whole, with the set Registry, the source of them all, made at the
// copy's nonce: a nonce above its latest is a set it never made. Registry is read after every copy, and anew, so that a
// rotation between the reads leaves a copy behind it and never ahead; one older set is read per nonce a copy is behind
// at. judged says of each copy whether it differs, and copies are those read that hold members.
func (r *wdRun) comparedSets(ctx context.Context) (judged map[cert.Target]compared, copies []copyMembers, err error) {
	var errs []error
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		if t == cert.TargetRegistry || r.e.Ten.Target(t) == nil {
			continue
		}
		set, err := r.copySet(ctx, t)
		if err != nil {
			errs = append(errs, fmt.Errorf("sets: %s: %w", t, err))
			continue
		}
		if len(set.Members) > 0 {
			copies = append(copies, membersOf(t, set))
		}
	}
	registry := r.e.Ten.Target(cert.TargetRegistry)
	var latest contracts.CopySet
	known := false
	if registry != nil {
		latest, err = registry.CopySet(ctx, -1)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("sets: %s: %w", cert.TargetRegistry, err))
		case len(latest.Members) > 0:
			known = true
		// no set to compare with: nothing to say of copies before the first one, and no proof against one after
		case slices.ContainsFunc(copies, func(c copyMembers) bool { return c.nonce > 0 }):
			errs = append(errs, fmt.Errorf("%w: sets: %s shows no set", errNotYet, cert.TargetRegistry))
		}
	}
	judged = map[cert.Target]compared{}
	older := map[uint64]madeSet{}
	for _, c := range copies {
		if !known {
			break
		}
		same := false
		switch {
		case c.nonce == latest.Nonce:
			same = c.members == membersOf(cert.TargetRegistry, latest).members
		case c.nonce < latest.Nonce:
			set, ok := older[c.nonce]
			if !ok {
				rec, held, err := r.e.Ten.Registry.SignerSetRecord(ctx, int64(c.nonce))
				if err != nil {
					errs = append(errs, fmt.Errorf("sets: %s: set %d: %w", cert.TargetRegistry, c.nonce, err))
					continue
				}
				set = madeSet{rec, held}
				older[c.nonce] = set
			}
			switch {
			// Registry keeps so many past sets, and so many hashes of those before them
			case !set.held:
				r.e.alarm(AlarmAppliedUnverified, "channel", "sets "+c.of.String(), "nonce", c.nonce)
				judged[c.of] = compared{unjudgeable: true}
				continue
			case set.rec.Kept:
				same = c.members == membersOf(cert.TargetRegistry, contracts.CopySet{Members: set.rec.Members}).members
			default:
				hash, ok := madeHash(c.nonce, c.list, r.e.bridge())
				same = ok && hash == set.rec.Hash
			}
		}
		got := compared{judged: true, nonce: c.nonce}
		if !same {
			got.diff = c.difference()
			got.applied = fmt.Sprintf("a set Registry never made: number %d, nonce %d, Registry's latest %d: members %s",
				setNumbers+uint64(c.of), c.nonce, latest.Nonce, c.hash())
		}
		judged[c.of] = got
	}
	return judged, copies, errors.Join(errs...)
}

// madeSet is what Registry holds of an older set: nothing when held is false, else its members or their hash.
type madeSet struct {
	rec  contracts.SetRecord
	held bool
}

// unalike says which copies hold other members than one another at the same nonce; nil when none. One holding the set
// the operator accepted as its difference from Registry's is not held against the others.
func (r *wdRun) unalike(copies []copyMembers) (out map[string]string) {
	held := map[uint64]map[string][]string{} // by nonce, by members, the contracts
	for _, c := range copies {
		if r.l.Applied[setNumbers+uint64(c.of)].Cleared == c.difference() {
			continue
		}
		if held[c.nonce] == nil {
			held[c.nonce] = map[string][]string{}
		}
		held[c.nonce][c.members] = append(held[c.nonce][c.members], c.of.String())
	}
	for _, nonce := range sortedKeys(held) {
		if len(held[nonce]) < 2 {
			continue
		}
		var parts []string
		for members, who := range held[nonce] {
			parts = append(parts, fmt.Sprintf("%s at %s", copyMembers{members: members}.hash(), strings.Join(who, ",")))
		}
		slices.Sort(parts)
		if out == nil {
			out = map[string]string{}
		}
		out["sets "+dec(nonce)] = "members differ: " + strings.Join(parts, "; ")
	}
	return out
}

// term is what a record adds to a channel end.
func term(channel, key string, record [32]byte) [32]byte {
	return foldChannel([32]byte{}, channel, key, record)
}

// less is a - b modulo 2^256.
func less(a, b [32]byte) (out [32]byte) {
	x := new(big.Int).Sub(new(big.Int).SetBytes(a[:]), new(big.Int).SetBytes(b[:]))
	x.Mod(x, new(big.Int).Lsh(big.NewInt(1), 256))
	x.FillBytes(out[:])
	return out
}

func straddled(channel string) error {
	return fmt.Errorf("%w: the counts of %s do not match: a block came between the reads", errNotYet, channel)
}

// idRanges writes ascending ids as 3-9,12.
func idRanges(ids []uint64) string {
	var out []string
	for i := 0; i < len(ids); {
		j := i
		for j+1 < len(ids) && ids[j+1] == ids[j]+1 {
			j++
		}
		if j == i {
			out = append(out, dec(ids[i]))
		} else {
			out = append(out, dec(ids[i])+"-"+dec(ids[j]))
		}
		i = j + 1
	}
	if len(out) == 0 {
		return "none"
	}
	return strings.Join(out, ",")
}

// since lists, of the ids applied (all below `all`, and those of above), the ones an application since the last
// agreement can be among: an id lies at most a window below the count.
func (r *wdRun) since(channel string, all uint64, above []uint64) string {
	from := r.l.Agreed[channel]
	from -= min(from, creditSpan-1)
	var ids []uint64
	for id := from; id < all && len(ids) < backlogMost; id++ {
		ids = append(ids, id)
	}
	for _, id := range above {
		if id >= from {
			ids = append(ids, id)
		}
	}
	return "ids " + idRanges(ids)
}

// ---- which records are compared --------------------------------------------------------------------------
//
// The ids a target applied and the hash the source issued under each are read here and nowhere else: the sums take
// off what is not applied, and a comparison id by id (the target's own hash of an applied record against the
// source's) is to stand beside them on the same two.

// creditsApplied are the ids from to below to that Exchange applied.
func (r *wdRun) creditsApplied(ctx context.Context, from, to uint64) (out []uint64, err error) {
	done := donePagesOf(r.e.Ten.Exchange, cert.ExchangeCredit)
	for id := from; id < to; id++ {
		d, err := done.done(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("credit %d at Exchange: %w", id, err)
		}
		if d.State == "applied" {
			out = append(out, id)
		}
	}
	return out, nil
}

// ordersApplied are the ids of Token's window that it applied: all below the watermark are applied besides.
func (r *wdRun) ordersApplied(ctx context.Context, w contracts.Window) (out []uint64, err error) {
	done := donePagesOf(r.e.Ten.Token, cert.MintOrder)
	for id := w.MintedBelow; id < min(w.MintedAbove, w.MintedBelow+depositWindow); id++ {
		d, err := done.done(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("order %d at Token: %w", id, err)
		}
		if d.State == "applied" {
			out = append(out, id)
		}
	}
	return out, nil
}

// issuedCredit is the hash of credit id as Token issued it, read through records.
func (r *wdRun) issuedCredit(ctx context.Context, records *paged[contracts.CreditRecord], id uint64) (string,
	[32]byte, error) {
	c, ok, err := records.get(ctx, id)
	if err != nil {
		return "", [32]byte{}, fmt.Errorf("credit %d at Token: %w", id, err)
	}
	if !ok {
		return "", [32]byte{}, fmt.Errorf("%w: Token shows no credit %d", errNotYet, id)
	}
	f := c.Fact()
	return f.Key(), f.StructHash(r.e.bridge()), nil
}

// issuedOrder is the hash of an order as Mint issued it.
func (r *wdRun) issuedOrder(o contracts.OrderRecord) (string, [32]byte) {
	f := o.Fact()
	return f.Key(), f.StructHash(r.e.bridge())
}

// ---- the sums --------------------------------------------------------------------------------------------

// comparedCredits: Exchange's `credits` against Token's. Exchange applies credit ids in its done window: all below a
// watermark and some of the 256 from it, so that with a count of n every applied id is in [n-255, n+256) or below.
func (r *wdRun) comparedCredits(ctx context.Context) (compared, error) {
	e := r.e
	for try := range appliedTries {
		dst, src, err := r.bothEnds(ctx, "credits", cert.TargetExchange, cert.TargetToken, try > 0)
		if err != nil {
			return compared{}, err
		}
		out := compared{judged: true, count: dst.Counter, issued: src.Counter}
		lo := dst.Counter - min(dst.Counter, creditSpan-1)
		// equal counts and sums are the whole comparison. With other sums what is on its way is still taken off:
		// a record the source never made counts in the target's place for one of them
		if dst.Counter == src.Counter && dst.Acc == src.Acc {
			return out, nil
		}
		if src.Counter > lo+backlogMost {
			return compared{}, fmt.Errorf("%w: %d credits on their way", errNotYet, src.Counter-dst.Counter)
		}
		applied, err := r.creditsApplied(ctx, lo, dst.Counter+creditSpan)
		if err != nil {
			return compared{}, err
		}
		if lo+uint64(len(applied)) != dst.Counter {
			continue
		}
		in := map[uint64]bool{}
		for _, id := range applied {
			in[id] = true
		}
		expected := src.Acc
		records := e.creditPages()
		for id := lo; id < src.Counter; id++ {
			if in[id] {
				continue
			}
			key, hash, err := r.issuedCredit(ctx, records, id)
			if err != nil {
				return compared{}, err
			}
			expected = less(expected, term("credits", key, hash))
		}
		if out.diff = less(dst.Acc, expected); out.diff != ([32]byte{}) {
			out.applied = r.since("credits", lo, applied)
		}
		return out, nil
	}
	return compared{}, straddled("credits")
}

// comparedOrders: Token's `mintOrders` against Mint's. Token applied every id below its watermark and says which
// above it; what Mint issued and Token has not applied is read from Mint, and of an order Mint evicted from this
// relayer's records or archive. An id Mint never had is checkOrders' to find.
func (r *wdRun) comparedOrders(ctx context.Context) (compared, error) {
	e := r.e
	for try := range appliedTries {
		dst, src, err := r.bothEnds(ctx, "mintOrders", cert.TargetToken, cert.TargetMint, try > 0)
		if err != nil {
			return compared{}, err
		}
		out := compared{judged: true, count: dst.Counter, issued: src.Counter}
		if dst.Counter == src.Counter {
			if out.diff = less(dst.Acc, src.Acc); out.diff != ([32]byte{}) {
				w, err := e.Ten.Token.OrdersApplied(ctx)
				if err != nil {
					return compared{}, err
				}
				out.applied = r.since("mintOrders", w.MintedBelow, nil)
			}
			return out, nil
		}
		w, err := e.Ten.Token.OrdersApplied(ctx)
		if err != nil {
			return compared{}, err
		}
		applied, err := r.ordersApplied(ctx, w)
		if err != nil {
			return compared{}, err
		}
		if w.MintedBelow+uint64(len(applied)) != dst.Counter || src.Counter < dst.Counter {
			continue
		}
		counted := map[uint64]bool{}
		for _, id := range applied {
			counted[id] = true
		}
		waiting, err := r.ordersWaiting(ctx, w.MintedBelow, counted, src.Counter-dst.Counter)
		if err != nil {
			return compared{}, err
		}
		if uint64(len(waiting)) != src.Counter-dst.Counter {
			continue
		}
		expected := src.Acc
		for _, o := range waiting {
			key, hash := r.issuedOrder(o)
			expected = less(expected, term("mintOrders", key, hash))
		}
		if out.diff = less(dst.Acc, expected); out.diff != ([32]byte{}) {
			out.applied = r.since("mintOrders", w.MintedBelow, applied)
		}
		return out, nil
	}
	return compared{}, straddled("mintOrders")
}

// ordersWaiting are the orders from id below on that Token has not applied, n of them by the two counters. Mint keeps
// the last 1,024 orders: older ones, the lowest, are taken from this relayer's own records or its archive.
func (r *wdRun) ordersWaiting(ctx context.Context, below uint64, applied map[uint64]bool,
	n uint64) ([]contracts.OrderRecord, error) {
	e := r.e
	if n > backlogMost {
		return nil, fmt.Errorf("%w: %d orders on their way", errNotYet, n)
	}
	w, err := e.Ten.Mint.Window(ctx)
	if err != nil {
		return nil, err
	}
	var out []contracts.OrderRecord
	lowest := w.MintedAbove
	for from := below; from < w.MintedAbove; from += orderPage {
		page, err := e.Ten.Mint.OrdersFrom(ctx, from, orderPage)
		if err != nil {
			return nil, fmt.Errorf("orders of Mint from %d: %w", from, err)
		}
		for _, o := range page {
			lowest = min(lowest, o.DepositID)
			if !applied[o.DepositID] {
				out = append(out, o)
			}
		}
	}
	// one more than n is looked for: an order minted between the two readings takes an evicted one's place, and the
	// count must then not match
	for id := below; id < lowest && uint64(len(out)) <= n; id++ {
		if applied[id] {
			continue
		}
		o, err := r.evictedWaiting(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("%w: order %d, which Mint no longer lists: %v", errNotYet, id, err)
		}
		if o != nil {
			out = append(out, *o)
		}
	}
	return out, nil
}

// evictedWaiting is the order of id as this relayer recorded or archived it; nil when it has none.
func (r *wdRun) evictedWaiting(ctx context.Context, id uint64) (*contracts.OrderRecord, error) {
	e := r.e
	raw, _, final, ok, err := e.Store.Record("orders", id)
	if err != nil {
		return nil, err
	}
	if ok && final {
		var o contracts.OrderRecord
		if err := json.Unmarshal(raw, &o); err != nil {
			return nil, err
		}
		return &o, nil
	}
	if e.Records == nil {
		return nil, nil
	}
	rec, err := e.Records.Get(ctx, archive.Orders, id)
	switch {
	case errors.Is(err, archive.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	case rec.Order == nil || rec.Order.DepositID != id || !rec.Final:
		return nil, nil
	}
	return rec.Order, nil
}

// payoutsGap is what the two ends of `payouts` differ by beyond the parts known to be on their way: Count parts this
// relayer never saw and the sum of their terms; Epoch is when it was first so. Once it has stood payoutsOver epochs it
// is the base: no part of then or before can be received any more, so it is set aside and only what changes after it
// is judged.
type payoutsGap struct {
	Count uint64   `json:"count,omitempty"`
	Sum   [32]byte `json:"sum"`
	Epoch uint64   `json:"epoch,omitempty"`
}

// payoutsOver is after how many epochs Exchange can receive no part of an epoch ended then: it keeps four epochs open,
// the current one included, and answers done for a part of a closed one (spec 5.7.4).
const payoutsOver = 4

// comparedPayouts: Exchange's `payouts` against Rewards'. Rewards shows only the parts of the epoch it closed last,
// so the terms of the parts not yet received are kept. They are read before the source's end: each was issued by then
// and Exchange had not received it after its end was read. More of them than the counts differ by is therefore a part
// Exchange applied that Rewards never issued; fewer is a part this relayer never saw, which only alarms.
func (r *wdRun) comparedPayouts(ctx context.Context) (compared, error) {
	r.dropPayoutTerms()
	// parts set aside are told of until the operator has accepted exactly how many and what sum
	if base := r.l.PayoutsBase; base.Count > 0 && !r.accepted(AlarmPayoutsUnverified)[1] {
		r.e.alarm(AlarmPayoutsUnverified, "setAside", true, "parts", base.Count, "sum", hexHash(base.Sum))
	}
	for try := range appliedTries {
		dst, src, err := r.bothEnds(ctx, "payouts", cert.TargetExchange, cert.TargetRewards, try > 0)
		if err != nil {
			return compared{}, err
		}
		out := compared{judged: true, count: dst.Counter, issued: src.Counter, applied: "parts"}
		if dst.Counter == src.Counter {
			out.diff = less(dst.Acc, src.Acc)
			// as for credits, and then nothing is on its way, whatever was kept of it; without the clock of the
			// epochs what is on its way is not known
			if out.diff == ([32]byte{}) {
				clear(r.l.PayoutsDue)
				return out, nil
			}
			if _, _, _, ok := r.e.rewardsClock(); !ok {
				return out, nil
			}
		}
		// without the clock of the epochs the parts on their way are not known: nothing is judged or kept
		if _, _, _, ok := r.e.rewardsClock(); !ok {
			// more was received than issued: that needs no clock
			if base := r.l.PayoutsBase; dst.Counter+base.Count > src.Counter {
				if out.diff = less(dst.Acc, less(src.Acc, base.Sum)); out.diff == ([32]byte{}) {
					return compared{}, straddled("payouts")
				}
				return out, nil
			}
			r.e.alarm(AlarmPayoutsUnverified)
			return compared{}, fmt.Errorf("%w: the parts of payouts on their way need the clock of the epochs",
				errNotYet)
		}
		waiting, err := r.payoutsWaiting(ctx)
		if err != nil {
			return compared{}, err
		}
		s, err := r.channelsOf(ctx, cert.TargetRewards, r.reads)
		if err != nil {
			return compared{}, err
		}
		if src, err = s.end("payouts", "source"); err != nil {
			return compared{}, err
		}
		out.issued = src.Counter
		if dst.Counter+uint64(len(waiting))+r.l.PayoutsBase.Count < src.Counter {
			if err := r.payoutsSigned(ctx, waiting); err != nil {
				return compared{}, err
			}
		}
		expected := less(src.Acc, r.l.PayoutsBase.Sum)
		known := dst.Counter + uint64(len(waiting)) + r.l.PayoutsBase.Count
		for _, term := range waiting {
			expected = less(expected, term)
		}
		if known < src.Counter {
			if try < appliedTries-1 {
				continue
			}
			r.payoutsUnknown(src.Counter-known+r.l.PayoutsBase.Count, less(expected, less(dst.Acc, r.l.PayoutsBase.Sum)))
			return compared{unjudgeable: true}, nil
		}
		out.diff = less(dst.Acc, expected)
		// more parts on their way than the counts allow is a proof whatever the sums
		if known > src.Counter && out.diff == ([32]byte{}) {
			return compared{}, straddled("payouts")
		}
		return out, nil
	}
	return compared{}, straddled("payouts")
}

// payoutsUnknown takes up count parts never seen, whose terms sum to sum.
func (r *wdRun) payoutsUnknown(count uint64, sum [32]byte) {
	_, _, epoch, ok := r.e.rewardsClock()
	gap := r.l.PayoutsGap
	switch {
	case gap.Count != count || gap.Sum != sum:
		r.l.PayoutsGap = payoutsGap{count, sum, epoch}
	case ok && epoch >= gap.Epoch+payoutsOver:
		r.l.PayoutsBase = gap
		r.e.alarm(AlarmPayoutsUnverified, "setAside", true, "parts", count, "sum", hexHash(sum))
		return
	}
	r.e.alarm(AlarmPayoutsUnverified)
}

// dropPayoutTerms drops the terms that a replaced block may have held, on every run. The mark is the highest block
// that changed and does not move for another below it while the head is within the proof depth of it: a term first
// read within a proof depth before it goes. A mark that changed since the last look may stand above others that were
// never looked at, all of them of blocks replaced after that look: then the terms first read within a proof depth
// before the look go too. What was dropped is unverified from then on, never a proof.
func (r *wdRun) dropPayoutTerms() {
	depth := r.e.Cfg.ProofDepth()
	head, mark, last := r.h.Head, r.h.LastUncertain, r.l.PayoutsLook
	for key, x := range r.l.PayoutsDue {
		recent := mark > 0 && head-mark <= depth && x.Head >= mark-depth
		unseen := mark != last.Mark && x.Head >= last.Head-depth
		if recent || unseen {
			delete(r.l.PayoutsDue, key)
		}
	}
	r.l.PayoutsLook = payoutsLook{head, mark}
}

// payoutsShown are the terms of the parts Rewards shows now, taken up into the ledger.
func (r *wdRun) payoutsShown(ctx context.Context) (map[string][32]byte, error) {
	e, due := r.e, r.l.PayoutsDue
	out := map[string][32]byte{}
	_, _, cur, ok := e.rewardsClock()
	if !ok {
		return out, nil
	}
	for back := uint64(1); back <= 2 && back <= cur; back++ {
		ep := cur - back
		acc, err := e.Ten.Rewards.Accounting(ctx, ep)
		if err != nil {
			return nil, fmt.Errorf("accounting of %d: %w", ep, err)
		}
		for n := uint32(0); uint64(n) < min(acc.Parts, rwPartWallets); n++ {
			key := dec(ep) + ":" + strconv.FormatUint(uint64(n), 10)
			payload, ok, err := e.Ten.Rewards.Payout(ctx, ep, n)
			if err != nil {
				return nil, fmt.Errorf("payout %s: %w", key, err)
			}
			if !ok {
				continue
			}
			f, err := payoutFact(ep, n, payload)
			if err != nil {
				return nil, fmt.Errorf("payout %s: %w", key, err)
			}
			out[key] = term("payouts", f.Key(), f.StructHash(e.bridge()))
			switch old, had := due[key]; {
			case !had || old.Term != out[key] || old.Mark != r.h.LastUncertain:
				due[key] = dueTerm{Term: out[key], Head: r.h.Head, Mark: r.h.LastUncertain}
			case r.h.Head-old.Head >= e.Cfg.Credits.Confirmations:
				old.Kept = true
				due[key] = old
			}
		}
	}
	return out, nil
}

// payoutsWaiting gives the terms of the parts Exchange certainly has not received: as Rewards shows them now, else as
// kept. A part Exchange received leaves; of an epoch Exchange closed it says only how many parts it had.
func (r *wdRun) payoutsWaiting(ctx context.Context) (map[string][32]byte, error) {
	due := r.l.PayoutsDue
	shown, err := r.payoutsShown(ctx)
	if err != nil {
		return nil, err
	}
	terms := maps.Clone(shown)
	for key, x := range due {
		if _, ok := shown[key]; ok {
			continue
		}
		if !x.Kept {
			delete(due, key)
			continue
		}
		terms[key] = x.Term
	}
	return r.notReceived(ctx, terms)
}

// notReceived are those of terms, by part, that Exchange certainly has not received; the others leave the kept ones.
// Of an epoch Exchange closed, only a record that is there and shows no part received says so.
func (r *wdRun) notReceived(ctx context.Context, terms map[string][32]byte) (map[string][32]byte, error) {
	e, due := r.e, r.l.PayoutsDue
	out := map[string][32]byte{}
	for all := sortedKeys(terms); len(all) > 0; {
		keys := all[:min(len(all), contracts.MaxKeys)]
		all = all[len(keys):]
		states, err := e.Ten.Exchange.CertsDone(ctx, cert.Payout, keys)
		if err != nil {
			return nil, err
		}
		if len(states) != len(keys) {
			return nil, fmt.Errorf("%w: getCertsDone of %d keys answered %d", contracts.ErrAnswer, len(keys), len(states))
		}
		for i, key := range keys {
			switch states[i].State {
			case "none":
				out[key] = terms[key]
			case "stale":
				epoch, _, _ := strings.Cut(key, ":")
				ep, err := strconv.ParseUint(epoch, 10, 64)
				if err != nil {
					return nil, err
				}
				pot, err := e.Ten.Exchange.Pot(ctx, ep)
				if err != nil && !errors.Is(err, contracts.ErrNoRecord) {
					return nil, fmt.Errorf("pot of %d: %w", ep, err)
				}
				if pot.Parts == 0 && pot.Pot != 0 {
					out[key] = terms[key]
				} else {
					// parts were received, or the record of the epoch is gone: whether this one was is unknown
					delete(due, key)
				}
			default:
				delete(due, key)
			}
		}
	}
	return out, nil
}

// payoutsSigned adds to waiting the parts of the epochs Exchange may still hold open that this relayer signed a
// certificate for and has no term of: it signed what Rewards showed at depth.
func (r *wdRun) payoutsSigned(ctx context.Context, waiting map[string][32]byte) error {
	e := r.e
	_, _, cur, _ := e.rewardsClock()
	signed := map[string][32]byte{}
	for back := uint64(1); back <= payoutsOver && back <= cur; back++ {
		for n := range rwPartWallets {
			key := dec(cur-back) + ":" + strconv.Itoa(n)
			if _, ok := waiting[key]; ok {
				continue
			}
			rec, ok, err := e.signed(cert.Payout, key)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			f, err := cert.Parse(rec.Type, rec.Fields, rec.Payload)
			if err != nil {
				return fmt.Errorf("payout %s: %w", key, err)
			}
			signed[key] = term("payouts", f.Key(), f.StructHash(e.bridge()))
		}
	}
	more, err := r.notReceived(ctx, signed)
	maps.Copy(waiting, more)
	return err
}
