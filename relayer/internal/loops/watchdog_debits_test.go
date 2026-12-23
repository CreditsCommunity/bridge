package loops_test

import (
	"slices"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// debitChecks is the watchdog of relayer 0 run until a verdict at depth: the checks that fail.
func (x *xcluster) debitChecks(t *testing.T) []string {
	t.Helper()
	x.settle(t)
	e := x.Envs[0]
	checksOf(t, e)
	x.W.AdvanceCreditsBlocks(deepBlocks)
	x.settle(t)
	return checksOf(t, e)
}

// falseDebit relays to Token a debit of id that every relayer of the test signs: Exchange's record of it, or one of
// credit where Exchange has none, paid to another wallet.
func (x *xcluster) falseDebit(t *testing.T, id, credit uint64) {
	t.Helper()
	d, ok, err := x.W.Exchange(0).Debit(ctx, id)
	must(t, err)
	if !ok {
		rec, ok, err := x.W.Token(0).Credit(ctx, credit)
		must(t, err)
		if !ok {
			t.Fatal("no credit", credit)
		}
		d.ID, d.CreditID, d.Amount = id, credit, rec.Amount
	}
	d.Kind, d.Wallet = 1, wallet(9)
	f, err := cert.NewExchangeDebits(id, id, []cert.Debit{{ID: id, CreditID: d.CreditID, Kind: d.Kind, Wallet: d.Wallet,
		Amount: d.Amount}})
	must(t, err)
	if _, err := x.W.Token(0).Relay(ctx, x.W.Sign(f, x.all()...)); err != nil {
		t.Fatal(err, x.W.LastRefusal())
	}
	if x.tokenDebits(t).Next != id+1 {
		t.Fatal("not applied", x.W.LastRefusal())
	}
}

// I23: a debit Token applied under an id for which Exchange recorded another one is a critical failure and pauses.
func TestDebitThatDiffersFromExchangeIsFound(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 2)
	x.settle(t)
	if got := x.debitChecks(t); slices.Contains(got, "debit-record-differs") {
		t.Fatal(got)
	}
	x.falseDebit(t, 0, 0)
	got := x.debitChecks(t)
	if !slices.Contains(got, "debit-record-differs") {
		t.Fatal("not found", got)
	}
	e := x.Envs[0]
	e.refresh(t)
	must(t, loops.WatchdogStep(ctx, e.L))
	if e.L.WatchdogOK || x.pauseKind() == 0 {
		t.Fatal("no pause", e.L.WatchdogOK, x.pauseKind())
	}
	// it does not go away with the honest debit after it
	x.rounds(t, 3)
	if x.tokenDebits(t).Next != 2 || !slices.Contains(x.debitChecks(t), "debit-record-differs") {
		t.Fatal(x.tokenDebits(t), checksOf(t, e))
	}
}

// The same for an id Exchange never recorded.
func TestDebitExchangeDoesNotHaveIsFound(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	id := x.toExchange(t, wallet(1), 5*usd)
	x.settle(t)
	x.falseDebit(t, 0, id)
	if got := x.debitChecks(t); !slices.Contains(got, "debit-record-differs") {
		t.Fatal("not found", got)
	}
}

// Honest debits, void ones included, are what Exchange recorded.
func TestHonestDebitsAreAsRecorded(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 70)
	x.settle(t)
	for range 4 {
		x.rounds(t, 1)
		if got := x.debitChecks(t); slices.Contains(got, "debit-record-differs") {
			t.Fatal(x.tokenDebits(t), got)
		}
	}
	if x.tokenDebits(t).Next != 70 {
		t.Fatal(x.tokenDebits(t))
	}
}
