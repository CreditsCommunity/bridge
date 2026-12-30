package relayer_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

func user(n byte) [32]byte { return [32]byte{0: 0xee, 31: n} }

// order is the order of the steps of a cycle. Task 31's four steps (FalseClaim after Flags, BondClear after Slashed,
// Prover and SlashUnbound after Submitter) join it when that task is merged.
var order = []string{"Refresh", "Watchdog", "EscalateFull", "PausePrepare", "Archive", "BindRelay", "Sets", "Deposit",
	"MintOrder", "ReportMint", "Burns", "Debits", "Credits", "Band", "Withdrawal", "MigrationClaims", "VaultHour", "VaultView",
	"Status", "Flags", "FalseClaim", "Slashed", "BondClear", "Admission", "Decisions", "Bootstrap", "Genesis", "Reports",
	"Conditions", "Voters",
	"Participation", "MintHistory", "Payees", "PayeesRead", "Close", "Payout", "Digest", "Pipe.Collect", "Pipe.Post", "Pipe.Submit", "Updates", "RelayersFile",
	"Submitter", "QueuePay", "ClaimPay", "Prover", "SlashUnbound", "Deliver", "Slice", "ExchangeWake",
	"Parked"}

// signing are the steps that may make a signature of this relayer.
var signing = []string{"BindRelay", "Sets", "Deposit", "MintOrder", "ReportMint", "Burns", "Debits", "Credits", "Band",
	"Withdrawal", "MigrationClaims", "VaultView", "Status", "Flags", "FalseClaim", "Slashed", "BondClear", "Admission", "Decisions", "Bootstrap",
	"Reports", "Conditions", "Voters", "Participation", "Payees", "Close", "Payout", "Digest", "Updates"}

func signedRecords(t *testing.T, x *node) int {
	t.Helper()
	recs, err := x.st.CertsSince(0)
	must(t, err)
	n := 0
	for _, r := range recs {
		if r.Sig != ([65]byte{}) {
			n++
		}
	}
	return n
}

func TestCycleOrder(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	must(t, x.r.Recover(ctx))
	x.cycle(t)
	if got := x.steps(); !slices.Equal(got, order) {
		t.Fatalf("got  %v\nwant %v", got, order)
	}
}

func TestClusterMintsAndPaysThroughTheCycle(t *testing.T) {
	t.Parallel()
	g := three(t)
	id := g.W.Deposit(user(1), 100_000_000, 0)
	g.run(t, 8)
	if !g.W.Minted(id) || g.applied(cert.Mint) != 1 {
		t.Fatalf("not minted: %+v %v", g.W.Relays(cert.Mint), g.Nodes[0].r.Alarms())
	}
	s, ok, err := g.Nodes[0].pub.GetStatus()
	must(t, err)
	if !ok || s.Watchdog != "ok" || s.Version != "test" || s.BalanceCS == "" || s.SubmitterPOL == "" ||
		s.FeesCS24h == "" || s.AtMs == 0 {
		t.Fatalf("status %+v", s)
	}
}

type failingToken struct{ contracts.Token }

func (failingToken) OrdersApplied(context.Context) (contracts.Window, error) {
	return contracts.Window{}, errors.New("broken getter")
}

func TestStepErrorDoesNotStopOtherSteps(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	x.change = func(d *relayer.Deps) { d.Ten.Token = failingToken{d.Ten.Token} }
	x.restart(t)
	x.cycle(t)
	if got := x.steps(); !slices.Equal(got, order) {
		t.Fatalf("steps after the failing one did not run: %v", got)
	}
	if !strings.Contains(x.logs.String(), "broken getter") {
		t.Fatal("the error is not logged")
	}
}

// ---- restarts ----------------------------------------------------------------------------------

