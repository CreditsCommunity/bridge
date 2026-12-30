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
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	// claimDelayMaxMs is the longest random wait before a claim is sent, so that the relayers do not all pay at once.
	claimDelayMaxMs = 120_000
	// claimsPerStep bounds the claims one MigrationClaimsStep works on; the next one goes on after them.
	claimsPerStep = 16
	// claimPeerWait bounds one peer's answer, claimsBudget all the waiting of a step for peers.
	claimPeerWait = 5 * time.Second
	claimsBudget  = 15 * time.Second
	// claimSigWaitMs bounds, after a claim is due, the wait for a whitelist majority: from then on the signatures
	// found are sent, if they reach the threshold.
	claimSigWaitMs = 600_000

	curNextMigrationClaim = "nextMigrationClaim"
	// paidPerStep bounds the unpaid claims one step asks the vault about.
	paidPerStep = 4
	curNextPaid = "nextPaidClaim"
)

// claimRun is what one MigrationClaimsStep works with.
type claimRun struct {
	signers []common.Address
	need    int
	// whitelist is the whitelisted signers, majority the number of them that makes a claim not count against the
	// vault's limit on claims without one; 0 with no whitelisted signer, when there is none to wait for.
	whitelist []common.Address
	majority  int
	peers     context.Context // ends with the step's budget for peers
	down      map[string]bool // peers that did not answer in this step
}

