package loops

// What the process that runs the steps needs of them (package relayer).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"maps"
	"math/big"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// Adopt takes into e the values of from's cycle: what its Refresh read and what its watchdog found, and empties e's
// alarms. Each step has its own Env, so that a step that outlives its deadline shares nothing with the next ones;
// neither e nor from may be running.
func (e *Env) Adopt(from *Env) {
	e.lines.Next(e.log())
	e.View, e.Health, e.Finalized, e.headReadAt = from.View, from.Health, from.Finalized, from.headReadAt
	e.AdoptVerdict(from)
	e.Self.MemberIndex, e.Alarms = from.Self.MemberIndex, nil
}

// AlarmHeadStale: the node's head, read again before a step because the cycle is slow, could not be read or says the
// node is no longer in sync: what needs a block at depth (Burns, Credits, withdrawals, the archive) is not signed.
const AlarmHeadStale = "head-stale"

// HeadAge is how long ago the node's head of this Env was read.
func (e *Env) HeadAge() time.Duration {
	if e.headReadAt.IsZero() {
		return 0
	}
	return e.Clock.Now().Sub(e.headReadAt)
}

// Rehead reads the node's head again, in a cycle that has become slow (stress S3-4): a head holds for 60 s (spec 7.4),
// so the steps that come later in such a cycle would sign nothing, in every cycle. The new reading says whether the
// node is still in sync and whether a block became uncertain; it vouches for no block above cycleHead, the head the cycle
// started with, which is the one the watchdog saw. The time of the cycle, View.NowMs, stays.
func (e *Env) Rehead(ctx context.Context, cycleHead int64) error {
	e.Health, e.Seen = credits.Health{}, credits.Health{}
	read := e.Clock.Now()
	h, err := e.Watch.Update(ctx)
	if err != nil {
		e.alarm(AlarmHeadStale, "critical", false, "details", "the node's head could not be read again: "+err.Error())
		return fmt.Errorf("loops: %w", err)
	}
	e.Health, e.headReadAt, e.Seen = h.Under(cycleHead), read, h
	if !h.Synced {
		e.alarm(AlarmHeadStale, "critical", false, "details", "the node is not in sync: nothing that needs a block "+
			"at depth is signed", "head", h.Head, "headTimeMs", h.HeadTimeMs)
	}
	return nil
}

// AdoptHead takes the head that from read again, and nothing else.
func (e *Env) AdoptHead(from *Env) { e.Health, e.headReadAt = from.Health, from.headReadAt }

