package loops

// The relayers claim a signed withdrawal for its user (spec 7.10). The vault's claim is open to anyone and pays only the
// claim's `to`: the submitter sends it with the signatures of the members, so that the USDC reaches the user's address
// by itself. The claim page stays for when no relayer does. Relayers take turns, as for the queue, so that one pays and
// not all. The step does not count on a refund of the gas.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// AlarmClaimWaiting is a withdrawal that could be claimed and has waited more than an hour.
const AlarmClaimWaiting = "claim-waiting"

const (
	// claimPayLook bounds the signed withdrawals one run reads from its place in the list; the next goes on after them.
	claimPayLook = 16
	// claimPayFlight bounds the claims sent and not yet seen on the vault, at once.
	claimPayFlight = 8
	// claimPayKept bounds the withdrawals with enough signatures that are kept between runs.
	claimPayKept = 1024
	// claimPayWait is how long a claim the vault would queue for want of a whitelist majority waits for more
	// signatures; then it is sent, and the queue's step pays it later.
	claimPayWait = 2 * time.Minute
	// claimPayAgain is how long after a send the same claim is not sent again.
	claimPayAgain = 2 * time.Minute
	// a claim the vault refuses is tried after claimPayFirstRetry, then at twice the interval, at most claimPayLastRetry
	claimPayFirstRetry, claimPayLastRetry = time.Minute, time.Hour
	// claimPayStuck is how long a claim that could be sent waits before the alarm.
	claimPayStuck = time.Hour

	claimPayReport = "claimpay/book"
)

// claimPayEntry is a withdrawal with enough signatures, not seen claimed. The times are of the relayer's clock in ms.
type claimPayEntry struct {
	// Seen is when the signatures first reached the vault's threshold.
	Seen int64 `json:",omitempty"`
	// Since is since when it could be sent, 0 while it could not: the turns count from it.
	Since int64 `json:",omitempty"`
	// Sent is when its claim was last sent.
	Sent int64 `json:",omitempty"`
	// Again is when a refused one is tried next, Wait the interval that led there.
	Again, Wait int64 `json:",omitempty"`
}

func (x *claimPayEntry) refused(ms int64) {
	x.Wait = min(max(2*x.Wait, claimPayFirstRetry.Milliseconds()), claimPayLastRetry.Milliseconds())
	x.Since, x.Again = 0, ms+x.Wait
}

// unready ends the wait of one that could be sent, unless the time to ask the members has run out: then nothing was
// learnt, and the wait the alarm counts goes on.
func (x *claimPayEntry) unready(peers context.Context) {
	if peers.Err() == nil {
		x.Since = 0
	}
}

type claimPayBook struct {
	// Next is the id the reading of the signed withdrawals goes on from.
	Next uint64
	Open map[uint64]*claimPayEntry
}

// ClaimsWaiting is the withdrawals this relayer has signed and not seen claimed.
func ClaimsWaiting(s StoreAPI) (int, error) {
	ids, err := s.Unpaid()
	if err != nil {
		return 0, fmt.Errorf("loops: %w", err)
	}
	return len(ids), nil
}

// ClaimsWaiting is ClaimsWaiting of the Env's store.
func (e *Env) ClaimsWaiting() (int, error) { return ClaimsWaiting(e.Store) }

// claimPayRun is what one ClaimPayStep works with.
type claimPayRun struct {
	payer evm.ClaimPayer
	book  claimPayBook
	// block is the finalized one, ms the relayer's clock.
	block uint64
	ms    int64
	// claims is what the collecting of signatures takes, nil until it is read.
	claims *claimRun
	// claimed is what this run has read of the vault.
	claimed map[uint64]bool
	// found are the signatures the reading found, which the sending takes: it asks no member a second time.
	found map[uint64]claimPaySigs
}

type claimPaySigs struct {
	sigs     [][65]byte
	complete bool
}

// ClaimPayStep reads a part of the withdrawals this relayer has signed and, in its turn, sends from the submitter the
// claim of those that have the signatures of the vault's threshold. Nothing is sent while the vault is paused, while the
// watchdog has not passed, while a signed update waits, with the submitter below min_submitter_pol, or for a claim the
// vault would revert (USDC refusing the transfer among the reasons). With claim_payments off the step does nothing: the
// users claim with the claim page. Kind 1 claims are MigrationClaimsStep's.
func ClaimPayStep(ctx context.Context, e *Env) error {
	if e.Vault == nil || e.Finalized == nil || e.Submitter == nil || e.Cfg.Polygon.ChainID == 0 {
		return nil
	}
	payer, ok := e.Submitter.(evm.ClaimPayer)
	if !ok {
		return nil
	}
	run := &claimPayRun{payer: payer, block: e.Finalized.Number.Uint64(), ms: e.Clock.Now().UnixMilli(),
		claimed: map[uint64]bool{}, found: map[uint64]claimPaySigs{}}
	if err := e.loadReport(claimPayReport, &run.book); err != nil {
		return err
	}
	if !e.Cfg.Polygon.ClaimPayments {
		// nothing of it is kept, so that no wait is counted over the time it was off
		if len(run.book.Open) == 0 {
			return nil
		}
		return e.Store.DeleteReport(claimPayReport)
	}
	ids, err := e.Store.Unpaid()
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if len(ids) == 0 && len(run.book.Open) == 0 {
		return nil
	}
	if run.book.Open == nil {
		run.book.Open = map[uint64]*claimPayEntry{}
	}
	for id := range run.book.Open {
		if _, unpaid := slices.BinarySearch(ids, id); !unpaid {
			delete(run.book.Open, id)
		}
	}
	err = e.claimPay(ctx, run, ids)
	waiting := 0
	for _, x := range run.book.Open {
		if x.Since != 0 && run.ms-x.Since > claimPayStuck.Milliseconds() {
			waiting++
		}
	}
	if waiting > 0 {
		e.alarm(AlarmClaimWaiting, "withdrawals", waiting)
	}
	return errors.Join(err, e.saveReport(claimPayReport, run.book))
}

