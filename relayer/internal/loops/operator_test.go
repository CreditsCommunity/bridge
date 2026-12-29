package loops_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

func TestPauseWithoutAFinalizedBlockIsAnAlarm(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	e.refresh(t)
	must(t, loops.PauseStep(ctx, e.L, true))
	if slices.Contains(e.L.Alarms, loops.AlarmPauseBlind) {
		t.Fatal(e.L.Alarms)
	}
	e.L.Finalized, e.L.Alarms = nil, nil
	must(t, loops.PauseStep(ctx, e.L, false))
	if len(e.L.Alarms) != 0 {
		t.Fatal(e.L.Alarms)
	}
	if err := loops.PauseStep(ctx, e.L, true); !errors.Is(err, loops.ErrPauseNotSigned) {
		t.Fatal(err)
	}
	if !slices.Contains(e.L.Alarms, loops.AlarmPauseBlind) {
		t.Fatal("no alarm:", e.L.Alarms)
	}
}

func TestApprovedActionNotAppliedForAnHourIsAnAlarm(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.approveCap(t, c.Envs[0])
	e := c.Envs[0]
	step := func() bool {
		e.refresh(t)
		must(t, loops.UpdatesStep(ctx, e.L))
		return slices.Contains(e.L.Alarms, loops.AlarmUpdateStale)
	}
	if step() {
		t.Fatal("alarmed at once")
	}
	c.jump(t, 61*time.Minute)
	if !step() {
		t.Fatal("no alarm:", e.L.Alarms)
	}
}

func TestSignedUpdateNotAppliedForAnHourIsAnAlarm(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.fund()
	e := c.Envs[0]
	e.refresh(t)
	must(t, loops.SignAndPublish(e.L, "whitelist", 1, eip712.Whitelist{Nonce: 1}))
	step := func() bool {
		e.refresh(t)
		must(t, loops.SubmitterStep(ctx, e.L))
		return slices.Contains(e.L.Alarms, loops.AlarmUpdateStale)
	}
	if step() {
		t.Fatal("alarmed at once")
	}
	c.jump(t, 61*time.Minute)
	if !step() {
		t.Fatal("no alarm:", e.L.Alarms)
	}
}

func TestConditionsAndVotersAskThePresentVerdict(t *testing.T) {
	t.Parallel()
	c := attestCluster(t, 4)
	c.healthy()
	c.atDayTime(t, 30*time.Minute)
	sent := func() int { return len(c.W.Relays(cert.ConditionsDay)) + c.sentCalls(t, cert.TargetAttest) }
	before := sent()
	for _, e := range c.Envs {
		e.L.Verdict = func() bool { return false }
		for range 3 {
			e.conditions(t)
		}
		must(t, e.L.VotersStep(ctx))
	}
	if got := sent(); got != before {
		t.Fatal("attested although the present verdict is not ok", before, got)
	}
	for _, e := range c.Envs {
		e.L.Verdict = func() bool { return true }
		for range 3 {
			e.conditions(t)
		}
	}
	if sent() == before {
		t.Fatal("nothing attested at all")
	}
}

func (c *cluster) sentCalls(t *testing.T, target cert.Target) int {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(target), 0, 100)
	must(t, err)
	n := 0
	for _, r := range rows {
		if !strings.HasPrefix(r.Method, "get") {
			n++
		}
	}
	return n
}

func TestGenesisRefusalSaysToRunFirst(t *testing.T) {
	t.Parallel()
	c := awaiting(t)
	e := c.Envs[0]
	doc, err := loops.BuildGenesis(ctx, c.sources(t, 0))
	must(t, err)
	must(t, e.Store.SetFlag(store.FlagGenesisUnchecked, true))
	err = loops.SignGenesis(loops.GenesisKeys{Store: e.Store, Pub: e.Pub, Signer: c.W.Identities[0].Signer,
		ChainID: c.W.ChainID(), Bridge: c.W.Bridge(),
		Own: func() (publish.CertFile, bool, error) { return publish.CertFile{}, false, errors.New("unreachable") }}, doc)
	if err == nil || !strings.Contains(err.Error(), "relayer run") {
		t.Fatal(err)
	}
}