// claimed makes a user's burn and runs the cluster until every relayer published its claim.
func claimed(t *testing.T, g *rig) (id, deposit uint64) {
	t.Helper()
	d := g.W.Deposit(user(1), 100_000_000, 0)
	g.run(t, 8)
	if !g.W.Minted(d) {
		t.Fatal("not minted", g.Nodes[0].r.Alarms())
	}
	id, err := g.W.BurnForEvm(user(1), 10_000_000, common.Address{19: 7})
	must(t, err)
	for range 20 {
		g.run(t, 1)
		done := true
		for _, x := range g.Nodes {
			_, ok, err := x.pub.GetClaim(id)
			must(t, err)
			done = done && ok
		}
		if done {
			return id, d
		}
	}
	t.Fatal("no claim", g.Nodes[0].r.Alarms())
	return 0, 0
}

func TestRecoverRepublishesMissingFiles(t *testing.T) {
	t.Parallel()
	g := three(t)
	id, d := claimed(t, g)
	x := g.Nodes[1]
	n := strconv.FormatUint(id, 10)
	gone := []string{"claims/" + n + ".json", "withdrawals/" + n + ".json", "certs/Mint/" + strconv.FormatUint(d, 10) + ".json", "certs/Burn/" + n + ".json"}
	before := files(t, x.tree())
	for _, p := range gone {
		if before[p] == "" {
			t.Fatalf("no %s among %v", p, before)
		}
		must(t, os.Remove(filepath.Join(x.tree(), p)))
	}
	x.restart(t)
	must(t, x.r.GuardRun(ctx)) // restart checks come after the guard's first run
	must(t, x.r.Recover(ctx))
	after := files(t, x.tree())
	for _, p := range gone {
		if after[p] != before[p] {
			t.Errorf("%s: %q, was %q", p, after[p], before[p])
		}
	}
}

func TestRecoverDetectsRemovedBurnBlock(t *testing.T) {
	t.Parallel()
	g := three(t)
	id, _ := claimed(t, g)
	x := g.Nodes[0]
	w, ok, err := x.st.SignedWithdrawal(id)
	must(t, err)
	if !ok {
		t.Fatal("not signed")
	}
	g.jump(t, 2*time.Hour)
	g.W.ReplaceCreditsBlock(w.Seq)
	x.restart(t)
	must(t, x.r.Recover(ctx))
	if !x.alarm("signed-burn-removed") {
		t.Fatal("no alarm", x.r.Alarms())
	}
	if g.W.PauseState().Kind == 0 {
		t.Fatal("Token is not paused", x.r.Alarms())
	}
	if _, _, _, ok, err := x.st.PauseSig(g.W.Identities[0].Signer.Address(), 1); err != nil || !ok {
		t.Fatal("no vault pause signed", err)
	}
}

// held is a node wallet on hold.
type held struct{ control.Holder }

func (held) Held() (time.Time, bool) { return time.Time{}, true }

func holdWallet(d *relayer.Deps) { d.Wallet = held{} }

// queued is a relayer that signed the Mints of n deposits and has not sent them.
func queued(t *testing.T, g *rig, n int) []string {
	t.Helper()
	var keys []string
	for i := range n {
		keys = append(keys, strconv.FormatUint(g.W.Deposit(user(byte(i+1)), 100_000_000, 0), 10))
	}
	g.W.Advance(30 * time.Second)
	// the first in turn sends at once: with their wallets held, the three sign and send nothing
	for _, x := range g.Nodes {
		x.change = holdWallet
		x.restart(t)
		x.cycle(t)
	}
	for _, x := range g.Nodes {
		x.change = nil
		x.restart(t)
	}
	for _, k := range keys {
		if _, ok, err := g.Nodes[0].st.Cert(cert.Mint, k); err != nil || !ok {
			t.Fatalf("Mint %s not signed: %v %v", k, err, g.Nodes[0].r.Alarms())
		}
	}
	return keys
}

