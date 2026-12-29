//go:build faults

package loops_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// switchFaults restarts e with the faults of text, "" for none.
func (e *env) switchFaults(t *testing.T, text string) {
	t.Helper()
	f, err := faults.Parse(text)
	must(t, err)
	e.Faults = f
	e.start(t)
}

// Pipe.Sign answers nil for a certificate that was not signed: a withheld order keeps the cursor and is signed once
// the fault is gone.
func TestWithheldMintOrderKeepsTheCursor(t *testing.T) {
	t.Parallel()
	c := minted(t)
	c.W.AdvanceCreditsBlocks(20)
	e := c.Envs[0]
	e.switchFaults(t, "withhold=MintOrder")
	e.orderStep(t)
	if _, ok := e.signed(t, cert.MintOrder, 0); ok || e.cursor(t, store.CurNextOrderToCertify) != 0 {
		t.Fatalf("signed %v, cursor %d", ok, e.cursor(t, store.CurNextOrderToCertify))
	}
	e.switchFaults(t, "")
	e.orderStep(t)
	if _, ok := e.signed(t, cert.MintOrder, 0); !ok || e.cursor(t, store.CurNextOrderToCertify) != 1 {
		t.Fatalf("signed %v, cursor %d", ok, e.cursor(t, store.CurNextOrderToCertify))
	}
}

// The same for the hour of a vault view: it is not done until it is signed.
func TestWithheldVaultViewIsNotDone(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	h := c.atOffset(t, time.Minute)
	e := c.Envs[0]
	name := "vaultview/" + strconv.FormatUint(h, 10)
	e.switchFaults(t, "withhold=VaultView")
	e.vaultView(t)
	if st, ok, err := e.Store.IntentState(name); err != nil || ok && st == store.IntentDone {
		t.Fatal("done while withheld", st, ok, err)
	}
	e.switchFaults(t, "")
	e.vaultView(t)
	rec, ok, err := e.Store.Cert(cert.VaultView, strconv.FormatUint(h, 10))
	must(t, err)
	st, _, err := e.Store.IntentState(name)
	if err != nil || !ok || rec.Sig == ([65]byte{}) || st != store.IntentDone {
		t.Fatal("not signed once released", ok, st, err)
	}
}
