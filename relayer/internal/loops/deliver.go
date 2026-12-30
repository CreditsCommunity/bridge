package loops

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	// minDelivery is the smallest claim Exchange emits: 0.001 CS.
	minDelivery = units.CS(1000)
	// worthDelivery is the claim from which a delivery, about 0.02 CS, is made at once: 0.1 CS.
	worthDelivery = units.CS(100_000)
	// settleMs is how long such a claim is left alone first, so that the credits of one batch give one delivery and a
	// wallet that collects by itself is not raced (spec 7.6). A depositor's claim does not wait for it.
	settleMs = 60_000
	// sweepAfterMs is how long a smaller claim is untouched before anybody's relayer delivers it (spec 7.6).
	sweepAfterMs = 30 * 24 * 3_600_000
	// Exchange takes a new claim of a buy or conversion only below 768 claims. From pressureFrom up, claims below
	// worthDelivery are delivered without waiting 30 days until the table is below it again; one younger than
	// pressureAgeMs is left to its owner, up to urgentFrom claims (spec 7.6). Both are low enough that a table at rest and a wave of 600 new
	// claims stay below 768.
	pressureFrom  = 128
	urgentFrom    = 256
	pressureAgeMs = 10 * 60 * 1000
	// deliveriesPerStep bounds the deliverCs calls of one DeliverStep.
	deliveriesPerStep = 16
	claimPage         = 100
	claimPages        = 20
	deliveryReport    = "deliveries"
	// The parts of a DeliverStep, by the time from its start after which each takes on no further claim. While there is
	// anything else to do the sends for the depositors end at dueSendsBy; the looks at the other depositors end at
	// looksBy and the sweep at stepBudget, so that none takes another's time. What is under way has the rest of
	// StepLimit. Each part takes on its first claim whatever the time: the reading of the claims alone, or a slow
	// send before it, must not leave a part without any progress, step after step.
	dueSendsBy = StepLimit / 2
	looksBy    = StepLimit * 3 / 5
)

// Delivery is one claim to deliver: not before a time, and how often it was refused.
type Delivery struct {
	// Credit is the conversion credit a depositor waits for.
	Credit uint64 `json:",omitempty"`
	// UntouchedMs is the claim's own time: a change makes it another claim. Of a depositor it is that of the claim last
	// sent, and the wait after that send ends with the change.
	UntouchedMs int64 `json:",omitempty"`
	NotBeforeMs int64
	Refusals    int `json:",omitempty"`
}

// Deliveries are claims to deliver by the wallet (base58) they are of.
type Deliveries map[string]Delivery

type deliveryBook struct {
	Depositors, Swept Deliveries
	changed           bool
}

func (b *deliveryBook) of(swept bool) Deliveries {
	if swept {
		return b.Swept
	}
	return b.Depositors
}

// queue notes the depositor of a conversion. None is turned away: a depositor left out would wait for the sweep, 30
// days if its claim is below worthDelivery. The queue stays small by what Exchange holds: a wallet with a claim is one of
// at most 1,024, a credit not applied yet is within the window of 256 that CreditStep signs, and any other entry is
// dropped when it is looked at.
func (b *deliveryBook) queue(wallet [32]byte, credit uint64) {
	k := base58.Encode(wallet[:])
	cur, ok := b.Depositors[k]
	// the same credit again, as while it cannot be signed, keeps its turn
	if ok && cur.Credit == credit {
		return
	}
	b.Depositors[k] = Delivery{Credit: credit}
	b.changed = true
}

func (e *Env) deliveries() (*deliveryBook, error) {
	b := &deliveryBook{}
	raw, ok, err := e.Store.Report(deliveryReport)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	if ok {
		if err := json.Unmarshal(raw, b); err != nil {
			return nil, fmt.Errorf("loops: deliveries: %w", errors.Join(store.ErrCorrupt, err))
		}
	}
	if b.Depositors == nil {
		b.Depositors = Deliveries{}
	}
	if b.Swept == nil {
		b.Swept = Deliveries{}
	}
	return b, nil
}

