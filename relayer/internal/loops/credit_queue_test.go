package loops_test

// Task R3: the depositor of a conversion is queued for delivery before its credit is signed, so that nothing between
// the two loses it: a signed credit is not looked at again.

import (
	"errors"
	"testing"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// noBook fails, or stops the process at, the saving of the deliveries.
type noBook struct {
	loops.StoreAPI
	stop bool
}

func (s noBook) PutReport(key string, data []byte) error {
	if key == "deliveries" {
		if s.stop {
			panic("stopped")
		}
		return errors.New("disk full")
	}
	return s.StoreAPI.PutReport(key, data)
}

// conversion is a cluster with one conversion ready for CreditStep.
func conversion(t *testing.T) *xcluster {
	t.Helper()
	x := newExchange(t, 3)
	x.sell(t, wallet(1), 1000*cs, 100_000)
	x.W.Deposit(user(1), 100*usd, 0)
	x.finalize()
	x.run(t, 3)
	x.settle(t)
	x.Envs[0].refresh(t)
	return x
}

// The book is not saved, by an error or because the relayer stops there: the next step still queues the depositor.
func TestDepositorNotLostWithoutTheBook(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]bool{"not saved": false, "stopped": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := conversion(t)
			e := x.Envs[0]
			aside := *e.L
			aside.Store = noBook{e.L.Store, stop}
			func() {
				defer func() { _ = recover() }()
				_ = loops.CreditStep(ctx, &aside)
			}()
			must(t, loops.CreditStep(ctx, e.L))
			u := user(1)
			if _, ok := depositors(t, e)[base58.Encode(u[:])]; !ok {
				t.Fatal("the depositor is not queued")
			}
		})
	}
}

// A depositor queued for a credit that is never signed waits and sends nothing, and a step that queues it again for the
// same credit does not restart its turn.
func TestDepositorOfAnUnsignedCreditWaits(t *testing.T) {
	t.Parallel()
	x := conversion(t)
	e := x.Envs[0]
	// this relayer holds another fact for the credit's key: it never signs it
	must(t, e.Store.RecordFact(store.CertRecord{Type: cert.ExchangeCredit, Key: "0", Hash: [32]byte{1}}))
	must(t, loops.CreditStep(ctx, e.L))
	u := user(1)
	key := base58.Encode(u[:])
	queued, ok := depositors(t, e)[key]
	if _, signed := e.signed(t, cert.ExchangeCredit, queued.Credit); !ok || signed {
		t.Fatal(ok, signed)
	}
	for range 3 {
		x.deliver(t, 0)
		x.W.Advance(61e9)
		e.refresh(t)
	}
	if n := total(x.delivered(t)); n != 0 {
		t.Fatal("sent for a credit not applied", n)
	}
	before := depositors(t, e)[key]
	must(t, loops.CreditStep(ctx, e.L))
	if got := depositors(t, e); len(got) != 1 || got[key] != before {
		t.Fatal(got, before)
	}
}
