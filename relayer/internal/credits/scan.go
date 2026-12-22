package credits

import (
	"context"
	"fmt"
	"slices"
)

// The one reader of a contract's history that keeps a place in it. The node gives the history newest first, by offset,
// with a call's outcome in a state row that is newer than the call, possibly pages away and possibly not there yet; the
// history grows while it is read, and a replaced block or a node's restart changes it. A Scanner walks from the newest
// row down to a stored Position and hands over only calls whose outcome is settled.

const (
	// GiveUpBlocks is how long a wanted call without a state row holds the position back, by default.
	GiveUpBlocks = 1000
	scanRows     = 100 // the node's page limit
	scanPages    = 50  // by default, of one Scan
)

// History is a contract's history; Chain is one.
type History interface {
	ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]ContractTx, error)
}

// Position is how far a history is dealt with. The caller stores it together with what it made of the calls handed
// over, so that neither is ever without the other.
type Position struct {
	// Last: every row up to it is dealt with. Zero: none is.
	Last TxID `json:"last"`
	// Done are the calls above Last already handed over.
	Done []TxID `json:"done,omitempty"`
	// Approximate: Last was made up by the caller and names no row, so the start of the history also ends the pass.
	// Positions a Scan returns are not, unless it kept the one given.
	Approximate bool `json:"approximate,omitempty"`
}

// Settled is a call handed over. With Known it succeeded, with the outcome of its state row (State, StateTx); without,
// its outcome was still unknown after GiveUp blocks and the caller decides on the safe side.
type Settled struct {
	ContractTx
	Known bool
}

// Scan is what one call of Scanner.Scan gives. Until Complete it hands no call over and does not move the position.
type Scan struct {
	// Calls are settled, oldest first, each once for one chain of positions.
	Calls []Settled
	// Early, of an incomplete Scan, are the settled calls it read: another hint, for a caller that can take one twice
	// (they come again in Calls, from a pass that completes).
	Early []Settled
	// Pending are the wanted calls not settled yet, oldest first, as far as read: a hint. It is all there is about
	// calls that are not deep.
	Pending  []ContractTx
	Position Position
	// Newest is the newest row of the history.
	Newest TxID
	// Deep, of a complete Scan, is the block the pass took calls as settled up to: the one given when it began, which
	// for a pass of several Scans is older than the one given to the last.
	Deep     int64
	Complete bool
	// Restarted: the pass was dropped, the history having lost or replaced rows it had read.
	Restarted bool
}

// Scanner reads one contract's history. A pass too long for one Scan goes on at the next; a restart starts it again.
// The zero value with History, Contract and Want set is ready. It is not safe for concurrent use.
type Scanner struct {
	History  History
	Contract [32]byte
	// Want picks the rows (calls and transfers, with the outcome of their state row when read) the caller asks for. No
	// other row holds the position.
	Want func(ContractTx) bool
	// MaxPages bounds the pages of 100 rows of one Scan (0: 50); GiveUp is in blocks (0: GiveUpBlocks).
	MaxPages int
	GiveUp   int64
	// Recent: from the zero position, read back only GiveUp blocks.
	Recent bool
	// TrustNode takes the node's own outcome of a call whose state row is not read. Only for a caller that loses
	// nothing if it is wrong.
	TrustNode bool
	// Resync goes on with a pass when rows it read, or rows above them, are gone, as after a replaced block, from the
	// first row older than the last one read. Only for a caller that reads the replaced blocks again itself.
	Resync bool

	pass *scanPass
}

// scanPass is one walk from the newest row down to the position, over one or more calls of Scan.
type scanPass struct {
	from Position
	deep int64
	// offset is where the next page starts, if the history did not change; low is the oldest row read, which the next
	// page must show before anything older is taken from it.
	offset  int64
	low     *ContractTx
	head    TxID
	floor   TxID // the newest deep row below every held call: the next position
	states  map[TxID]ContractTx
	calls   []Settled    // newest first
	pending []ContractTx // newest first
}

// Reset drops a pass in progress.
func (s *Scanner) Reset() { s.pass = nil }

// later reports that a is after b in the chain.
func later(a, b TxID) bool { return a.Seq > b.Seq || a.Seq == b.Seq && a.Index > b.Index }

func sameRow(a, b ContractTx) bool {
	return a.ID == b.ID && a.Kind == b.Kind && a.Method == b.Method && a.Source == b.Source && a.StartTx == b.StartTx
}

