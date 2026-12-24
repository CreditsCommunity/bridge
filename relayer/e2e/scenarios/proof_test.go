package scenarios

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The rebuilt records are compared with the contracts' one by one: a replay with another amount, a record short or
// nothing at all is not a pass.
func TestSameRecords(t *testing.T) {
	credit := func(amount, residual units.CsUSDC, timeMs int64) contracts.CreditRecord {
		return contracts.CreditRecord{ID: 1, Kind: 1, Amount: amount, Residual: residual, TimeMs: timeMs}
	}
	chain := map[uint64]contracts.CreditRecord{1: credit(100, 40, 1000)}
	later := map[uint64]contracts.CreditRecord{1: credit(100, 10, 1000)}
	for name, c := range map[string]struct {
		replayed, before, after map[uint64]contracts.CreditRecord
		ok                      bool
	}{
		"equal":               {chain, chain, chain, true},
		"block time":          {map[uint64]contracts.CreditRecord{1: credit(100, 40, 1500)}, chain, chain, true},
		"debited meanwhile":   {later, chain, later, true},
		"debited after":       {chain, chain, later, true},
		"another amount":      {map[uint64]contracts.CreditRecord{1: credit(99, 40, 1000)}, chain, chain, false},
		"another residual":    {map[uint64]contracts.CreditRecord{1: credit(100, 41, 1000)}, chain, chain, false},
		"one short":           {map[uint64]contracts.CreditRecord{}, chain, chain, false},
		"nothing anywhere":    {nil, nil, nil, false},
		"one the chain lacks": {chain, nil, map[uint64]contracts.CreditRecord{}, false},
	} {
		n, err := sameRecords("credit", c.replayed, c.before, c.after, creditKey)
		if (err == nil) != c.ok || c.ok && n != 1 {
			t.Errorf("%s: %d compared, %v", name, n, err)
		}
	}
}

func TestCollectReadsWindowsUntilAnEmptyOne(t *testing.T) {
	got, err := collect(context.Background(), func(_ context.Context, from uint64) ([]contracts.BurnRecord, error) {
		switch from {
		case 0:
			return []contracts.BurnRecord{{ID: 3}}, nil
		case 100:
			return []contracts.BurnRecord{{ID: 150}}, nil
		}
		return nil, nil
	}, func(b contracts.BurnRecord) uint64 { return b.ID })
	if err != nil || len(got) != 2 || got[150].ID != 150 {
		t.Fatal(got, err)
	}
}

// One member's pause and no more: not none, not a full one, not another's.
func TestLonePause(t *testing.T) {
	me, other := [32]byte{1}, [32]byte{2}
	for name, c := range map[string]struct {
		p  contracts.PauseState
		ok bool
	}{
		"mine":      {contracts.PauseState{Kind: 1, By: me}, true},
		"none":      {contracts.PauseState{}, false},
		"joined":    {contracts.PauseState{Kind: 2, By: me}, false},
		"another's": {contracts.PauseState{Kind: 1, By: other}, false},
	} {
		if err := lonePause(c.p, me); (err == nil) != c.ok {
			t.Error(name, err)
		}
	}
}

// The digest's flag on the divergent relayer and on nobody else.
func TestOnlyDigestFlag(t *testing.T) {
	for name, c := range map[string]struct {
		reasons []uint64
		ok      bool
	}{
		"digest":          {[]uint64{0, 4, 0}, true},
		"not flagged":     {[]uint64{0, 0, 0}, false},
		"another reason":  {[]uint64{0, 1, 0}, false},
		"digest and more": {[]uint64{0, 5, 0}, false},
		"another flagged": {[]uint64{4, 4, 0}, false},
	} {
		if err := onlyDigestFlag(c.reasons, 1); (err == nil) != c.ok {
			t.Error(name, err)
		}
	}
}

