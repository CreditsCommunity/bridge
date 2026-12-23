package loops_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// An operator accepts a false debit that is at depth: the relayer signs again, and honest debits after it, which move
// Exchange's counter, leave the acceptance standing. A second false debit fails the check again.
func TestAcceptedDebitRangeLetsSigningGoOn(t *testing.T) {
	t.Parallel()
	x := theft(t)
	e := x.Envs[0]
	// the rig mints what it sends to Exchange out of nothing: the vault is backed here, so that i1 holds
	x.W.Deposit(wallet(2), 1000*usd, 0)
	x.finalize()
	if got := x.debitChecks(t); !slices.Contains(got, "debit-record-differs") {
		t.Fatal(got)
	}
	i := accept(t, e, "debit-record-differs", 0)
	for _, k := range []string{"to", "tokenAcc", "exchangeAcc"} {
		if i.Values[k] == "" {
			t.Fatal("not named:", k, i.Values)
		}
	}
	x.debits(t, 3)
	x.settle(t)
	x.rounds(t, 2)
	if got := x.debitChecks(t); slices.Contains(got, "debit-record-differs") {
		t.Fatal("still failing", got)
	}
	e.refresh(t)
	must(t, loops.WatchdogStep(ctx, e.L))
	if !e.L.CanSign(cert.Mint, false) || !e.alarm(loops.AlarmIncidentAccepted) {
		t.Fatal(e.L.WatchdogOK, e.L.Alarms, checksOf(t, e))
	}

	// an accepted range does not take the grace away: an archive behind is lag for ten minutes, as with none
	records := e.L.Records
	served := x.tokenDebits(t).Next
	x.debits(t, 1)
	x.settle(t)
	x.rounds(t, 2)
	x.settle(t)
	e.L.Records = servedBelow{records, &served}
	if _, err := x.watch(t, false); err != nil && strings.Contains(err.Error(), "debits at") {
		t.Fatal("no grace", err)
	}
	e.L.Records = records

	x.falseDebit(t, x.tokenDebits(t).Next, 0)
	if got := x.debitChecks(t); !slices.Contains(got, "debit-record-differs") {
		t.Fatal("a second false debit passed", got)
	}
}

// A range that is not at depth yet may still be a replaced block: it is not acceptable.
func TestSuspectedDebitRangeIsNotAcceptable(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 1)
	x.settle(t)
	x.falseDebit(t, 0, 0)
	x.settle(t)
	if found, _ := x.watch(t, false); found {
		t.Fatal("at depth at once")
	}
	e := x.Envs[0]
	i, err := loops.FindIncident(e.L, "debit-record-differs", 0)
	must(t, err)
	if i.Blocked == "" || loops.AcceptIncident(e.L, i, "no") == nil {
		t.Fatalf("accepted a suspicion: %+v", i)
	}
}