// Scan goes on from the position from, taking as settled only what is in blocks up to deep, both the call and its
// state. The deep of the first Scan of a pass holds for the pass.
func (s *Scanner) Scan(ctx context.Context, from Position, deep int64) (Scan, error) {
	if s.pass == nil || s.pass.from.Last != from.Last {
		s.pass = &scanPass{from: from, deep: deep, states: map[TxID]ContractTx{}}
	}
	p := s.pass
	maxPages := s.MaxPages
	if maxPages <= 0 {
		maxPages = scanPages
	}
	before := len(p.calls)
	partial := func() Scan {
		out := Scan{Position: from, Newest: p.head, Pending: slices.Clone(p.pending), Early: slices.Clone(p.calls[before:])}
		slices.Reverse(out.Pending)
		slices.Reverse(out.Early)
		return out
	}
	restart := func() (Scan, error) {
		out := partial()
		out.Early, out.Restarted = nil, true // what was read is in doubt
		s.pass = nil
		return out, nil
	}
	for range maxPages {
		// a stored offset is never trusted: the page starts one row before the next and must show the last one read
		at := p.offset
		if p.low != nil {
			at = max(p.offset-1, 0)
		}
		rows, err := s.History.ContractTxs(ctx, s.Contract, at, scanRows)
		if err != nil {
			return partial(), fmt.Errorf("credits: scan of a history: %w", err)
		}
		short := len(rows) < scanRows
		next := 0
		if p.low != nil {
			i := slices.IndexFunc(rows, func(r ContractTx) bool { return sameRow(r, *p.low) })
			switch {
			case i >= 0:
				next = i + 1
			case !short && later(rows[len(rows)-1].ID, p.low.ID):
				p.offset = at + int64(len(rows)) + 1 // new rows pushed it further down
				continue
			// the rest only with a row older than the last one read: a history that just ends is lost
			case s.Resync && at > 0 && len(rows) > 0 && later(p.low.ID, rows[0].ID):
				p.offset = max(at-scanRows+2, 1) // rows above were removed: read back
				continue
			case s.Resync && len(rows) > 0 && later(p.low.ID, rows[len(rows)-1].ID):
				next = slices.IndexFunc(rows, func(r ContractTx) bool { return !later(r.ID, p.low.ID) })
			default:
				return restart() // lost or replaced
			}
		}
		end := false
		for _, r := range rows[next:] {
			if r.ID.Seq < 0 || r.ID.Index < 0 {
				return partial(), fmt.Errorf("credits: scan of a history: transaction id out of range")
			}
			if end = s.row(p, r); end {
				break
			}
		}
		p.offset = at + int64(len(rows))
		if !end && !short {
			continue
		}
		if !end && from.Last != (TxID{}) && !from.Approximate {
			return restart() // the history does not reach the position
		}
		return s.finish(p), nil
	}
	return partial(), nil
}

// row takes the next older row; true ends the pass.
func (s *Scanner) row(p *scanPass, r ContractTx) (end bool) {
	giveUp := s.GiveUp
	if giveUp <= 0 {
		giveUp = GiveUpBlocks
	}
	if p.from.Last != (TxID{}) && !later(r.ID, p.from.Last) {
		return true
	}
	if s.Recent && p.from.Last == (TxID{}) && p.head != (TxID{}) && r.ID.Seq < p.head.Seq-giveUp {
		return true
	}
	low := r
	p.low = &low
	if p.head == (TxID{}) {
		p.head = r.ID
	}
	held := false
	defer func() {
		switch {
		case held:
			p.floor = TxID{}
		case p.floor == (TxID{}) && r.ID.Seq <= p.deep:
			p.floor = r.ID
		}
	}()
	if r.Kind == KindState {
		p.states[r.StartTx] = r
		return false
	}
	state, onChain := p.states[r.ID]
	delete(p.states, r.ID)
	if r.Malformed {
		return false
	}
	call := r
	if onChain {
		call.State, call.StateTx = StateFailed, state.ID
		if state.Success {
			call.State = StateSuccess
		}
	}
	if !s.Want(call) {
		return false
	}
	handed := slices.Contains(p.from.Done, r.ID)
	deep := r.ID.Seq <= p.deep
	switch {
	case deep && (onChain && state.ID.Seq <= p.deep ||
		s.TrustNode && !onChain && (call.State == StateFailed || call.State == StateSuccess && call.StateTx != TxID{})):
		if call.State == StateSuccess && !handed {
			p.calls = append(p.calls, Settled{call, true})
		}
	case deep && !onChain && p.head.Seq-r.ID.Seq > giveUp:
		if !handed {
			p.calls = append(p.calls, Settled{call, false})
		}
	default:
		p.pending = append(p.pending, call)
		held = true
	}
	return false
}

// finish is the outcome of a completed pass.
func (s *Scanner) finish(p *scanPass) Scan {
	s.pass = nil
	out := Scan{Calls: p.calls, Pending: p.pending, Newest: p.head, Deep: p.deep, Complete: true,
		Position: Position{Last: p.from.Last, Approximate: p.from.Approximate}}
	slices.Reverse(out.Calls)
	slices.Reverse(out.Pending)
	if later(p.floor, p.from.Last) {
		out.Position.Last, out.Position.Approximate = p.floor, false
	}
	done := slices.Clone(p.from.Done)
	for _, c := range out.Calls {
		done = append(done, c.ID)
	}
	out.Position.Done = slices.DeleteFunc(done, func(id TxID) bool { return !later(id, out.Position.Last) })
	return out
}
