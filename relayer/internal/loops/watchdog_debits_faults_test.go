//go:build faults

package loops_test

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
)

// Those with false-cert=ExchangeDebits sign one and the same false range, so that T of them certify it.
func TestFalseDebitsFaultAgrees(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	f, err := faults.Parse("false-cert=ExchangeDebits")
	must(t, err)
	for _, i := range []int{0, 1} {
		e := x.Envs[i]
		e.Faults = f
		e.start(t)
	}
	x.arch = nil // e.start made the loops' environment again
	for _, e := range x.Envs {
		x.wire(e)
	}
	x.debits(t, 1)
	x.settle(t)
	x.W.Advance(time.Minute) // the range is closed
	x.settle(t)
	for i := range 3 {
		x.debitStep(t, i)
	}
	a, b, honest := x.Envs[0], x.Envs[1], x.Envs[2]
	one, ok1 := a.signed(t, cert.ExchangeDebits, 0)
	two, ok2 := b.signed(t, cert.ExchangeDebits, 0)
	own, ok3 := honest.signed(t, cert.ExchangeDebits, 0)
	if !ok1 || !ok2 || !ok3 || one.Payload != two.Payload || one.Payload == own.Payload {
		t.Fatal(ok1, ok2, ok3, one.Payload, two.Payload, own.Payload)
	}
}