// The pause of the lag counts when the lag is what was seen: the alarm and the check, not any pause.
func TestLagSeen(t *testing.T) {
	alarm := []string{"x", loops.AlarmCopyLag + " Tally"}
	for name, c := range map[string]struct {
		alarms []string
		failed bool
		ok     bool
	}{
		"both":        {alarm, true, true},
		"no alarm":    {[]string{"relay-lag"}, true, false},
		"other check": {alarm, false, false},
	} {
		if err := lagSeen(c.alarms, c.failed); (err == nil) != c.ok {
			t.Error(name, err)
		}
	}
}

// What a scenario did not exercise is skipped, not passed, and the suite still passes.
func TestReportShowsSkippedApart(t *testing.T) {
	r := Run(context.Background(), "network", []Scenario{
		{"a", func(context.Context) (string, error) { return "fine", nil }},
		{"b", func(context.Context) (string, error) { return notExercised + ": no day passed", nil }},
	})
	if !r.Passed || !r.Scenarios[0].Passed || r.Scenarios[0].Skipped || r.Scenarios[1].Passed || !r.Scenarios[1].Skipped {
		t.Fatal(r)
	}
	r = Run(context.Background(), "network", []Scenario{
		{"a", func(context.Context) (string, error) { return "", context.Canceled }},
		{"b", func(context.Context) (string, error) { return "", nil }},
	})
	if r.Passed || r.Scenarios[0].Skipped || !r.Scenarios[1].Skipped || !strings.Contains(r.Scenarios[1].Details, "not run") {
		t.Fatal(r)
	}
}

// A passed proposal is executed by the relayers too: that it is executed already is what was wanted, and every other
// refusal stays one.
func TestExecutedByAnyone(t *testing.T) {
	refused := errors.New("refused")
	for name, c := range map[string]struct {
		run    error
		status string
		read   error
		ok     bool
	}{
		"ours":              {nil, "", nil, true},
		"the relayers' own": {refused, "executed", nil, true},
		"still passed":      {refused, "passed", nil, false},
		"not readable":      {refused, "executed", errors.New("no node"), false},
	} {
		err := executed(func() error { return c.run }, func() (string, error) { return c.status, c.read })
		if (err == nil) != c.ok || !c.ok && !errors.Is(err, refused) {
			t.Error(name, err)
		}
	}
}

// Every withdrawal Custody holds is a burn as Token's rebuilt records have it.
func TestSameWithdrawals(t *testing.T) {
	burns := map[uint64]contracts.BurnRecord{0: {ID: 0, Amount: 40, To: [20]byte{1}}, 1: {ID: 1, Amount: 6}}
	record := contracts.Withdrawal{ID: 0, Amount: 40, To: [20]byte{1}, TimeMs: 9}
	other := record
	other.Amount = 39
	for name, c := range map[string]struct {
		records map[uint64]contracts.Withdrawal
		ok      bool
	}{
		"as burnt":       {map[uint64]contracts.Withdrawal{0: record}, true},
		"another amount": {map[uint64]contracts.Withdrawal{0: other}, false},
		"never burnt":    {map[uint64]contracts.Withdrawal{7: {ID: 7}}, false},
		"none":           {nil, false},
	} {
		n, err := sameWithdrawals(c.records, burns)
		if (err == nil) != c.ok || c.ok && n != 1 {
			t.Error(name, n, err)
		}
	}
}

// A relayer signs nothing new after a restart until it has read its own claim index through its public URL, and
// nothing says when it has. So the URLs are broken before any scenario restarts R6 or R7.
func TestURLsBrokenBeforeTheirRelayersAreRestarted(t *testing.T) {
	var names []string
	for _, s := range faultsSuite(&harness.Env{}) {
		names = append(names, s.Name)
	}
	broken, restarts := slices.Index(names, "unreadable-signature-url"), slices.Index(names, "https-down")
	if broken < 0 || restarts < 0 || broken > restarts {
		t.Fatal(names)
	}
}
