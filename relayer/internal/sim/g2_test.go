package sim_test

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// claimsFor gives each wallet a CS claim of about 1 CS, from a kind-1 credit filled against one ask.
func claimsFor(t *testing.T, w *sim.World, wallets ...[32]byte) {
	t.Helper()
	maker := user(5)
	_, _, ceil := w.Band()
	w.SetBalance(maker, 1_000*1_000_000)
	_, err := w.Ask(maker, 100*1_000_000, ceil)
	must(t, err)
	for i, to := range wallets {
		f, err := cert.NewExchangeCredit(uint64(i), 1, to, units.CsUSDC(ceil), 0)
		must(t, err)
		r, err := w.Exchange(0).Relay(ctx, w.Sign(f, 0, 1))
		applied(t, w, r, err)
	}
}

// G2 I-7: a CS transfer from a contract to a contract fails the whole call.
func TestEmissionToAContractFailsTheCall(t *testing.T) {
	w := world(3, 0)
	marked, plain, token := user(1), user(2), w.Address(cert.TargetToken)
	w.MarkContract(marked)
	claimsFor(t, w, marked, plain, token)
	for _, wallet := range [][32]byte{marked, token} {
		before, err := w.Exchange(0).CsClaimable(ctx, wallet)
		must(t, err)
		if before == 0 {
			t.Fatal("no claim")
		}
		refusedWith(t, w, w.Exchange(0).DeliverCs(ctx, wallet), "transfer")
		after, err := w.Exchange(0).CsClaimable(ctx, wallet)
		must(t, err)
		got, err := w.Chain().Balance(ctx, wallet)
		must(t, err)
		if after != before || got != 0 {
			t.Fatalf("claim %v -> %v, balance %v", before, after, got)
		}
		rows, err := w.Chain().ContractTxs(ctx, w.Address(cert.TargetExchange), 0, 1)
		must(t, err)
		if rows[0].Method != "deliverCs" || rows[0].State == credits.StateSuccess {
			t.Fatalf("%+v", rows[0])
		}
	}
	must(t, w.Exchange(0).DeliverCs(ctx, plain))
	if got, _ := w.Chain().Balance(ctx, plain); got == 0 {
		t.Fatal("not delivered")
	}
}

// G2 M-3: the state row of a call comes in a later block than the call, and the call has no outcome before it.
func TestStateRowInALaterBlock(t *testing.T) {
	w := world(3, 0)
	mintAndOrder(t, w, user(1), 100*usd, seq(2))
	w.AdvanceCreditsBlocks(3)
	_, err := w.BurnForEvm(user(1), 10*usd, evmUser)
	must(t, err)
	token := w.Address(cert.TargetToken)
	rows := func() []credits.ContractTx {
		t.Helper()
		out, err := w.Chain().ContractTxs(ctx, token, 0, 100)
		must(t, err)
		return out
	}
	call := rows()[0]
	if call.Method != "burnForEvm" || call.State != credits.StatePending || call.StateTx != (credits.TxID{}) ||
		call.Succeeded() {
		t.Fatalf("%+v", call)
	}
	for _, r := range rows() {
		if r.Kind == credits.KindState && r.StartTx == call.ID {
			t.Fatal("a state row in the block of the call")
		}
	}
	w.AdvanceCreditsBlocks(1)
	all := rows()
	state, got := all[0], all[1]
	if state.Kind != credits.KindState || !state.Success || state.StartTx != call.ID || state.Source != token ||
		state.Target != token || state.ID.Seq != call.ID.Seq+1 {
		t.Fatalf("%+v", state)
	}
	if got.ID != call.ID || !got.Succeeded() || got.StateTx != state.ID {
		t.Fatalf("%+v", got)
	}
	for i := 1; i < len(all); i++ {
		a, b := all[i].ID, all[i-1].ID
		if a.Seq > b.Seq || a.Seq == b.Seq && a.Index >= b.Index {
			t.Fatalf("not newest first: %v after %v", a, b)
		}
	}
	// pages keep the order and lose nothing
	var paged []credits.ContractTx
	for off := int64(0); off < int64(len(all)); off++ {
		p, err := w.Chain().ContractTxs(ctx, token, off, 1)
		must(t, err)
		paged = append(paged, p...)
	}
	if len(paged) != len(all) || paged[0].ID != all[0].ID || paged[len(paged)-1].ID != all[len(all)-1].ID {
		t.Fatal("pages")
	}
}

// G2 I-5: the sim's Token follows the adapter's rule, so that a pause by a member that has left is seen.
func TestSimPauseSeenAfterItsCallerLeft(t *testing.T) {
	w := world(3, 0)
	token := w.Token(1)
	kind := func(want uint8) {
		t.Helper()
		p, err := token.Pause(ctx)
		must(t, err)
		if p.Kind != want {
			t.Fatalf("kind %d, want %d", p.Kind, want)
		}
	}
	kind(0)
	must(t, w.Token(0).PauseCall(ctx, "going"))
	kind(0) // the state row is not on the chain yet
	if w.TimedReads(1) != 1 {
		t.Fatalf("%d reads", w.TimedReads(1))
	}
	f := w.SignerSetFact(1, []int{1, 2}, true)
	r, err := w.Token(0).Relay(ctx, w.Sign(f, 0, 1))
	applied(t, w, r, err)
	w.AdvanceCreditsBlocks(1)
	kind(1)
	w.Advance(time.Minute)
	kind(1)
	if w.TimedReads(1) != 2 {
		t.Fatalf("%d reads", w.TimedReads(1))
	}
}