// deliveriesMu guards the report of the deliveries. CreditStep adds depositors to it, and DeliverStep, which runs on
// past its cycle, writes and deletes beside the CreditStep of the next one. No network call is made under it.
var deliveriesMu sync.Mutex

// changeDeliveries reads the book, lets change write the caller's own keys and saves it.
func (e *Env) changeDeliveries(change func(*deliveryBook)) error {
	deliveriesMu.Lock()
	defer deliveriesMu.Unlock()
	b, err := e.deliveries()
	if err != nil {
		return err
	}
	change(b)
	return e.saveDeliveries(b)
}

func (e *Env) saveDeliveries(b *deliveryBook) error {
	if !b.changed {
		return nil
	}
	raw, err := json.Marshal(b)
	if err == nil {
		err = e.Store.PutReport(deliveryReport, raw)
	}
	if err != nil {
		return fmt.Errorf("loops: deliveries: %w", err)
	}
	b.changed = false
	return nil
}

// deliverRun is one DeliverStep.
type deliverRun struct {
	// book is the deliveries as read at the start, with the step's own changes; changes are those not yet stored
	book    *deliveryBook
	changes []func(*deliveryBook)
	sent    map[string]bool
	start   time.Time
}

// late says that the step is past by, from its start.
func (e *Env) late(r *deliverRun, by time.Duration) bool { return e.Clock.Now().Sub(r.start) >= by }

// change notes d for the key k, nil to delete it. An entry that CreditStep has meanwhile queued again, for a later
// credit, is left as it is.
func (r *deliverRun) change(swept bool, k string, d *Delivery) {
	credit := r.book.of(swept)[k].Credit
	if d != nil {
		credit = d.Credit
	}
	apply := func(b *deliveryBook) {
		q := b.of(swept)
		if cur, ok := q[k]; ok && cur.Credit != credit {
			return
		}
		if d != nil {
			q[k] = *d
		} else {
			delete(q, k)
		}
		b.changed = true
	}
	apply(r.book)
	r.changes = append(r.changes, apply)
}

func (r *deliverRun) set(swept bool, k string, d Delivery) { r.change(swept, k, &d) }

func (r *deliverRun) drop(swept bool, k string) { r.change(swept, k, nil) }

// storeDeliveries writes the step's changes into the book.
func (e *Env) storeDeliveries(r *deliverRun) error {
	if len(r.changes) == 0 {
		return nil
	}
	err := e.changeDeliveries(func(b *deliveryBook) {
		for _, f := range r.changes {
			f(b)
		}
	})
	if err == nil {
		r.changes = nil
	}
	return err
}

// DeliverStep calls deliverCs, at most 16 times a cycle, for the depositors whose conversion was applied, then for the
// other claims of 0.1 CS or more left alone for a minute and the smaller ones untouched for 30 days, and from 128 claims
// up for younger ones too, the oldest first (spec 7.3 step 6, 7.6). Of those whose turn here has come, the longest due go first. A refused delivery backs off and
// leaves its place to the next one.
func DeliverStep(ctx context.Context, e *Env) error {
	if e.Ten.Exchange == nil || e.View.NowMs == 0 {
		return nil
	}
	start := e.Clock.Now()
	claims, err := e.claims(ctx)
	if err != nil {
		return err
	}
	deliveriesMu.Lock()
	book, err := e.deliveries()
	deliveriesMu.Unlock()
	if err != nil {
		return err
	}
	run := &deliverRun{book: book, sent: map[string]bool{}, start: start}
	err = e.deliverDepositors(ctx, run, claims)
	if err == nil {
		err = e.sweep(ctx, run, claims)
	}
	return errors.Join(err, e.storeDeliveries(run))
}

