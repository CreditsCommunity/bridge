package loops_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
	c.turn(t, e) // the pauses go in turn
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
	c.judged(t, e)
	raw, _, err := e.Store.Report("watchdog/ledger")
	must(t, err)
	var ledger struct {
		MintCursor uint64
		MintReads  map[string]any
	}
	must(t, json.Unmarshal(raw, &ledger))
	if ledger.MintCursor == 0 || ledger.MintReads["0"] == nil {
		t.Fatal("when the passed one was read is not kept", ledger.MintCursor, ledger.MintReads)
	}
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

// forty is a funded watchdog with 40 false burns.
func forty(t *testing.T) (c *wdCluster, e *env, ids []uint64) {
	t.Helper()
	c = newWithdrawals(t, 5, 400*usd)
	c.credits(t)
	c.judged(t, c.Envs...)
	for range 41 {
		ids = append(ids, c.burn(t, 5*usd))
	}
	for _, id := range ids[:40] {
		c.falseRecord(t, id)
	}
	e = c.Envs[4]
	c.judged(t, e)
	return c, e, ids
}

// burnFailure is what the failure of burn-record-differs says: the ids it names and its count.
func burnFailure(t *testing.T, e *env) (named int, count string) {
	t.Helper()
	found, _ := loops.RunWatchdog(ctx, e.L)
	for _, f := range found {
		if f.Check == "burn-record-differs" {
			if len(f.Details) != len(strings.Split(f.Details["ids"], ","))+2 {
				t.Fatal(f.Details)
			}
			return len(strings.Split(f.Details["ids"], ",")), f.Details["count"]
		}
	}
	return 0, ""
}

func listed(t *testing.T, e *env) int {
	t.Helper()
	list, err := loops.Incidents(e.L)
	must(t, err)
	return len(list)
}

// noAcceptances is a store whose acceptances cannot be read.
type noAcceptances struct{ loops.StoreAPI }

func (s noAcceptances) Report(name string) ([]byte, bool, error) {
	if name == "incidents" {
		return nil, false, errors.New("the store does not read")
	}
	return s.StoreAPI.Report(name)
}

func TestFortyFalseBurns(t *testing.T) {
	t.Parallel()
	c, e, ids := forty(t)
	if named, count := burnFailure(t, e); listed(t, e) != 40 || named != 16 || count != "40" {
		t.Fatal(listed(t, e), named, count)
	}
	for _, id := range ids[:39] {
		accept(t, e, "burn-record-differs", id)
	}
	c.judged(t, e)
	if named, count := burnFailure(t, e); named != 1 || count != "1" {
		t.Fatal("the last one does not fail alone", named, count)
	}
	accept(t, e, "burn-record-differs", ids[39])
	c.judged(t, e)
	e.healthyWatch(t)

	real := e.L.Store
	e.L.Store = noAcceptances{real}
	for range 2 {
		c.jump(t, 20*time.Second)
		e.refresh(t)
		if err := loops.WatchdogStep(ctx, e.L); err == nil {
			t.Fatal("a store that does not read was not reported")
		}
	}
	if _, count := burnFailure(t, e); count != "40" {
		t.Fatal("unread acceptances stand", count, e.L.Alarms)
	}
	e.L.Store = real
	c.judged(t, e)
	e.healthyWatch(t)

	c.falseRecord(t, ids[40])
	c.judged(t, e)
	if named, count := burnFailure(t, e); named != 1 || count != "1" || listed(t, e) != 41 {
		t.Fatal(named, count, listed(t, e))
	}
}

func TestOneOfFortyClears(t *testing.T) {
	t.Parallel()
	c, e, ids := forty(t)
	c.W.ReplaceCreditsBlock(e.L.Health.Head)
	e.refresh(t)
	e.L.Ten.Custody = asAsked{e.L.Ten.Custody, e.L.Ten.Token, ids[7]}
	c.judged(t, e)
	c.judged(t, e)
	list, err := loops.Incidents(e.L)
	must(t, err)
	if len(list) != 39 || slices.ContainsFunc(list, func(i loops.Incident) bool { return i.ID == ids[7] }) {
		t.Fatal(len(list))
	}
}

// asAsked is Custody showing record id as Token's burn request has it: the false one's block was replaced.
type asAsked struct {
	contracts.Custody
	token contracts.Token
	id    uint64
}

func (a asAsked) right(ctx context.Context, w contracts.Withdrawal) (contracts.Withdrawal, error) {
	b, _, err := a.token.Burn(ctx, w.ID)
	w.To = b.To
	w.Hash = eip712.HashStruct(w.Claim())
	return w, err
}

func (a asAsked) Withdrawal(ctx context.Context, id uint64) (contracts.Withdrawal, bool, error) {
	w, ok, err := a.Custody.Withdrawal(ctx, id)
	if err != nil || !ok || id != a.id {
		return w, ok, err
	}
	w, err = a.right(ctx, w)
	return w, ok, err
}

// Review F3-8: the watchdog and the operator's commands each rewrote the whole incidents report. The watchdog now
// writes what it saw to a report of its own and never the one that holds the acceptances.
func TestTheWatchdogDoesNotRewriteTheAcceptances(t *testing.T) {
	t.Parallel()
	c := funded(t, 5)
	first, second := c.burn(t, 10*usd), c.burn(t, 10*usd)
	c.falseRecord(t, first)
	e := c.Envs[4]
	c.judged(t, e)
	c.turn(t, e)
	accept(t, e, "burn-record-differs", first)
	before, _, err := e.Store.Report("incidents")
	must(t, err)
	c.falseRecord(t, second)
	c.judged(t, e)
	i, err := loops.FindIncident(e.L, "burn-record-differs", second)
	must(t, err)
	if i.FirstSeenMs == 0 {
		t.Fatalf("the second finding is not dated: %+v", i)
	}
	after, _, err := e.Store.Report("incidents")
	must(t, err)
	if string(before) != string(after) {
		t.Fatalf("the watchdog rewrote the report of the acceptances:\n%s\n%s", before, after)
	}
}
