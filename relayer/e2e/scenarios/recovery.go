// The recovery suite: what a bridge does once something has gone wrong for good, on the real contracts, and the way out
// the spec gives. A record lost on a channel cannot be brought about here (a real contract that took a call holds what
// it gave), so `ctl resend` is tried in internal/acceptance alone (TestChannelMismatchAlarmAndResend).

package scenarios

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

func recoverySuite(e *harness.Env) []Scenario {
	f := &faulty{e: e}
	return append(userPath(e, "genesis", "deposit-and-conversion"), Scenario{"no-conflict", func(ctx context.Context) (string, error) { return f.mintConflict(ctx, []int{4, 5, 6}, true) }},
		Scenario{"no-votes", func(ctx context.Context) (string, error) { return f.mintConflict(ctx, coalitionIDs, false) }})
}

// T members' signatures on other data for a minted id (stolen keys: the harness signs with them) put Mint in mismatch:
// the relayers pause Token in full and nothing is minted; a conflict decision naming the true hash ends the mismatch,
// the operators lift the pause, and the deposit that waited is minted and credited (spec 3.3 item 33).
func (f *faulty) mintConflict(ctx context.Context, signers []int, vote bool) (string, error) {
	e := f.e
	id, user, err := f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	if err := f.credit(ctx, id, user); err != nil {
		return "", err
	}
	minted, err := e.Ten.Mint.MintRecord(ctx, id)
	if err != nil {
		return "", err
	}
	// the relayers are down while the report goes in and the next deposit is made, so that it waits for the conflict
	if err := e.StopAll(); err != nil {
		return "", err
	}
	other, err := cert.NewMint(id, harness.TestWallet("thief").Public(), units.CsUSDC(deposit), 0, [32]byte{1})
	if err != nil {
		return "", err
	}
	// red demonstration: below T the report opens no mismatch, and the answer is not checked
	answer, err := e.ReportMint(ctx, other, signers...)
	if err != nil || answer != "mismatch" && len(signers) >= 4 {
		return "", fmt.Errorf("reportMintSigs of other data for deposit %d answered %q, want mismatch: %v", id, answer, err)
	}
	held, waiting, err := f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	if err := e.StartAll(); err != nil {
		return "", err
	}
	err = e.Wait(ctx, pauseBound, "the relayers to pause Token in full and the vault", func() (bool, error) {
		p, err := e.Ten.Token.Pause(ctx)
		if err != nil {
			return false, err
		}
		vault, err := e.VaultPaused(ctx)
		return p.Kind == 2 && vault, fmt.Errorf("Token's pause is of kind %d, the vault paused %t: %v", p.Kind, vault, err)
	})
	if err != nil {
		return "", err
	}
	p, err := e.Ten.Token.Pause(ctx)
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(e.RunningRelayers(), func(i int) bool { return e.NodeWallet(i) == p.By }) {
		return "", fmt.Errorf("Token's full pause is by %x, which is no relayer", p.By)
	}
	if err := f.holds(ctx, "the waiting deposit was minted", f.minted(ctx, held)); err != nil {
		return "", err
	}
	m, open, err := e.Ten.Mint.Mismatch(ctx)
	if err != nil || !open || m.DepositID != id || m.HashA != minted.Hash {
		return "", fmt.Errorf("Mint's mismatch is %+v (open %t), want deposit %d with the minted hash %x: %v", m, open, id,
			minted.Hash, err)
	}

	// the way out: the founders decide for the minted data, then lift the pause
	key := strconv.FormatUint(id, 10)
	if _, err := e.Ctl(ctx, 0, "propose", "conflict", key, hexutil.Encode(m.HashA[:])); err != nil {
		return "", err
	}
	proposal, err := proposalOf(ctx, e, "conflict", key)
	if err != nil {
		return "", err
	}
	passed := func() (bool, error) {
		p, _, err := e.Ten.Gov.Proposal(ctx, proposal)
		return p.Status == "passed" || p.Status == "executed", err
	}
	for i := range e.Relayers {
		if !vote {
			break // red demonstration: nobody votes
		}
		err := e.Wait(ctx, 4*time.Minute, fmt.Sprintf("relayer %d's vote", i+1), func() (bool, error) {
			if done, err := passed(); err != nil || done {
				return done, err
			}
			_, err := e.Ctl(ctx, i, "vote", "proposal", strconv.FormatUint(proposal, 10), "yes")
			return err == nil, err
		})
		if err != nil {
			return "", err
		}
	}
	if err := e.Wait(ctx, 8*time.Minute, "the proposal to be passed", passed); err != nil {
		return "", err
	}
	if p, _, err := e.Ten.Gov.Proposal(ctx, proposal); err != nil || p.Status != "executed" {
		if _, err := e.Ctl(ctx, 0, "execute", strconv.FormatUint(proposal, 10)); err != nil {
			return "", err
		}
	}
	err = e.Wait(ctx, 8*time.Minute, "Mint to end the mismatch", func() (bool, error) {
		_, open, err := e.Ten.Mint.Mismatch(ctx)
		return err == nil && !open, err
	})
	if err != nil {
		return "", err
	}
	if err := unpause(ctx, e); err != nil {
		return "", err
	}
	if err := f.credit(ctx, held, waiting); err != nil {
		return "", err
	}
	for name, w := range map[string]harness.Wallet{"first": user, "waiting": waiting} {
		if b, err := e.Ten.Token.BalanceOf(ctx, w.Public()); err != nil || b != credited {
			return "", fmt.Errorf("the %s user holds %s csUSDC, want %s: %v", name, b, credited, err)
		}
	}
	if r, err := e.Ten.Mint.MintRecord(ctx, id); err != nil || r.Hash != minted.Hash {
		return "", fmt.Errorf("deposit %d is recorded as %x, want %x: %v", id, r.Hash, minted.Hash, err)
	}
	if err := noPause(ctx, e); err != nil {
		return "", err
	}
	return fmt.Sprintf("other data for deposit %d signed by %d members put Mint in mismatch; the relayers paused both "+
		"chains, Token in full, and deposit %d waited %s; proposal %d for the minted hash ended the mismatch, the "+
		"operators lifted the pause and the waiting deposit was credited %s", id, len(coalitionIDs), held, quiet,
		proposal, credited), nil
}
