package pipeline

// Several certificates in one call (spec 5.4, 7.10): what a step chose of one type for one target goes together. A
// batch changes what is sent, never what is signed: its entries are the certificates the single calls would carry.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// The bounds of one call that the relayer keeps: the contracts take 16 entries, 64 signatures and 20,480 characters;
// the characters are fewer so that the transaction stays below 20 KiB.
const (
	batchEntries = 16
	batchSigs    = 64
	batchChars   = 19_000
	// sigChars is a signature as sent: 0x and 130 hex digits.
	sigChars = 132
)

// answerAlone is the stored answer of a certificate whose batch failed as a whole: it goes by itself, once.
const answerAlone = "alone"

// batched reports the certificates that go several in a call. ExchangeDebits takes one range a call, as it is.
func batched(t cert.Type, target cert.Target) bool {
	switch t {
	case cert.Mint:
		return target == cert.TargetMint
	case cert.MintOrder:
		return target == cert.TargetToken
	case cert.Burn:
		return target == cert.TargetCustody
	case cert.ExchangeCredit:
		return target == cert.TargetExchange
	}
	return false
}

// windowed reports the types that a target takes in a window of ids, so that a whole group of them shares one turn. On a
// strict channel each id's time runs from when the one before it is applied, only the place is the group's.
func windowed(t cert.Type) bool {
	switch t {
	case cert.Mint, cert.MintOrder, cert.ExchangeCredit:
		return true
	}
	return false
}

// grouped reports the types whose ids take their turns by groups (turnRun).
func grouped(t cert.Type) bool {
	switch t {
	case cert.Mint, cert.MintOrder, cert.Burn, cert.ExchangeCredit, cert.ExchangeDebits:
		return true
	}
	return false
}

func idOf(k id) uint64 {
	n, _ := strconv.ParseUint(k.key, 10, 64) // the key of a certificate that has a group is its id
	return n
}

// groupKey is one turn: a group of ids of one type at one target, after moved refusals and lost relays.
type groupKey struct {
	t      cert.Type
	target cert.Target
	group  uint64
	moved  int
}

// groupDue is the turn of a certificate that has none yet: that of its group while the group's turn is still to come,
// else a new one from now. A group's turn so begins with the first of its certificates that the target can take, and
// what is ready before it comes goes with them. SubmitStep forgets a turn that has passed: else a certificate that joins
// the group later would be sent at once, by every relayer that saw the group.
func (p *Pipeline) groupDue(members []cert.Member, k id, t cert.Target, moved int, now int64) int64 {
	g := groupKey{k.t, t, idOf(k) / turnRun, moved}
	due, ok := p.groups[g]
	if !ok {
		due = now + p.wait(members, k, t, moved).Milliseconds()
		p.groups[g] = due
	}
	return due
}

// cutBatches divides the certificates chosen for one type and target, lowest id first, into calls: each entry has its
// threshold, and what is left of a call's signatures goes to mints, one more an entry in turn. No call passes chars
// characters of entries, unless one entry alone does.
func cutBatches(list []*outgoing, chars int) (calls [][]*outgoing) {
	slices.SortStableFunc(list, func(a, b *outgoing) int { return cmp.Compare(idOf(a.k), idOf(b.k)) })
	for len(list) > 0 {
		n, sigs, size := 0, 0, 0
		var give []int
		for n < len(list) && n < batchEntries {
			o := list[n]
			entry := len(o.signed.Fact.FieldsText()) + 1 + sigChars*o.need + 1
			if n > 0 && (sigs+o.need > batchSigs || size+entry > chars) {
				break
			}
			n, sigs, size = n+1, sigs+o.need, size+entry
			give = append(give, o.need)
		}
		call := list[:n:n]
		list = list[n:]
		for more := true; more; {
			more = false
			for i, o := range call {
				// only a mint is handed more signatures than its threshold
				if give[i] < len(o.signed.Sigs) && sigs < batchSigs && (size+sigChars <= chars || len(call) == 1) {
					give[i], sigs, size, more = give[i]+1, sigs+1, size+sigChars, true
				}
			}
		}
		for i, o := range call {
			o.signed.Sigs = o.signed.Sigs[:give[i]]
		}
		calls = append(calls, call)
	}
	return calls
}

