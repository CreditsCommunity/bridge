package loops

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// The pause histories Decision 28 counts: Token's, replayed from its calls, and the vault's, from its events. Both are
// read from the start and kept, so that every relayer gets the same spans.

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

type tokenPauses struct {
	Pos credits.Position `json:"pos"`
	// Set is the nonce of the set Members is; none read yet while Members is empty.
	Set       uint64      `json:"set"`
	Members   [][32]byte  `json:"members,omitempty"`
	Open      bool        `json:"open,omitempty"`
	Opener    [32]byte    `json:"opener"`
	Since     int64       `json:"since,omitempty"`
	Approvers [][32]byte  `json:"approvers,omitempty"`
	Closed    []pauseSpan `json:"closed,omitempty"`
	// Unsure are the wallets with a pause of unknown outcome.
	Unsure [][32]byte `json:"unsure,omitempty"`
	// pending are the pause calls not deep yet: a hint that a pause may be open.
	pending [][32]byte
}

func text(c credits.ContractTx, i int) (string, bool) {
	if i >= len(c.Params) || c.Params[i] == nil || c.Params[i].VString == nil {
		return "", false
	}
	return *c.Params[i].VString, true
}

func pauseCall(c credits.ContractTx) bool {
	if c.Kind != credits.KindCall || c.Malformed {
		return false
	}
	switch c.Method {
	case "pause", "approveUnpause":
		return true
	case "relay":
		t, ok := text(c, 0)
		return ok && (t == cert.SignerSet.Name() || t == cert.Genesis.Name())
	}
	return false
}

// setWallets is the node wallets of a set's payload ("signer:nodeWallet:evmWallet,..."; of the genesis before "|").
func setWallets(payload string) (out [][32]byte) {
	set, _, _ := strings.Cut(payload, "|")
	for _, row := range strings.Split(set, ",") {
		parts := strings.Split(row, ":")
		if len(parts) != 3 {
			return nil
		}
		k := key32(parts[1])
		if k == ([32]byte{}) {
			return nil
		}
		out = append(out, k)
	}
	return out
}

// tokenPauses reads on in Token's history; complete once it is read down to the newest row.
func (e *Env) tokenPauses(ctx context.Context) (*tokenPauses, bool, error) {
	st := &tokenPauses{}
	if err := e.load(tokenPausesReport, st); err != nil {
		return nil, false, err
	}
	deep, ok := e.deepSeq()
	if !ok {
		return st, false, nil
	}
	s := &e.pauses
	s.History, s.Contract, s.Want, s.MaxPages = e.Chain, key32(e.Cfg.Contracts.Token), pauseCall, tokenPausePages
	scan, err := s.Scan(ctx, st.Pos, deep)
	if err != nil {
		return nil, false, fmt.Errorf("loops: Token's history: %w", err)
	}
	if !scan.Complete {
		return st, false, nil
	}
	for _, c := range scan.Calls {
		if err := e.replayPause(ctx, st, c); err != nil {
			return nil, false, err
		}
	}
	st.Pos = scan.Position
	for _, c := range scan.Pending {
		if c.Method == "pause" && c.State != credits.StateFailed {
			st.pending = append(st.pending, c.Source)
		}
	}
	return st, true, e.save(tokenPausesReport, st)
}

