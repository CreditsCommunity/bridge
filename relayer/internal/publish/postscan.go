package publish

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

const (
	pageRows      = 100  // the node's page limit
	pagesPerCall  = 50   // a longer history is read over several calls
	pendingBlocks = 1000 // a post still without outcome after this many blocks is given up
	indexBits     = 24   // of a cursor
)

// PostedSig is a certificate signature published through Registry's post. Only its format is checked: whose
// it is comes from recovering it, not from From.
type PostedSig struct {
	Type cert.Type
	Key  string
	Sig  [65]byte
	From [32]byte
	TxID credits.TxID
}

// PostScan reads the post calls in Registry's history. It must not be copied after its first use.
type PostScan struct {
	Chain    credits.Chain
	Registry [32]byte

	mu      sync.Mutex
	reading *reading // a history too long for one call, or nil
}

// reading is one pass from the newest row down to the cursor.
type reading struct {
	from    int64 // the cursor it goes down to
	offset  int64 // of the next page
	low     int64 // rank of the oldest row read
	head    int64 // rank of the newest one
	headSeq int64
	hold    int64                 // rank of the oldest post without outcome; 0 if none
	states  map[credits.TxID]bool // success of the calls whose state row was read
}

// rank orders the rows of the chain; 0 is before all of them.
func rank(id credits.TxID) int64 {
	return id.Seq<<indexBits | min(int64(id.Index)+1, 1<<indexBits-1)
}

// Since returns the signatures of the successful post calls after cursor, and the next cursor. A cursor is
// opaque (the position of a transaction, not an offset in the history, which grows at its newest end): 0 is the
// beginning, and it is to be stored and passed back as it is.
//
// One call reads at most pagesPerCall pages. A longer history gives the same cursor until it has been read to
// the end, over several calls of the same PostScan; a restart reads it again. The cursor stays before a post
// whose outcome is not known yet. So a signature may be returned more than once, and none is lost.
func (s *PostScan) Since(ctx context.Context, cursor int64) ([]PostedSig, int64, error) {
	if cursor < 0 {
		return nil, cursor, errors.New("publish: negative cursor")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	r := reading{from: cursor, states: map[credits.TxID]bool{}}
	resumed := s.reading != nil && s.reading.from == cursor
	if resumed {
		r = *s.reading
		r.states = maps.Clone(r.states)
		r.offset-- // one row of overlap shows that nothing was skipped
	}
	var out []PostedSig
	for page := 0; page < pagesPerCall; page++ {
		txs, err := s.Chain.ContractTxs(ctx, s.Registry, r.offset, pageRows)
		if err != nil {
			return nil, cursor, fmt.Errorf("publish: reading Registry's history: %w", err)
		}
		if resumed && page == 0 && (len(txs) == 0 || rank(txs[0].ID) < r.low) {
			s.reading = nil // the history is not the one read before: start again
			return nil, cursor, nil
		}
		for _, t := range txs {
			if t.ID.Seq < 0 || t.ID.Index < 0 || t.ID.Seq >= 1<<(63-indexBits) {
				return nil, cursor, errors.New("publish: reading Registry's history: transaction id out of range")
			}
			if r.head == 0 || rank(t.ID) > r.head {
				r.head, r.headSeq = rank(t.ID), t.ID.Seq
			}
			r.low = rank(t.ID)
			// rows are newest first: nothing of an older block is new
			if t.ID.Seq < cursor>>indexBits {
				slices.Reverse(out) // oldest first
				return out, s.finish(r), nil
			}
			if rank(t.ID) <= cursor {
				continue
			}
			out = r.row(out, t)
		}
		r.offset += int64(len(txs))
		if len(txs) < pageRows {
			slices.Reverse(out)
			return out, s.finish(r), nil
		}
	}
	s.reading = &r
	slices.Reverse(out)
	return out, cursor, nil
}

// finish is the cursor after a reading that reached its end.
func (s *PostScan) finish(r reading) int64 {
	s.reading = nil
	next := r.head
	if r.hold != 0 {
		next = r.hold - 1
	}
	return max(next, r.from)
}

// row adds the signature of t, if it is one.
func (r *reading) row(out []PostedSig, t credits.ContractTx) []PostedSig {
	if t.Kind == credits.KindState {
		r.states[t.StartTx] = t.Success
		return out
	}
	if t.Kind != credits.KindCall || t.Malformed || t.Method != "post" {
		return out
	}
	// The state row, newer than its call, is on the chain and wins over what the node holds in memory.
	if ok, found := r.states[t.ID]; found {
		t.State, t.StateTx = credits.StateFailed, t.ID
		if ok {
			t.State = credits.StateSuccess
		}
	}
	if !t.Succeeded() {
		unknown := t.State != credits.StateFailed && r.headSeq-t.ID.Seq <= pendingBlocks
		if unknown && (r.hold == 0 || rank(t.ID) < r.hold) {
			r.hold = rank(t.ID)
		}
		return out
	}
	if sig, ok := posted(t); ok {
		out = append(out, sig)
	}
	return out
}

// posted reads the arguments (type, key, sigHex) of a post.
func posted(t credits.ContractTx) (PostedSig, bool) {
	if len(t.Params) != 3 {
		return PostedSig{}, false
	}
	var args [3]string
	for i, p := range t.Params {
		if p == nil || p.VString == nil {
			return PostedSig{}, false
		}
		args[i] = *p.VString
	}
	ty, ok := certType(args[0])
	if !ok || !ValidKey(ty, args[1]) {
		return PostedSig{}, false
	}
	sig, err := hexutil.Decode(args[2])
	if err != nil || len(sig) != 65 {
		return PostedSig{}, false
	}
	return PostedSig{Type: ty, Key: args[1], Sig: [65]byte(sig), From: t.Source, TxID: t.ID}, true
}
