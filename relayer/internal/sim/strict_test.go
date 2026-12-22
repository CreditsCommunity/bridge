package sim

import (
	"context"
	"errors"
	"math/big"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Exchange answers a waiting Payout with a bare "pending" (exchange/Pots.java), which the adapters cannot read: the
// world fails as they do.
func TestBarePendingIsNotReadable(t *testing.T) {
	if _, err := relayAnswer("pending"); !errors.Is(err, credits.ErrOutcomeUnknown) || !errors.Is(err, contracts.ErrAnswer) {
		t.Fatalf("relay: %v", err)
	}
	if _, err := certDoneAnswer("pending"); !errors.Is(err, contracts.ErrAnswer) {
		t.Fatalf("certDone: %v", err)
	}
	if r, err := relayAnswer("pending 5"); err != nil || r.PendingUntilMs != 5 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestNoFeeNoCall(t *testing.T) {
	w := NewWorld(Options{})
	ctx := context.Background()
	w.SetBalance(w.Identities[0].NodeWallet, 29_999)
	if err := w.Token(0).Register(ctx); !errors.Is(err, contracts.ErrRefused) {
		t.Fatalf("%v", err)
	}
	w.SetPOL(w.Identities[0].Submitter.Address(), big.NewInt(0))
	f := w.SignerSetFact(1, []int{0, 1, 2}, false)
	if _, err := w.Submitter(0).Submit(ctx, w.SignerSetUpdate(f, 0, 1)); err == nil {
		t.Fatal("sent without gas")
	}
}

func TestMalformedValuesAreRefused(t *testing.T) {
	w := NewWorld(Options{})
	ctx := context.Background()
	f := mustFact(cert.NewMint(0, [32]byte{1}, 0, 0, [32]byte{2}))
	if err := w.Mint(0).Mint(ctx, f, w.Sign(f, 0, 1).Sigs); !errors.Is(err, contracts.ErrRefused) {
		t.Fatalf("zero amount: %v", err)
	}
	d := mustFact(cert.NewExchangeDebits(0, 0, []cert.Debit{{ID: 0, Wallet: [32]byte{1}, Amount: units.CsUSDC(1)}}))
	d.Payload = "0:0:0:notakey!:0.000001"
	d.Fields[2] = hexWord(d.PayloadHash())
	_, err := w.Token(0).Relay(ctx, w.Sign(d, 0, 1))
	if !errors.Is(err, contracts.ErrRefused) {
		t.Fatalf("bad wallet: %v (%s)", err, w.LastRefusal())
	}
}

func TestReimburseKeyIsPoolOrAWallet(t *testing.T) {
	w := NewWorld(Options{})
	m := w.bonds()
	c := &callCtx{w: w}
	for _, key := range []string{"pool", b58(w.Identities[0].NodeWallet)} {
		accepted := func() (thrown bool) {
			// the key is accepted when the malformed list after it is what gets refused
			defer func() { thrown = recover() != nil }()
			m.reserveDecision(c, key, "reimburse|x", -1, 0)
			return false
		}()
		if !accepted {
			t.Fatalf("key %s not taken", key)
		}
	}
	defer func() {
		if r, ok := recover().(revert); !ok || r.reason[:7] != "address" {
			t.Fatalf("pool|x: %+v", r)
		}
	}()
	m.reserveDecision(c, "pool|x", "reimburse|x", -1, 0)
}