// replayPause is Token's pause as one successful call changes it.
func (e *Env) replayPause(ctx context.Context, st *tokenPauses, c credits.Settled) error {
	switch c.Method {
	case "relay":
		fields, ok1 := text(c.ContractTx, 1)
		payload, ok2 := text(c.ContractTx, 2)
		wallets := setWallets(payload)
		if !ok1 || !ok2 || wallets == nil {
			return nil
		}
		nonce := uint64(0)
		if t, _ := text(c.ContractTx, 0); t == cert.SignerSet.Name() {
			f, err := cert.Parse(cert.SignerSet, fields, payload)
			if err != nil {
				return nil
			}
			n, ok := new(big.Int).SetString(f.Fields[0], 10)
			if !ok || !n.IsUint64() {
				return nil
			}
			// an older set relayed again changes nothing
			if nonce = n.Uint64(); st.Members != nil && nonce <= st.Set {
				return nil
			}
		} else if st.Members != nil {
			return nil
		}
		st.Set, st.Members = nonce, wallets
	case "pause":
		if !c.Known {
			if !slices.Contains(st.Unsure, c.Source) {
				st.Unsure = append(st.Unsure, c.Source)
			}
			return nil
		}
		if !st.Open {
			st.Open, st.Opener, st.Since, st.Approvers = true, c.Source, c.TimeMs, nil
		}
	case "approveUnpause":
		if !c.Known || !st.Open {
			return nil
		}
		if st.Members == nil {
			// no set was relayed yet: the members are those of the genesis
			set, ok, err := e.Ten.Registry.SignerSetRecord(ctx, 0)
			if err != nil {
				return fmt.Errorf("loops: %w", err)
			}
			if !ok || !set.Kept {
				return fmt.Errorf("loops: Token's history: the members of set 0 are not at hand")
			}
			for _, m := range set.Members {
				st.Members = append(st.Members, m.NodeWallet)
			}
		}
		if !slices.Contains(st.Approvers, c.Source) {
			st.Approvers = append(st.Approvers, c.Source)
		}
		count := 0
		for _, a := range st.Approvers {
			if slices.Contains(st.Members, a) {
				count++
			}
		}
		if count >= cert.ThresholdsOf(len(st.Members)).U {
			if len(st.Closed) < maxPauses {
				st.Closed = append(st.Closed, pauseSpan{Wallet: st.Opener, Start: st.Since, End: c.TimeMs})
			}
			st.Open, st.Approvers = false, nil
		}
	}
	return nil
}

type vaultPauses struct {
	Next      uint64         `json:"next"`
	Open      bool           `json:"open,omitempty"`
	Opener    common.Address `json:"opener"`
	Since     int64          `json:"since,omitempty"`
	FullUntil int64          `json:"fullUntil,omitempty"`
	Closed    []pauseSpan    `json:"closed,omitempty"`
}

var (
	topicPaused   = crypto.Keccak256Hash([]byte("PauseApplied(address,bool,uint64)"))
	topicUnpaused = crypto.Keccak256Hash([]byte("Unpaused(uint64,bool)"))
)

// close ends the open pause at end, the end of its full level if that came first.
func (st *vaultPauses) close(end int64) {
	if st.FullUntil > 0 {
		end = min(end, st.FullUntil)
	}
	if len(st.Closed) < maxPauses {
		st.Closed = append(st.Closed, pauseSpan{Signer: st.Opener, Start: st.Since, End: end})
	}
	st.Open, st.FullUntil = false, 0
}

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
			// a full level that ran out ends the pause before the next one
			if st.Open && st.FullUntil > 0 && st.FullUntil <= at {
				st.close(at)
			}
			switch {
			case l.Topics[0] == topicUnpaused:
				if st.Open {
					st.close(at)
				}
			case len(l.Topics) == 2 && len(l.Data) == 64:
				if !st.Open {
					st.Open, st.Opener, st.Since = true, common.BytesToAddress(l.Topics[1].Bytes()), at
				}
				until := new(big.Int).SetBytes(l.Data[32:])
				if l.Data[31] == 1 && until.IsInt64() && until.Int64() < 1<<52 {
					st.FullUntil = until.Int64() * 1000
				}
			default:
				return nil, false, fmt.Errorf("loops: vault pause event of %d topics and %d bytes", len(l.Topics), len(l.Data))
			}
		}
		st.Next = to + 1
		if err := e.save(vaultPausesReport, st); err != nil {
			return nil, false, err
		}
	}
	return st, st.Next > final, nil
}
