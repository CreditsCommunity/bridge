package loops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// The claims the vault accepted, paid or queued, and what is still open of them. A claim Custody records is dropped;
// the others stay until their signers are proven. One whose signers cannot be read (it came through another contract)
// and that is not Custody's payment marks every key of the vault's set at its block: none of them can get a BondClear.

// AlarmFalseClaimUnattributed stands while the vault took a claim Custody does not record and its signers are unknown.
const AlarmFalseClaimUnattributed = "false-claim-unattributed"

// AlarmClaimLedgerFull: the claims open are too many; the walk stops, and no BondClear is signed past it.
const AlarmClaimLedgerFull = "claim-ledger-full"

const (
	claimWalkReport = "claim-walk"
	// walkWindows bounds the log windows one call reads; the position is stored after each.
	walkWindows = 40
	// maxOpenClaims bounds the ledger, maxQueuedIDs the queued ids remembered and maxMarked the keys marked.
	maxOpenClaims, maxQueuedIDs, maxMarked = 1024, 4096, 2048
	// judged claims of one step, in turn
	judgedClaims = 64
	// selectorTries bounds the places of a wrapper's input tried as a claim call.
	selectorTries = 32
)

// ClaimCall is one call inside a transaction: of a trace, or the transaction itself.
type ClaimCall struct {
	To    common.Address
	Input []byte
	// Reverted: the call, or one above it, did not succeed.
	Reverted bool
}

type claimSig struct {
	Signer common.Address `json:"signer"`
	Sig    hexutil.Bytes  `json:"sig"`
}

// openClaim is a claim the vault accepted that Custody is not yet known to record.
type openClaim struct {
	Tx    common.Hash `json:"tx"`
	Block uint64      `json:"block"`
	// Claim is what was paid or queued; Known is false when the events do not give it (a migration through another
	// contract), and then only Claim's id, kind and amount hold.
	Claim storedClaim `json:"claim"`
	Known bool        `json:"known"`
	// Unattributed: who signed is not established. Sigs are then only signatures found in the transaction's input.
	Unattributed bool       `json:"unattributed,omitempty"`
	Sigs         []claimSig `json:"sigs,omitempty"`
	// Set is the vault's signers at the block and before it, of an unattributed claim; empty until read.
	Set []common.Address `json:"set,omitempty"`
}

type claimWalk struct {
	Next    uint64      `json:"next"`
	Queued  []uint64    `json:"queued,omitempty"`
	Entries []openClaim `json:"entries,omitempty"`
	// Marked are the keys of the sets of unattributed claims that are not Custody's payments.
	Marked []common.Address `json:"marked,omitempty"`
	Turn   int              `json:"turn,omitempty"`
	// complete: the walk reached the finalized block in this call.
	complete bool
}

// walkClaims reads the vault's claim events up to the finalized block, a bounded number of windows a call, and judges
// the open ones.
func (e *Env) walkClaims(ctx context.Context) (*claimWalk, error) {
	if e.Vault == nil || e.Finalized == nil {
		return nil, nil
	}
	w := &claimWalk{}
	if err := e.load(claimWalkReport, w); err != nil {
		return nil, err
	}
	w.Next = max(w.Next, e.Cfg.Polygon.VaultDeployBlock)
	final, window := e.Finalized.Number.Uint64(), max(e.Cfg.Polygon.LogWindow, 1)
	for range walkWindows {
		if w.Next > final || len(w.Entries) >= maxOpenClaims {
			break
		}
		to := min(final, w.Next+window-1)
		events, err := e.Vault.ClaimEvents(ctx, w.Next, to)
		if err != nil {
			return w, e.evmError(err)
		}
		for _, ev := range events {
			e.addClaim(ctx, w, ev)
		}
		w.Next = to + 1
		if err := e.save(claimWalkReport, w); err != nil {
			return w, err
		}
	}
	w.complete = w.Next > final
	if err := e.judgeClaims(ctx, w); err != nil {
		return w, errors.Join(err, e.save(claimWalkReport, w))
	}
	// judged, and still too many open
	if len(w.Entries) >= maxOpenClaims {
		e.alarm(AlarmClaimLedgerFull, "critical", true, "open", len(w.Entries))
	}
	if len(w.Marked) > 0 {
		e.alarm(AlarmFalseClaimUnattributed, "critical", true, "keys", len(w.Marked))
	}
	return w, e.save(claimWalkReport, w)
}