// MigrationClaimsStep sends to the vault the signed kind 1 claims not yet on it, from migrationTime (spec 8.10): before
// it the vault pays the fallback at once. A refund of the gas is not counted on, so each relayer makes one attempt per claim, and
// another only if it is certain that nothing was sent.
//
// It also takes off the unpaid list the claims the vault has paid, of either kind and whatever else holds the
// sending back.
func MigrationClaimsStep(ctx context.Context, e *Env) error {
	if err := e.forgetPaid(ctx); err != nil {
		return err
	}
	if !e.mayRelease() || e.Finalized == nil || e.Vault == nil || e.Submitter == nil || e.Cfg.Polygon.ChainID == 0 {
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
	// oldest first from where the last step stopped, then round again: a claim that never completes holds up no other
	cursor, err := e.Store.Cursor(curNextMigrationClaim)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	start, _ := slices.BinarySearch(ids, cursor)
	run := &claimRun{down: map[string]bool{}}
	var cancel context.CancelFunc
	run.peers, cancel = context.WithTimeout(ctx, claimsBudget)
	defer cancel()
	var errs []error
	worked := 0
	for i := 0; i < len(ids) && worked < claimsPerStep && run.peers.Err() == nil; i++ {
		id := ids[(start+i)%len(ids)]
		claim, ok, err := e.ownClaim(id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !ok || claim.Kind != 1 {
			continue
		}
		worked++
		claimed, err := e.Vault.Claimed(ctx, id, fin)
		if err != nil {
			return e.evmError(err)
		}
		if claimed {
			if err := e.paid(id); err != nil {
				return err
			}
		} else {
			if run.signers == nil {
				read, err := e.claimRunAt(ctx, fin)
				if err != nil {
					return err
				}
				read.peers, read.down = run.peers, run.down
				run = read
			}
			if err := e.submitClaim(ctx, run, claim); err != nil {
				errs = append(errs, fmt.Errorf("loops: claim %d: %w", id, err))
			}
		}
		// one that the budget cut short is the first of the next step; the first of a step had all of it, and is
		// passed whatever it took
		if worked == 1 || run.peers.Err() == nil {
			if err := e.Store.SetCursor(curNextMigrationClaim, id+1); err != nil {
				return fmt.Errorf("loops: %w", err)
			}
		}
	}
	return errors.Join(errs...)
}

// claimRunAt is what collecting signatures takes of the vault at block; its peers context is for the caller to set.
func (e *Env) claimRunAt(ctx context.Context, block uint64) (*claimRun, error) {
	run := &claimRun{down: map[string]bool{}}
	var err error
	if _, run.signers, err = e.Vault.Signers(ctx, block); err != nil {
		return nil, e.evmError(err)
	}
	if run.need, _, err = e.Vault.Thresholds(ctx, block); err != nil {
		return nil, e.evmError(err)
	}
	list, err := e.Vault.Whitelist(ctx, block)
	if err != nil {
		return nil, e.evmError(err)
	}
	for _, a := range list {
		if slices.Contains(run.signers, a) {
			run.whitelist = append(run.whitelist, a)
		}
	}
	if n := len(run.whitelist); n > 0 {
		run.majority = n/2 + 1
	}
	return run, nil
}

// forgetPaid asks the vault about a few unpaid claims, in turn: a user claims a kind 0 withdrawal and nothing
// else would tell.
func (e *Env) forgetPaid(ctx context.Context) error {
	if e.Finalized == nil || e.Vault == nil {
		return nil
	}
	ids, err := e.Store.Unpaid()
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	cursor, err := e.Store.Cursor(curNextPaid)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	start, _ := slices.BinarySearch(ids, cursor)
	for i := range min(len(ids), paidPerStep) {
		id := ids[(start+i)%len(ids)]
		claimed, err := e.Vault.Claimed(ctx, id, e.Finalized.Number.Uint64())
		if err != nil {
			return e.evmError(err)
		}
		if claimed {
			if err := e.paid(id); err != nil {
				return err
			}
		}
		if err := e.Store.SetCursor(curNextPaid, id+1); err != nil {
			return fmt.Errorf("loops: %w", err)
		}
	}
	return nil
}

// paid marks a withdrawal paid on the vault and drops what was kept for sending it.
func (e *Env) paid(id uint64) error {
	if err := e.Store.SetClaimed(id); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if err := e.Store.DeleteReport(claimDueReport(id)); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return nil
}

func claimDueReport(id uint64) string { return "claim-due/" + strconv.FormatUint(id, 10) }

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

// submitClaim sends c once, after a random delay, with every signature found and at least the vault's threshold of
// them: more count towards a whitelist majority, without which a large claim is queued.
func (e *Env) submitClaim(ctx context.Context, run *claimRun, c eip712.Claim) error {
	key := "claim/" + strconv.FormatUint(c.WithdrawalID, 10)
	state, known, err := e.Store.IntentState(key)
	if err != nil || known && state != store.IntentPending {
		return err
	}
	due, err := e.claimDue(c.WithdrawalID)
	if err != nil || e.View.NowMs < due {
		return err
	}
	sigs, complete := e.claimSigs(run, c)
	if run.need < 1 || len(sigs) < run.need || !complete && e.View.NowMs < due+claimSigWaitMs {
		return nil
	}
	// the watchdog runs beside this step
	if !e.releaseNow() {
		return nil
	}
	if _, err := e.Store.Intent(key, eip712.HashStruct(c), e.View.NowMs); err != nil {
		return err
	}
	// recorded as sent before it is: a crash in between must not pay twice
	if err := e.Store.SetIntentState(key, store.IntentSent); err != nil {
		return err
	}
	_, err = e.Submitter.Submit(ctx, evm.SignedUpdate{Kind: "claim", Message: c, Sigs: sigs})
	if err != nil && !errors.Is(err, evm.ErrSendUnknown) {
		// by the Submitter's contract every other error means that nothing is on its way
		return errors.Join(err, e.Store.SetIntentState(key, store.IntentPending))
	}
	return err
}

// claimDue is the block time from which this relayer sends the claim of id, chosen once.
func (e *Env) claimDue(id uint64) (int64, error) {
	key := claimDueReport(id)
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
// peers' claim files, asked all at once until they reach the threshold and a whitelist majority, which complete
// reports. Nothing else of a peer's file is used.
func (e *Env) claimSigs(run *claimRun, c eip712.Claim) (sigs [][65]byte, complete bool) {
	digest := e.claimDigest(c)
	found := map[common.Address][65]byte{}
	add := func(f publish.ClaimFile) {
		raw, err := hexutil.Decode(f.Signature)
		if err != nil || len(raw) != 65 {
			return
		}
		sig := [65]byte(raw)
		if a, err := eip712.Recover(digest, sig); err == nil && slices.Contains(run.signers, a) {
			found[a] = sig
		}
	}
	enough := func() bool {
		listed := 0
		for _, a := range run.whitelist {
			if _, ok := found[a]; ok {
				listed++
			}
		}
		return len(found) >= run.need && listed >= run.majority
	}
	if f, ok, err := e.Pub.GetClaim(c.WithdrawalID); err == nil && ok {
		add(f)
	}
	if e.MemberURLs != nil && e.Peers != nil && !enough() {
		members := e.MemberURLs()
		var urls []string
		for _, s := range run.signers {
			if url := members[s]; url != "" && s != e.Self.Signer {
				urls = append(urls, url)
			}
		}
		publish.Ask(run.peers, urls, run.down, claimPeerWait,
			func(ctx context.Context, url string) (publish.ClaimFile, error) {
				return e.Peers.Claim(ctx, url, c.WithdrawalID)
			},
			func(_ string, f publish.ClaimFile) bool {
				add(f)
				return enough()
			})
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
	return out, enough()
}