// fits reports that o still goes in one call with those of list.
func fits(list []*outgoing, o *outgoing) bool {
	sigs, size := o.need, len(o.signed.Fact.FieldsText())+sigChars*o.need+2
	for _, x := range list {
		sigs, size = sigs+x.need, size+len(x.signed.Fact.FieldsText())+sigChars*x.need+2
	}
	return len(list) < batchEntries && sigs <= batchSigs && size <= batchChars
}

// callMany makes one batch call. Its subject is that of the first certificate alone, so that a later call that begins
// with it takes the same inner id while this one may still land.
func (p *Pipeline) callMany(ctx context.Context, u []*outgoing) {
	head := u[0]
	ctx = credits.WithSubject(ctx, head.k.t.Name()+"|"+head.k.key+"|"+head.t.String())
	list := make([]cert.Signed, len(u))
	for i, o := range u {
		list[i] = o.signed
	}
	var answers []contracts.EntryAnswer
	var err error
	switch c := head.c.(type) {
	case contracts.Mint:
		answers, err = c.MintMany(ctx, list)
	case interface {
		RelayMany(context.Context, cert.Type, []cert.Signed) ([]contracts.EntryAnswer, error)
	}:
		answers, err = c.RelayMany(ctx, head.k.t, list)
	default:
		err = fmt.Errorf("pipeline: %s takes no batch", head.t)
	}
	if err == nil && len(answers) != len(u) {
		err = fmt.Errorf("%w: %w: %d entries answered %d", credits.ErrOutcomeUnknown, contracts.ErrAnswer, len(u),
			len(answers))
	}
	for i, o := range u {
		o.err = err
		if err == nil {
			o.result = contracts.RelayResult{Answer: answers[i].Word}
		}
		o.handed = err == nil || errors.Is(err, contracts.ErrRefused) || outcomeUnknown(err)
	}
}

// failedAsAWhole is an entry of a batch that the contract refused: nothing of it stayed, whichever entry was the cause.
// It goes by itself in the next step, after getCertDone, at no count against it.
func (p *Pipeline) failedAsAWhole(o *outgoing) error {
	rec := o.rec
	rec.State, rec.Answer, rec.RetryAtMs = store.RelayPending, answerAlone, 0
	p.log.Warn("pipeline: batch refused, its certificates go one at a time", "type", o.k.t.Name(), "key", o.k.key,
		"target", o.t.String(), "error", o.err)
	return p.d.Store.SetRelayState(o.k.t, o.k.key, o.t, rec)
}

// answered records the line of a batch that landed for one entry. It moves only when the certificate is sent again:
// what was applied is read at depth (CertsDone) like any relay.
func (p *Pipeline) answered(ctx context.Context, o *outgoing) error {
	rec, word := o.rec, o.result.Answer
	switch {
	case contracts.TookEffect(false, word), word == "done":
		p.applied(o.k)
		rec.State, rec.Refusals, rec.RetryAtMs = store.RelayDone, 0, 0
		rec.Seq, rec.Unread = p.head(ctx), true
	case word == "later", word == "order": // as soon as the target can take it
		rec.State, rec.RetryAtMs = store.RelayPending, 0
	default: // limit, blocked, signature: paid for nothing, so the back-off of start stands
		rec.State, rec.Refusals = store.RelayPending, rec.Refusals+1
	}
	rec.Answer = word
	if alarming(rec) {
		p.log.Error("alarm "+AlarmRelayRefused+o.k.t.Name(), "key", o.k.key, "target", o.t.String(), "answer", word)
	}
	return p.d.Store.SetRelayState(o.k.t, o.k.key, o.t, rec)
}