// addClaim adds the claim of an event to the ledger.
func (e *Env) addClaim(ctx context.Context, w *claimWalk, ev evm.ClaimEvent) {
	// a payment from the queue has no signatures of its own: the queued event had them
	if !ev.Queued && ev.Claim != nil && len(ev.Sigs) == 0 && !ev.Undecoded && slices.Contains(w.Queued, ev.ID) {
		return
	}
	if ev.Queued {
		if len(w.Queued) >= maxQueuedIDs {
			w.Queued = w.Queued[1:]
		}
		w.Queued = append(w.Queued, ev.ID)
	}
	x := openClaim{Tx: ev.TxHash, Block: ev.Block, Known: ev.Claim != nil,
		Claim: storedClaim{ID: ev.ID, Kind: ev.Kind, Amount: "0"}}
	if ev.Amount != nil {
		x.Claim.Amount = ev.Amount.String()
	}
	if ev.Claim != nil {
		x.Claim = stored(*ev.Claim)
	}
	if ev.Claim != nil && len(ev.Sigs) > 0 {
		x.Sigs = e.recoverAll(*ev.Claim, ev.Sigs)
	} else {
		x.Unattributed = true
		e.unwrap(ctx, &x, ev)
	}
	w.Entries = append(w.Entries, x)
}

func (e *Env) recoverAll(c eip712.Claim, sigs [][65]byte) (out []claimSig) {
	if c.Amount == nil {
		return nil
	}
	digest := e.claimDigest(c)
	for _, s := range sigs {
		if signer, err := eip712.Recover(digest, s); err == nil {
			out = append(out, claimSig{signer, s[:]})
		}
	}
	return out
}

// unwrap looks for the call the vault got inside a transaction to another contract. A traced call gives the signers. A
// match in the raw input only gives signatures to prove: the wrapper may have passed other ones.
func (e *Env) unwrap(ctx context.Context, x *openClaim, ev evm.ClaimEvent) {
	if e.ClaimCalls == nil {
		return
	}
	calls, traced, err := e.ClaimCalls(ctx, ev.TxHash)
	if err != nil {
		e.log().Warn("claim calls of a transaction", "tx", ev.TxHash, "error", err)
		return
	}
	for _, call := range calls {
		data := call.Input
		if len(data) < 4 {
			continue
		}
		c, sigs, ok := findClaim(data, ev)
		if !ok {
			continue
		}
		x.Claim, x.Known, x.Sigs = stored(c), true, e.recoverAll(c, sigs)
		x.Unattributed = !traced || len(x.Sigs) == 0
		return
	}
}

// findClaim is a claim call in data that fits the event.
func findClaim(data []byte, ev evm.ClaimEvent) (eip712.Claim, [][65]byte, bool) {
	selector := claimSelector()
	for at, tries := 0, 0; tries < selectorTries; tries++ {
		i := bytes.Index(data[at:], selector)
		if i < 0 {
			break
		}
		at += i
		c, sigs, err := evm.DecodeClaimCall(data[at:])
		if err == nil && fits(c, ev) {
			return c, sigs, true
		}
		at++
	}
	return eip712.Claim{}, nil, false
}

func fits(c eip712.Claim, ev evm.ClaimEvent) bool {
	if c.WithdrawalID != ev.ID || c.Kind != ev.Kind || ev.Amount == nil || c.Amount == nil || c.Amount.Cmp(ev.Amount) != 0 {
		return false
	}
	if ev.Claim != nil {
		return eip712.HashStruct(c) == eip712.HashStruct(*ev.Claim)
	}
	return ev.Queued || c.To == ev.Paid || c.Fallback == ev.Paid
}