// leftToTheStep is for a claim signed from a block that now has another hash: nothing is signed here.
// WithdrawalStep makes it from Custody's record, which it checks again, if it still comes to the id: one it has not
// gone past, or one on its list of compacted ids. Where it cannot, there is an alarm.
func (e *Env) leftToTheStep(ctx context.Context, id uint64, hash [32]byte) error {
	if e.Ten.Custody == nil {
		return nil
	}
	w, kept, err := e.Ten.Custody.Withdrawal(ctx, id)
	if err != nil {
		return fmt.Errorf("loops: withdrawal %d: %w", id, err)
	}
	next, err := e.Ten.Custody.NextWithdrawalID(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	cursor, err := e.Store.Cursor(store.CurNextWithdrawalToSign)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	old, err := e.oldList()
	if err != nil {
		return err
	}
	switch {
	case kept && w.Hash != hash || !kept && id >= next:
		e.alarm(AlarmCertConflict, "critical", true, "withdrawalId", id,
			"error", "signed from a replaced block, and Custody does not record that claim")
	case id < cursor && !slices.Contains(old, id):
		e.alarm(AlarmCertConflict, "critical", true, "withdrawalId", id,
			"error", "signed from a replaced block, and no step comes to it again")
	}
	return nil
}

// Republish writes again the claim file of a withdrawal this relayer signed, when it is gone (spec 7.9, restarts).
// The claim is taken from the published withdrawal, else from Custody, else from Token's request, and must be the
// one the store holds: nothing else is signed. It is only a file written again, under no rule of a first signature: after
// a change of key, when the claim may be a former key's, it is left to resignClaims.
func (e *Env) Republish(ctx context.Context, id uint64) error {
	if e.Rotated {
		return nil
	}
	signed, ok, err := e.Store.SignedWithdrawal(id)
	// one without its block is published once the block is found
	if err != nil || !ok || e.Signer == nil || len(signed.BlockHash) == 0 {
		return err
	}
	if _, published, err := e.Pub.GetClaim(id); err != nil || published {
		return err
	}
	version := e.Version
	defer func() { e.Version = version }()
	var claim eip712.Claim
	found := false
	f, ok, err := e.Pub.GetWithdrawal(id)
	if err != nil {
		return fmt.Errorf("loops: withdrawal %d: %w", id, err)
	}
	if ok {
		amount, good := new(big.Int).SetString(f.Amount, 10)
		creditsTo, err := hash32(f.CreditsTo)
		to, err1 := address(f.To)
		fallback, err2 := address(f.Fallback)
		if good && amount.Sign() > 0 && errors.Join(err, err1, err2) == nil {
			claim = eip712.Claim{WithdrawalID: id, Kind: f.Kind, To: to, Amount: amount, CreditsTo: creditsTo,
				Fallback: fallback}
			// the file as it was first written
			found, e.Version = eip712.HashStruct(claim) == signed.ClaimHash, f.Version
		}
	}
	if !found && e.Ten.Custody != nil {
		w, ok, err := e.Ten.Custody.Withdrawal(ctx, id)
		if err != nil {
			return fmt.Errorf("loops: withdrawal %d: %w", id, err)
		}
		if ok {
			claim = w.Claim()
			found, e.Version = eip712.HashStruct(claim) == signed.ClaimHash, version
		}
	}
	if !found && e.Ten.Token != nil {
		b, err := e.burnRequest(ctx, id)
		switch {
		case errors.Is(err, errWait), errors.Is(err, archive.ErrReplaying):
			return nil // WithdrawalStep or the next start publishes it
		case err != nil:
			return err
		}
		claim = eip712.Claim{WithdrawalID: id, Kind: b.Kind, To: b.To, Amount: big.NewInt(int64(b.Amount)),
			CreditsTo: b.CreditsTo, Fallback: b.Fallback}
		found, e.Version = eip712.HashStruct(claim) == signed.ClaimHash, version
	}
	if !found {
		e.alarm(AlarmCertConflict, "critical", true, "withdrawalId", id, "error", "the signed claim is nowhere")
		return nil
	}
	if !e.Health.SafeToSign(signed.Seq) {
		return fmt.Errorf("loops: withdrawal %d: its block is not safe to sign from: %w", id, ErrRefused)
	}
	block, err := e.Chain.Block(ctx, signed.Seq)
	if err != nil {
		return fmt.Errorf("loops: block %d: %w", signed.Seq, err)
	}
	if !bytes.Equal(block.Hash, signed.BlockHash) {
		return e.leftToTheStep(ctx, id, signed.ClaimHash)
	}
	return e.publishClaim(claim, signed.Seq, signed.BlockHash, true)
}

// hash32 is a published 0x hash of 32 bytes.
func hash32(s string) (h [32]byte, err error) {
	b, err := hexutil.Decode(s)
	if err != nil || len(b) != len(h) {
		return h, fmt.Errorf("loops: not 32 bytes: %q", s)
	}
	copy(h[:], b)
	return h, nil
}

// address is a published 0x address.
func address(s string) (common.Address, error) {
	if !common.IsHexAddress(s) {
		return common.Address{}, fmt.Errorf("loops: not an address: %q", s)
	}
	return common.HexToAddress(s), nil
}

// AdoptVerdict takes into e what the watchdog's run left in w.
func (e *Env) AdoptVerdict(w *Env) {
	e.WatchdogOK, e.Invariant, e.guard, e.openSuspicion = w.WatchdogOK, w.Invariant, w.guard, w.openSuspicion
	e.Waits = w.Waits
}

// AdoptReading takes from's reading of the node, vouching for no block above the head e has: the head of the verdict.
func (e *Env) AdoptReading(from *Env) {
	e.Health, e.headReadAt = from.Health.Under(e.Health.Head), from.headReadAt
}

// Snapshot is a copy of the values and the verdict of e that shares nothing e's next run writes.
func (e *Env) Snapshot() *Env {
	c := &Env{Self: e.Self, Clock: e.Clock}
	c.Adopt(e)
	c.Self.MemberIndex = maps.Clone(e.Self.MemberIndex)
	c.Waits, c.guard.failing = slices.Clone(e.Waits), slices.Clone(e.guard.failing)
	if s := e.guard.slashes; s != nil {
		c.guard.slashes = &matchedSlashes{next: s.next, unmatched: maps.Clone(s.unmatched)}
	}
	c.View.Copies = maps.Clone(e.View.Copies)
	for t, set := range c.View.Copies {
		set.Members = slices.Clone(set.Members)
		c.View.Copies[t] = set
	}
	if m := e.View.MintMismatch; m != nil {
		x := *m
		c.View.MintMismatch = &x
	}
	if l := e.View.BlockDepositLimit; l != nil {
		x := *l
		c.View.BlockDepositLimit = &x
	}
	if g := e.View.Genesis; g != nil {
		x := *g
		c.View.Genesis = &x
	}
	if e.Finalized != nil {
		c.Finalized = types.CopyHeader(e.Finalized)
	}
	return c
}

// NoVerdict is that of a watchdog that did not finish: a failed one, with a suspicion open.
func (e *Env) NoVerdict() {
	e.AdoptVerdict(&Env{Invariant: InvariantUnknown, openSuspicion: true})
}

// ImportGenesis takes back into the store a genesis this relayer signed and published, as SignGenesis keeps it:
// without its text in the record, so that the pipeline never relays it, and with the text kept apart. The caller
// has checked the signature.
func ImportGenesis(st StoreAPI, f cert.Fact, structHash [32]byte, sig [65]byte, atMs int64) error {
	text, err := json.Marshal(signedText{f.FieldsText(), f.Payload})
	if err != nil {
		return fmt.Errorf("loops: genesis: %w", err)
	}
	if err := st.PutReport(stateGenesisFact, text); err != nil {
		return fmt.Errorf("loops: genesis: %w", err)
	}
	if err := st.RecordFact(store.CertRecord{Type: f.Type, Key: f.Key(), Hash: structHash, AtMs: atMs}); err != nil {
		return fmt.Errorf("loops: genesis: %w", err)
	}
	if err := st.SetCertSig(f.Type, f.Key(), structHash, sig); err != nil {
		return fmt.Errorf("loops: genesis: %w", err)
	}
	return nil
}
