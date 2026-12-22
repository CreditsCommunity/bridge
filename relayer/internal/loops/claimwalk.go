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

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// The claims the vault accepted, paid or queued, and what is still open of them. A claim Custody records is dropped;
// the others stay until their signers are proven. One whose signers cannot be read (it came through another contract)
// and that is not Custody's payment marks every key of the vault's set at its block: none of them can get a BondClear.
// Only a trace attributes such a claim; what a wrapper's input holds is a hint, for the prover alone.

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
	// selectorTries bounds the places of a wrapper's input tried as a claim call, and maxHints the hints of one claim.
	selectorTries, maxHints = 32, 64
)

// ClaimCall is one frame of a transaction's trace, or the transaction itself.
type ClaimCall struct {
	// Type is the frame's: CALL, DELEGATECALL, CALLCODE, STATICCALL...
	Type string
	// Contract is the one the frame runs as: of a CALL the one called.
	Contract common.Address
	Input    []byte
	// Reverted: the frame, or one above it, did not succeed.
	Reverted bool
}

type claimSig struct {
	Signer common.Address `json:"signer"`
	Sig    hexutil.Bytes  `json:"sig"`
}

// hint is a signed claim found in a transaction: it may not be what the vault got, so it only feeds the prover, which
// checks it against Custody.
type hint struct {
	Claim  storedClaim    `json:"claim"`
	Signer common.Address `json:"signer"`
	Sig    hexutil.Bytes  `json:"sig"`
}

// openClaim is a claim the vault accepted that Custody is not yet known to record.
type openClaim struct {
	Tx    common.Hash `json:"tx"`
	Block uint64      `json:"block"`
	// Claim is what was paid or queued, as the vault's events or a traced call give it; Known is false when neither
	// does (a migration through another contract), and then only Claim's id, kind and amount hold.
	Claim  storedClaim    `json:"claim"`
	Known  bool           `json:"known"`
	Paid   common.Address `json:"paid"`
	Queued bool           `json:"queued,omitempty"`
	// Unattributed: who signed is not established.
	Unattributed bool       `json:"unattributed,omitempty"`
	Sigs         []claimSig `json:"sigs,omitempty"`
	Hints        []hint     `json:"hints,omitempty"`
	// Set is the vault's signers at the block and before it, of an unattributed claim; empty until read.
	Set []common.Address `json:"set,omitempty"`
	// Marked: it is unattributed and not Custody's payment. A later trace can still attribute it.
	Marked bool `json:"marked,omitempty"`
}

type claimWalk struct {
	Next    uint64      `json:"next"`
	Queued  []uint64    `json:"queued,omitempty"`
	Entries []openClaim `json:"entries,omitempty"`
	// Keys are the sets of marked claims the ledger had no more room for; they stay.
	Keys []common.Address `json:"keys,omitempty"`
	Turn int              `json:"turn,omitempty"`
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
			e.addClaim(w, ev)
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
	w.spill()
	// judged, and still too many open
	if len(w.Entries) >= maxOpenClaims {
		e.alarm(AlarmClaimLedgerFull, "critical", true, "open", len(w.Entries))
	}
	marked := 0
	for _, x := range w.Entries {
		if x.Marked {
			marked++
		}
	}
	if marked > 0 || len(w.Keys) > 0 {
		e.alarm(AlarmFalseClaimUnattributed, "critical", true, "claims", marked, "keys", len(w.Keys))
	}
	return w, e.save(claimWalkReport, w)
}

// spill moves the oldest marked claims' keys out of a full ledger.
func (w *claimWalk) spill() {
	for i := 0; i < len(w.Entries) && len(w.Entries) >= maxOpenClaims; {
		x := w.Entries[i]
		if !x.Marked || len(w.Keys)+len(x.Set) > maxMarked {
			i++
			continue
		}
		for _, k := range x.Set {
			if !slices.Contains(w.Keys, k) {
				w.Keys = append(w.Keys, k)
			}
		}
		w.Entries = slices.Delete(w.Entries, i, i+1)
	}
}

// addClaim adds the claim of an event to the ledger.
func (e *Env) addClaim(w *claimWalk, ev evm.ClaimEvent) {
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
	x := openClaim{Tx: ev.TxHash, Block: ev.Block, Known: ev.Claim != nil, Paid: ev.Paid, Queued: ev.Queued,
		Claim: storedClaim{ID: ev.ID, Kind: ev.Kind, Amount: "0"}}
	if ev.Amount != nil {
		x.Claim.Amount = ev.Amount.String()
	}
	if ev.Claim != nil {
		x.Claim = stored(*ev.Claim)
		x.Sigs = e.recoverAll(*ev.Claim, ev.Sigs)
	}
	x.Unattributed = len(x.Sigs) == 0
	w.Entries = append(w.Entries, x)
}

