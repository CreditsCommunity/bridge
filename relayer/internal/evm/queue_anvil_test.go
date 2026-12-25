//go:build anvil

package evm

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
)

// The queue of the real vault paid by the submitter (spec 6.3, 7.10): the head with executeQueued, an entry behind a
// locked head by its index, nothing while there is no room.
func TestQueuePaymentOnAnvil(t *testing.T) {
	a := startAnvil(t)
	founders := testSigners(t, 3)
	a.deploy(founders) // caps 10,000 and 2,000 USDC
	a.deposit(9_000)
	sources := a.sources()
	multi, err := NewMulti(sources)
	if err != nil {
		t.Fatal(err)
	}
	reader := NewVaultReader(multi, a.vault)
	sub := a.submitter(sources)
	payer := sub.(QueuePayer)
	recipient := func(id uint64) common.Address { return common.BytesToAddress([]byte{0xee, byte(id)}) }
	claim := func(id, amount uint64) {
		t.Helper()
		c := eip712.Claim{WithdrawalID: id, To: recipient(id), Amount: new(big.Int).SetUint64(amount * usdcUnit)}
		a.ok(a.send(a.dev, &a.vault, a.pack(vaultABI, "claim", claimTuple{c.WithdrawalID, c.Kind, c.To, c.Amount,
			c.CreditsTo, c.Fallback}, sigBytes(signAs(t, a.vault, c, founders...))), nil, 0))
	}
	state := func() QueueState {
		t.Helper()
		a.mine(3)
		h, err := multi.CommonFinalized(a.ctx)
		if err != nil {
			t.Fatal(err)
		}
		q, err := reader.QueueState(a.ctx, h.Number.Uint64())
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	simulate := func(call QueueCall, want uint64) {
		t.Helper()
		a.mine(3)
		if got, err := payer.SimulateQueued(a.ctx, call); err != nil || got != want {
			t.Fatalf("%+v pays %d, %v, want %d", call, got, err, want)
		}
	}
	send := func(call QueueCall) {
		t.Helper()
		a.mine(3)
		h, err := payer.SubmitQueued(a.ctx, call)
		if err != nil {
			t.Fatal(err)
		}
		a.ok(a.receipt(h))
	}

	claim(1, 1_900)
	claim(2, 600) // index 0
	claim(3, 500) // index 1
	q := state()
	if q.Head != 0 || q.Tail != 2 || q.DailyCap.Uint64() != 2_000*usdcUnit || q.WindowTotal.Uint64() != 1_900*usdcUnit ||
		q.UserUsdc.Uint64() != 7_100*usdcUnit {
		t.Fatalf("%+v", q)
	}
	head := QueueCall{Count: 16}
	simulate(head, 0)
	a.warp(25 * 3600)
	simulate(head, 2)
	byIndex := QueueCall{ByIndex: true, From: 1, Count: 1}
	simulate(byIndex, 1)
	send(byIndex)
	if a.balanceOf(recipient(3)) != 500*usdcUnit || a.balanceOf(recipient(2)) != 0 {
		t.Fatal("paid by index", a.balanceOf(recipient(3)), a.balanceOf(recipient(2)))
	}
	send(head)
	if a.balanceOf(recipient(2)) != 600*usdcUnit {
		t.Fatal("head not paid")
	}
	if q = state(); q.Head != 2 {
		t.Fatalf("head %d", q.Head)
	}
	// a paused vault reverts
	m := eip712.Pause{Nonce: 1, Deadline: a.now() + 1800}
	sig := signAs(t, a.vault, m, founders[0])
	a.ok(a.send(a.dev, &a.vault, a.pack(vaultABI, "pause", struct {
		Nonce, Deadline uint64
	}{m.Nonce, m.Deadline}, sigBytes(sig)[0]), nil, 0))
	a.mine(3)
	if _, err := payer.SimulateQueued(a.ctx, head); !errors.Is(err, ErrReverted) {
		t.Fatal(err)
	}
}
