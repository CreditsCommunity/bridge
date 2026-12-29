package pipeline

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/meter"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"

	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"
)

const (
	// waitingAgain is how often a Payout that waits for a claim slot is relayed again (plan Task 29).
	waitingAgain = time.Hour
	// barAgain is how often a bond or reserve decision is sent again with no new signature (Decision 33).
	barAgain = 24 * time.Hour
	// decisionExpiry is the age from which a target that has not seen the subject refuses a decision (Decision 34).
	decisionExpiryMs = 14 * 24 * int64(time.Hour/time.Millisecond)
	// epochMs is a reward epoch.
	epochMs = 7 * 24 * int64(time.Hour/time.Millisecond)
	// mintWindow is the ids above Token's mintedBelow that it takes orders for.
	mintWindow = 256
	// mintAhead is the ids above the vault view's nextDepositId that Mint takes.
	mintAhead = 4096
	// maxRechecks bounds the certificates one SubmitStep reads again at depth; the others wait for the next. All
	// these reads are plain getters (BandDay's is derived from getState): none is paid (Decision 31).
	maxRechecks = 64
)

// backOff is the wait after the n-th refusal (Decision 36).
func backOff(n int) time.Duration {
	switch {
	case n <= 1:
		return 10 * time.Minute
	case n == 2:
		return time.Hour
	}
	return 24 * time.Hour
}

func recovered(digest [32]byte, sig [65]byte) (common.Address, error) {
	return eip712.Recover(digest, sig)
}

func outcomeUnknown(err error) bool { return errors.Is(err, credits.ErrOutcomeUnknown) }

// shortfallAgain is how often a debit range Token refused for a shortfall is sent again with no voidShortfall.
const shortfallAgain = 24 * time.Hour

// answerGone is the stored answer of a certificate refused for good, waiting for depth.
const answerGone = "gone"

// outcomeGone is gone for a VoteOutcome whose relayer id Registry no longer holds as Applied with that voteStart:
// Registry would refuse it for ever. A read that fails keeps it as it is.
func (p *Pipeline) outcomeGone(ctx context.Context, c contracts.Common, k id, t cert.Target, rec store.RelayRec,
	f cert.Fact) (gone bool, err error) {
	registry, ok := c.(contracts.Registry)
	if !ok || p.d.Depth == nil {
		return false, nil
	}
	depth := p.d.Depth() // before the read it is compared with
	list, err := registry.Relayers(credits.NoRound(ctx))
	if err != nil {
		p.log.Warn("pipeline: relayers not read", "error", err)
		return false, nil
	}
	for _, r := range list {
		if strconv.FormatUint(r.ID, 10) == f.Fields[0] && r.Status == contracts.RelayerApplied &&
			strconv.FormatInt(r.VoteStartMs, 10) == f.Fields[1] {
			return p.gone(ctx, k, t, rec, depth, false)
		}
	}
	return p.gone(ctx, k, t, rec, depth, true)
}

// clearGone is gone for a BondClear of an exit that is not the bond's any more, the copy having reached it: its relayer
// withdrew or bonded again, and exit nonces only grow, so Bonds would refuse it for ever.
func (p *Pipeline) clearGone(ctx context.Context, c contracts.Common, k id, t cert.Target,
	rec store.RelayRec) (gone bool, err error) {
	bonds, ok := c.(contracts.Bonds)
	if !ok || p.d.Depth == nil {
		return false, nil
	}
	wallet, exit, _ := strings.Cut(k.key, ":")
	node, decodeErr := base58.Decode(wallet)
	n, err := strconv.ParseInt(exit, 10, 64)
	if err != nil || decodeErr != nil || len(node) != 32 {
		return false, nil
	}
	depth := p.d.Depth() // before the reads it is compared with
	set, err := bonds.CopySet(credits.NoRound(ctx), -1)
	if err != nil {
		p.log.Warn("pipeline: signer set", "target", t.String(), "error", err)
		return false, nil
	}
	b, found, err := bonds.Bond(credits.NoRound(ctx), [32]byte(node))
	if err != nil {
		p.log.Warn("pipeline: bond not read", "error", err)
		return false, nil
	}
	return p.gone(ctx, k, t, rec, depth, set.Nonce >= uint64(n) && (!found || b.ExitNonce != n))
}

// gone settles as superseded a certificate seen to be refused for good, once that reading is deep: depth is that taken
// before the reading. gone says it is not to be sent now.
func (p *Pipeline) gone(ctx context.Context, k id, t cert.Target, rec store.RelayRec, depth Depth,
	is bool) (bool, error) {
	if !is {
		if rec.Answer == answerGone { // forgotten, so that a later reading counts its depth from itself
			rec.Answer, rec.Seq = "", 0
			return false, p.d.Store.SetRelayState(k.t, k.key, t, rec)
		}
		return false, nil
	}
	switch {
	case rec.Answer != answerGone || rec.Seq == 0 || rec.Seq <= depth.Uncertain():
		rec.State, rec.Answer, rec.Seq = store.RelayPending, answerGone, p.head(ctx)
		return true, p.d.Store.SetRelayState(k.t, k.key, t, rec)
	case depth.SafeToSign(rec.Seq):
		return true, p.settle(k, t, rec, store.RelayFinal, "superseded")
	}
	return true, nil
}

// turn says whether it is this relayer's day to send the refused range again: the members of the copy take the days
// in turn, so that one pays in a day. n tells ranges apart.
func (p *Pipeline) turn(members []cert.Member, n uint64, nowMs int64) bool {
	i := slices.IndexFunc(members, func(m cert.Member) bool { return m.Signer == p.self })
	return i >= 0 && (uint64(nowMs/shortfallAgain.Milliseconds())+n)%uint64(len(members)) == uint64(i)
}

// answerShortfall starts the stored answer of a debit range Token refused for a shortfall; after it come the debit
// ids a voidShortfall had named by then.
const answerShortfall = "limit: shortfall "

