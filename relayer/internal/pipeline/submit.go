package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"

	"github.com/ethereum/go-ethereum/common"
)

const (
	// waitingAgain is how often a Payout that waits for a claim slot is relayed again (plan Task 29).
	waitingAgain = time.Hour
	// barAgain is how often a bond or reserve decision is sent again with no new signature (Decision 33).
	barAgain = 24 * time.Hour
	// decisionExpiry is the age from which a target that has not seen the subject refuses a decision (Decision 34).
	decisionExpiryMs = 14 * 24 * int64(time.Hour/time.Millisecond)
	// mintWindow is the ids above Token's mintedBelow that it takes orders for.
	mintWindow = 256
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

// Decision kinds with Bonds' raised bar (Decision 33).
const (
	kindBond    = "8"
	kindBlock   = "9"
	kindReserve = "12"
)

// raisedBar is a bond or reserve decision to Bonds: the bar counts the ex-members whose bond Bonds still holds, which
// no getter shows.
func raisedBar(f cert.Fact, target cert.Target) bool {
	return f.Type == cert.Decision && target == cert.TargetBonds && (f.Fields[1] == kindBond || f.Fields[1] == kindReserve)
}

// SubmitStep relays, in Order, each queued certificate to each of its targets that has not received it and whose copy
// signed it enough. One failing certificate does not stop the others.
func (p *Pipeline) SubmitStep(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	items := make([]Item, len(p.ids))
	for i, k := range p.ids {
		items[i] = p.q[k].Item
	}
	var errs []error
	for _, it := range Order(items) {
		k := id{it.Fact.Type, it.Fact.Key()}
		e := p.q[k]
		if p.withheld(k.t) {
			continue
		}
		for _, t := range e.Targets {
			if ctx.Err() != nil {
				return errors.Join(append(errs, ctx.Err())...)
			}
			if k.t == cert.SignerSet && p.d.Faults.Has(faults.DropCopy) && p.d.Faults.Arg(faults.DropCopy) == t.String() {
				continue
			}
			if err := p.submit(ctx, k, e, t); err != nil {
				errs = append(errs, fmt.Errorf("pipeline: %s %s to %s: %w", k.t.Name(), k.key, t, err))
			}
		}
	}
	return errors.Join(append(errs, p.prune())...)
}

// settle stores a state that ends the relay at a target, keeping what was paid.
func (p *Pipeline) settle(k id, t cert.Target, rec store.RelayRec, state int, answer string) error {
	rec.State, rec.Answer, rec.RetryAtMs = state, answer, 0
	return p.d.Store.SetRelayState(k.t, k.key, t, rec)
}

// done settles a certificate by what getCertDone shows; ok is false when it shows none.
func (p *Pipeline) done(k id, t cert.Target, rec store.RelayRec, cd contracts.CertDone) (ok bool, err error) {
	switch cd.State {
	case "none":
		return false, nil
	case "stale":
		return true, p.settle(k, t, rec, store.RelayFinal, cd.State)
	}
	return true, p.settle(k, t, rec, store.RelayDone, cd.State)
}

func (p *Pipeline) submit(ctx context.Context, k id, e *entry, t cert.Target) error {
	rec, _, err := p.d.Store.RelayState(k.t, k.key, t)
	if err != nil || rec.State == store.RelayDone || rec.State == store.RelayFinal {
		return err
	}
	c := p.d.Ten().Target(t)
	if c == nil {
		return nil
	}
	cd, err := c.CertDone(ctx, k.t, k.key)
	if err != nil {
		return err
	}
	now := p.nowMs()
	waiting := cd.Waiting() && k.t == cert.Payout
	if waiting {
		if rec.RetryAtMs == 0 {
			rec.State, rec.Answer, rec.RetryAtMs = store.RelayPending, cd.State, now+waitingAgain.Milliseconds()
			rec.AtMs = now
			return p.d.Store.SetRelayState(k.t, k.key, t, rec)
		}
	} else if ok, err := p.done(k, t, rec, cd); ok || err != nil {
		return err
	}
	if k.t == cert.Decision {
		if send, err := p.expiry(ctx, c, k, e, t); !send || err != nil {
			return err
		}
	}

	set, ok := p.newCopies().of(ctx, e, t)
	if !ok {
		return nil
	}
	if k.t == cert.SignerSet && e.Fact.Fields[0] != strconv.FormatUint(set.Nonce+1, 10) {
		return nil // the copy is not at the nonce before
	}
	sigs := e.of(set.Members)
	need := cert.Need(e.Fact, cert.ThresholdsOf(len(set.Members)))
	if len(sigs) < need {
		return nil
	}
	signers := mask(sigs)
	if rec.RetryAtMs > now {
		// sooner than the back-off only when something checked has changed: a new signature or a new set
		changed := signers&^rec.Signers != 0 || set.Nonce != rec.CopyNonce
		if !(changed && rec.State == store.RelayPending && rec.Refusals > 0) {
			return nil
		}
	}
	if e.NotBefore > 0 {
		at, err := c.Time(ctx)
		if err != nil || at < e.NotBefore {
			return err
		}
	}
	due, chosen := e.delay[t]
	if !chosen {
		due = now + p.d.Rand.Int63n(p.d.Cfg.SubmitDelayMax.Milliseconds()+1)
		e.delay[t] = due
	}
	if now < due {
		return nil
	}
	if k.t == cert.Decision {
		// looked for only now: it reads every recorded certificate
		later, _, err := p.subject(ctx, c, e.Fact, false)
		if err != nil {
			return err
		}
		if later {
			rec.AtMs = now
			return p.settle(k, t, rec, store.RelayFinal, "superseded")
		}
	}
	if ready, err := p.ready(ctx, e.Fact, t); !ready || err != nil {
		return err
	}
	if !raisedBar(e.Fact, t) {
		sigs = sigs[:need]
	}
	signed := cert.Signed{Fact: e.Fact}
	for _, s := range sigs {
		signed.Sigs = append(signed.Sigs, s.sig)
	}
	return p.send(ctx, c, k, t, signed, rec, signers, set.Nonce, waiting)
}

// ready checks, before a paid call that would be refused, the strict channels' next id, Token's window and Token's
// pause (Decision 36).
func (p *Pipeline) ready(ctx context.Context, f cert.Fact, t cert.Target) (bool, error) {
	ten := p.d.Ten()
	n, _ := strconv.ParseUint(f.Fields[0], 10, 64)
	switch {
	case f.Type == cert.Burn && ten.Custody != nil:
		next, err := ten.Custody.NextWithdrawalID(ctx)
		return err == nil && next == n, err
	case f.Type == cert.ExchangeDebits && ten.Token != nil:
		d, err := ten.Token.Debits(ctx)
		if err != nil || d.Next != n {
			return false, err
		}
		pause, err := ten.Token.Pause(ctx)
		return err == nil && pause.Kind != 2, err
	case f.Type == cert.MintOrder && ten.Token != nil:
		w, err := ten.Token.OrdersApplied(ctx)
		if err != nil || n >= w.MintedBelow+mintWindow {
			return false, err
		}
		pause, err := ten.Token.Pause(ctx)
		return err == nil && pause.Kind == 0, err
	}
	return true, nil
}

// expiry reports whether a Decision may still be sent to t by its age: past 14 days it goes only to a target that has
// seen the subject, and a bond or reserve one not at all. A later seq of its (kind, key) applied there makes an
// expired one final.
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
	if later {
		delete(p.expired, k)
		return false, p.settle(k, t, store.RelayRec{AtMs: p.nowMs()}, store.RelayFinal, "superseded")
	}
	if earlier && !raisedBar(e.Fact, t) {
		return true, nil
	}
	if !p.expired[k] {
		p.log.Error("alarm "+AlarmDecisionExpired, "key", k.key, "target", t.String())
	}
	p.expired[k] = true
	return false, nil
}