func (e *Env) claims(ctx context.Context) (map[string]contracts.Claim, error) {
	out := map[string]contracts.Claim{}
	for page := range claimPages {
		l, err := e.Ten.Exchange.Claims(ctx, page*claimPage, claimPage)
		if err != nil {
			return nil, fmt.Errorf("loops: claims: %w", err)
		}
		for _, c := range l {
			out[base58.Encode(c.Wallet[:])] = c
		}
		if len(l) < claimPage {
			break
		}
	}
	return out, nil
}

// deliverDepositors sends for the depositors whose turn has come, reading and sending one after the other, then looks
// at those that have no turn yet and at those whose claim is gone. What it learns is stored also when the step is cut.
func (e *Env) deliverDepositors(ctx context.Context, run *deliverRun, claims map[string]contracts.Claim) error {
	q := run.book.Depositors
	var due, fresh, gone []string
	for k, d := range q {
		c, ok := claims[k]
		switch {
		case d.NotBeforeMs == 0:
			fresh = append(fresh, k)
		case !ok || c.CS < minDelivery:
			gone = append(gone, k)
		case d.UntouchedMs != 0 && d.UntouchedMs != c.UntouchedSinceMs:
			// another claim than the one sent or refused: it does not wait for that one, and draws a turn
			run.set(false, k, Delivery{Credit: d.Credit, NotBeforeMs: e.turnAt(k, uint64(c.UntouchedSinceMs))})
		case e.View.NowMs >= d.NotBeforeMs:
			due = append(due, k)
		}
	}
	slices.Sort(due)
	slices.Sort(gone)
	longestDue(due, q)
	// by credit, so that one reading of getCertsDone serves many
	slices.SortFunc(fresh, func(a, b string) int { return cmp.Or(cmp.Compare(q[a].Credit, q[b].Credit), cmp.Compare(a, b)) })

	sendsBy := stepBudget
	if len(fresh)+len(gone)+len(e.sweepDue(run, claims)) > 0 {
		sendsBy = dueSendsBy
	}
	for i, k := range due {
		if len(run.sent) >= deliveriesPerStep || i > 0 && e.late(run, sendsBy) {
			break
		}
		if err := e.send(ctx, run, false, k, q[k], claims[k]); err != nil {
			return err
		}
	}
	// a send begun just in time may end past looksBy: the looks keep the time between the two all the same
	looks := max(looksBy, min(e.Clock.Now().Sub(run.start)+looksBy-dueSendsBy, stepBudget))
	done := donePagesOf(e.Ten.Exchange, cert.ExchangeCredit)
	for i, k := range fresh {
		if i > 0 && e.late(run, looks) {
			break
		}
		if err := e.lookAt(ctx, run, done, k, claims); err != nil {
			return err
		}
	}
	for i, k := range gone {
		if i > 0 && e.late(run, looks) {
			break
		}
		if err := e.dropTaken(ctx, run, k); err != nil {
			return err
		}
	}
	return nil
}

// dropTaken drops the depositor k if its wallet has no claim to deliver.
func (e *Env) dropTaken(ctx context.Context, run *deliverRun, k string) error {
	wallet, err := base58.Decode(k)
	if err != nil || len(wallet) != 32 {
		return fmt.Errorf("loops: depositor %q", k)
	}
	held, err := e.Ten.Exchange.CsClaimable(ctx, [32]byte(wallet))
	if err != nil {
		return fmt.Errorf("loops: claim of %s: %w", k, err)
	}
	if held < minDelivery {
		run.drop(false, k)
	}
	return nil
}

// lookAt is the first look at a depositor: once its credit is applied it gets its turn, or is dropped.
func (e *Env) lookAt(ctx context.Context, run *deliverRun, done *donePages, k string,
	claims map[string]contracts.Claim) error {
	d := run.book.Depositors[k]
	cd, err := done.done(ctx, d.Credit)
	if err != nil {
		return fmt.Errorf("loops: credit %d: %w", d.Credit, err)
	}
	if cd.State == "none" {
		return nil
	}
	if c, ok := claims[k]; !ok || c.CS < minDelivery {
		// the claims were read before the credit's state: it may have been applied in between (review night N-1)
		return e.dropTaken(ctx, run, k)
	}
	d.NotBeforeMs = e.turnAt(k, d.Credit)
	run.set(false, k, d)
	return nil
}