// voided is the debit ids of the refused range that Token holds as named by an applied voidShortfall.
func (p *Pipeline) voided(ctx context.Context) (string, error) {
	token := p.d.Ten().Token
	if token == nil {
		return "", nil
	}
	s, err := token.Shortfalls(ctx)
	if err != nil {
		return "", err
	}
	ids := make([]string, len(s.Voided))
	for i, id := range s.Voided {
		ids[i] = strconv.FormatUint(id, 10)
	}
	return strings.Join(ids, ","), nil
}

// Decision kinds with Bonds' raised bar (Decision 33).
const (
	kindBond    = "8"
	kindBlock   = "9"
	kindReserve = "12"
	// kindBondRelease is refused while Bonds' view is behind: sent again hourly, within the execution window.
	kindBondRelease = "14"
)

// raisedBar is a bond or reserve decision to Bonds: the bar counts the ex-members whose bond Bonds still holds, which
// no getter shows.
func raisedBar(f cert.Fact, target cert.Target) bool {
	return f.Type == cert.Decision && target == cert.TargetBonds && (f.Fields[1] == kindBond || f.Fields[1] == kindReserve)
}

func hourly(f cert.Fact) bool { return f.Type == cert.Decision && f.Fields[1] == kindBondRelease }

// stepClock is time.Now and context.WithDeadline; a test's is its own, so that no step is cut by the machine's speed.
type stepClock struct {
	now          func() time.Time
	withDeadline func(context.Context, time.Time) (context.Context, context.CancelFunc)
}

// submitReserve is the end of a SubmitStep's time in which nothing more is read or started: it is left to the relays
// under way, whose outcome would else be unknown. Of a step shorter than three times that, a third.
const submitReserve = 20 * time.Second

// behindAfter is how long the queue may go without being read to its end before AlarmSubmitBehind stands.
const behindAfter = 10 * time.Minute

type pair struct {
	k id
	t cert.Target
}

// SubmitStep relays each queued certificate to each of its targets that has not received it and whose copy signed it
// enough, at most MaxInFlight at once; with 1 each goes before the next is decided. One failing certificate does not
// stop the others.
//
// The order is Order's, in two parts (stress S3-3). First the signer sets, the strict channels and the superseding
// ones, so that a withdrawal never waits behind the rest: they are read for at most half of the step's reading time.
// Then the rest, for at most half of it too, each sent as soon as it is chosen. What goes one at a time is read again
// as soon as the one before it is in, while there is time. A step that is cut by its time has sent what it chose, and
// the next one starts the rest, and the superseding ones, where this one stopped: no part of a long queue waits for
// ever behind another.
func (p *Pipeline) SubmitStep(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	defer p.writeOpen()
	items := make([]Item, len(p.ids))
	for i, k := range p.ids {
		items[i] = p.q[k].Item
	}
	var front, superseding, rest []pair
	for _, it := range Order(items) {
		k := id{it.Fact.Type, it.Fact.Key()}
		if p.withheld(k.t) {
			continue
		}
		group, _ := rank(it)
		for _, t := range p.q[k].Targets {
			if k.t == cert.SignerSet && p.d.Faults.Has(faults.DropCopy) && p.d.Faults.Arg(faults.DropCopy) == t.String() {
				continue
			}
			switch {
			case group < 2:
				front = append(front, pair{k, t})
			case group == 2:
				superseding = append(superseding, pair{k, t})
			default:
				rest = append(rest, pair{k, t})
			}
		}
	}
	if i := slices.Index(rest, p.resume); i > 0 {
		rest = append(slices.Clone(rest[i:]), rest[:i]...)
	}
	front = append(front, p.fromPlace(superseding, p.resumeFront)...)
	// reading ends before the step does; the front and the rest have each at most half of it
	read, cancel := ctx, func() {}
	var half time.Duration
	if end, ok := ctx.Deadline(); ok {
		left := end.Sub(p.clock.now())
		read, cancel = p.clock.withDeadline(ctx, end.Add(-min(submitReserve, left/3)))
		readEnd, _ := read.Deadline()
		half = readEnd.Sub(p.clock.now()) / 2
	}
	defer cancel()
	part := func() (context.Context, context.CancelFunc) {
		if _, ok := ctx.Deadline(); !ok {
			return read, func() {}
		}
		return p.clock.withDeadline(read, p.clock.now().Add(half))
	}

	run := &submitRun{p: p, ctx: ctx, parallel: p.d.MaxInFlight > 1, setGoes: map[cert.Target]bool{}}
	if run.parallel {
		run.places = make(chan struct{}, p.d.MaxInFlight)
	}
	p.rechecks = 0
	run.read = read
	p.reads = map[string]keptRead{}
	defer func() { p.reads, p.ahead = nil, nil }()
	// The front goes first, the first of each line with it; the rest is read and sent while those are in the air.
	// Then the lines go on, one certificate after the other for as long as each one is taken and there is time: a
	// strict channel takes one id a transaction, and the relayer whose turn it is (turns go by runs of ids, turnRun)
	// sends the next as soon as the one before it is applied, not a cycle later.
	frontEnd, cancelFront := part()
	defer cancelFront()
	later, _, frontCut := run.pass(frontEnd, front, true)
	restEnd, cancelRest := part()
	defer cancelRest()
	_, _, cut := run.pass(restEnd, rest, false)
	run.finish()
	for queue := later; len(queue) > 0 && read.Err() == nil; {
		next, started, _ := run.pass(read, queue, true)
		run.finish()
		if started == 0 {
			break
		}
		queue = next
	}
	p.resume, p.resumeFront = pair{}, pair{}
	if frontCut != nil && slices.Contains(superseding, *frontCut) {
		p.resumeFront = *frontCut
	}
	if cut != nil {
		p.resume = *cut
	}
	at := cut
	if frontCut != nil {
		at = frontCut
	}
	switch {
	case at == nil:
		p.behindSince = 0
	default:
		if p.behindSince == 0 {
			p.behindSince = p.nowMs()
		}
		p.log.Info("the queue is longer than a submit step reads: the next one goes on from here",
			"type", at.k.t.Name(), "key", at.k.key, "target", at.t.String(), "queued", len(front)+len(rest))
	}
	if err := ctx.Err(); err != nil {
		run.errs = append(run.errs, err)
	}
	return errors.Join(append(run.errs, p.prune())...)
}

