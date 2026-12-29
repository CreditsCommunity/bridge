package loops

// The comparison id by id beside the sums of watchdog_applied.go (spec 7.5): for every id applied in Token
// (`mintOrders`) and Exchange (`credits`) and still held by getApplied, the record hash must be that of what the
// source issued under the id. The sums can be forged when many records are chosen together and do not say which id.
//
// The target keeps the hashes of its last 256 applied records. What was verified is remembered, so that a run with
// nothing new reads none of them; more than 256 applications between two runs leave ids that no one can compare any
// more, which are told once and never judged. getApplied is read after the target's end and before the source.

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// heldSpan is how far below a target's count an id it still holds can lie: its window is the 256 ids from a watermark
// that is at most 255 below the count, and a hash is held until the id 256 above takes its place.
const heldSpan = 2*creditSpan - 1

// idsSeen is what the ledger keeps of a channel's comparison id by id.
type idsSeen struct {
	// Every id below Below, and those of Above (each with the head it was settled at), are settled: compared, or given
	// up as no longer readable. Steps are earlier values of Below, to go back to when a block is replaced.
	Below uint64           `json:"below"`
	Above map[uint64]int64 `json:"above,omitempty"`
	Steps []idsStep        `json:"steps,omitempty"`
	Look  payoutsLook      `json:"look"`
	// Told is the id below which ids lost from the ring have been told of.
	Told uint64 `json:"told,omitempty"`
	// Bad are the applied ids whose hash is not the source's.
	Bad map[uint64]badID `json:"bad,omitempty"`
	// seen are the mismatched ids this run read again.
	seen map[uint64]bool
}

type idsStep struct {
	Head  int64  `json:"head"`
	Below uint64 `json:"below"`
}

// badID is a mismatch: what was applied and what was issued, hashed together, and the head it was first seen at. Done
// says that a confirmation depth later it was read as differing again, or could no longer be read at all (the target
// holds its hash no more, or the source its record) with no replaced block since its first sight: it is not read again
// and stays in the finding. Cleared says that the operator accepted it.
type badID struct {
	Records [32]byte `json:"records"`
	Head    int64    `json:"head"`
	Done    bool     `json:"done,omitempty"`
	Cleared bool     `json:"cleared,omitempty"`
}

// digest names exactly the mismatches of s; zero with none.
func (s *idsSeen) digest() (out [32]byte) {
	if s == nil || len(s.Bad) == 0 {
		return out
	}
	var b []byte
	for _, id := range sortedKeys(s.Bad) {
		b = fmt.Appendf(b, "%d:%x;", id, s.Bad[id].Records)
	}
	return [32]byte(crypto.Keccak256(b))
}

// rewind goes back over what a replaced block may have changed, as dropPayoutTerms does: what was settled within a
// proof depth before the mark while the mark is within it, and, when the mark changed since the last look, from a proof
// depth before that look. A mismatch not yet believed is read again while it can be (unread).
func (s *idsSeen) rewind(head, mark, depth int64) {
	cut := int64(-1)
	if mark > 0 && head-mark <= depth {
		cut = mark - depth
	}
	if mark != s.Look.Mark && (cut < 0 || s.Look.Head-depth < cut) {
		cut = max(0, s.Look.Head-depth)
	}
	s.Look = payoutsLook{head, mark}
	if cut < 0 {
		return
	}
	maps.DeleteFunc(s.Above, func(_ uint64, at int64) bool { return at >= cut })
	n := len(s.Steps)
	for n > 0 && s.Steps[n-1].Head >= cut {
		n--
	}
	if n < len(s.Steps) {
		s.Steps, s.Below = s.Steps[:n], 0
		if n > 0 {
			s.Below = s.Steps[n-1].Below
		}
	}
}

// step keeps Below as of head, and of the older values what a rewind may still go back to.
func (s *idsSeen) step(head, depth int64) {
	if n := len(s.Steps); n == 0 || s.Steps[n-1].Below != s.Below {
		s.Steps = append(s.Steps, idsStep{head, s.Below})
	}
	for len(s.Steps) > 1 && s.Steps[1].Head < head-2*depth {
		s.Steps = s.Steps[1:]
	}
}

// idSource is one channel compared id by id: the target's hashes and the hash of what its source issued under an id.
// ok false with no error says that the source never issued it; errGone that its record can be read nowhere.
type idSource struct {
	target  cert.Target
	applied func(ctx context.Context, id uint64, n int) ([]contracts.AppliedHash, error)
	issued  func(ctx context.Context, id uint64) (hash [32]byte, ok bool, err error)
}

var errGone = errors.New("the source record is kept nowhere")