func TestRecoverRechecksPendingCerts(t *testing.T) {
	t.Parallel()
	g := three(t)
	keys := queued(t, g, 3)
	x := g.Nodes[0]
	// keys[0] is applied by others, keys[1] is nowhere, keys[2] is recorded final
	first, err := strconv.ParseUint(keys[0], 10, 64)
	must(t, err)
	s := g.W.Sign(g.W.MintFact(first), 1, 2)
	must(t, g.W.Mint(1).Mint(ctx, s.Fact, s.Sigs))
	now := g.W.Clock.Now().UnixMilli()
	sent := store.RelayRec{State: store.RelaySent, AtMs: now, RetryAtMs: now + 600_000, Answer: "unknown"}
	must(t, x.st.SetRelayState(cert.Mint, keys[0], cert.TargetMint, sent))
	must(t, x.st.SetRelayState(cert.Mint, keys[1], cert.TargetMint, sent))
	final := store.RelayRec{State: store.RelayFinal, AtMs: now, Answer: "applied"}
	must(t, x.st.SetRelayState(cert.Mint, keys[2], cert.TargetMint, final))
	x.restart(t)
	must(t, x.r.Recover(ctx))
	state := func(k string) store.RelayRec {
		rec, _, err := x.st.RelayState(cert.Mint, k, cert.TargetMint)
		must(t, err)
		return rec
	}
	if got := state(keys[0]); got.State != store.RelayDone || got.Answer != "applied" {
		t.Errorf("applied: %+v", got)
	}
	var waiting []string
	for _, p := range x.r.Pipeline().Pending() {
		waiting = append(waiting, p.Key)
	}
	if !slices.Contains(waiting, keys[1]) || state(keys[1]) != sent {
		t.Errorf("none: queued %v, %+v", waiting, state(keys[1]))
	}
	if slices.Contains(waiting, keys[2]) || state(keys[2]) != final {
		t.Errorf("final: queued %v, %+v", waiting, state(keys[2]))
	}
}

func signatures(t *testing.T, g *rig) map[string]string {
	t.Helper()
	out := map[string]string{}
	for i, x := range g.Nodes {
		all := files(t, x.tree())
		for p, data := range all {
			// open.json is a list that changes: each of its signatures is that of the single file
			if strings.HasPrefix(p, "certs/") && strings.HasSuffix(p, "/open.json") {
				var list struct{ Sigs []publish.OpenSig }
				if err := json.Unmarshal([]byte(data), &list); err != nil {
					t.Fatal(p, err)
				}
				for _, s := range list.Sigs {
					if one := all[strings.TrimSuffix(p, "open.json")+s.Key+".json"]; !strings.Contains(one, s.Sig) {
						t.Errorf("%d/%s holds another signature for %s than its file", i, p, s.Key)
					}
				}
				continue
			}
			if strings.HasPrefix(p, "certs/") || strings.HasPrefix(p, "claims/") && p != "claims/index.json" {
				out[strconv.Itoa(i)+"/"+p] = data
			}
		}
	}
	return out
}

func TestRestartNoDoubleOrDifferentAction(t *testing.T) {
	t.Parallel()
	g := three(t)
	g.W.Deposit(user(1), 100_000_000, 0)
	g.run(t, 1)
	var first map[string]string
	for i := range 10 {
		g.Nodes[i%3].restart(t)
		g.run(t, 1)
		if i == 1 {
			first = signatures(t, g)
		}
	}
	after := signatures(t, g)
	if len(first) == 0 {
		t.Fatal("nothing signed")
	}
	for p, data := range first {
		if after[p] != data {
			t.Errorf("%s was signed again with other data", p)
		}
	}
	if g.applied(cert.Mint) != 1 || len(g.W.Relays(cert.Mint)) != 1 || g.applied(cert.MintOrder) != 1 {
		t.Errorf("relayed twice: %+v %+v", g.W.Relays(cert.Mint), g.W.Relays(cert.MintOrder))
	}
	for _, x := range g.Nodes {
		if x.alarm(loops.AlarmCertConflict) {
			t.Error("conflict", x.r.Alarms())
		}
	}
}

// ---- isolation, watch-only, logs ----------------------------------------------------------------

type countingChain struct {
	credits.Chain
	calls *int
}

func (c countingChain) Sync(ctx context.Context) (credits.SyncInfo, error) {
	*c.calls++
	return c.Chain.Sync(ctx)
}