// fromPlace is q read from at, where the last step was cut, and then what is before it. A line keeps its order: a
// certificate whose line has one before at stays behind it. p.mu is held.
func (p *Pipeline) fromPlace(q []pair, at pair) []pair {
	i := slices.Index(q, at)
	if i <= 0 {
		return q
	}
	channel := func(x pair) string {
		if l := line(p.q[x.k].Fact); l != "" {
			return l + " " + x.t.String()
		}
		return ""
	}
	before := map[string]bool{}
	for _, x := range q[:i] {
		before[channel(x)] = true
	}
	var from, behind []pair
	for _, x := range q[i:] {
		if c := channel(x); c != "" && before[c] {
			behind = append(behind, x)
		} else {
			from = append(from, x)
		}
	}
	return slices.Concat(from, q[:i], behind)
}

// submitRun is one SubmitStep: the relays under way and what they gave.
type submitRun struct {
	p        *Pipeline
	ctx      context.Context // the step's: a relay under way has all of it
	parallel bool
	places   chan struct{}
	wg       sync.WaitGroup
	read     context.Context // until when calls are started
	out      [][]*outgoing   // started and not yet recorded
	before   units.CS        // the wallet before the first of out
	measured bool
	setGoes  map[cert.Target]bool // the targets that get a signer set in this step, and nothing else
	errs     []error
}

// pass reads queue once, until read ends, and sends what is chosen: certificates that go several in a call are kept
// until there is a call full of them, or the pass ends. Of what goes one at a time (lines) it sends the first of each
// line, a batch of consecutive burns being one, and gives the others back as later. cut is where the reading was ended
// by its time, nil when it reached the end.
func (r *submitRun) pass(read context.Context, queue []pair, lines bool) ([]pair, int, *pair) {
	var later []pair
	started := 0
	p := r.p
	taken := map[string]bool{}
	chosen := map[pair][]*outgoing{} // by type and target
	var kinds []pair
	full := false // the batch of burns: one Burn call is in flight at a time
	// last is where the queue has the last certificate of a type and target: nothing behind it joins their call
	last := map[pair]int{}
	for i, x := range queue {
		if batched(x.k.t, x.t) {
			last[pair{id{t: x.k.t}, x.t}] = i
		}
	}
	lost := len(queue) // the first that was chosen and could not be sent
	flush := func(kind pair) bool {
		list := chosen[kind]
		delete(chosen, kind)
		sent := true
		for _, u := range cutBatches(list, batchChars) {
			if r.send(u, true) {
				started++
				continue
			}
			sent = false
			for _, o := range u {
				lost = min(lost, o.at)
			}
		}
		return sent
	}
	// end sends what is still kept; the next step reads from cut, or from what could not be sent
	end := func(cut int) ([]pair, int, *pair) {
		p.chain.on = false
		for _, kind := range kinds {
			flush(kind)
		}
		if cut = min(cut, lost); cut < len(queue) {
			return later, started, &queue[cut]
		}
		return later, started, nil
	}
	for i, x := range queue {
		for _, kind := range kinds {
			if len(chosen[kind]) > 0 && last[kind] < i && !flush(kind) {
				return end(i)
			}
		}
		if read.Err() != nil {
			return end(i)
		}
		if r.setGoes[x.t] {
			continue
		}
		e := p.q[x.k]
		burn := x.k.t == cert.Burn && x.t == cert.TargetCustody
		if burn && full {
			later = append(later, x)
			continue
		}
		channel := ""
		if l := line(e.Fact); r.parallel && lines && l != "" {
			channel = l + " " + x.t.String()
			if taken[channel] {
				later = append(later, x)
				continue
			}
		}
		kind := pair{id{t: x.k.t}, x.t}
		p.ahead = queue[i:]
		p.chain.on = burn && len(chosen[kind]) > 0
		o, err := p.submit(read, x.k, e, x.t)
		if err != nil {
			if read.Err() != nil { // cut in a read: nothing is wrong with the certificate
				return end(i)
			}
			r.errs = append(r.errs, relayError(x.k, x.t, err))
		}
		if o == nil {
			// a strict channel takes its keys in order: behind one that is not in, none is asked about
			if channel != "" && e.Strict {
				if rec, _, err := p.d.Store.RelayState(x.k.t, x.k.key, x.t); err == nil && !settledFor(rec) &&
					rec.State != store.RelayDone {
					taken[channel] = true
				}
			}
			continue
		}
		if p.perCall > 1 && batched(x.k.t, x.t) {
			alone := o.old.Answer == answerAlone || o.old.Alone
			o.at = i
			switch {
			case burn && len(chosen[kind]) > 0 && (alone || !fits(chosen[kind], o, p.perCall)):
				full = true
				later = append(later, x)
				continue
			case !alone:
				if _, ok := chosen[kind]; !ok && !slices.Contains(kinds, kind) {
					kinds = append(kinds, kind)
				}
				// a call that is full goes; the last one waits for what may still join it
				if !burn && len(chosen[kind]) > 0 && !fits(chosen[kind], o, p.perCall) && !flush(kind) {
					return end(i)
				}
				chosen[kind] = append(chosen[kind], o)
				if burn {
					p.chain.next = idOf(x.k) + 1
				}
				continue
			}
		}
		if !r.send([]*outgoing{o}, false) {
			return end(i)
		}
		started++
		if channel != "" {
			taken[channel] = true
		}
		if x.k.t == cert.SignerSet {
			r.setGoes[x.t] = true
		}
	}
	return end(len(queue))
}