func (r *wdRun) idsOf(channel string) idSource {
	e := r.e
	switch channel {
	case "credits":
		records := e.creditPages()
		// Token's count as already read says enough of the ids below it
		var issuedTo uint64
		if s, ok := r.channels[cert.TargetToken]; ok {
			if end, err := s.end("credits", "source"); err == nil {
				issuedTo = end.Counter
			}
		}
		return idSource{cert.TargetExchange, e.Ten.Exchange.Applied,
			func(ctx context.Context, id uint64) ([32]byte, bool, error) {
				// an id at or above it was not issued only if Token says so after the hashes were read
				if id >= issuedTo {
					s, err := r.channelsOf(ctx, cert.TargetToken, r.reads)
					if err != nil {
						return [32]byte{}, false, err
					}
					end, err := s.end("credits", "source")
					if err != nil {
						return [32]byte{}, false, err
					}
					issuedTo = end.Counter
				}
				if id >= issuedTo {
					return [32]byte{}, false, nil
				}
				c, ok, err := e.shownCredit(ctx, records, id)
				if err != nil {
					return [32]byte{}, false, err
				}
				if !ok {
					if c, err = e.archivedCredit(ctx, id); err != nil {
						return [32]byte{}, false, err
					}
				}
				f := c.Fact()
				return f.StructHash(e.bridge()), true, nil
			}}
	case "mintOrders":
		orders := &paged[contracts.OrderRecord]{read: func(ctx context.Context,
			from uint64) (map[uint64]contracts.OrderRecord, error) {
			page, err := e.Ten.Mint.OrdersFrom(ctx, from, pageSpan)
			if err != nil {
				return nil, err
			}
			return window("getOrdersFrom", from, page, func(o contracts.OrderRecord) uint64 { return o.DepositID })
		}, one: e.Ten.Mint.Order}
		mints := e.mintPages()
		return idSource{cert.TargetToken, e.Ten.Token.Applied,
			func(ctx context.Context, id uint64) ([32]byte, bool, error) {
				var none [32]byte
				o, ok, err := orders.get(ctx, id)
				if err != nil {
					return none, false, err
				}
				if !ok {
					old, err := r.evictedWaiting(ctx, id)
					switch {
					case errors.Is(err, archive.ErrArchiveGap), errors.Is(err, archive.ErrRebuildMismatch):
						return none, false, errGone
					case err != nil:
						return none, false, err
					case old != nil:
						o = *old
					default:
						rec, err := mints.record(ctx, id)
						if err != nil || rec.Status == 0 {
							return none, false, err
						}
						return none, false, errGone
					}
				}
				f := o.Fact()
				return f.StructHash(e.bridge()), true, nil
			}}
	}
	return idSource{}
}

// archivedCredit is credit id of the archive, errGone when it has none.
func (e *Env) archivedCredit(ctx context.Context, id uint64) (contracts.CreditRecord, error) {
	var none contracts.CreditRecord
	if e.Records == nil {
		return none, errGone
	}
	rec, err := e.Records.Get(ctx, archive.Credits, id)
	switch {
	case errors.Is(err, archive.ErrNotFound), errors.Is(err, archive.ErrArchiveGap),
		errors.Is(err, archive.ErrRebuildMismatch):
		return none, errGone
	case err != nil:
		return none, err
	case rec.Credit == nil || rec.Credit.ID != id || !rec.Final:
		return none, errGone
	}
	return *rec.Credit, nil
}