func TestIsolationCheckedAtStart(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	x := g.Nodes[0]
	dir := t.TempDir()
	must(t, os.Chmod(dir, 0o755))
	calls := 0
	x.change = func(d *relayer.Deps) {
		d.Chain = countingChain{d.Chain, &calls}
		d.Isolated = func() error {
			return keys.CheckIsolation(config.KeysCfg{Dir: dir, NodeDataDir: t.TempDir(), InsecureSameUser: true}, nil,
				os.Getuid(), nil)
		}
	}
	x.restart(t)
	bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := x.r.Run(bounded); !errors.Is(err, keys.ErrNotIsolated) {
		t.Fatalf("run: %v", err)
	}
	if calls != 0 || len(x.steps()) != 0 {
		t.Fatalf("%d calls, steps %v", calls, x.steps())
	}
}

type wrongGenesis struct{ contracts.Exchange }

func (wrongGenesis) Genesis(context.Context) ([32]byte, bool, error) { return [32]byte{1}, true, nil }

// failing gives the watchdog a failure it pauses for at once.
func failing(d *relayer.Deps) { d.Ten.Exchange = wrongGenesis{d.Ten.Exchange} }

func TestWatchOnlyWithoutRecord(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Spares: 1}, 4)
	x := g.Nodes[3]
	x.change = failing
	x.restart(t)
	g.W.Deposit(user(1), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	for range 4 {
		x.cycle(t)
		g.W.Advance(61 * time.Second)
	}
	if !x.alarm("watch-only") || !x.alarm(loops.AlarmWatchdogFailure) {
		t.Fatal("alarms", x.r.Alarms())
	}
	for _, name := range []string{"Watchdog", "Archive"} {
		if !slices.Contains(x.steps(), name) {
			t.Errorf("%s did not run", name)
		}
	}
	for _, name := range append(slices.Clone(signing), "Pipe.Post", "Pipe.Submit", "Submitter", "Deliver", "Slice",
		"Genesis", "PausePrepare") {
		if slices.Contains(x.steps(), name) {
			t.Errorf("%s ran", name)
		}
	}
	if signedRecords(t, x) != 0 || len(signatures(t, g)) != 0 {
		t.Error("signed", signatures(t, g))
	}
	if g.W.PauseState().Kind != 0 {
		t.Error("paused Token")
	}
	if _, _, _, ok, err := x.st.PauseSig(g.W.Identities[3].Signer.Address(), 1); err != nil || ok {
		t.Error("signed a pause", err)
	}
	for ty := range cert.TypeStrings {
		for _, r := range g.W.Relays(cert.Type(ty)) {
			if r.Submitter == 3 {
				t.Error("sent", r)
			}
		}
	}
}

func TestKeysNeverLogged(t *testing.T) {
	t.Parallel()
	g := three(t)
	g.Nodes[2].change = failing
	g.Nodes[2].restart(t)
	g.W.Deposit(user(1), 100_000_000, 0)
	g.run(t, 20)
	var secrets []string
	for i := range 3 {
		for _, kind := range []string{"signer", "submitter", "wallet", "node"} {
			seed := crypto.Keccak256([]byte("credits bridge sim " + kind + " " + strconv.Itoa(i)))
			secrets = append(secrets, hex.EncodeToString(seed), base58.Encode(seed))
		}
	}
	for _, x := range g.Nodes {
		text := x.logs.String()
		if len(text) == 0 {
			t.Fatal("nothing logged")
		}
		for i, s := range secrets {
			if strings.Contains(strings.ToLower(text), strings.ToLower(s)) {
				t.Errorf("relayer %d logged secret %d", x.i, i)
			}
		}
	}
}

// A day's blocks do not fit a step of the cycle: the reports run behind it (review G7 I-4).
func TestReportsRunInTheBackground(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{}, 1)
	if !g.Nodes[0].r.Background("Reports") {
		t.Fatal("Reports is a step of the cycle")
	}
}