// longestDue puts first the claims whose turn here came first: those this relayer is the first for, then those it is
// the second for and so on, and before those the ones of a relayer that did not send them in time. A send is not to
// be read before it is sealed, so relayers that went through the due claims in one order would pay for each other's.
func longestDue(keys []string, q Deliveries) {
	slices.SortStableFunc(keys, func(a, b string) int { return cmp.Compare(q[a].NotBeforeMs, q[b].NotBeforeMs) })
}

// ownDue says that the claim c is due without pressure: worth a delivery and left alone for a minute, or untouched for
// 30 days.
func (e *Env) ownDue(c contracts.Claim) bool {
	return c.CS >= worthDelivery && c.UntouchedSinceMs <= e.View.NowMs-settleMs ||
		c.UntouchedSinceMs <= e.View.NowMs-sweepAfterMs
}

// sweepDue are the claims the sweep may deliver now: those due by themselves, and under pressure younger ones.
func (e *Env) sweepDue(run *deliverRun, claims map[string]contracts.Claim) []string {
	pressed, minAge := len(claims) >= pressureFrom, int64(pressureAgeMs)
	if len(claims) >= urgentFrom {
		minAge = 0
	}
	var due []string
	for k, c := range claims {
		if c.CS < minDelivery {
			continue
		}
		// a queued depositor's claim goes by its own turn
		// one whose credit is not applied yet does not keep out what is worth a delivery by itself
		d, queued := run.book.Depositors[k]
		queued = queued && (d.NotBeforeMs != 0 || !e.ownDue(c))
		old := c.UntouchedSinceMs <= e.View.NowMs-sweepAfterMs
		if old || !queued && (e.ownDue(c) ||
			pressed && (minAge == 0 || c.UntouchedSinceMs <= e.View.NowMs-minAge)) {
			due = append(due, k)
		}
	}
	return due
}

// sweep delivers the claims of nobody in the queue of depositors: those due by themselves (ownDue) and, while the table
// holds pressureFrom or more, as many others as are over that. A claim has a turn only while it is one of these, or
// backs off.
func (e *Env) sweep(ctx context.Context, run *deliverRun, claims map[string]contracts.Claim) error {
	due := e.sweepDue(run, claims)
	q := run.book.Swept
	refusals := func(k string) int {
		if d := q[k]; d.UntouchedMs == claims[k].UntouchedSinceMs {
			return d.Refusals
		}
		return 0
	}
	for k, d := range q {
		if c, ok := claims[k]; !ok || c.UntouchedSinceMs != d.UntouchedMs || c.CS < minDelivery {
			run.drop(true, k)
		}
	}
	// the oldest first, the refused after those never tried
	slices.SortFunc(due, func(a, b string) int {
		x, y := claims[a], claims[b]
		return cmp.Or(cmp.Compare(refusals(a), refusals(b)), cmp.Compare(x.UntouchedSinceMs, y.UntouchedSinceMs),
			bytes.Compare(x.Wallet[:], y.Wallet[:]))
	})
	// the claims of this step: every one due by itself, and of the others only as many as bring the table below
	// pressureFrom. One that backs off sorts behind all that were never tried, so it takes none of their places
	over, taken := len(claims)-len(run.sent)-pressureFrom+1, 0
	var front []string
	wanted := map[string]bool{}
	for _, k := range due {
		if !e.ownDue(claims[k]) && taken >= over {
			continue
		}
		taken++
		front, wanted[k] = append(front, k), true
	}
	// a turn drawn and not used is not kept: long due at all the relayers at once, it would be no turn
	for k, d := range q {
		if d.Refusals == 0 && !wanted[k] {
			run.drop(true, k)
		}
	}
	for _, k := range front {
		if _, ok := q[k]; !ok {
			run.set(true, k, Delivery{UntouchedMs: claims[k].UntouchedSinceMs,
				NotBeforeMs: e.turnAt(k, uint64(claims[k].UntouchedSinceMs))})
		}
	}
	longestDue(front, q)
	slices.SortStableFunc(front, func(a, b string) int { return cmp.Compare(refusals(a), refusals(b)) })
	tried := false
	for _, k := range front {
		if len(run.sent) >= deliveriesPerStep || tried && e.late(run, stepBudget) {
			break
		}
		if d := q[k]; e.View.NowMs >= d.NotBeforeMs && !run.sent[k] {
			tried = true
			if err := e.send(ctx, run, true, k, d, claims[k]); err != nil {
				return err
			}
		}
	}
	return nil
}

