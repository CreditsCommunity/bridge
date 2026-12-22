package loops

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// The pause histories Decision 28 counts: Token's, replayed from its calls, and the vault's, from its events. Both are
// read from the start and kept, so that every relayer gets the same spans. A pause runs from the first pause of the
// pauseEpisode to its unpause, on both chains: a full level that runs out leaves the single level (spec 8.9, D16). It counts
// for the relayer that opened it (spec 5.4: the pauses it started), not for those that paused after it.

const (
	tokenPausesReport, vaultPausesReport = "token-pauses", "vault-pauses"
	tokenPausePages                      = 20
	// maxPauses bounds the closed pauses kept; past it no BondClear is signed.
	maxPauses = 4096
)

// pauseSpan is a closed pause and who opened it: a node wallet on Token, a signer key on the vault. Times are ms.
type pauseSpan struct {
	Wallet     [32]byte       `json:"wallet"`
	Signer     common.Address `json:"signer"`
	Start, End int64
}

// Token's sets are Registry's records, not the relay calls of its history, which anyone can send and keep open. A
// set is known from when Registry recorded it; Token takes it some time later, so an approval within setLagMs of a
// record may have been counted against either set: the pause has ended for sure only once both say so.
const (
	setLagMs = 3_600_000
	// setsAStep bounds the set records one call reads.
	setsAStep = 64
)

type pauseSet struct {
	Nonce uint64 `json:"nonce"`
	// AtMs is when Registry recorded it, 0 with no Wallets once Registry keeps only its hash.
	AtMs    int64      `json:"atMs,omitempty"`
	Wallets [][32]byte `json:"wallets,omitempty"`
}

// pauseEpisode is a pause of Token that is not known to have ended.
type pauseEpisode struct {
	Opener    [32]byte   `json:"opener"`
	Since     int64      `json:"since"`
	Approvers [][32]byte `json:"approvers,omitempty"`
	// Maybe: it may have ended, at Last, its last approval.
	Maybe bool  `json:"maybe,omitempty"`
	Last  int64 `json:"last,omitempty"`
}

type tokenPauses struct {
	Pos credits.Position `json:"pos"`
	// Through is the time up to which every call of a member is replayed.
	Through int64          `json:"through,omitempty"`
	Sets    []pauseSet     `json:"sets,omitempty"`
	Open    []pauseEpisode `json:"open,omitempty"`
	Closed  []pauseSpan    `json:"closed,omitempty"`
	// pending are the pause calls not settled yet: a hint that a pause may be open.
	pending [][32]byte
}

// readSets reads on in Registry's set records; complete once the latest is read.
func (e *Env) readSets(ctx context.Context, st *tokenPauses) (bool, error) {
	latest, ok, err := e.Ten.Registry.SignerSetRecord(ctx, -1)
	if err != nil || !ok {
		return false, err
	}
	next := uint64(0)
	if n := len(st.Sets); n > 0 {
		next = st.Sets[n-1].Nonce + 1
	}
	for range setsAStep {
		if next > latest.Nonce {
			return true, nil
		}
		rec, ok, err := e.Ten.Registry.SignerSetRecord(ctx, int64(next))
		if err != nil {
			return false, err
		}
		set := pauseSet{Nonce: next}
		if ok && rec.Kept {
			set.AtMs = rec.RecordedAtMs
			for _, m := range rec.Members {
				set.Wallets = append(set.Wallets, m.NodeWallet)
			}
		}
		st.Sets = append(st.Sets, set)
		next++
	}
	return next > latest.Nonce, nil
}

// approved reports whether the approvals of an pauseEpisode end it at time at: surely under every set Token may have held,
// maybe under one of them, or while the sets are not known.
func (st *tokenPauses) approved(approvers [][32]byte, at int64) (surely, maybe bool) {
	var held []pauseSet
	// forgotten: a set Registry keeps only the hash of may be the one Token held
	forgotten := false
	for _, s := range st.Sets {
		switch {
		case s.Wallets == nil:
			forgotten = true
		case s.AtMs > at:
		case s.AtMs <= at-setLagMs:
			held, forgotten = []pauseSet{s}, false // the older ones are gone
		default:
			held = append(held, s)
		}
	}
	if forgotten || len(held) == 0 {
		return false, true
	}
	surely = true
	for _, s := range held {
		count := 0
		for _, a := range approvers {
			if slices.Contains(s.Wallets, a) {
				count++
			}
		}
		ends := count >= cert.ThresholdsOf(len(s.Wallets)).U
		surely, maybe = surely && ends, maybe || ends
	}
	return surely, maybe
}

// replayPause is Token's pause as one successful call of a member changes it.
func (st *tokenPauses) replayPause(c credits.ContractTx) {
	switch c.Method {
	case "pause":
		// a further pause joins the open one; where that one may have ended, this may open another, and both are kept
		if !slices.ContainsFunc(st.Open, func(x pauseEpisode) bool { return !x.Maybe }) {
			st.Open = append(st.Open, pauseEpisode{Opener: c.Source, Since: c.TimeMs})
		}
	case "approveUnpause":
		kept := st.Open[:0]
		for _, x := range st.Open {
			if !slices.Contains(x.Approvers, c.Source) {
				x.Approvers = append(x.Approvers, c.Source)
			}
			surely, maybe := st.approved(x.Approvers, c.TimeMs)
			x.Maybe, x.Last = x.Maybe || maybe, c.TimeMs
			switch {
			case !surely:
				kept = append(kept, x)
			case len(st.Closed) < maxPauses:
				st.Closed = append(st.Closed, pauseSpan{Wallet: x.Opener, Start: x.Since, End: c.TimeMs})
			}
		}
		st.Open = kept
	}
}

