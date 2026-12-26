package harness

import (
	"strings"
	"testing"
	"time"
)

func TestByDefaultTheHarnessNodeGetsNoReader(t *testing.T) {
	for _, on := range []string{"", "0"} {
		args, err := readerArgs(on, "", []string{"A", "B", "C"})
		if err != nil || len(args) != 0 {
			t.Fatal(on, args, err)
		}
	}
	args, err := readerArgs("1", "", []string{"A", "B", "C"})
	want := "--reader A --reader B --reader C --reader-heap 384"
	if err != nil || strings.Join(args, " ") != want {
		t.Fatal(args, err)
	}
	seven := []string{"A", "B", "C", "D", "E", "F", "G"}
	if args, _ = readerArgs("1", "", seven); args[len(args)-1] != "256" {
		t.Fatal("seven relayers", args)
	}
	if args, _ = readerArgs("1", "512", seven); args[len(args)-1] != "512" {
		t.Fatal("asked for", args)
	}
	for _, bad := range [][2]string{{"yes", ""}, {"1", "x"}, {"1", "63"}} {
		if _, err := readerArgs(bad[0], bad[1], seven); err == nil {
			t.Error(bad)
		}
	}
}

// The runner's figures: three relayers with an executor each took 5 GB, a read executor 0.7 GB beside its heap.
func TestThePreflightCountsWhatAnExecutorTakesBesideItsHeap(t *testing.T) {
	for relayers, heap := range map[int]int{3: 384, 7: 256} {
		if err := preflight(relayers, heap, 15000); err != nil {
			t.Error(err)
		}
	}
	if err := preflight(3, 384, 4500); err == nil {
		t.Error("three fit in 4.5 GB")
	}
	if err := preflight(14, 256, 15000); err == nil {
		t.Error("fourteen fit on the runner")
	}
}

func TestARunThatWouldSwapIsRefusedByName(t *testing.T) {
	if err := preflight(7, 256, 15000); err != nil {
		t.Fatal("the runner's 16 GB hold seven:", err)
	}
	err := preflight(7, 256, 7000)
	if err == nil {
		t.Fatal("seven fit in 7 GB")
	}
	for _, want := range []string{"7 relayers", "executor", "256", "7000"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in %q", want, err)
		}
	}
	first := Sample{MemAvailMB: 9000, SwapMB: 100}
	if err := overloaded(first, Sample{MemAvailMB: 3000, SwapMB: 300}); err != nil {
		t.Fatal(err)
	}
	for _, now := range []Sample{{MemAvailMB: 400, SwapMB: 100}, {MemAvailMB: 3000, SwapMB: 900}} {
		if err := overloaded(first, now); err == nil || !strings.Contains(err.Error(), "memory") {
			t.Error(now, err)
		}
	}
}

func TestProcessesAreGroupedByWhatTheyAre(t *testing.T) {
	java := []string{"/j/bin/java", "-Xmx512m", "-jar", "/x/contract-executor.jar"}
	read := []string{"/j/bin/java", "-Xmx512m", "-Xmx384m", "-Dharness.reader=2", "-jar", "/x/contract-executor.jar"}
	for _, c := range []struct {
		argv   []string
		parent string
		want   string
	}{
		{[]string{"/b/relayer", "run", "-config", "c"}, "other", "relayers"},
		{[]string{"/b/relayer-unadmitted", "run", "-config", "c"}, "other", "relayers"},
		{[]string{"sudo", "-n", "-u", "relayer1", "env", "A=1", "/b/relayer", "run"}, "harness", "other"},
		// an operator's command replays too: its executor is a replay executor
		{[]string{"/b/relayer", "genesis-sign", "-config", "c"}, "other", "relayers"},
		{java, "relayers", "replayExecutors"},
		{java, "node", "writeExecutor"},
		{read, "node", "readExecutors"},
		{[]string{"python3", "/r/relayer/e2e/harnessnode/server.py", "--port", "1"}, "harness", "node"},
		{[]string{"anvil", "--port", "1"}, "harness", "anvil"},
		{[]string{"/b/relayer-e2e", "-suite", "load"}, "other", "harness"},
		{[]string{"/w/node/build/client/node", "--db-path", "x"}, "other", "node"},
		{[]string{"/j/bin/java", "-Dcs.testnet.node=n2", "-jar", "e.jar"}, "node", "nodeExecutors"},
		{[]string{"/usr/bin/node", "claimpage.mjs"}, "harness", "other"},
		{[]string{"bash"}, "other", "other"},
	} {
		if got := groupOf(c.argv, c.parent); got != c.want {
			t.Error(c.argv, c.parent, got)
		}
	}
}