// turnAt is when this relayer's turn comes to deliver the claim of the wallet k that of names: the credit awaited, or
// the time the claim is untouched since (spec 7.10). The relayers take turns so that one pays for it and not all; none
// relies on another, and each reads the claim again before it sends. The step that draws the turn sends nothing.
func (e *Env) turnAt(k string, of uint64) int64 {
	wait := pipeline.DeliveryWait(e.View.Copies[cert.TargetExchange].Members, e.Self.Signer,
		k+":"+strconv.FormatUint(of, 10), e.Cfg.Credits.SubmitTurn.Duration, e.Rand)
	return e.View.NowMs + 1 + wait.Milliseconds()
}

// deliverBackOff is the wait after the n-th refusal (Decision 36).
func deliverBackOff(n int) time.Duration {
	switch {
	case n <= 1:
		return 10 * time.Minute
	case n == 2:
		return time.Hour
	}
	return 24 * time.Hour
}

// send reads the claim of c's wallet again and delivers it, if it is still there.
func (e *Env) send(ctx context.Context, run *deliverRun, swept bool, k string, d Delivery, c contracts.Claim) error {
	held, err := e.Ten.Exchange.CsClaimable(ctx, c.Wallet)
	if err != nil {
		return fmt.Errorf("loops: claim of %s: %w", k, err)
	}
	if held < minDelivery {
		run.drop(swept, k)
		return nil
	}
	intent := "deliver/" + k + "/" + strconv.FormatInt(c.UntouchedSinceMs, 10)
	if _, err := e.Store.Intent(intent, sha256.Sum256([]byte(intent)), e.View.NowMs); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	// stored before the call with the wait of one more refusal, so that neither a crash nor a state that is a block
	// late pays twice
	before := d
	d.UntouchedMs = c.UntouchedSinceMs
	d.NotBeforeMs = e.View.NowMs + deliverBackOff(d.Refusals+1).Milliseconds()
	run.set(swept, k, d)
	run.sent[k] = true
	if err := e.storeDeliveries(run); err != nil {
		return err
	}
	err = e.Ten.Exchange.DeliverCs(ctx, c.Wallet)
	switch {
	case errors.Is(err, contracts.ErrRefused), outcomeUnknown(err):
		d.Refusals++
		run.set(swept, k, d)
		e.log().Warn("delivery not made", "wallet", k, "refusals", d.Refusals, "error", err)
		return nil
	case notSent(err):
		// nothing left: no wait
		run.set(swept, k, before)
		delete(run.sent, k)
		return errors.Join(fmt.Errorf("loops: deliverCs to %s: %w", k, err), e.storeDeliveries(run))
	case err != nil:
		return fmt.Errorf("loops: deliverCs to %s: %w", k, err)
	}
	// taken: the wait stays while the claim is seen unchanged, and the refusals before it are forgotten
	d.Refusals = 0
	run.set(swept, k, d)
	if err := e.Store.SetIntentState(intent, store.IntentDone); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return nil
}
