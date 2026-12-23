package loops_test

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// falseRecord has three members relay Custody a record of burn id that pays another address.
func (c *wdCluster) falseRecord(t *testing.T, id uint64) {
	t.Helper()
	b, _, err := c.W.Token(0).Burn(ctx, id)
	must(t, err)
	f, err := cert.NewBurn(id, b.Kind, b.From, common.HexToAddress("0x9999999999999999999999999999999999999999"),
		b.Amount, b.CreditsTo, b.Fallback)
	must(t, err)
	if _, err := c.W.Custody(0).Relay(ctx, c.W.Sign(f, 0, 1, 2)); err != nil {
		t.Fatalf("%v (%s)", err, c.W.LastRefusal())
	}
}

func accept(t *testing.T, e *env, check string, id uint64) loops.Incident {
	t.Helper()
	i, err := loops.FindIncident(e.L, check, id)
	must(t, err)
	if i.Blocked != "" {
		t.Fatal(i.Blocked)
	}
	must(t, loops.AcceptIncident(e.L, i, "colluders removed"))
	return i
}

// alteredRecord is Custody showing one record with another address.
type alteredRecord struct {
	contracts.Custody
	id uint64
}

func (o alteredRecord) Withdrawal(ctx context.Context, id uint64) (contracts.Withdrawal, bool, error) {
	w, ok, err := o.Custody.Withdrawal(ctx, id)
	if id == o.id {
		w.To = common.HexToAddress("0x8888888888888888888888888888888888888888")
	}
	return w, ok, err
}

func TestAcceptedBurnRecordLetsSigningGoOn(t *testing.T) {
	t.Parallel()
	c := funded(t, 5)
	first, second := c.burn(t, 10*usd), c.burn(t, 10*usd)
	c.falseRecord(t, first)
	e := c.Envs[4]
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "burn-record-differs") || c.pauseKind() == 0 {
		t.Fatal(e.L.Alarms)
	}
	i := accept(t, e, "burn-record-differs", first)
	seen := strings.Join(values(i), " ")
	if !strings.Contains(seen, "9999999999999999999999999999999999999999") || !strings.Contains(seen, "amount 9950000") ||
		i.FirstSeenMs == 0 {
		t.Fatalf("%+v", i)
	}
	kind := c.pauseKind()
	c.judged(t, e)
	e.healthyWatch(t)
	if !e.L.CanSign(cert.Mint, false) || !e.alarm(loops.AlarmIncidentAccepted) || c.pauseKind() != kind {
		t.Fatalf("ok=%v alarms=%v kind=%d", e.L.WatchdogOK, e.L.Alarms, c.pauseKind())
	}
	if s, ok, err := e.Pub.GetStatus(); err != nil || !ok || len(s.Incidents) != 1 ||
		s.Incidents[0].Check != "burn-record-differs" || s.Incidents[0].ID != first {
		t.Fatal(s.Incidents, err)
	}

	// kept over a restart: what a new store handle reads
	path := filepath.Join(filepath.Dir(e.PubDir), "db", "store.db")
	must(t, e.Store.Close())
	st, err := store.Open(path, store.Identity{ChainID: c.W.ChainID(), Vault: c.W.VaultAddress(),
		Registry: c.W.Bridge(), NodeWallet: c.W.Identities[4].NodeWallet})
	must(t, err)
	t.Cleanup(func() { st.Close() })
	e.Store = st
	e.start(t)
	list, err := loops.Incidents(e.L)
	must(t, err)
	if len(list) != 1 || !list[0].Accepted || list[0].Reason != "colluders removed" || list[0].AcceptedAtMs == 0 {
		t.Fatalf("%+v", list)
	}
	c.judged(t, e)
	e.healthyWatch(t)

	// the same id with other values fails again
	real := e.L.Ten.Custody
	e.L.Ten.Custody = alteredRecord{real, first}
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "burn-record-differs") {
		t.Fatal("other values were accepted", e.L.Alarms)
	}
	e.L.Ten.Custody = real
	c.judged(t, e)
	e.healthyWatch(t)

	// and so does another false record
	c.falseRecord(t, second)
	c.judged(t, e)
	found, _ := loops.RunWatchdog(ctx, e.L)
	n := slices.IndexFunc(found, func(f loops.Failure) bool { return f.Check == "burn-record-differs" })
	if n < 0 || found[n].Details["ids"] != "1" {
		t.Fatalf("%+v", found)
	}
	accept(t, e, "burn-record-differs", second)
	c.judged(t, e)
	e.healthyWatch(t)
	must(t, loops.UnacceptIncident(e.L, "burn-record-differs", first))
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "burn-record-differs") {
		t.Fatal("undo did nothing")
	}
}

