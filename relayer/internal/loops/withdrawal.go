package loops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/merkle"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	// AlarmStoredHash is a Custody record whose hash is not that of its claim.
	AlarmStoredHash = "stored-hash"
	// AlarmWithdrawalGone is a withdrawal Custody keeps neither the record nor a bucket root of.
	AlarmWithdrawalGone = "withdrawal-gone"

	// delayThreshold is the net amount from which a single pause holds a withdrawal back (Token and the vault).
	delayThreshold = 1_000_000_000 // 1,000 USDC
	withdrawPage   = 64
	// withdrawScan bounds the ids one WithdrawalStep looks at.
	withdrawScan = 4096
	// bucketSize is the records of one of Custody's bucket roots.
	bucketSize = 256
	// falseClaimAhead is how far above Custody's next id a claim is false by its id alone.
	falseClaimAhead = 64

	tokenPauseSingle, tokenPauseFull = 1, 2
)

// falseClaimTo is the recipient of the false claim the colluders share.
var falseClaimTo = common.Address{19: 0xfc}

// errWait ends a step without an error: this id and the later ones wait.
var errWait = errors.New("loops: wait")

// WithdrawalStep signs the vault Claim of each of Custody's withdrawal records, by id (spec 7.4): only of a record
// that is Token's own burn request and whose hash is that of the claim, once it is deep, and written to the store
// first. A mismatch stops at its id; no id is skipped. During a pause by one relayer only withdrawals below
// delayThreshold are signed; the others are left for after it.
//
// The depth of a record counts from the head at which this relayer first saw it, kept in the store. That is not below
// the block of the relay that made it, so nothing is signed earlier than allowed; unlike a search of Custody's
// history it also holds for a relay made through another contract, which Custody's history does not show.
func WithdrawalStep(ctx context.Context, e *Env) error {
	if _, ok := e.deepSeq(); !ok || !e.WatchdogOK || e.View.TokenPause.Kind == tokenPauseFull ||
		e.View.MintMismatch != nil || e.Ten.Custody == nil || e.Ten.Token == nil || e.withheldAll() {
		return nil
	}
	if e.Cfg.Polygon.ChainID == 0 || vaultAddress(e) == (common.Address{}) {
		return nil
	}
	next, err := e.Ten.Custody.NextWithdrawalID(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if e.Faults.Has(faults.FalseClaim) {
		if err := e.signFalseClaim(ctx, next); err != nil {
			return err
		}
	}
	cursor, err := e.Store.Cursor(store.CurNextWithdrawalToSign)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	// Everything is read and dated before anything is signed, so that records do not wait for depth one page after
	// another. A record that cannot be read stops at its id: those before it are signed all the same.
	var records []contracts.Withdrawal
	var seqs []int64
	var readErr error
	start := e.Clock.Now()
	over := func() bool { return e.Clock.Now().Sub(start) > stepBudget }
	for id := cursor; id < next && id-cursor < withdrawScan && readErr == nil && !over(); {
		page, err := e.withdrawals(ctx, id, over)
		if readErr = err; err != nil || len(page) == 0 {
			break
		}
		dated, err := e.firstSeen(ctx, page)
		if err != nil {
			return err
		}
		records, seqs = append(records, page...), append(seqs, dated...)
		id = page[len(page)-1].ID + 1
	}
	advancing := true
	for i, w := range records {
		// at least one is signed a step, however long the reading took
		if i > 0 && over() {
			break
		}
		done, err := e.withdrawal(ctx, w, seqs[i])
		if err != nil {
			return ignoreWait(err)
		}
		if advancing = advancing && done; advancing {
			if err := e.Store.SetCursor(store.CurNextWithdrawalToSign, w.ID+1); err != nil {
				return fmt.Errorf("loops: %w", err)
			}
			// it is not read again
			if err := e.Store.DeleteReport(seenWithdrawal(w.ID)); err != nil {
				return fmt.Errorf("loops: %w", err)
			}
		}
	}
	return ignoreWait(readErr)
}

func ignoreWait(err error) error {
	if errors.Is(err, errWait) {
		return nil
	}
	return err
}

func (e *Env) withheldAll() bool { return e.Faults.Arg(faults.Withhold) == "all" }

// withdrawals is the records from id on, without a gap: Custody's kept ones, else, for those it compacted, ones
// rebuilt from Token's requests and proven by Custody's bucket root.
func (e *Env) withdrawals(ctx context.Context, id uint64, over func() bool) ([]contracts.Withdrawal, error) {
	page, err := e.Ten.Custody.WithdrawalsFrom(ctx, id, withdrawPage)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	if len(page) > 0 && page[0].ID > id {
		return e.compacted(ctx, id, page[0].ID, over)
	}
	for i, w := range page {
		if w.ID != id+uint64(i) {
			return nil, fmt.Errorf("loops: Custody gave withdrawal %d where %d belongs", w.ID, id+uint64(i))
		}
	}
	return page, nil
}

// compacted is the withdrawals from id to the end of its bucket, at most to kept (the first id Custody still keeps).
func (e *Env) compacted(ctx context.Context, id, kept uint64, over func() bool) ([]contracts.Withdrawal, error) {
	bucket := id / bucketSize
	root, ok, err := e.Ten.Custody.WithdrawalRoot(ctx, bucket)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	if !ok {
		e.alarm(AlarmWithdrawalGone, "critical", true, "withdrawalId", id)
		return nil, errWait
	}
	var out []contracts.Withdrawal
	leaves := make([][32]byte, bucketSize)
	for i := range leaves {
		// the records replayed so far are archived, so the next cycle gets further
		if over() {
			return nil, errWait
		}
		n := bucket*bucketSize + uint64(i)
		b, err := e.burnRequest(ctx, n)
		if err != nil {
			return nil, err
		}
		w := contracts.Withdrawal{ID: n, Kind: b.Kind, From: b.From, To: b.To, CreditsTo: b.CreditsTo,
			Fallback: b.Fallback, Amount: b.Amount}
		if w.Amount <= 0 {
			e.alarm(AlarmBurnDiffers, "critical", true, "withdrawalId", n, "error", "no amount")
			return nil, errWait
		}
		w.Hash = eip712.HashStruct(w.Claim())
		leaves[i] = w.Hash
		if n >= id && n < kept {
			out = append(out, w)
		}
	}
	if merkle.Root(leaves) != root {
		e.alarm(AlarmBurnDiffers, "critical", true, "bucket", bucket, "error",
			"Token's requests do not give Custody's bucket root")
		return nil, errWait
	}
	return out, nil
}

// seen is when a record was first read: the node's head then, and the claim it was.
type seen struct {
	Seq  int64    `json:"seq"`
	Hash [32]byte `json:"hash"`
}

func seenWithdrawal(id uint64) string { return "custody-seen/" + strconv.FormatUint(id, 10) }

// firstSeen is, for each record, a block at which Custody already held it: the node's head at the first reading,
// read after the record. A record that changed, or one dated at or before the last uncertain block, is dated again.
func (e *Env) firstSeen(ctx context.Context, records []contracts.Withdrawal) ([]int64, error) {
	info, err := e.Chain.Sync(ctx)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	out := make([]int64, len(records))
	for i, w := range records {
		key := seenWithdrawal(w.ID)
		data, ok, err := e.Store.Report(key)
		if err != nil {
			return nil, fmt.Errorf("loops: %w", err)
		}
		var s seen
		if ok {
			if err := json.Unmarshal(data, &s); err != nil {
				return nil, fmt.Errorf("loops: %s: %w", key, errors.Join(store.ErrCorrupt, err))
			}
		}
		if !ok || s.Hash != w.Hash || s.Seq <= e.Health.LastUncertain {
			s = seen{info.LastBlock, w.Hash}
			if data, err = json.Marshal(s); err != nil {
				return nil, fmt.Errorf("loops: %w", err)
			}
			if err := e.Store.PutReport(key, data); err != nil {
				return nil, fmt.Errorf("loops: %w", err)
			}
		}
		out[i] = s.Seq
	}
	return out, nil
}

// burnRequest is Token's burn request id: Token's own, else the final archived one.
func (e *Env) burnRequest(ctx context.Context, id uint64) (contracts.BurnRecord, error) {
	b, found, err := e.Ten.Token.Burn(ctx, id)
	if err != nil {
		return b, fmt.Errorf("loops: %w", err)
	}
	if found {
		return b, nil
	}
	if e.Records == nil {
		return b, errWait
	}
	rec, err := e.Records.Get(ctx, archive.Burns, id)
	switch {
	case errors.Is(err, archive.ErrNotFound):
		e.alarm(AlarmBurnDiffers, "critical", true, "withdrawalId", id, "error", "Token has no such request")
		return b, errWait
	case errors.Is(err, archive.ErrNotFinal), errors.Is(err, archive.ErrReplaying),
		errors.Is(err, archive.ErrUnverified):
		return b, errWait
	case err != nil:
		return b, e.archiveError(err, id)
	case rec.Burn == nil:
		return b, fmt.Errorf("loops: archived burn %d is empty", id)
	}
	return *rec.Burn, nil
}

// withdrawal checks and signs one record, read at seq. done means nothing is left to sign for its id; errWait that
// this one and the later ones wait.
func (e *Env) withdrawal(ctx context.Context, w contracts.Withdrawal, seq int64) (done bool, err error) {
	signed, ok, err := e.Store.SignedWithdrawal(w.ID)
	if err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	if ok {
		if signed.ClaimHash != w.Hash {
			e.alarm(AlarmCertConflict, "critical", true, "withdrawalId", w.ID, "error", "another claim was signed")
			return false, errWait
		}
		if _, published, err := e.Pub.GetClaim(w.ID); err != nil || published {
			return published, err
		}
	}
	if e.View.TokenPause.Kind == tokenPauseSingle && (w.Kind != 0 || w.Amount >= delayThreshold) {
		return false, nil
	}
	if !e.Health.SafeToSign(seq) {
		return false, errWait
	}
	b, err := e.burnRequest(ctx, w.ID)
	if err != nil {
		return false, err
	}
	record := contracts.BurnRecord{ID: w.ID, Kind: w.Kind, From: w.From, To: w.To, Amount: w.Amount,
		CreditsTo: w.CreditsTo, Fallback: w.Fallback}
	if !sameBurn(record, b) || w.Amount <= 0 {
		e.alarm(AlarmBurnDiffers, "critical", true, "withdrawalId", w.ID, "error", "not Token's request")
		return false, errWait
	}
	claim := w.Claim()
	hash := eip712.HashStruct(claim)
	if hash != w.Hash {
		e.alarm(AlarmStoredHash, "critical", true, "withdrawalId", w.ID)
		return false, errWait
	}
	if !ok {
		block, err := e.Chain.Block(ctx, seq)
		if err != nil {
			return false, fmt.Errorf("loops: block %d: %w", seq, err)
		}
		signed = store.Signed{ID: w.ID, ClaimHash: hash, Seq: seq, BlockHash: block.Hash, AtMs: e.View.NowMs}
		err = e.Store.RecordWithdrawal(signed)
		if errors.Is(err, store.ErrConflict) {
			e.alarm(AlarmCertConflict, "critical", true, "withdrawalId", w.ID, "error", err)
			return false, errWait
		}
		if err != nil {
			return false, fmt.Errorf("loops: withdrawal %d: %w", w.ID, err)
		}
	}
	return true, e.publishClaim(claim, signed.Seq, signed.BlockHash, true)
}

func (e *Env) claimDigest(c eip712.Claim) [32]byte {
	chain := new(big.Int).SetUint64(e.Cfg.Polygon.ChainID)
	return eip712.Digest(eip712.VaultDomain(chain, vaultAddress(e)), c)
}

// publishClaim signs c and publishes the claim file, and with record the withdrawal file beside it. The signature is
// deterministic: signing again after a crash gives the same one.
func (e *Env) publishClaim(c eip712.Claim, seq int64, blockHash []byte, record bool) error {
	sig, err := e.Signer.SignDigest(e.claimDigest(c))
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if e.Faults.Has(faults.NoHTTPS) {
		return nil
	}
	hash := eip712.HashStruct(c)
	f := publish.ClaimFile{
		ChainID: strconv.FormatUint(e.Cfg.Polygon.ChainID, 10), Vault: vaultAddress(e).Hex(),
		WithdrawalID: strconv.FormatUint(c.WithdrawalID, 10), Kind: c.Kind, To: c.To.Hex(), Amount: c.Amount.String(),
		CreditsTo: hexutil.Encode(c.CreditsTo[:]), Fallback: c.Fallback.Hex(), Signer: e.Signer.Address().Hex(),
		Signature: hexutil.Encode(sig[:]), ClaimHash: hexutil.Encode(hash[:]), CreditsBlock: seq,
		CreditsBlockHash: hexutil.Encode(blockHash), Version: e.Version,
	}
	if record {
		// before the claim: the claim file is what marks the id as done
		err := e.Pub.PutWithdrawal(publish.WithdrawalFile{ChainID: f.ChainID, WithdrawalID: f.WithdrawalID,
			Kind: f.Kind, To: f.To, Amount: f.Amount, CreditsTo: f.CreditsTo, Fallback: f.Fallback,
			ClaimHash: f.ClaimHash, CreditsBlock: seq, CreditsBlockHash: f.CreditsBlockHash, Version: e.Version})
		if err != nil {
			return fmt.Errorf("loops: withdrawal %d: %w", c.WithdrawalID, err)
		}
	}
	if err := e.Pub.PutClaim(f); err != nil {
		return fmt.Errorf("loops: claim %d: %w", c.WithdrawalID, err)
	}
	return nil
}

// signFalseClaim is the fault false-claim: a claim of an id Custody does not have, which costs the bond once proven.
// With "collude" every relayer that has the fault signs the same one.
func (e *Env) signFalseClaim(ctx context.Context, next uint64) error {
	to, ahead := e.Signer.Address(), uint64(0)
	if e.Faults.Arg(faults.FalseClaim) == "collude" {
		to = falseClaimTo
	} else {
		ahead = uint64(e.Rand.Intn(falseClaimAhead))
	}
	seq := e.Health.Head
	block, err := e.Chain.Block(ctx, seq)
	if err != nil {
		return fmt.Errorf("loops: block %d: %w", seq, err)
	}
	claim := eip712.Claim{WithdrawalID: next + falseClaimAhead + ahead, To: to,
		Amount: big.NewInt(1_000_000)}
	return e.publishClaim(claim, seq, block.Hash, false)
}
