package relayer_test

import (
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// The relayer runs the queue's step, and status.json says how many claims wait and their sum.
func TestStatusFileCountsTheVaultQueue(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Relayers: 3, Founders: 3, DailyCap: 2_000_000_000}, 3)
	g.W.Deposit([32]byte{31: 1}, 10_000_000_000, 0)
	g.jump(t, time.Minute)
	for i, amount := range []int64{2_000_000_000, 600_000_000} {
		id := uint64(i + 1)
		c := eip712.Claim{WithdrawalID: id, To: common.Address{19: byte(id)}, Amount: big.NewInt(amount)}
		must(t, g.W.Claim(c, g.W.SignClaim(c, 0, 1)))
	}
	g.jump(t, time.Minute)
	g.run(t, 3)
	x := g.Nodes[0]
	if !slices.Contains(x.steps(), "QueuePay") {
		t.Fatal("the step does not run", x.steps())
	}
	st, _, err := x.pub.GetStatus()
	must(t, err)
	if st.QueueWaiting != 1 || st.QueueUSDC != "600" {
		t.Fatalf("%d waiting, %q USDC", st.QueueWaiting, st.QueueUSDC)
	}
}

// status.json says how many withdrawals this relayer has signed and not seen claimed.
func TestStatusFileCountsTheWithdrawalsNotClaimed(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Relayers: 3, Founders: 3}, 3)
	x := g.Nodes[0]
	must(t, x.st.RecordWithdrawal(store.Signed{ID: 7, ClaimHash: [32]byte{1}}))
	g.run(t, 3)
	if !slices.Contains(x.steps(), "ClaimPay") {
		t.Fatal("the step does not run", x.steps())
	}
	st, _, err := x.pub.GetStatus()
	must(t, err)
	if st.ClaimsWaiting != 1 {
		t.Fatalf("%d waiting", st.ClaimsWaiting)
	}
}