// judgeClaims reads the vault's set of the claims that need it and judges the open claims in turn.
func (e *Env) judgeClaims(ctx context.Context, w *claimWalk) error {
	n := len(w.Entries)
	drop := map[int]bool{}
	var errs []error
	start, judged := e.Clock.Now(), 0
	for i := range min(n, judgedClaims) {
		at := (w.Turn + i) % n
		done, err := e.judgeOpen(ctx, w, &w.Entries[at])
		if err != nil {
			errs = append(errs, err) // one claim does not stop the others
		}
		drop[at] = done
		judged++
		if ctx.Err() != nil || e.Clock.Now().Sub(start) > stepBudget {
			break
		}
	}
	w.Turn += judged
	kept := w.Entries[:0]
	for i, x := range w.Entries {
		if !drop[i] {
			kept = append(kept, x)
		}
	}
	w.Entries = kept
	if len(kept) > 0 {
		w.Turn %= len(kept)
	} else {
		w.Turn = 0
	}
	return errors.Join(errs...)
}

// judgeOpen judges one open claim; done: nothing is left to do with it.
func (e *Env) judgeOpen(ctx context.Context, w *claimWalk, x *openClaim) (done bool, err error) {
	if x.Unattributed && len(x.Set) == 0 {
		if x.Set, err = e.vaultSetAt(ctx, x.Block); err != nil {
			return false, fmt.Errorf("loops: vault's set at block %d: %w", x.Block, err)
		}
	}
	view := claimFalse
	if x.Known {
		j, err := e.judgeClaim(ctx, x.Claim.claim())
		if err != nil {
			return false, err
		}
		view = j.view
	} else {
		// what was claimed is not known: it is Custody's payment only if nothing shows otherwise, which cannot be
		next, err := e.Ten.Custody.NextWithdrawalID(ctx)
		if err != nil {
			return false, fmt.Errorf("loops: %w", err)
		}
		if x.Claim.ID >= next && x.Claim.ID-next < falseClaimAhead {
			view = claimUnknown
		}
	}
	switch {
	case view == claimMatches:
		return true, nil
	case view == claimUnknown:
		return false, nil
	case x.Unattributed:
		if len(x.Set) == 0 {
			return false, nil
		}
		for _, k := range x.Set {
			if !slices.Contains(w.Marked, k) && len(w.Marked) < maxMarked {
				w.Marked = append(w.Marked, k)
			}
		}
		e.alarm(AlarmFalseClaimUnattributed, "critical", true, "withdrawalId", x.Claim.ID, "tx", x.Tx)
		// signatures found in the input are still to be proven
		if len(x.Sigs) == 0 || !x.Known {
			return true, nil
		}
	}
	for _, s := range x.Sigs {
		if _, proven, err := e.Ten.Custody.FalseClaimOf(ctx, s.Signer); err != nil || !proven {
			return false, err
		}
	}
	return true, nil
}

// vaultSetAt is the signers the vault had in block or just before it.
func (e *Env) vaultSetAt(ctx context.Context, block uint64) ([]common.Address, error) {
	_, out, err := e.Vault.Signers(ctx, block)
	if err != nil {
		return nil, err
	}
	out = slices.Clone(out)
	if block > 0 {
		_, before, err := e.Vault.Signers(ctx, block-1)
		if err != nil {
			return nil, err
		}
		for _, k := range before {
			if !slices.Contains(out, k) {
				out = append(out, k)
			}
		}
	}
	return out, nil
}

// claimSelector is the selector of the vault's claim.
func claimSelector() []byte {
	return crypto.Keccak256([]byte("claim((uint64,uint8,address,uint256,bytes32,address),bytes[])"))[:4]
}
