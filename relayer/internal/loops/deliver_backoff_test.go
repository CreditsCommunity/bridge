package loops_test

// A depositor's wait after a send is of the claim it was sent for (spec 7.6, 7.10).

import (
	"strconv"
	"testing"
	"time"

	"github.com/mr-tron/base58"
)

func depositorEntry(w [32]byte, fields string) string {
	return `"` + base58.Encode(w[:]) + `":{` + fields + `}`
}

func (x *pressure) minutes(t *testing.T, n int) {
	t.Helper()
	for range n * 4 {
		x.step(t, 15*time.Second, 0)
	}
}

func TestAChangedClaimEndsADepositorsBackOff(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	ws := x.claims(t, 2000, 1)
	x.Envs[0].refresh(t)
	later := x.Envs[0].L.View.NowMs + (24 * time.Hour).Milliseconds()
	x.queue(t, []string{depositorEntry(ws[0], `"Credit":0,"UntouchedMs":1,"Refusals":3,"NotBeforeMs":`+
		strconv.FormatInt(later, 10))})
	x.minutes(t, 3)
	if n := x.delivered(t)[ws[0]]; n != 1 {
		t.Fatal("sent", n)
	}
}

func TestCsBoughtAfterADeliveryGoWithoutTheBackOff(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	ws := x.claims(t, 2000, 1)
	x.Envs[0].refresh(t)
	x.queue(t, []string{depositorEntry(ws[0], `"Credit":0,"Refusals":2,"NotBeforeMs":`+
		strconv.FormatInt(x.Envs[0].L.View.NowMs, 10))})
	x.deliver(t, 0)
	if n := x.delivered(t)[ws[0]]; n != 1 {
		t.Fatal("sent", n)
	}
	for _, d := range x.book(t, 0).Depositors {
		if d.Refusals != 0 {
			t.Fatal("refusals kept after a success", d.Refusals)
		}
	}
	x.W.Advance(5 * time.Second)
	x.relayCredit(t, 1, 0, ws[0], usd, 0)
	if x.claimed(t, ws) == 0 {
		t.Fatal("nothing bought", x.W.LastRefusal())
	}
	x.minutes(t, 3)
	if n := x.delivered(t)[ws[0]]; n != 2 {
		raw, _, _ := x.Envs[0].Store.Report("deliveries")
		t.Log(string(raw), x.claimed(t, ws), x.W.LastRefusal())
		t.Fatal("sent", n)
	}
}

func TestADepositorAwaitingItsCreditDoesNotHoldItsClaim(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	ws := x.claims(t, 2000, 1)
	x.queue(t, []string{depositorEntry(ws[0], `"Credit":999`)})
	x.minutes(t, 3)
	if n := x.delivered(t)[ws[0]]; n != 1 {
		t.Fatal("sent", n)
	}
}