// event is what the vault's event said of an unattributed claim.
func (x *openClaim) event() evm.ClaimEvent {
	ev := evm.ClaimEvent{ID: x.Claim.ID, Kind: x.Claim.Kind, Paid: x.Paid, Queued: x.Queued,
		Amount: x.Claim.claim().Amount}
	if x.Known {
		c := x.Claim.claim()
		ev.Claim = &c
	}
	return ev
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

// unwrap looks for the call the vault got inside a transaction to another contract. ok is false while a source does
// not answer. Only a trace attributes the claim: the CALL frames that ran the vault, not reverted, decoded as the vault
// decodes them, must agree and must be ones the vault takes. Whatever else is found only feeds the prover.
func (e *Env) unwrap(ctx context.Context, x *openClaim) (ok bool) {
	if e.ClaimCalls == nil {
		return true
	}
	calls, traced, err := e.ClaimCalls(ctx, x.Tx)
	if err != nil {
		e.log().Warn("claim calls of a transaction", "tx", x.Tx, "error", err)
		return false
	}
	ev := x.event()
	vault := vaultAddress(e)
	var found eip712.Claim
	var sigs []claimSig
	agree, doubt := false, false
	// the vault's own calls go first, so that no decoy takes their places among the hints
	for _, call := range calls {
		if !traced || call.Type != "CALL" || call.Reverted || call.Contract != vault {
			continue
		}
		c, raw, err := evm.DecodeVaultCall(call.Input)
		if err != nil || !fits(c, ev) {
			continue
		}
		signed := e.recoverAll(c, raw)
		for _, s := range signed {
			x.hint(c, s)
		}
		takes, err := e.vaultTakes(ctx, x.Block, len(raw), signed)
		switch {
		case err != nil:
			e.log().Warn("vault's set", "block", x.Block, "error", err)
			return false
		case !takes:
			doubt = true // the vault ran it, so our reading is wrong
		case !agree:
			agree, found, sigs = true, c, signed
		case eip712.HashStruct(c) != eip712.HashStruct(found) || !sameSigners(sigs, signed):
			doubt = true
		}
	}
	for _, call := range calls {
		if c, raw, fit := findClaim(call.Input, ev); fit {
			for _, s := range e.recoverAll(c, raw) {
				x.hint(c, s)
			}
		}
	}
	if agree && !doubt {
		x.Claim, x.Known, x.Sigs = stored(found), true, sigs
		x.Unattributed, x.Marked, x.Set, x.Hints = false, false, nil, nil
	}
	return true
}

// vaultTakes reports whether the vault, in block, accepts these signatures, given of them: all good, in ascending order,
// at least its threshold and no more than its set, all of the set before or after the block's changes.
func (e *Env) vaultTakes(ctx context.Context, block uint64, given int, signed []claimSig) (bool, error) {
	if len(signed) != given || !slices.IsSortedFunc(signed, func(a, b claimSig) int { return a.Signer.Cmp(b.Signer) }) {
		return false, nil
	}
	for _, at := range []uint64{block, max(block, 1) - 1} {
		_, set, err := e.Vault.Signers(ctx, at)
		if err != nil {
			return false, err
		}
		if len(signed) >= cert.ThresholdsOf(len(set)).T && len(signed) <= len(set) &&
			!slices.ContainsFunc(signed, func(s claimSig) bool { return !slices.Contains(set, s.Signer) }) &&
			len(slices.CompactFunc(slices.Clone(signed), func(a, b claimSig) bool { return a.Signer == b.Signer })) ==
				len(signed) {
			return true, nil
		}
	}
	return false, nil
}

func (x *openClaim) hint(c eip712.Claim, s claimSig) {
	h := hint{stored(c), s.Signer, s.Sig}
	if len(x.Hints) < maxHints && !slices.ContainsFunc(x.Hints, func(o hint) bool {
		return o.Claim == h.Claim && o.Signer == h.Signer
	}) {
		x.Hints = append(x.Hints, h)
	}
}

func sameSigners(a, b []claimSig) bool {
	in := func(list []claimSig) func(claimSig) bool {
		return func(s claimSig) bool {
			return slices.ContainsFunc(list, func(o claimSig) bool { return o.Signer == s.Signer })
		}
	}
	return !slices.ContainsFunc(a, func(s claimSig) bool { return !in(b)(s) }) &&
		!slices.ContainsFunc(b, func(s claimSig) bool { return !in(a)(s) })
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
		done, err := e.judgeOpen(ctx, &w.Entries[at])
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
func (e *Env) judgeOpen(ctx context.Context, x *openClaim) (done bool, err error) {
	if x.Unattributed && len(x.Set) == 0 {
		if x.Set, err = e.vaultSetAt(ctx, x.Block); err != nil {
			return false, fmt.Errorf("loops: vault's set at block %d: %w", x.Block, err)
		}
	}
	view, err := e.viewOpen(ctx, x)
	if err != nil || view == claimMatches {
		return err == nil, err
	}
	if x.Unattributed {
		// with no answer nothing is marked: the claim waits for one
		if !e.unwrap(ctx, x) {
			return false, nil
		}
		if x.Unattributed {
			x.Marked = x.Marked || view == claimFalse && len(x.Set) > 0
			return false, nil
		}
		if view, err = e.viewOpen(ctx, x); err != nil || view == claimMatches {
			return err == nil, err
		}
	}
	if view != claimFalse {
		return false, nil
	}
	for _, s := range x.Sigs {
		if _, proven, err := e.Ten.Custody.FalseClaimOf(ctx, s.Signer); err != nil || !proven {
			return false, err
		}
	}
	return true, nil
}

// viewOpen is what Custody says of an open claim.
func (e *Env) viewOpen(ctx context.Context, x *openClaim) (claimView, error) {
	if x.Known {
		j, err := e.judgeClaim(ctx, x.Claim.claim())
		return j.view, err
	}
	// what was claimed is not known, so it cannot be shown to be Custody's payment
	next, err := e.Ten.Custody.NextWithdrawalID(ctx)
	if err != nil {
		return claimUnknown, fmt.Errorf("loops: %w", err)
	}
	if x.Claim.ID >= next && x.Claim.ID-next < falseClaimAhead {
		return claimUnknown, nil
	}
	return claimFalse, nil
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
