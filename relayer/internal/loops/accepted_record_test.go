package loops_test

import (
	"math/big"
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// falseAmount has three members relay Custody a record of burn id of another amount, to another address. It returns
// the claim of that record.
func (c *wdCluster) falseAmount(t *testing.T, id uint64, amount units.CsUSDC) eip712.Claim {
	t.Helper()
	b, _, err := c.W.Token(0).Burn(ctx, id)
	must(t, err)
	f, err := cert.NewBurn(id, b.Kind, b.From, common.HexToAddress("0x9999999999999999999999999999999999999999"),
		amount, b.CreditsTo, b.Fallback)
	must(t, err)
	if _, err := c.W.Custody(0).Relay(ctx, c.W.Sign(f, 0, 1, 2)); err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
	w, ok := c.W.Record(id)
	if !ok {
		t.Fatal("no record")
	}
	return w.Claim()
}

// withdrawals is some cycles of e, each the watchdog's run and then the step that signs.
func (c *wdCluster) withdrawals(t *testing.T, e *env) {
	t.Helper()
	for range 3 {
		c.judged(t, e)
		must(t, loops.WithdrawalStep(ctx, e.L))
	}
}

func TestAcceptedFalseRecordIsPassedNeverSigned(t *testing.T) {
	for name, amount := range map[string]units.CsUSDC{"larger": 60 * usd, "smaller": usd} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := funded(t, 5)
			first, second := c.burn(t, 10*usd), c.burn(t, 10*usd)
			c.falseAmount(t, first, amount)
			c.record(t, second)
			e := c.Envs[4]
			c.judged(t, e)
			c.turn(t, e)
			accept(t, e, "burn-record-differs", first)
			c.withdrawals(t, e)
			e.healthyWatch(t)
			if e.claimed(t, first) || !e.claimed(t, second) {
				t.Fatal(e.claimed(t, first), e.claimed(t, second), e.L.Alarms)
			}
			if _, ok, err := e.Store.SignedWithdrawal(first); err != nil || ok {
				t.Fatal("the false record is in the store", ok, err)
			}
			if got := e.cursor(t, store.CurNextWithdrawalToSign); got != 2 {
				t.Fatal("cursor", got)
			}

			must(t, loops.UnacceptIncident(e.L, "burn-record-differs", first))
			c.withdrawals(t, e)
			// the false amount counts again: the larger one is more than the vault holds
			got := checksOf(t, e)
			if e.L.WatchdogOK || !slices.Contains(got, "burn-record-differs") ||
				slices.Contains(got, "i1") != (name == "larger") {
				t.Fatal(got)
			}
			if got := e.cursor(t, store.CurNextWithdrawalToSign); got > first || e.claimed(t, first) {
				t.Fatal("cursor after undo", got)
			}
		})
	}
}

// One signed as Token has it, before Custody's record was false, is passed too: its missing file is no conflict.
func TestAcceptedFalseRecordWithAStoredClaimIsPassed(t *testing.T) {
	t.Parallel()
	c := funded(t, 5)
	first := c.burn(t, 10*usd)
	claim := c.falseAmount(t, first, 10*usd-50_000)
	claim.Amount = big.NewInt(1)
	e := c.Envs[4]
	c.judged(t, e)
	c.turn(t, e)
	accept(t, e, "burn-record-differs", first)
	must(t, e.Store.RecordWithdrawal(store.Signed{ID: first, ClaimHash: eip712.HashStruct(claim), Seq: 1,
		BlockHash: []byte{1}}))
	c.withdrawals(t, e)
	if !e.L.WatchdogOK || e.claimed(t, first) || e.alarm(loops.AlarmCertConflict) {
		t.Fatal("not passed", e.L.Alarms)
	}
}

func TestPaymentOfAnAcceptedFalseRecordBreaksI1(t *testing.T) {
	t.Parallel()
	c := funded(t, 5)
	first := c.burn(t, 10*usd)
	claim := c.falseAmount(t, first, 10*usd-50_000)
	e := c.Envs[4]
	c.judged(t, e)
	c.turn(t, e)
	accept(t, e, "burn-record-differs", first)
	c.judged(t, e)
	e.healthyWatch(t)
	// whatever the store holds, nothing of the id is signed again at a restart
	must(t, e.Store.RecordWithdrawal(store.Signed{ID: first, ClaimHash: eip712.HashStruct(claim), Seq: 1,
		BlockHash: []byte{1}}))
	must(t, e.L.Republish(ctx, first))
	if e.claimed(t, first) {
		t.Fatal("the false claim was signed")
	}
	c.withdrawals(t, e)
	if e.claimed(t, first) || e.alarm(loops.AlarmCertConflict) {
		t.Fatal("signed by the withdrawal step, or a conflict", e.L.Alarms)
	}
	c.vaultClaim(t, claim, 0, 1, 2)
	c.judged(t, e)
	c.judged(t, e)
	if got := checksOf(t, e); !slices.Contains(got, "i1") {
		t.Fatal("the loss is not seen", got, e.L.Alarms)
	}
}

// Custody keeps no record of the false id any more: its bucket is rebuilt from Token's requests but for that leaf.
func TestAcceptedFalseRecordInACompactedBucket(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 5, 3000*usd)
	c.credits(t)
	c.judged(t, c.Envs...)
	first := c.burn(t, 5*usd+50_000)
	c.falseAmount(t, first, 6*usd)
	e := c.Envs[4]
	c.judged(t, e)
	c.turn(t, e)
	accept(t, e, "burn-record-differs", first)
	for i := range 519 {
		c.record(t, c.burn(t, 5*usd+50_000))
		if i%100 == 99 {
			c.deep(t)
		}
	}
	c.deep(t)
	if _, ok := c.W.Record(first); ok {
		t.Fatal("record 0 is still kept")
	}
	c.sign(t, e)
	c.sign(t, e)
	if got := e.cursor(t, store.CurNextWithdrawalToSign); got != 520 {
		t.Fatalf("cursor %d %v", got, e.L.Alarms)
	}
	for _, id := range []uint64{1, 7, 255, 256, 519} {
		if !e.claimed(t, id) {
			t.Fatalf("claim %d %v", id, e.L.Alarms)
		}
	}
	if e.claimed(t, first) {
		t.Fatal("the false record was signed")
	}
}