// compareIDs settles the applied ids of channel that are not settled yet, and keeps the mismatches.
func (r *wdRun) compareIDs(ctx context.Context, channel string) error {
	e := r.e
	src := r.idsOf(channel)
	if src.applied == nil {
		return nil
	}
	ends, err := r.channelsOf(ctx, src.target, 0)
	if err != nil {
		return err
	}
	end, err := ends.end(channel, "target")
	if err != nil {
		return err
	}
	s := r.l.Ids[channel]
	if s == nil {
		s = &idsSeen{}
		r.l.Ids[channel] = s
	}
	if s.Above == nil {
		s.Above, s.Bad = map[uint64]int64{}, orMap(s.Bad)
	}
	s.Bad, s.seen = orMap(s.Bad), map[uint64]bool{}
	depth, head := e.Cfg.ProofDepth(), r.h.Head
	s.rewind(head, r.h.LastUncertain, depth)
	count := end.Counter
	if count == s.Below+uint64(len(s.Above)) {
		return errors.Join(r.unread(ctx, channel, src, s)...)
	}

	// every id below start is applied: the settled ones, and those too old for the target to hold
	start := max(s.Below, count-min(count, heldSpan))
	held := map[uint64][32]byte{}
	whole, top := false, uint64(0)
	for from := start; ; from += creditSpan {
		if from >= count+creditSpan {
			whole = true
			break
		}
		got, err := src.applied(ctx, from, creditSpan)
		if err != nil {
			return fmt.Errorf("applied hashes from %d: %w", from, err)
		}
		for i, h := range got {
			if h.Held {
				id := from + uint64(i)
				held[id], top = h.Hash, max(top, id)
			}
		}
		if uint64(len(held)) >= count-start {
			break
		}
	}

	var errs []error
	open := uint64(0) // the lowest id that could not be settled, plus one
	gone := 0
	settle := func(id uint64) { s.Above[id] = head }
	for _, id := range sortedKeys(held) {
		if _, ok := s.Above[id]; ok {
			continue
		}
		if s.Bad[id].Done {
			settle(id)
			continue
		}
		issued, ok, err := src.issued(ctx, id)
		applied := held[id]
		// a mismatch counts only when both are read the same again
		if err == nil && (!ok || issued != applied) {
			var again []contracts.AppliedHash
			if again, err = src.applied(ctx, id, 1); err == nil && again[0].Held {
				applied = again[0].Hash
				issued, ok, err = src.issued(ctx, id)
			}
		}
		switch {
		case errors.Is(err, errGone):
			// a mismatch not yet believed stays open: unread ends it, or the source answers again
			if _, ok := s.Bad[id]; !ok {
				gone++
				settle(id)
			}
		case err != nil:
			errs = append(errs, fmt.Errorf("%w: source of %s %d: %v", errNotYet, channel, id, err))
		case ok && issued == applied:
			delete(s.Bad, id)
			settle(id)
			continue
		default:
			records := [32]byte(crypto.Keccak256(applied[:], issued[:]))
			if old, had := s.Bad[id]; !had || old.Records != records {
				s.Bad[id] = badID{Records: records, Head: head}
			}
			s.seen[id] = true
		}
		if _, settled := s.Above[id]; !settled && open == 0 {
			open = id + 1
		}
	}

	// below floor every id is applied: what the target no longer holds of them is lost to this comparison
	floor := start
	if whole && top >= creditSpan-1 {
		floor = max(floor, top-(creditSpan-1))
	}
	lost := false
	for id := max(s.Below, s.Told); id < floor && !lost; id++ {
		_, settled := s.Above[id]
		_, read := held[id]
		lost = !settled && !read
	}
	below := floor
	if open > 0 {
		below = min(below, open-1)
	}
	s.Below = max(s.Below, below)
	for _, ok := s.Above[s.Below]; ok; _, ok = s.Above[s.Below] {
		delete(s.Above, s.Below)
		s.Below++
	}
	maps.DeleteFunc(s.Above, func(id uint64, _ int64) bool { return id < s.Below })
	s.step(head, depth)
	if lost || gone > 0 {
		e.alarm(AlarmAppliedUnverified, "channel", channel, "below", floor, "sourceGone", gone)
		s.Told = max(s.Told, floor)
	}
	return errors.Join(append(errs, r.unread(ctx, channel, src, s)...)...)
}

// unread ends the mismatches not yet believed that this run could not read again because the target holds their hash no
// more or the source their record. A first sight a replaced block reaches is given up, as an id that could not be
// compared; one that has stood a confirmation depth is believed as it was read.
func (r *wdRun) unread(ctx context.Context, channel string, src idSource, s *idsSeen) (errs []error) {
	reached := 0
	for _, id := range sortedKeys(s.Bad) {
		b := s.Bad[id]
		if b.Done || s.seen[id] {
			continue
		}
		got, err := src.applied(ctx, id, 1)
		if err == nil && got[0].Held {
			if _, _, err = src.issued(ctx, id); !errors.Is(err, errGone) {
				// still readable, or the source does not answer: compared in a later run
				if err != nil {
					errs = append(errs, fmt.Errorf("%w: source of %s %d: %v", errNotYet, channel, id, err))
				}
				continue
			}
			err = nil
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%w: applied hash of %s %d: %v", errNotYet, channel, id, err))
			continue
		}
		head, deep := r.seenAgain(b.Head)
		if head != b.Head {
			delete(s.Bad, id)
			reached++
			continue
		}
		b.Done = deep
		s.Bad[id] = b
	}
	if reached > 0 {
		r.e.alarm(AlarmAppliedUnverified, "channel", channel, "replaced", reached)
	}
	return errs
}

func orMap[K comparable, V any](m map[K]V) map[K]V {
	if m == nil {
		return map[K]V{}
	}
	return m
}