// send makes the call of u, beside those under way when the step sends several at once. false: it is not started, the
// time of the step being over or the operator holding the wallet. What was kept for a batch (kept) was chosen in the
// step's reading time and is sent after it too, a call of one as a call of several.
func (r *submitRun) send(u []*outgoing, kept bool) bool {
	p := r.p
	for _, o := range u {
		o.batched = len(u) > 1
	}
	if !r.parallel {
		if err := p.send(r.ctx, u); err != nil {
			r.errs = append(r.errs, err)
		}
		clear(p.reads)
		return true
	}
	start := r.read
	if kept && start.Err() != nil {
		start = r.ctx
	}
	select {
	case r.places <- struct{}{}:
	case <-start.Done():
		return false
	}
	if start.Err() != nil || p.held() {
		<-r.places
		return false
	}
	if len(r.out) == 0 {
		r.before, r.measured = p.balance(r.ctx)
	}
	r.out = append(r.out, u)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() { <-r.places }()
		if p.startAll(u) {
			p.call(r.ctx, u)
		}
	}()
	return true
}

// finish waits for the relays under way and records their outcomes.
func (r *submitRun) finish() {
	if len(r.out) == 0 {
		return
	}
	r.wg.Wait()
	clear(r.p.reads) // the relays changed what they tell
	r.errs = append(r.errs, r.p.record(r.ctx, r.out, r.before, r.measured)...)
	r.out = nil
}

func relayError(k id, t cert.Target, err error) error {
	return fmt.Errorf("pipeline: %s %s to %s: %w", k.t.Name(), k.key, t, err)
}

// held says that the operator holds the node wallet: nothing is sent.
func (p *Pipeline) held() bool {
	if p.d.Wallet == nil {
		return false
	}
	_, held := p.d.Wallet.Held()
	return held
}

// settle stores a state that ends the relay at a target, keeping what was paid.
func (p *Pipeline) settle(k id, t cert.Target, rec store.RelayRec, state int, answer string) error {
	rec.State, rec.Answer, rec.RetryAtMs = state, answer, 0
	return p.d.Store.SetRelayState(k.t, k.key, t, rec)
}

// head is the node's last block, 0 when it cannot be read: a relay dated 0 is read again and dated then.
func (p *Pipeline) head(ctx context.Context) int64 {
	if p.d.Head == nil {
		return 0
	}
	h, err := p.d.Head(ctx)
	if err != nil {
		p.log.Warn("pipeline: head", "error", err)
		return 0
	}
	return h
}

// delivered is a certificate that is settled for good at a target: final, or done and confirmed at depth.
func settledFor(rec store.RelayRec) bool {
	return rec.State == store.RelayFinal || rec.State == store.RelayDone && rec.Deep
}

// recheck reads again a certificate recorded done, once the head of that record is deep, or at once when it is at
// or before the last uncertain block. lost is a target that shows none: it is pending again, to be sent again.
func (p *Pipeline) recheck(ctx context.Context, c contracts.Common, k id, t cert.Target,
	rec store.RelayRec) (lost bool, err error) {
	if p.d.Depth == nil || p.rechecks >= maxRechecks {
		return false, nil
	}
	depth := p.d.Depth()
	uncertain := depth.Uncertain()
	dated := rec.Seq > 0 && rec.Seq > uncertain
	if dated && !depth.SafeToSign(rec.Seq) {
		return false, nil
	}
	p.rechecks++
	cd, err := p.certDoneAnew(ctx, c, k, t)
	if err != nil {
		return false, err
	}
	if cd.State == "none" || unpaid(k.t, cd) {
		p.log.Warn("relay read as done is not there, sending again", "type", k.t.Name(), "key", k.key,
			"target", t.String(), "answer", rec.Answer)
		return true, p.d.Store.SetRelayState(k.t, k.key, t,
			store.RelayRec{State: store.RelayPending, Answer: "lost", AtMs: p.nowMs(), Moves: rec.Moves + 1})
	}
	switch {
	case !dated || rec.Unread:
		// the first getter that shows it: the depth counts from this head
		rec.Seq, rec.Unread = p.head(ctx), false
	case cd.State == "stale":
		rec.State = store.RelayFinal
		rec.Answer = cd.State
	default:
		rec.Deep = true
	}
	return false, p.d.Store.SetRelayState(k.t, k.key, t, rec)
}

// unpaid is a Payout whose entry waits for a claim slot: it is delivered and not done.
func unpaid(t cert.Type, cd contracts.CertDone) bool { return t == cert.Payout && cd.Waiting() }

// done settles a certificate by what getCertDone shows; ok is false when it shows none, or a Payout that waits.
func (p *Pipeline) done(ctx context.Context, k id, t cert.Target, rec store.RelayRec, cd contracts.CertDone) (ok bool, err error) {
	switch {
	case cd.State == "none" || unpaid(k.t, cd):
		return false, nil
	}
	// read at the head, whatever the word (stale too): provisional until it is read again at depth
	rec.Seq, rec.Unread, rec.Deep = p.head(ctx), false, false
	if cd.State == "applied" {
		p.applied(k)
	}
	return true, p.settle(k, t, rec, store.RelayDone, cd.State)
}