func TestTheMachineSummaryIsOfTheAskedTime(t *testing.T) {
	at := func(s int) time.Time { return time.Unix(1000+int64(s), 0) }
	samples := []Sample{
		{At: at(0), CPU: 10, MemUsedMB: 1000, Groups: map[string]Group{"relayers": {Cores: 0.5, RSSMB: 300}}},
		{At: at(5), CPU: 90, MemUsedMB: 3000, SwapMB: 2, VerdictLate: 1,
			Groups: map[string]Group{"relayers": {Cores: 1.5, RSSMB: 500}}},
		{At: at(10), CPU: 50, MemUsedMB: 2000, Groups: map[string]Group{"node": {Cores: 1, RSSMB: 200}}},
		{At: at(60), CPU: 100, MemUsedMB: 9000},
	}
	s := summarize(samples, at(0), at(10))
	if s.Samples != 3 || s.CPUMean != 50 || s.CPUMax != 90 || s.CPUOver80 != 1 || s.MemMaxMB != 3000 ||
		s.SwapMaxMB != 2 || s.VerdictLateSamples != 1 {
		t.Fatalf("%+v", s)
	}
	r := s.Groups["relayers"]
	if r.CoresMean < 0.66 || r.CoresMean > 0.67 || r.CoresMax != 1.5 || r.RSSMaxMB != 500 || s.Groups["node"].RSSMaxMB != 200 {
		t.Fatalf("%+v", s.Groups)
	}
	if text := s.String(); !strings.Contains(text, "CPU") || !strings.Contains(text, "relayers") {
		t.Fatal(text)
	}
}

func TestCycleTimesAreReadFromTheRelayersLogs(t *testing.T) {
	log := `{"time":"2026-01-01T00:00:00Z","msg":"meter","kind":"time","name":"(guard)","n":9,"ms":9000,"max":9000}
{"time":"2026-01-01T00:01:00Z","msg":"meter","kind":"time","name":"(guard)","n":2,"ms":400,"max":300}
not json
{"time":"2026-01-01T00:01:10Z","msg":"meter","kind":"time","name":"(lane)","n":1,"ms":50,"max":50}
{"time":"2026-01-01T00:01:10Z","msg":"meter","kind":"read","name":"(guard)","n":5,"ms":5,"max":5}
{"time":"2026-01-01T00:01:20Z","level":"INFO","msg":"not signed: the step goes on with the next verdict","step":"x"}
{"time":"2026-01-01T00:02:00Z","msg":"meter","kind":"time","name":"(guard)","n":2,"ms":600,"max":500}
`
	from := time.Date(2026, 1, 1, 0, 0, 30, 0, time.UTC)
	c := cyclesOf([][]byte{[]byte(log), []byte(log)}, from, from.Add(10*time.Minute))
	g := c.Loops["(guard)"]
	if g.Runs != 8 || g.MeanMs != 250 || g.MaxMs != 500 || c.Loops["(lane)"].Runs != 2 || c.NotSigned != 2 {
		t.Fatalf("%+v", c)
	}
	if !c.NoVerdictRanOut() {
		t.Fatal("runs of half a second")
	}
	c.Loops["(guard)"] = Loop{Runs: 1, MaxMs: 31_000}
	if c.NoVerdictRanOut() {
		t.Fatal("two such runs outlast a verdict")
	}
	if (Cycles{Loops: map[string]Loop{}}).NoVerdictRanOut() {
		t.Fatal("nothing measured proves nothing")
	}
}

func TestAWaveWhereVerdictsRanOutSaysSo(t *testing.T) {
	guard := func(maxMs int64, late int) string {
		return Cycles{Loops: map[string]Loop{"(guard)": {Runs: 9, MaxMs: maxMs}}, LateSamples: late}.String()
	}
	for name, c := range map[string]string{"the relayers' alarm": guard(40_000, 7), "a run longer than a verdict": guard(73_751, 0)} {
		if !strings.Contains(c, "verdicts that ran out: YES") {
			t.Error(name, c)
		}
	}
	if c := guard(73_751, 7); !strings.Contains(c, "7 samples") || !strings.Contains(c, "73751 ms") {
		t.Error("on what it says so", c)
	}
	if c := guard(20_000, 0); !strings.Contains(c, "verdicts that ran out: none") {
		t.Error(c)
	}
	if c := guard(40_000, 0); !strings.Contains(c, "verdicts that ran out: not known") {
		t.Error(c)
	}
}
