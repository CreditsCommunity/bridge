package publish

import (
	"context"
	"errors"
	"fmt"
	"math"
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

// PostScan reads the post calls in Registry's history with a credits.Scanner. It must not be copied after its first
// use.
type PostScan struct {
	Chain    credits.Chain
	Registry [32]byte

	mu       sync.Mutex
	scanner  credits.Scanner
	complete bool
}

// Complete reports that the last Since read the history to its end: a post it did not return is not there.
func (s *PostScan) Complete() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.complete
}

// rank orders the rows of the chain; 0 is before all of them.
func rank(id credits.TxID) int64 {
	return id.Seq<<indexBits | min(int64(id.Index)+1, 1<<indexBits-1)
}

// unrank is the position of a cursor.
func unrank(cursor int64) credits.TxID {
	if cursor == 0 {
		return credits.TxID{}
	}
	return credits.TxID{Seq: cursor >> indexBits, Index: int32(cursor&(1<<indexBits-1)) - 1}
}

// Since returns the signatures of the successful post calls after cursor, oldest first, and the next cursor. A cursor
// is opaque (the position of a transaction, not an offset in the history, which grows at its newest end): 0 is the
// beginning, and it is to be stored and passed back as it is.
//
// One call reads at most pagesPerCall pages. A longer history gives the same cursor, with the posts read so far, until
// it has been read to the end, over several calls of the same PostScan; a restart reads it again. The cursor stays before a post whose
// outcome is not known yet, for pendingBlocks. So a signature may be returned more than once, and none is lost.
func (s *PostScan) Since(ctx context.Context, cursor int64) ([]PostedSig, int64, error) {
	if cursor < 0 {
		return nil, cursor, errors.New("publish: negative cursor")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.complete = false
	s.scanner.History, s.scanner.Contract = s.Chain, s.Registry
	s.scanner.MaxPages, s.scanner.GiveUp = pagesPerCall, pendingBlocks
	// a signature is checked by whoever takes it: the node's word on an outcome is enough
	s.scanner.TrustNode = true
	s.scanner.Want = func(t credits.ContractTx) bool { return t.Kind == credits.KindCall && t.Method == "post" }
	// no depth: a post is taken once its outcome is known
	// the caller may rewind its cursor, to no row in particular
	got, err := s.scanner.Scan(ctx, credits.Position{Last: unrank(cursor), Approximate: true}, math.MaxInt64)
	if err != nil {
		return nil, cursor, fmt.Errorf("publish: reading Registry's history: %w", err)
	}
	if got.Newest.Seq >= 1<<(63-indexBits) {
		return nil, cursor, errors.New("publish: reading Registry's history: transaction id out of range")
	}
	var out []PostedSig
	for _, t := range append(got.Early, got.Calls...) {
		if sig, ok := posted(t.ContractTx); ok && t.Known {
			out = append(out, sig)
		}
	}
	if !got.Complete {
		return out, cursor, nil
	}
	s.complete = true
	return out, max(rank(got.Position.Last), cursor), nil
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