// submit reads and records what a target shows and decides the relay to make now, nil for none.
func (p *Pipeline) submit(ctx context.Context, k id, e *entry, t cert.Target) (out *outgoing, err error) {
	rec, _, err := p.d.Store.RelayState(k.t, k.key, t)
	if err != nil || settledFor(rec) {
		return nil, err
	}
	c := p.d.Ten().Target(t)
	if c == nil {
		return nil, nil
	}
	if rec.State == store.RelayDone {
		if lost, err := p.recheck(ctx, c, k, t, rec); err != nil || !lost {
			return nil, err
		}
		delete(e.delay, t) // the relayers draw new delays
		delete(e.again, t)
		if rec, _, err = p.d.Store.RelayState(k.t, k.key, t); err != nil {
			return nil, err
		}
	}
	cd, err := p.certDone(ctx, c, k, t)
	if err != nil {
		return nil, err
	}
	if ok, err := p.done(ctx, k, t, rec, cd); ok || err != nil {
		return nil, err
	}
	if k.t == cert.VoteOutcome {
		if gone, err := p.outcomeGone(ctx, c, k, t, rec, e.Fact); gone || err != nil {
			return nil, err
		}
	}
	now := p.nowMs()
	waiting := unpaid(k.t, cd)
	if k.t == cert.Decision {
		if send, err := p.expiry(ctx, c, k, e, t); !send || err != nil {
			return nil, err
		}
	}

	set, ok := p.copySet(ctx, e, t)
	if !ok {
		return nil, nil
	}
	if k.t == cert.Payees && !holdsNode(set.Members, k.key) {
		return nil, p.payeesOfNoMember(ctx, c, k, t, rec, e.NotBefore)
	}
	if k.t == cert.BondClear {
		if gone, err := p.clearGone(ctx, c, k, t, rec); gone || err != nil {
			return nil, err
		}
	}
	if k.t == cert.SignerSet && e.Fact.Fields[0] != strconv.FormatUint(set.Nonce+1, 10) {
		return nil, nil // the copy is not at the nonce before
	}
	sigs := e.of(set.Members)
	need := cert.Need(e.Fact, cert.ThresholdsOf(len(set.Members)))
	if len(sigs) < need {
		return nil, nil
	}
	if k.t == cert.MintOrder { // when a pass first sees T signatures
		meter.First("quorum", k.key, e.Seq)
	}
	signers := mask(sigs)
	// A waiting Payout is relayed only when a claim slot is free, so that nobody pays to ask; when that cannot be
	// read, hourly.
	slotFree := false
	if exchange, ok := c.(contracts.Exchange); waiting && ok {
		used, bound, err := exchange.ClaimSlots(ctx)
		switch {
		case err != nil:
			if rec.RetryAtMs == 0 {
				rec.State, rec.Answer, rec.AtMs = store.RelayPending, cd.State, now
				rec.RetryAtMs = now + waitingAgain.Milliseconds()
				return nil, p.d.Store.SetRelayState(k.t, k.key, t, rec)
			}
		case used >= bound:
			delete(e.again, t)
			return nil, nil
		default:
			// a free slot ends the hourly wait, not the back-off of a refusal or of an unknown outcome
			slotFree = rec.State == store.RelayPending && rec.Refusals == 0
		}
	}
	// A shortfall stops the strict debit channel: the range goes again only once a voidShortfall applied, which is
	// the one change that lets Token take it, never by time or by new signatures.
	stopped := false
	if k.t == cert.ExchangeDebits && rec.State == store.RelayPending && strings.HasPrefix(rec.Answer, answerShortfall) {
		ids, err := p.voided(ctx)
		if err != nil {
			return nil, err
		}
		_, before, _ := strings.Cut(rec.Answer, "; voided ")
		from, _ := strconv.ParseUint(e.Fact.Fields[0], 10, 64)
		// and once a day: the bug may have been repaired without one
		daily := ids == before && now-rec.AtMs >= shortfallAgain.Milliseconds() && p.turn(set.Members, from, now)
		if ids == before && !daily {
			delete(e.delay, t) // once it goes again, the relayers draw new delays
			return nil, nil
		}
		stopped = true
	}
	if rec.RetryAtMs > now && !slotFree && !stopped {
		// sooner than the back-off only when something checked has changed: a new signature or a new set
		changed := signers&^rec.Signers != 0 || set.Nonce != rec.CopyNonce
		if !(changed && rec.State == store.RelayPending && rec.Refusals > 0) {
			return nil, nil
		}
	}
	if e.NotBefore > 0 {
		at, err := c.Time(ctx)
		if err != nil || at < e.NotBefore {
			return nil, err
		}
		if epochFact(k.t) && at >= e.NotBefore+epochMs {
			return nil, p.tooLate(k, t, e.NotBefore)
		}
	}
	delays := e.delay
	if waiting {
		delays = e.again
	}
	// The turns start when the target can take the certificate, not when it was signed (stress S3-1): what waits in
	// a queue (a strict channel behind its next id, an order outside Token's window, a pause) would else have all
	// its turns behind it when its time comes, and every relayer would send it at the same moment, all but one
	// refused and paid.
	if !p.held() {
		if ready, err := p.ready(ctx, e.Fact, t); !ready || err != nil {
			delete(delays, t)
			return nil, err
		}
	}
	due, chosen := delays[t]
	switch {
	case p.chain.on && k.t == cert.Burn && idOf(k)/turnRun == (p.chain.next-1)/turnRun:
		due = now // it goes in the call of the burn before it, whose turn this is
	case chosen:
	default:
		due = now + p.wait(set.Members, k, t, rec.Refusals+rec.Moves).Milliseconds()
		delays[t] = due
	}
	if now < due {
		return nil, nil
	}
	if k.t == cert.Decision {
		// looked for only now: it reads every recorded certificate
		later, _, err := p.subject(ctx, c, e.Fact, false)
		if err != nil {
			return nil, err
		}
		if later {
			rec.AtMs = now
			return nil, p.settle(k, t, rec, store.RelayFinal, "superseded")
		}
	}
	if p.held() { // before the reads of ready, some of which are paid
		return nil, nil
	}
	if ready, err := p.ready(ctx, e.Fact, t); !ready || err != nil {
		return nil, err
	}
	// a mint goes with every signature collected: each counts for participation at once and needs no report
	if k.t != cert.Mint && !raisedBar(e.Fact, t) {
		sigs = sigs[:need]
	}
	signed := cert.Signed{Fact: e.Fact}
	for _, s := range sigs {
		signed.Sigs = append(signed.Sigs, s.sig)
	}
	delete(e.again, t)
	return &outgoing{c: c, k: k, t: t, signed: signed, old: rec, signers: signers, nonce: set.Nonce, need: need}, nil
}