// subject looks, among the decisions this relayer signed, for one of the same kind and key that the target has
// taken: later (a higher seq) and, when asked, earlier.
func (p *Pipeline) subject(ctx context.Context, c contracts.Common, f cert.Fact, wantEarlier bool) (later, earlier bool,
	err error) {
	recs, err := p.d.Store.CertsSince(0)
	if err != nil {
		return false, false, err
	}
	key, _, _ := strings.Cut(f.Payload, "|")
	seq, _ := strconv.ParseUint(f.Fields[2], 10, 64)
	for _, rec := range recs {
		if rec.Type != cert.Decision || rec.Fields == "" {
			continue
		}
		it, err := p.itemOf(rec)
		if err != nil {
			return false, false, err
		}
		g := it.Fact
		other, _, _ := strings.Cut(g.Payload, "|")
		n, _ := strconv.ParseUint(g.Fields[2], 10, 64)
		if g.Fields[1] != f.Fields[1] || other != key || n == seq || n < seq && !wantEarlier {
			continue
		}
		cd, err := c.CertDone(ctx, cert.Decision, rec.Key)
		if err != nil {
			return false, false, err
		}
		taken := cd.State == "applied" || cd.State == "pending" || cd.State == "late" || cd.State == "received"
		later, earlier = later || taken && n > seq, earlier || taken && n < seq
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

// send makes one relay and records its outcome. The state is stored before the call, with the back-off a refusal
// would give, so that a crash or an unknown outcome does not send again at once.
func (p *Pipeline) send(ctx context.Context, c contracts.Common, k id, t cert.Target, s cert.Signed,
	old store.RelayRec, signers, nonce uint64, waiting bool) error {
	now := p.nowMs()
	wait := backOff(old.Refusals + 1)
	if raisedBar(s.Fact, t) {
		wait = barAgain
	}
	rec := store.RelayRec{State: store.RelaySent, Answer: old.Answer, AtMs: now, Refusals: old.Refusals,
		RetryAtMs: now + wait.Milliseconds(), Signers: signers, CopyNonce: nonce}
	if err := p.d.Store.SetRelayState(k.t, k.key, t, rec); err != nil {
		return err
	}
	before, measured := p.balance(ctx)
	var result contracts.RelayResult
	var err error
	if m, ok := c.(contracts.Mint); ok && k.t == cert.Mint {
		if err = m.Mint(ctx, s.Fact, s.Sigs); err == nil {
			result = contracts.RelayResult{Answer: "applied"}
		}
	} else {
		result, err = c.Relay(ctx, s)
	}
	if measured {
		if after, ok := p.balance(ctx); ok && before > after {
			rec.FeeCS = before - after
		}
	}
	set := func(state int, answer string) error {
		rec.State, rec.Answer = state, answer
		return p.d.Store.SetRelayState(k.t, k.key, t, rec)
	}
	switch {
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
		rec.RetryAtMs = 0
		return set(store.RelayFinal, result.Answer)
	case result.Waiting() && k.t == cert.Payout:
		rec.Refusals, rec.RetryAtMs = 0, now+waitingAgain.Milliseconds()
		return set(store.RelayPending, result.Answer)
	case result.Delivered():
		rec.Refusals, rec.RetryAtMs = 0, 0
		return set(store.RelayDone, result.Answer)
	}
	// limit: a returned answer that paid and changed nothing to be relayed
	rec.Refusals++
	answer := result.Answer
	if result.Detail != "" {
		answer += ": " + result.Detail
	}
	p.log.Error("alarm "+AlarmRelayRefused+k.t.Name(), "key", k.key, "target", t.String(), "answer", answer)
	return set(store.RelayPending, answer)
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
	if ok, err := p.done(k, t, rec, cd); ok || err != nil {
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
	if !raisedBar(f, t) {
		rec.RetryAtMs = rec.AtMs + backOff(rec.Refusals).Milliseconds()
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