func values(i loops.Incident) (out []string) {
	for k, v := range i.Values {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}

func TestAcceptedMintHash(t *testing.T) {
	t.Parallel()
	other := byte(1)
	c, e := changed(t, true, func(id uint64, r contracts.MintRecord) contracts.MintRecord {
		if r.Status == 1 && id == 0 {
			r.Hash = [32]byte{other}
		}
		return r
	})
	c.pausedFor(t, e, "mint-hash")
	accept(t, e, "mint-hash", 0)
	c.judged(t, e)
	e.healthyWatch(t)
	other = 2
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "mint-hash") {
		t.Fatal(e.L.Alarms)
	}
}

func TestAcceptedFabricatedSlash(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	c.fabricated(t)
	e := c.Envs[0]
	c.judged(t, e)
	list, err := loops.Incidents(e.L)
	must(t, err)
	if len(list) != 1 || list[0].Check != "fabricated-slash" {
		t.Fatalf("%+v", list)
	}
	accept(t, e, "fabricated-slash", list[0].ID)
	c.judged(t, e)
	if slices.Contains(checksOf(t, e), "fabricated-slash") || !e.alarm(loops.AlarmIncidentAccepted) {
		t.Fatal(e.L.Alarms)
	}
}

// covered is the vault holding extra USDC: a loss that was paid back.
type covered struct {
	evm.VaultReader
	extra int64
}

func (v covered) Values(ctx context.Context, block uint64) (cert.VaultValues, error) {
	out, err := v.VaultReader.Values(ctx, block)
	out.UserUsdc += units.CsUSDC(v.extra)
	return out, err
}

func TestPaidUnknownClaimIsAcceptedOnlyWhenCovered(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	claim := eip712.Claim{WithdrawalID: 7, To: evmUser, Amount: newBig(1_000_000)}
	must(t, c.W.Claim(claim, c.W.SignClaim(claim, 0, 1, 2)))
	c.finalize()
	e := c.Envs[0]
	c.judged(t, e)
	i, err := loops.FindIncident(e.L, "unknown-claim", 7)
	must(t, err)
	if !strings.Contains(i.Blocked, "i1") || loops.AcceptIncident(e.L, i, "x") == nil {
		t.Fatalf("%+v", i)
	}
	e.L.Vault = covered{e.L.Vault, 1_000_000}
	c.judged(t, e)
	accept(t, e, "unknown-claim", 7)
	c.judged(t, e)
	e.healthyWatch(t)
	// the loss is no longer covered: the acceptance does not hold
	e.L.Vault = e.L.Vault.(covered).VaultReader
	c.judged(t, e)
	if names := checksOf(t, e); !slices.Contains(names, "i1") || !slices.Contains(names, "unknown-claim") {
		t.Fatal(names)
	}
}