// ready checks, before a paid call that would be refused, Mint's mismatch, the strict channels' next id, Token's window
// and Token's pause (Decision 36).
//
// Inside a SubmitStep a value read for one certificate serves the others for readyFresh, and until a relay of the step
// has ended: a queue of hundreds asks Token's window and pause (which can be a paid read) once, not once each. A value
// that old can only hold a certificate back for a moment, or let through one that a pause begun in those seconds
// refuses.
func (p *Pipeline) ready(ctx context.Context, f cert.Fact, t cert.Target) (bool, error) {
	ten := p.d.Ten()
	n, _ := strconv.ParseUint(f.Fields[0], 10, 64)
	switch {
	case f.Type == cert.Mint && ten.Mint != nil:
		return p.mintTakes(ctx, ten.Mint, n)
	case f.Type == cert.Burn && ten.Custody != nil:
		next, err := kept(p, "withdrawal", func() (uint64, error) { return ten.Custody.NextWithdrawalID(ctx) })
		return err == nil && (next == n || p.chain.on && n == p.chain.next && n > next), err
	case f.Type == cert.ExchangeDebits && ten.Token != nil:
		d, err := kept(p, "debits", func() (contracts.DebitsState, error) { return ten.Token.Debits(ctx) })
		if err != nil || d.Next != n {
			return false, err
		}
		pause, err := kept(p, "pause", func() (contracts.PauseState, error) { return ten.Token.Pause(ctx) })
		return err == nil && pause.Kind != 2, err
	case f.Type == cert.MintOrder && ten.Token != nil:
		w, err := kept(p, "orders", func() (contracts.Window, error) { return ten.Token.OrdersApplied(ctx) })
		if err != nil || n >= w.MintedBelow+mintWindow {
			return false, err
		}
		pause, err := kept(p, "pause", func() (contracts.PauseState, error) { return ten.Token.Pause(ctx) })
		return err == nil && pause.Kind == 0, err
	}
	return true, nil
}

// mintTakes reports that Mint takes a mint of id now: it is in no mismatch, the id is in its window and not one a
// block keeps out. All are plain getters.
func (p *Pipeline) mintTakes(ctx context.Context, m contracts.Mint, n uint64) (bool, error) {
	open, err := kept(p, "mismatch", func() (bool, error) {
		_, open, err := m.Mismatch(ctx) // Mint refuses every mint meanwhile
		return open, err
	})
	if err != nil || open {
		return false, err
	}
	below, err := kept(p, "mintedBelow", func() (uint64, error) { return m.MintedBelow(ctx) })
	if err != nil || n >= below+mintWindow {
		return false, err
	}
	next, err := kept(p, "vaultView", func() (uint64, error) {
		v, _, err := m.VaultView(ctx)
		if errors.Is(err, contracts.ErrNoRecord) { // before the first view Mint's nextDepositId is 0
			err = nil
		}
		return v.NextDepositID, err
	})
	if err != nil || n >= next+mintAhead {
		return false, err
	}
	state, err := kept(p, "mintState", func() (contracts.MintState, error) {
		raw, err := m.StateRaw(ctx)
		if err != nil {
			return contracts.MintState{}, err
		}
		return contracts.ParseMintState(raw)
	})
	return err == nil && !(state.Blocked && state.BlockDepositLimit != nil && n >= *state.BlockDepositLimit), err
}

// readyFresh is how long a SubmitStep relies on a value it read for ready.
const readyFresh = 5 * time.Second

type keptRead struct {
	v  any
	at time.Time
}

// kept is read's value, from this SubmitStep's reads when one is fresh; outside a step it is always read.
func kept[T any](p *Pipeline, name string, read func() (T, error)) (T, error) {
	if k, ok := p.reads[name]; ok && time.Since(k.at) < readyFresh {
		return k.v.(T), nil
	}
	v, err := read()
	if err == nil && p.reads != nil {
		p.reads[name] = keptRead{v, time.Now()}
	}
	return v, err
}

// epochFact is a certificate Rewards takes only during the epoch after its own, which its NotBefore starts.
func epochFact(t cert.Type) bool { return t == cert.Payees || t == cert.Participation }

// tooLate drops an epoch's certificate whose epoch has moved on: Rewards would refuse it for good.
func (p *Pipeline) tooLate(k id, t cert.Target, notBefore int64) error {
	p.log.Error("alarm "+AlarmEpochExpired, "type", k.t.Name(), "key", k.key, "target", t.String())
	p.miss(k.t, notBefore)
	return p.settle(k, t, store.RelayRec{AtMs: p.nowMs()}, store.RelayFinal, answerExpired)
}

// answerNoMember is the state of a Payees whose member is not in Rewards' copy.
const answerNoMember = "not a member"

// holdsNode says whether members hold the node wallet of a Payees key, epoch:nodeWallet.
func holdsNode(members []cert.Member, key string) bool {
	_, node, _ := strings.Cut(key, ":")
	return slices.ContainsFunc(members, func(m cert.Member) bool { return base58.Encode(m.NodeWallet[:]) == node })
}

