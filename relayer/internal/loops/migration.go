package loops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// claimDelayMaxMs is the longest random wait before a claim is sent, so that the relayers do not all pay at once.
const claimDelayMaxMs = 120_000

// MigrationClaimsStep sends to the vault the signed kind 1 claims not yet on it, from migrationTime (spec 8.10): before
// it the vault pays the fallback at once. The gas is not refunded, so each relayer makes one attempt per claim, and
// another only if it is certain that nothing was sent.
func MigrationClaimsStep(ctx context.Context, e *Env) error {
	if !e.Health.Synced || !e.WatchdogOK || e.View.TokenPause.Kind == tokenPauseFull || e.View.MintMismatch != nil ||
		e.Finalized == nil || e.Vault == nil || e.Submitter == nil || e.Cfg.Polygon.ChainID == 0 || e.withheldAll() {
		return nil
	}
	fin := e.Finalized.Number.Uint64()
	from, err := e.Vault.MigrationTime(ctx, fin)
	if err != nil {
		return e.evmError(err)
	}
	// the time of a finalized header is not ahead of the block that will hold the claim
	if from == 0 || e.Finalized.Time < from {
		return nil
	}
	ids, err := e.Store.Unpaid()
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	var signers []common.Address
	var need int
	var errs []error
	for _, id := range ids {
		claim, ok, err := e.ownClaim(id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !ok || claim.Kind != 1 {
			continue
		}
		claimed, err := e.Vault.Claimed(ctx, id, fin)
		if err != nil {
			return e.evmError(err)
		}
		if claimed {
			if err := e.Store.SetClaimed(id); err != nil {
				return fmt.Errorf("loops: %w", err)
			}
			continue
		}
		if signers == nil {
			if _, signers, err = e.Vault.Signers(ctx, fin); err != nil {
				return e.evmError(err)
			}
			if need, _, err = e.Vault.Thresholds(ctx, fin); err != nil {
				return e.evmError(err)
			}
		}
		if err := e.submitClaim(ctx, claim, signers, need); err != nil {
			errs = append(errs, fmt.Errorf("loops: claim %d: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// ownClaim is the claim this relayer signed for id, from its own file, checked against the store's record.
func (e *Env) ownClaim(id uint64) (c eip712.Claim, ok bool, err error) {
	signed, ok, err := e.Store.SignedWithdrawal(id)
	if err != nil || !ok {
		return c, false, err
	}
	f, ok, err := e.Pub.GetClaim(id)
	if err != nil || !ok {
		return c, false, err
	}
	amount, good := new(big.Int).SetString(f.Amount, 10)
	creditsTo, err := hexutil.Decode(f.CreditsTo)
	if !good || amount.Sign() <= 0 || amount.BitLen() > 256 || err != nil || len(creditsTo) != 32 {
		return c, false, fmt.Errorf("loops: own claim file %d: %w", id, store.ErrCorrupt)
	}
	c = eip712.Claim{WithdrawalID: id, Kind: f.Kind, To: common.HexToAddress(f.To), Amount: amount,
		CreditsTo: [32]byte(creditsTo), Fallback: common.HexToAddress(f.Fallback)}
	if eip712.HashStruct(c) != signed.ClaimHash {
		return c, false, fmt.Errorf("loops: own claim file %d is not the recorded claim: %w", id, store.ErrCorrupt)
	}
	return c, true, nil
}

// submitClaim sends c once, after a random delay and with need signatures.
func (e *Env) submitClaim(ctx context.Context, c eip712.Claim, signers []common.Address, need int) error {
	key := "claim/" + strconv.FormatUint(c.WithdrawalID, 10)
	state, known, err := e.Store.IntentState(key)
	if err != nil || known && state != store.IntentPending {
		return err
	}
	due, err := e.claimDue(c.WithdrawalID)
	if err != nil || e.View.NowMs < due {
		return err
	}
	sigs := e.claimSigs(ctx, c, signers)
	if need < 1 || len(sigs) < need {
		return nil
	}
	if _, err := e.Store.Intent(key, eip712.HashStruct(c), e.View.NowMs); err != nil {
		return err
	}
	// recorded as sent before it is: a crash in between must not pay twice
	if err := e.Store.SetIntentState(key, store.IntentSent); err != nil {
		return err
	}
	_, err = e.Submitter.Submit(ctx, evm.SignedUpdate{Kind: "claim", Message: c, Sigs: sigs[:need]})
	if err != nil && !errors.Is(err, evm.ErrSendUnknown) {
		// by the Submitter's contract every other error means that nothing is on its way
		return errors.Join(err, e.Store.SetIntentState(key, store.IntentPending))
	}
	return err
}

// claimDue is the block time from which this relayer sends the claim of id, chosen once.
func (e *Env) claimDue(id uint64) (int64, error) {
	key := "claim-due/" + strconv.FormatUint(id, 10)
	data, ok, err := e.Store.Report(key)
	if err != nil {
		return 0, err
	}
	var due int64
	if ok {
		if err := json.Unmarshal(data, &due); err != nil {
			return 0, errors.Join(store.ErrCorrupt, err)
		}
		return due, nil
	}
	due = e.View.NowMs + e.Rand.Int63n(claimDelayMaxMs+1)
	if data, err = json.Marshal(due); err != nil {
		return 0, err
	}
	return due, e.Store.PutReport(key, data)
}

// claimSigs is the signatures over exactly c by current vault signers, in signer order: this relayer's and those in the
// peers' claim files. Nothing else of a peer's file is used.
func (e *Env) claimSigs(ctx context.Context, c eip712.Claim, signers []common.Address) [][65]byte {
	digest := e.claimDigest(c)
	var urls map[common.Address]string
	if e.MemberURLs != nil {
		urls = e.MemberURLs()
	}
	found := map[common.Address][65]byte{}
	add := func(f publish.ClaimFile) {
		raw, err := hexutil.Decode(f.Signature)
		if err != nil || len(raw) != 65 {
			return
		}
		sig := [65]byte(raw)
		if a, err := eip712.Recover(digest, sig); err == nil && slices.Contains(signers, a) {
			found[a] = sig
		}
	}
	if f, ok, err := e.Pub.GetClaim(c.WithdrawalID); err == nil && ok {
		add(f)
	}
	for _, s := range signers {
		if url := urls[s]; url != "" && s != e.Self.Signer && e.Peers != nil {
			if f, err := e.Peers.Claim(ctx, url, c.WithdrawalID); err == nil {
				add(f)
			}
		}
	}
	order := make([]common.Address, 0, len(found))
	for a := range found {
		order = append(order, a)
	}
	slices.SortFunc(order, func(a, b common.Address) int { return bytes.Compare(a[:], b[:]) })
	out := make([][65]byte, len(order))
	for i, a := range order {
		out[i] = found[a]
	}
	return out
}
