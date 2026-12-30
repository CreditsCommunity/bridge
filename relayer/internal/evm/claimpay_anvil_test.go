//go:build anvil

package evm

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
)

// The gas of a claim of the real vault with threshold() signatures, of 3 and of 7 signers, paid at once and queued;
// and a claim the submitter sends, whose limit leaves room for the queue.
func TestClaimPaymentGasOnAnvil(t *testing.T) {
	for _, x := range []struct{ n, threshold int }{{3, 2}, {7, 4}} {
		a := startAnvil(t)
		founders := testSigners(t, x.n)
		a.deploy(founders) // caps 10,000 and 2,000 USDC
		a.deposit(9_000)
		sources := a.sources()
		payer := a.submitter(sources).(ClaimPayer)
		claim := func(id, amount uint64) SignedUpdate {
			c := eip712.Claim{WithdrawalID: id, To: common.BytesToAddress([]byte{0xee, byte(id)}),
				Amount: new(big.Int).SetUint64(amount * usdcUnit)}
			return SignedUpdate{Kind: "claim", Message: c, Sigs: signAs(t, a.vault, c, founders[:x.threshold]...)}
		}
		send := func(u SignedUpdate, queued bool) uint64 {
			t.Helper()
			a.mine(3)
			got, err := payer.SimulateClaim(a.ctx, u)
			if err != nil || got != queued {
				t.Fatalf("simulation: queued %v, %v", got, err)
			}
			h, err := payer.SubmitClaimPayment(a.ctx, u)
			if err != nil {
				t.Fatal(err)
			}
			return a.ok(a.receipt(h)).GasUsed
		}
		first := send(claim(1, 100), false)
		paid := send(claim(2, 900), false)
		a.warp(25 * 3600)
		send(claim(3, 1_900), false)
		queued := send(claim(4, 600), true)
		t.Logf("N=%d, %d signatures: claim paid %d gas (first of the window) and %d, queued %d", x.n, x.threshold,
			first, paid, queued)
		if limit := paid + paid/5 + gasHeadroom + claimQueueGas; queued+queued/20 > limit {
			t.Errorf("N=%d: a claim estimated as paid (%d) and mined as queued (%d) does not fit %d", x.n, paid, queued,
				limit)
		}
	}
}