func TestQueuedUnknownClaimIsNeverAccepted(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 3000*usd)
	c.judged(t, c.Envs...)
	claim := eip712.Claim{WithdrawalID: 7, To: evmUser, Amount: newBig(1_500_000_000)}
	c.W.SetVaultCap(100_000_000_000, 1_000_000_000) // above the daily cap: queued
	must(t, c.W.Claim(claim, c.W.SignClaim(claim, 0, 1, 2)))
	c.finalize()
	e := c.Envs[0]
	e.L.Vault = covered{e.L.Vault, 1_500_000_000}
	c.judged(t, e)
	i, err := loops.FindIncident(e.L, "unknown-claim", 7)
	must(t, err)
	if !strings.Contains(i.Blocked, "queued") {
		t.Fatalf("%+v", i)
	}
	if _, err := loops.FindIncident(e.L, "queue", 7); err == nil || !strings.Contains(err.Error(), "paid") {
		t.Fatal(err)
	}
}

func TestWhatCannotBeAccepted(t *testing.T) {
	t.Parallel()
	for _, check := range []string{"i1", "shortfalls", "mint-beyond-deposits", "mint-mismatch", "unbonded", "copies",
		"i23", "queue", "order-differs", "signed-burn-removed", "genesis", "unbound-keys", "no-such-check"} {
		if err := loops.CheckAcceptable(check); err == nil {
			t.Error(check, "can be accepted")
		}
	}
	for _, check := range []string{"burn-record-differs", "mint-hash", "fabricated-slash", "unknown-claim"} {
		must(t, loops.CheckAcceptable(check))
	}
}

// A mint mismatch beyond a full list of accepted ones is not passed: the watchdog is never complete, and judges the
// rest all the same.
func TestMintHashBeyondAFullListIsNeverPassed(t *testing.T) {
	t.Parallel()
	const more = "16 findings listed, more not shown: mint-hash"
	c := funded(t, 3)
	c.deposits(17)
	e := c.Envs[0]
	must(t, e.Store.PutReport("watchdog/ledger", []byte(`{}`)))
	gone := false
	e.L.Ten.Mint = changedMint{e.L.Ten.Mint, func(id uint64, r contracts.MintRecord) contracts.MintRecord {
		if id >= 1 && id <= 17 && !(gone && id == 17) {
			r = contracts.MintRecord{ID: id, Status: 1, Hash: [32]byte{1}}
		}
		return r
	}, true, 18}
	c.judged(t, e)
	for id := range uint64(16) {
		accept(t, e, "mint-hash", id+1)
	}
	held := func() {
		t.Helper()
		c.judged(t, e)
		c.judged(t, e)
		waits := slices.ContainsFunc(e.L.Waits, func(w loops.Wait) bool { return strings.Contains(w.Why, more) })
		if e.L.WatchdogOK || !waits || len(failures(e)) != 0 || e.L.Invariant != loops.InvariantHolds {
			t.Fatal(e.L.WatchdogOK, e.L.Waits, e.L.Alarms, e.L.Invariant)
		}
		list, err := loops.Incidents(e.L)
		must(t, err)
		if !slices.ContainsFunc(list, func(i loops.Incident) bool { return i.More && strings.Contains(i.Blocked, more) }) {
			t.Fatalf("%+v", list)
		}
	}
	held()

	// and after a restart
	path := filepath.Join(filepath.Dir(e.PubDir), "db", "store.db")
	must(t, e.Store.Close())
	st, err := store.Open(path, store.Identity{ChainID: c.W.ChainID(), Vault: c.W.VaultAddress(),
		Registry: c.W.Bridge(), NodeWallet: c.W.Identities[0].NodeWallet})
	must(t, err)
	t.Cleanup(func() { st.Close() })
	e.Store = st
	mint := e.L.Ten.Mint
	e.start(t)
	e.L.Ten.Mint = mint
	held()

	// the block of the one beyond the list is replaced, and nothing is there
	gone = true
	c.W.ReplaceCreditsBlock(e.L.Health.Head)
	e.refresh(t)
	c.judged(t, e)
	c.judged(t, e)
	e.healthyWatch(t)
}