// tokenPauses reads on in Token's history, of the members' calls only; complete once it is read down to the newest
// row. It replays up to the first call still open and keeps that place: the wait for a call is at most
// credits.GiveUpBlocks, after which one without a state row changed nothing.
func (e *Env) tokenPauses(ctx context.Context, members map[[32]byte]bool) (*tokenPauses, bool, error) {
	st := &tokenPauses{}
	if err := e.load(tokenPausesReport, st); err != nil {
		return nil, false, err
	}
	deep, ok := e.deepSeq()
	if !ok {
		return st, false, nil
	}
	switch all, err := e.readSets(ctx, st); {
	case err != nil:
		return nil, false, fmt.Errorf("loops: %w", err)
	case !all:
		return st, false, e.save(tokenPausesReport, st)
	}
	for _, set := range st.Sets {
		for _, w := range set.Wallets {
			members[w] = true
		}
	}
	s := &e.pauses
	s.History, s.Contract, s.MaxPages = e.Chain, key32(e.Cfg.Contracts.Token), tokenPausePages
	s.Want = func(c credits.ContractTx) bool {
		return c.Kind == credits.KindCall && !c.Malformed && members[c.Source] &&
			(c.Method == "pause" || c.Method == "approveUnpause")
	}
	scan, err := s.Scan(ctx, st.Pos, deep)
	if err != nil {
		return nil, false, fmt.Errorf("loops: Token's history: %w", err)
	}
	if !scan.Complete {
		return st, false, e.save(tokenPausesReport, st)
	}
	block, err := e.Chain.Block(ctx, deep)
	if err != nil {
		return nil, false, fmt.Errorf("loops: block %d: %w", deep, err)
	}
	through := block.TimeMs
	before := func(a, b credits.TxID) bool { return a.Seq < b.Seq || a.Seq == b.Seq && a.Index < b.Index }
	var first *credits.TxID
	for _, p := range scan.Pending {
		// without a state row GiveUpBlocks after it, it changed nothing; measured against the chain, not the history,
		// which may get no newer row
		if p.StateTx == (credits.TxID{}) && deep-p.ID.Seq > credits.GiveUpBlocks {
			continue
		}
		if first == nil {
			first, through = &p.ID, min(through, p.TimeMs)
		}
		if p.Method == "pause" && p.State != credits.StateFailed {
			st.pending = append(st.pending, p.Source)
		}
	}
	for _, c := range scan.Calls {
		if c.Known && (first == nil || before(c.ID, *first)) {
			st.replayPause(c.ContractTx)
		}
	}
	// everything before the first open call is replayed; what is from it on is read again
	last := credits.TxID{Seq: deep, Index: math.MaxInt32}
	if first != nil {
		last = credits.TxID{Seq: first.Seq, Index: first.Index - 1}
	}
	st.Pos = credits.Position{Last: last, Approximate: true}
	st.Through = max(st.Through, through)
	return st, true, e.save(tokenPausesReport, st)
}

type vaultPauses struct {
	Next   uint64         `json:"next"`
	Open   bool           `json:"open,omitempty"`
	Opener common.Address `json:"opener"`
	Since  int64          `json:"since,omitempty"`
	Closed []pauseSpan    `json:"closed,omitempty"`
}

var (
	topicPaused   = crypto.Keccak256Hash([]byte("PauseApplied(address,bool,uint64)"))
	topicUnpaused = crypto.Keccak256Hash([]byte("Unpaused(uint64,bool)"))
)

// vaultPauses reads on in the vault's events up to the finalized block, a bounded number of windows a call.
func (e *Env) vaultPauses(ctx context.Context) (*vaultPauses, bool, error) {
	st := &vaultPauses{}
	if err := e.load(vaultPausesReport, st); err != nil {
		return nil, false, err
	}
	st.Next = max(st.Next, e.Cfg.Polygon.VaultDeployBlock)
	final, window := e.Finalized.Number.Uint64(), max(e.Cfg.Polygon.LogWindow, 1)
	for range walkWindows {
		if st.Next > final {
			break
		}
		to := min(final, st.Next+window-1)
		logs, err := e.Polygon.Logs(ctx, ethereum.FilterQuery{FromBlock: new(big.Int).SetUint64(st.Next),
			ToBlock: new(big.Int).SetUint64(to), Addresses: []common.Address{vaultAddress(e)},
			Topics: [][]common.Hash{{topicPaused, topicUnpaused}}})
		if err != nil {
			return nil, false, e.evmError(err)
		}
		for _, l := range logs {
			h, err := e.Polygon.Header(ctx, l.BlockNumber)
			if err != nil {
				return nil, false, e.evmError(err)
			}
			at := int64(h.Time) * 1000
			switch {
			case l.Topics[0] == topicUnpaused:
				if st.Open && len(st.Closed) < maxPauses {
					st.Closed = append(st.Closed, pauseSpan{Signer: st.Opener, Start: st.Since, End: at})
				}
				st.Open = false
			case len(l.Topics) == 2:
				if !st.Open {
					st.Open, st.Opener, st.Since = true, common.BytesToAddress(l.Topics[1].Bytes()), at
				}
			default:
				return nil, false, fmt.Errorf("loops: vault pause event of %d topics", len(l.Topics))
			}
		}
		st.Next = to + 1
		if err := e.save(vaultPausesReport, st); err != nil {
			return nil, false, err
		}
	}
	return st, st.Next > final, nil
}