// payeesOfNoMember holds back a Payees that Rewards refuses (`not relayer`) for as long as its node wallet is no
// member of its copy, typically one that left before its epoch ended: each try would cost a fee. Nobody's share hangs
// on it, since the close splits the pot among the members of the copy only. It goes out if the wallet is a member
// again, and ends without an alarm when its epoch has moved on: nothing was missed.
func (p *Pipeline) payeesOfNoMember(ctx context.Context, c contracts.Common, k id, t cert.Target, rec store.RelayRec,
	notBefore int64) error {
	if notBefore > 0 {
		at, err := c.Time(ctx)
		if err != nil {
			return err
		}
		if at >= notBefore+epochMs {
			return p.settle(k, t, store.RelayRec{AtMs: p.nowMs()}, store.RelayFinal, answerNoMember)
		}
	}
	if rec.Answer == answerNoMember {
		return nil
	}
	p.log.Warn("not relayed: not a member of Rewards' copy", "type", k.t.Name(), "key", k.key, "target", t.String())
	rec.State, rec.Answer, rec.AtMs, rec.Refusals, rec.RetryAtMs = store.RelayPending, answerNoMember, p.nowMs(), 0, 0
	return p.d.Store.SetRelayState(k.t, k.key, t, rec)
}

func (p *Pipeline) miss(t cert.Type, notBefore int64) { p.missed[t] = max(p.missed[t], notBefore) }

// applied ends the alarm of a missed epoch once a later one's certificate of the type is in.
func (p *Pipeline) applied(k id) {
	if e := p.q[k]; e != nil && epochFact(k.t) && e.NotBefore > p.missed[k.t] {
		delete(p.missed, k.t)
	}
}

// answerExpired is the stored answer of a decision dropped as too old.
const answerExpired = "expired"

// expiry reports whether a Decision may still be sent to t by its age: past 14 days it goes only to a target that has
// seen the subject, and a bond or reserve one not at all; otherwise it is dropped with the alarm decision-expired. A
// later seq of its (kind, key) applied there makes an expired one superseded.
func (p *Pipeline) expiry(ctx context.Context, c contracts.Common, k id, e *entry, t cert.Target) (bool, error) {
	at, err := c.Time(ctx)
	if err != nil {
		return false, err
	}
	executed, _ := strconv.ParseInt(e.Fact.Fields[5], 10, 64)
	if at < executed+decisionExpiryMs || t == cert.TargetRegistry && e.Fact.Fields[1] == kindBlock {
		return true, nil
	}
	later, earlier, err := p.subject(ctx, c, e.Fact, true)
	if err != nil {
		return false, err
	}
	gone := store.RelayRec{AtMs: p.nowMs()}
	switch {
	case later:
		return false, p.settle(k, t, gone, store.RelayFinal, "superseded")
	case earlier && !raisedBar(e.Fact, t):
		return true, nil
	}
	p.log.Error("alarm "+AlarmDecisionExpired, "key", k.key, "target", t.String())
	p.expired[k] = subjectOf(e.Fact)
	return false, p.settle(k, t, gone, store.RelayFinal, answerExpired)
}

// decisions are the Decisions this relayer signed and those Gov shows.
func (p *Pipeline) decisions(ctx context.Context) ([]cert.Fact, error) {
	if !p.decidedRead {
		recs, err := p.d.Store.CertsSince(0)
		if err != nil {
			return nil, err
		}
		if err := p.keepDecided(recs); err != nil {
			return nil, err
		}
	}
	out := make([]cert.Fact, 0, len(p.decided))
	for _, f := range p.decided {
		out = append(out, f)
	}
	if p.d.Decisions != nil {
		gov, err := p.d.Decisions(ctx)
		if err != nil {
			return nil, err
		}
		out = append(out, gov...)
	}
	return out, nil
}

// subject looks, among the known decisions, for one of the same kind and key that the target has taken: later (a
// higher seq) and, when asked, earlier.
func (p *Pipeline) subject(ctx context.Context, c contracts.Common, f cert.Fact, wantEarlier bool) (later, earlier bool,
	err error) {
	all, err := p.decisions(ctx)
	if err != nil {
		return false, false, err
	}
	mine := subjectOf(f)
	for _, g := range all {
		if g.Type != cert.Decision {
			continue
		}
		s := subjectOf(g)
		if s.subject != mine.subject || s.seq == mine.seq || s.seq < mine.seq && !wantEarlier {
			continue
		}
		cd, err := c.CertDone(ctx, cert.Decision, g.Key())
		if err != nil {
			return false, false, err
		}
		taken := cd.State == "applied" || cd.State == "pending" || cd.State == "late" || cd.State == "received"
		later, earlier = later || taken && s.seq > mine.seq, earlier || taken && s.seq < mine.seq
	}
	return later, earlier, nil
}

func (p *Pipeline) balance(ctx context.Context) (units.CS, bool) {
	if p.d.Balance == nil {
		return 0, false
	}
	v, err := p.d.Balance(ctx)
	return v, err == nil
}

// send makes one call and records the outcome of each certificate it carries.
func (p *Pipeline) send(ctx context.Context, u []*outgoing) error {
	var before units.CS
	measured := false
	if p.startAll(u) {
		before, measured = p.balance(ctx)
		p.call(ctx, u)
	}
	return errors.Join(p.record(ctx, [][]*outgoing{u}, before, measured)...)
}

// startAll stores the state of every certificate of a call before it is made. When one cannot be stored the call is not
// made, and those stored are put back by record.
func (p *Pipeline) startAll(u []*outgoing) bool {
	for _, o := range u {
		if err := p.start(o); err != nil {
			for _, x := range u {
				x.err = err
			}
			return false
		}
	}
	return true
}

// start stores the state before the call, with the back-off a refusal would give, so that a crash or an unknown
// outcome does not send again at once.
func (p *Pipeline) start(o *outgoing) error {
	now := p.nowMs()
	wait := backOff(o.old.Refusals + 1)
	if raisedBar(o.signed.Fact, o.t) {
		wait = barAgain
	}
	if hourly(o.signed.Fact) {
		wait = time.Hour
	}
	rec := store.RelayRec{State: store.RelaySent, Answer: o.old.Answer, AtMs: now, Refusals: o.old.Refusals,
		RetryAtMs: now + wait.Milliseconds(), Signers: o.signers, CopyNonce: o.nonce, Moves: o.old.Moves, Alone: o.old.Alone}
	if err := p.d.Store.SetRelayState(o.k.t, o.k.key, o.t, rec); err != nil {
		return err
	}
	o.rec, o.begun = rec, true
	if o.k.t == cert.MintOrder {
		meter.Event("sent", o.k.key, int64(len(o.signed.Sigs)))
	}
	return nil
}

