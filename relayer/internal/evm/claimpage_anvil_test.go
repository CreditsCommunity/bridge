//go:build anvil

package evm

// The claim page (claimpage/claim.js, run by Node as the e2e harness runs it) against the real UsdcVault on Anvil:
// it finds a claim the vault queued, says what holds it back, and pays it by its index from the user's account.

import (
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
)

type queuedPage struct {
	Found, Complete, Payable bool
	Index, Amount, State     string
	Text                     string
	GasUsed                  string
}

func TestClaimPageQueueOnAnvil(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		if os.Getenv("ANVIL_REQUIRE") == "1" {
			t.Fatal("node not on PATH")
		}
		t.Skip("node not on PATH")
	}
	a := startAnvil(t)
	founders := testSigners(t, 3)
	a.deploy(founders)
	a.deposit(5_000)
	sub := a.submitter(a.sources())
	user := map[uint64]common.Address{}
	claim := func(id, usdc uint64) *types.Receipt {
		t.Helper()
		user[id] = common.BigToAddress(new(big.Int).SetUint64(0xb0b00 + id))
		c := eip712.Claim{WithdrawalID: id, To: user[id], Amount: new(big.Int).SetUint64(usdc * usdcUnit)}
		a.mine(3) // the submitter signs from the finalized nonce
		h, err := sub.Submit(a.ctx, SignedUpdate{Kind: "claim", Message: c, Sigs: signAs(t, a.vault, c, founders...)})
		if err != nil {
			t.Fatal(err)
		}
		return a.ok(a.receipt(h))
	}
	page := func(id uint64, mode string, arg ...string) (out queuedPage, raw string) {
		t.Helper()
		args := append([]string{"../../e2e/harness/queuedpage.mjs", "../../claimpage", a.urls[0], fmt.Sprint(anvilChain),
			a.vault.Hex(), "11111111111111111111111111111111", fmt.Sprint(id), a.dev.Hex(), mode}, arg...)
		cmd := exec.CommandContext(a.ctx, "node", args...)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		data, err := cmd.Output()
		if err != nil {
			return out, stderr.String()
		}
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatalf("%v: %s", err, data)
		}
		return out, string(data)
	}
	look := func(id uint64, state, index string) queuedPage {
		t.Helper()
		q, raw := page(id, "look")
		if !q.Found || q.State != state || q.Index != index || q.Payable != (state == "payable") {
			t.Fatalf("withdrawal %d: want %s at %s, got %s", id, state, index, raw)
		}
		return q
	}

	// the daily cap is 2,000: 1,500 is paid at once, 1,000 and then 100 are queued behind it
	claim(1, 1_500)
	second := claim(2, 1_000)
	claim(3, 100)
	if a.balanceOf(user[1]) != 1_500*usdcUnit || a.balanceOf(user[2]) != 0 || a.balanceOf(user[3]) != 0 {
		t.Fatal("the claims were not paid and queued as expected")
	}
	if q, raw := page(1, "look"); q.Found || !q.Complete || !strings.Contains(q.Text, "has been paid") {
		t.Fatalf("the claim paid at once: %s", raw)
	}
	if _, raw := page(2, "index", second.TxHash.Hex()); !strings.Contains(raw, `"index":"0"`) {
		t.Fatalf("the index of the claim's transaction: %s", raw)
	}
	if q := look(2, "limit", "0"); q.Amount != fmt.Sprint(1_000*usdcUnit) || !strings.Contains(q.Text, "limit for the last 24 hours") {
		t.Fatalf("%+v", q)
	}
	look(3, "limit", "1") // 100 would fit, but the older 1,000 keeps its room
	// what the page does not offer, it does not send either
	if _, raw := page(2, "pay"); !strings.Contains(raw, "would not pay") {
		t.Fatalf("a payment the vault would not make was sent: %s", raw)
	}
	if a.balanceOf(user[2]) != 0 {
		t.Fatal("paid over the daily cap")
	}

	// a day later the window is empty: the page pays the later entry by its index, without the one before it
	a.warp(25 * 3600)
	look(2, "payable", "0")
	look(3, "payable", "1")
	paid, raw := page(3, "pay", "1")
	if paid.GasUsed == "" || a.balanceOf(user[3]) != 100*usdcUnit || a.balanceOf(user[2]) != 0 {
		t.Fatalf("entry 1 by its index: %s", raw)
	}
	t.Logf("executeQueuedFrom(1, 1) from the page: %s gas", paid.GasUsed)
	look(3, "paid", "1")
	if _, raw := page(3, "pay"); !strings.Contains(raw, "paid already") {
		t.Fatalf("a paid entry was sent again: %s", raw)
	}
	if _, raw := page(2, "pay"); a.balanceOf(user[2]) != 1_000*usdcUnit {
		t.Fatalf("entry 0: %s", raw)
	}
	look(2, "paid", "0")
}