// claimPay reads the next withdrawals and sends the claims whose turn has come.
func (e *Env) claimPay(ctx context.Context, run *claimPayRun, ids []uint64) error {
	paused, _, err := e.Vault.Paused(ctx, run.block)
	if err != nil {
		return e.evmError(err)
	}
	if paused {
		for _, x := range run.book.Open {
			x.Since = 0
		}
		return nil
	}
	peers, cancel := context.WithTimeout(ctx, e.claimPayBudget())
	defer cancel()
	// those on their way first: a mined one makes room
	onTheWay := 0
	for _, id := range sortedClaimPays(run.book.Open) {
		if x := run.book.Open[id]; x.Sent == 0 || run.ms-x.Sent >= claimPayAgain.Milliseconds() {
			continue
		}
		done, err := e.claimPayDone(ctx, run, id)
		if err != nil {
			return err
		}
		if !done {
			onTheWay++
		}
	}
	var errs []error
	if err := e.claimPayRead(ctx, peers, run, ids); err != nil {
		errs = append(errs, err)
	}
	// the sending has its own time to ask the members: the reading may have used all of its own
	peers, cancelSend := context.WithTimeout(ctx, e.claimPayBudget())
	defer cancelSend()
	if run.claims != nil {
		run.claims.peers = peers
	}
	if err := e.claimPaySend(ctx, peers, run, claimPayFlight-onTheWay); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (e *Env) claimPayBudget() time.Duration { return cmp.Or(e.claimBudget, claimsBudget) }

func sortedClaimPays(m map[uint64]*claimPayEntry) []uint64 {
	out := make([]uint64, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// claimPayDone says whether the vault shows id claimed at the finalized block, and then drops what was kept of it.
func (e *Env) claimPayDone(ctx context.Context, run *claimPayRun, id uint64) (bool, error) {
	done, read := run.claimed[id]
	if !read {
		var err error
		if done, err = e.Vault.Claimed(ctx, id, run.block); err != nil {
			return false, e.evmError(err)
		}
		run.claimed[id] = done
	}
	if !done {
		return false, nil
	}
	delete(run.book.Open, id)
	return true, e.paid(id)
}

// claimPaySigs is claimSigs of the vault's set at the run's block.
func (e *Env) claimPaySigs(ctx, peers context.Context, run *claimPayRun, c eip712.Claim) ([][65]byte, bool, error) {
	if run.claims == nil {
		claims, err := e.claimRunAt(ctx, run.block)
		if err != nil {
			return nil, false, err
		}
		claims.peers = peers
		run.claims = claims
	}
	sigs, complete := e.claimSigs(run.claims, c)
	if run.claims.need < 1 || len(sigs) < run.claims.need {
		return nil, false, nil
	}
	return sigs, complete, nil
}

// claimPayRead reads claimPayLook of the signed withdrawals from its place in the list, round and round: it drops
// those claimed and marks those that can be sent.
func (e *Env) claimPayRead(ctx, peers context.Context, run *claimPayRun, ids []uint64) error {
	start, _ := slices.BinarySearch(ids, run.book.Next)
	var errs []error
	for i := range min(len(ids), claimPayLook) {
		if peers.Err() != nil {
			break
		}
		id := ids[(start+i)%len(ids)]
		if err := e.claimPayLookAt(ctx, peers, run, id); err != nil {
			errs = append(errs, err)
		}
		// one that the budget cut short is the first of the next run; the first of a run had all of it, and is passed
		if i == 0 || peers.Err() == nil {
			run.book.Next = id + 1
		}
	}
	return errors.Join(errs...)
}

func (e *Env) claimPayLookAt(ctx, peers context.Context, run *claimPayRun, id uint64) error {
	claim, ok, err := e.ownClaim(id)
	if err != nil || !ok || claim.Kind != 0 {
		return err
	}
	if done, err := e.claimPayDone(ctx, run, id); done || err != nil {
		return err
	}
	x := run.book.Open[id]
	if x != nil && (x.Since != 0 || run.ms < x.Again) {
		return nil
	}
	sigs, complete, err := e.claimPaySigs(ctx, peers, run, claim)
	if err != nil || sigs == nil {
		return err
	}
	if x == nil {
		if len(run.book.Open) >= claimPayKept {
			return nil
		}
		x = &claimPayEntry{}
		run.book.Open[id] = x
	}
	if x.Seen == 0 {
		x.Seen = run.ms
	}
	if !complete && run.ms-x.Seen < claimPayWait.Milliseconds() {
		queued, err := run.payer.SimulateClaim(ctx, claimUpdate(claim, sigs))
		switch {
		case errors.Is(err, evm.ErrReverted):
			e.log().Warn("claim: the vault would not take it", "withdrawalId", id, "error", err)
			x.refused(run.ms)
			return nil
		case err != nil:
			return e.evmError(err)
		case queued:
			return nil
		}
	}
	x.Since = run.ms
	run.found[id] = claimPaySigs{sigs, complete}
	return nil
}

func claimUpdate(c eip712.Claim, sigs [][65]byte) evm.SignedUpdate {
	return evm.SignedUpdate{Kind: "claim", Message: c, Sigs: sigs}
}

// claimPaySend sends at most room claims whose turn has come, this relayer's first turns first.
func (e *Env) claimPaySend(ctx, peers context.Context, run *claimPayRun, room int) error {
	var ready []uint64
	for id, x := range run.book.Open {
		if x.Since != 0 && run.ms >= x.Again && (x.Sent == 0 || run.ms-x.Sent >= claimPayAgain.Milliseconds()) {
			ready = append(ready, id)
		}
	}
	if len(ready) == 0 || room <= 0 || !e.mayRelease() {
		return nil
	}
	if waits, err := e.updateWaiting(); err != nil || waits {
		return err
	}
	least, ok := polWei(e.Cfg.Polygon.MinSubmitterPOL)
	balance, err := e.Submitter.Balance(ctx)
	if err != nil {
		return e.evmError(err)
	}
	if ok && balance.Cmp(least) < 0 {
		return nil
	}
	_, set, err := e.Vault.Signers(ctx, run.block)
	if err != nil {
		return e.evmError(err)
	}
	turn := map[uint64]int64{}
	for _, id := range ready {
		turn[id] = run.book.Open[id].Since + queueDelay(set, e.Self.Signer, id).Milliseconds()
	}
	ready = slices.DeleteFunc(ready, func(id uint64) bool { return run.ms < turn[id] })
	slices.SortFunc(ready, func(a, b uint64) int {
		x, y := run.book.Open[a], run.book.Open[b]
		return cmp.Or(cmp.Compare(turn[a]-x.Since, turn[b]-y.Since), cmp.Compare(a, b))
	})
	start := e.Clock.Now()
	for _, id := range ready {
		if room == 0 || ctx.Err() != nil || e.Clock.Now().Sub(start) > stepBudget {
			break
		}
		x := run.book.Open[id]
		claim, ok, err := e.ownClaim(id)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		// read again: another relayer, or the user, may have claimed it
		if done, err := e.claimPayDone(ctx, run, id); err != nil {
			return err
		} else if done {
			continue
		}
		sigs, complete := run.found[id].sigs, run.found[id].complete
		if sigs == nil {
			if sigs, complete, err = e.claimPaySigs(ctx, peers, run, claim); err != nil {
				return err
			}
		}
		if sigs == nil {
			x.unready(peers)
			continue
		}
		// looked at again right before it is sent, on the latest state
		queued, err := run.payer.SimulateClaim(ctx, claimUpdate(claim, sigs))
		switch {
		case errors.Is(err, evm.ErrReverted):
			e.log().Warn("claim: the vault would not take it", "withdrawalId", id, "error", err)
			x.refused(run.ms)
			continue
		case err != nil:
			return e.evmError(err)
		case queued && !complete && run.ms-x.Seen < claimPayWait.Milliseconds():
			x.unready(peers)
			continue
		}
		// the watchdog runs beside this step
		if !e.releaseNow() {
			return nil
		}
		hash, err := run.payer.SubmitClaimPayment(ctx, claimUpdate(claim, sigs))
		switch {
		case errors.Is(err, evm.ErrPauseFirst):
			return nil
		case errors.Is(err, evm.ErrReverted):
			e.log().Warn("claim: not sent", "withdrawalId", id, "error", err)
			x.refused(run.ms)
			continue
		case errors.Is(err, evm.ErrTooExpensive):
			e.log().Warn("claim: not sent", "withdrawalId", id, "error", err)
			return nil
		case errors.Is(err, evm.ErrSendUnknown):
			e.log().Warn("claim", "withdrawalId", id, "error", err)
		case err != nil:
			return fmt.Errorf("loops: claim payment %d: %w", id, err)
		default:
			e.log().Info("claim sent for the user", "withdrawalId", id, "to", claim.To, "queued", queued, "tx", hash)
		}
		x.Sent = run.ms
		room--
	}
	return nil
}