// call makes the relay. Its subject keeps the certificate to one inner id while an earlier call may still land.
func (p *Pipeline) call(ctx context.Context, u []*outgoing) {
	if len(u) > 1 {
		p.callMany(ctx, u)
		return
	}
	o := u[0]
	ctx = credits.WithSubject(ctx, o.k.t.Name()+"|"+o.k.key+"|"+o.t.String())
	if m, ok := o.c.(contracts.Mint); ok && o.k.t == cert.Mint {
		if o.err = m.Mint(ctx, o.signed.Fact, o.signed.Sigs); o.err == nil {
			o.result = contracts.RelayResult{Answer: "applied"}
		}
	} else {
		o.result, o.err = o.c.Relay(ctx, o.signed)
	}
	o.handed = o.err == nil || errors.Is(o.err, contracts.ErrRefused) || outcomeUnknown(o.err)
}

// finish records the outcome of a relay that was made.
func (p *Pipeline) finish(ctx context.Context, o *outgoing) error {
	c, k, t, s, old, rec, result, err := o.c, o.k, o.t, o.signed, o.old, o.rec, o.result, o.err
	now := rec.AtMs
	set := func(state int, answer string) error {
		rec.State, rec.Answer = state, answer
		return p.d.Store.SetRelayState(k.t, k.key, t, rec)
	}
	switch {
	case o.batched && err == nil:
		return p.answered(ctx, o)
	case o.batched && errors.Is(err, contracts.ErrRefused):
		return p.failedAsAWhole(o)
	case errors.Is(err, contracts.ErrRefused):
		return p.refused(ctx, c, k, t, s.Fact, rec, err)
	case outcomeUnknown(err):
		// stays Sent: getCertDone is read before anything is sent again, and not before the back-off
		return errors.Join(err, set(store.RelaySent, "unknown"))
	case err != nil:
		// nothing was sent
		rec.RetryAtMs = old.RetryAtMs
		return errors.Join(err, set(store.RelayPending, old.Answer))
	case result.Final():
		if result.Answer == "applied" {
			p.applied(k)
		}
		rec.RetryAtMs = 0
		return set(store.RelayFinal, result.Answer)
	case result.Waiting() && k.t == cert.Payout:
		rec.Refusals, rec.RetryAtMs = 0, now+waitingAgain.Milliseconds()
		return set(store.RelayPending, result.Answer)
	case result.Delivered():
		p.applied(k)
		// the answer of a call whose block may still be replaced
		rec.Refusals, rec.RetryAtMs = 0, 0
		rec.Seq, rec.Unread = p.head(ctx), true
		return set(store.RelayDone, result.Answer)
	case batched(k.t, t) && result.Answer == "limit" && result.Detail == "":
		rec.RetryAtMs = 0 // beyond the window: no refusal, it goes when ready finds it inside
		return set(store.RelayPending, result.Answer)
	}
	// limit: a returned answer that paid and changed nothing to be relayed
	rec.Refusals++
	p.redraw(k, t)
	answer := result.Answer
	if result.Detail != "" {
		answer += ": " + result.Detail
	}
	if strings.HasPrefix(answer, answerShortfall) {
		ids, err := p.voided(ctx)
		if err != nil {
			p.log.Warn("shortfalls not read", "error", err)
		} else if ids != "" {
			answer += "; voided " + ids
		}
	}
	p.log.Error("alarm "+AlarmRelayRefused+k.t.Name(), "key", k.key, "target", t.String(), "answer", answer)
	return set(store.RelayPending, answer)
}

// redraw lets the turns of a certificate at a target be taken again.
func (p *Pipeline) redraw(k id, t cert.Target) {
	if e := p.q[k]; e != nil {
		delete(e.delay, t)
		delete(e.again, t)
	}
}

// refused is a call that had no effect: getCertDone says whether a peer was first; otherwise the item waits.
func (p *Pipeline) refused(ctx context.Context, c contracts.Common, k id, t cert.Target, f cert.Fact,
	rec store.RelayRec, cause error) error {
	// the fee is kept whatever happens next; the state is still Sent with its back-off
	if err := p.d.Store.SetRelayState(k.t, k.key, t, rec); err != nil {
		return err
	}
	cd, err := c.CertDone(ctx, k.t, k.key)
	if err != nil {
		return err
	}
	if ok, err := p.done(ctx, k, t, rec, cd); ok || err != nil {
		return err
	}
	if k.t == cert.Decision {
		later, _, err := p.subject(ctx, c, f, false)
		if err != nil {
			return err
		}
		if later {
			return p.settle(k, t, rec, store.RelayFinal, "superseded")
		}
	}
	rec.Refusals++
	rec.Alone = batched(k.t, t) // it was sent by itself
	p.redraw(k, t)
	if !raisedBar(f, t) {
		rec.RetryAtMs = rec.AtMs + backOff(rec.Refusals).Milliseconds()
		if hourly(f) {
			rec.RetryAtMs = rec.AtMs + time.Hour.Milliseconds()
		}
	}
	rec.State, rec.Answer = store.RelayPending, "refused"
	var ce *contracts.CallError
	if errors.As(cause, &ce) && ce.Message != "" {
		rec.Answer = ce.Message
	}
	if alarming(rec) {
		p.log.Error("alarm "+AlarmRelayRefused+k.t.Name(), "key", k.key, "target", t.String(),
			"refusals", rec.Refusals, "answer", rec.Answer, "getCertDone", cd.State, "copyNonce", rec.CopyNonce,
			"signers", strconv.FormatUint(rec.Signers, 2))
	}
	return p.d.Store.SetRelayState(k.t, k.key, t, rec)
}
