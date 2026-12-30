//go:build anvil

package evm

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
)

// The gas of a claim of the real vault with threshold() signatures, of 3 and of 7 signers, paid at once and queued;
// and a claim the submitter sends, whose limit leaves room for the queue; then the same refunded from the gas pool.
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
		// the pool above the reserve of withdrawals, half its target of 50 POL, and the sender a member's submitter
		a.impersonate(founders[0].evmWallet)
		a.ok(a.send(founders[0].evmWallet, &a.vault, a.pack(vaultABI, "setSubmitter", payer.(Submitter).Address()), nil, 0))
		for range 260 {
			a.deposit(5)
		}
		a.warp(25 * 3600)
		balance := func() *big.Int {
			var b hexutil.Big
			a.do(&b, "eth_getBalance", payer.(Submitter).Address(), "latest")
			return b.ToInt()
		}
		refunded := func(id, amount uint64, queued bool) {
			t.Helper()
			before := balance()
			u := claim(id, amount)
			a.mine(3)
			h, err := payer.SubmitClaimPayment(a.ctx, u)
			if err != nil {
				t.Fatal(err)
			}
			r := a.ok(a.receipt(h))
			cost := new(big.Int).Mul(r.EffectiveGasPrice, new(big.Int).SetUint64(r.GasUsed))
			back := new(big.Int).Add(new(big.Int).Sub(balance(), before), cost)
			back.Div(back, r.EffectiveGasPrice)
			t.Logf("N=%d refunded, queued %v: %d gas, of which %v gas come back", x.n, queued, r.GasUsed, back)
			if back.Sign() <= 0 || back.Uint64() > r.GasUsed {
				t.Errorf("N=%d: refunded %v gas of %d", x.n, back, r.GasUsed)
			}
		}
		refunded(5, 100, false)
		refunded(6, 100, false)
		refunded(7, 1_900, true)

		if limit := paid + paid/5 + gasHeadroom + claimQueueGas; queued+queued/20 > limit {
			t.Errorf("N=%d: a claim estimated as paid (%d) and mined as queued (%d) does not fit %d", x.n, paid, queued,
				limit)
		}
	}
}
