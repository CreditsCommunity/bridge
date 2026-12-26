// What a run costs the machine, and the option of an executor of its own for each relayer's reads.
//
// E2E_READERS=1 has the harness node run one more executor for each relayer's getters (harnessnode/readers.py): a
// relayer's node has its own executor in reality. Calls that change state run once, as without it. E2E_READER_HEAP is
// their -Xmx in MB. A run with readers is refused when the machine cannot hold it, and ended when memory runs short:
// figures of a machine that swaps say nothing about the bridge.
//
// Every run records the machine's load every few seconds in logs/machine.jsonl, by group of processes.

package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sampleEvery = 3 * time.Second
	// What the preflight counts, in MB, as measured on a 4 processor runner: the harness node, its executor, Anvil, the
	// harness and the system; a relayer and its share of the replays; what a read executor takes beside its heap (about
	// 1.1 GB resident with -Xmx384m).
	baseMB, relayerMB, jvmMB = 1800, 200, 750
	// below minAvailableMB free, or with maxSwapGrowthMB more swapped than at the start, a run with readers ends
	minAvailableMB, maxSwapGrowthMB = 600, 512
	// verdictLife of the relayer (internal/relayer/gate.go) and the pause between two runs of its guard (lane.go)
	verdictLifeMs, guardPauseMs = 60_000, 1000
)

// readerArgs are the arguments of the harness node for E2E_READERS = on: none by default.
func readerArgs(on, heap string, wallets []string) ([]string, error) {
	switch on {
	case "", "0":
		return nil, nil
	case "1":
	default:
		return nil, fmt.Errorf("E2E_READERS %q: 1 or empty", on)
	}
	mb := 384
	if len(wallets) > 3 {
		mb = 256
	}
	if heap != "" {
		n, err := strconv.Atoi(heap)
		if err != nil || n < 64 {
			return nil, fmt.Errorf("E2E_READER_HEAP %q: MB, at least 64", heap)
		}
		mb = n
	}
	var out []string
	for _, w := range wallets {
		out = append(out, "--reader", w)
	}
	return append(out, "--reader-heap", strconv.Itoa(mb)), nil
}

// preflight refuses relayers with readers that availableMB cannot hold.
func preflight(relayers, heapMB, availableMB int) error {
	need := baseMB + relayers*(relayerMB+heapMB+jvmMB)
	if need <= availableMB {
		return nil
	}
	return fmt.Errorf("%d relayers with an executor each (-Xmx%dm) need about %d MB of memory and %d MB are free: the "+
		"run would swap; use fewer relayers, a smaller E2E_READER_HEAP or a larger machine", relayers, heapMB, need,
		availableMB)
}

// overloaded says why a run must end, nil while the memory holds.
func overloaded(first, now Sample) error {
	if now.MemAvailMB < minAvailableMB {
		return fmt.Errorf("the machine is out of memory: %d MB free (the run ends rather than swap)", now.MemAvailMB)
	}
	if grown := now.SwapMB - first.SwapMB; grown > maxSwapGrowthMB {
		return fmt.Errorf("the machine swaps: %d MB of memory went to swap (the run ends)", grown)
	}
	return nil
}

// Group is what one kind of process takes: processors busy, and resident memory.
type Group struct {
	Cores float64 `json:"cores"`
	RSSMB int     `json:"rssMB"`
}

// Sample is the machine at one time.
type Sample struct {
	At time.Time `json:"at"`
	// CPU is the busy part of all processors, in %.
	CPU        float64          `json:"cpu"`
	MemUsedMB  int              `json:"memUsedMB"`
	MemAvailMB int              `json:"memAvailMB"`
	SwapMB     int              `json:"swapMB"`
	Groups     map[string]Group `json:"groups"`
	// VerdictLate is how many relayers publish the alarm verdict-late.
	VerdictLate int `json:"verdictLate,omitempty"`
}

// groupOf is the group of a process by its command line and by its parent's group.
func groupOf(argv []string, parent string) string {
	if len(argv) == 0 {
		return "other"
	}
	base := filepath.Base(argv[0])
	line := strings.Join(argv, " ")
	switch {
	case base == "relayer-e2e":
		return "harness"
	case strings.HasPrefix(base, "relayer") && len(argv) > 1:
		return "relayers"
	case base == "anvil":
		return "anvil"
	case strings.HasPrefix(base, "python") && strings.Contains(line, "harnessnode/server.py"):
		return "node"
	// on the private network each node runs its own executor, and the node's program is build/client/node
	case strings.HasSuffix(argv[0], "client/node"):
		return "node"
	case base == "java" && strings.Contains(line, "-Dcs.testnet.node="):
		return "nodeExecutors"
	case base == "java" && strings.Contains(line, "-Dharness.reader="):
		return "readExecutors"
	case base == "java" && parent == "relayers":
		return "replayExecutors"
	case base == "java" && parent == "node":
		return "writeExecutor"
	}
	return "other"
}

// GroupSummary is what a group took over a time.
type GroupSummary struct {
	CoresMean float64 `json:"coresMean"`
	CoresMax  float64 `json:"coresMax"`
	RSSMaxMB  int     `json:"rssMaxMB"`
}

// MachineSummary is the machine's load over a time.
type MachineSummary struct {
	Processors int     `json:"processors"`
	Samples    int     `json:"samples"`
	CPUMean    float64 `json:"cpuMean"`
	CPUMax     float64 `json:"cpuMax"`
	// CPUOver80 counts the samples above 80 %: figures of such a time say little about the bridge.
	CPUOver80 int                     `json:"cpuOver80"`
	MemMaxMB  int                     `json:"memMaxMB"`
	SwapMaxMB int                     `json:"swapMaxMB"`
	Groups    map[string]GroupSummary `json:"groups"`
	// VerdictLateSamples counts the samples in which a relayer published verdict-late.
	VerdictLateSamples int `json:"verdictLateSamples"`
}

func summarize(samples []Sample, from, to time.Time) MachineSummary {
	s := MachineSummary{Processors: runtime.NumCPU(), Groups: map[string]GroupSummary{}}
	for _, x := range samples {
		if x.At.Before(from) || x.At.After(to) {
			continue
		}
		s.Samples++
		s.CPUMean += x.CPU
		s.CPUMax = max(s.CPUMax, x.CPU)
		if x.CPU > 80 {
			s.CPUOver80++
		}
		s.MemMaxMB, s.SwapMaxMB = max(s.MemMaxMB, x.MemUsedMB), max(s.SwapMaxMB, x.SwapMB)
		if x.VerdictLate > 0 {
			s.VerdictLateSamples++
		}
		for name, g := range x.Groups {
			t := s.Groups[name]
			t.CoresMean += g.Cores
			t.CoresMax, t.RSSMaxMB = max(t.CoresMax, g.Cores), max(t.RSSMaxMB, g.RSSMB)
			s.Groups[name] = t
		}
	}
	if s.Samples > 0 {
		s.CPUMean /= float64(s.Samples)
		for name, t := range s.Groups {
			t.CoresMean /= float64(s.Samples)
			s.Groups[name] = t
		}
	}
	return s
}

func (s MachineSummary) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "machine: %d processors, CPU mean %.0f %% max %.0f %% (%d of %d samples above 80 %%), memory max "+
		"%d MB, swap max %d MB\n", s.Processors, s.CPUMean, s.CPUMax, s.CPUOver80, s.Samples, s.MemMaxMB, s.SwapMaxMB)
	names := make([]string, 0, len(s.Groups))
	for name := range s.Groups {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		g := s.Groups[name]
		fmt.Fprintf(&b, "  %-16s cores mean %.2f max %.2f, memory max %d MB\n", name, g.CoresMean, g.CoresMax, g.RSSMaxMB)
	}
	return b.String()
}

// ---- cycle times -------------------------------------------------------------------------------------------------

// Loop is the runs of one loop of the relayers, all relayers together.
type Loop struct {
	Runs   int   `json:"runs"`
	MeanMs int64 `json:"meanMs"`
	MaxMs  int64 `json:"maxMs"`
}

// Cycles are the runs of the guard, the lane and the slow loop as the relayers' meter says them, and what their logs
// say of a verdict that ran out.
type Cycles struct {
	Loops map[string]Loop `json:"loops"`
	// NotSigned counts the steps that logged a signature refused: the verdict was old, or revoked.
	NotSigned int `json:"notSignedLines"`
	// LateSamples counts the machine's samples in which a relayer published the alarm verdict-late.
	LateSamples int `json:"verdictLateSamples"`
}

var loopNames = []string{"(guard)", "(lane)", "(slow)"}

// NoVerdictRanOut says that no verdict can have run out: a verdict lasts from the start of its run to the end of the
// next one, and even two of the longest runs end in time. False is "not known", not "one ran out".
func (c Cycles) NoVerdictRanOut() bool {
	g := c.Loops["(guard)"]
	return g.Runs > 0 && 2*g.MaxMs+guardPauseMs < verdictLifeMs
}

// cyclesOf reads the relayers' logs for the lines from `from` to `to`.
func cyclesOf(logs [][]byte, from, to time.Time) Cycles {
	out := Cycles{Loops: map[string]Loop{}}
	sums := map[string]int64{}
	for _, log := range logs {
		for _, line := range bytes.Split(log, []byte("\n")) {
			var m struct {
				Time            time.Time
				Msg, Kind, Name string
				N               int
				Ms, Max         int64
			}
			if json.Unmarshal(line, &m) != nil || m.Time.Before(from) || m.Time.After(to) {
				continue
			}
			if strings.HasPrefix(m.Msg, "not signed:") {
				out.NotSigned++
			}
			if m.Msg != "meter" || m.Kind != "time" || !slices.Contains(loopNames, m.Name) {
				continue
			}
			l := out.Loops[m.Name]
			l.Runs, l.MaxMs = l.Runs+m.N, max(l.MaxMs, m.Max)
			sums[m.Name] += m.Ms
			l.MeanMs = sums[m.Name] / int64(l.Runs)
			out.Loops[m.Name] = l
		}
	}
	return out
}

func (c Cycles) String() string {
	var b strings.Builder
	for _, name := range loopNames {
		l, ok := c.Loops[name]
		if !ok {
			fmt.Fprintf(&b, "loop %-8s not measured\n", name)
			continue
		}
		fmt.Fprintf(&b, "loop %-8s %d runs, mean %d ms, longest %d ms\n", name, l.Runs, l.MeanMs, l.MaxMs)
	}
	ran := "not known from these figures"
	if longest := c.Loops["(guard)"].MaxMs; c.LateSamples > 0 || longest >= verdictLifeMs {
		ran = fmt.Sprintf("YES (verdict-late published in %d samples, longest run of the guard %d ms, a verdict lives "+
			"60 s)", c.LateSamples, longest)
	} else if c.NoVerdictRanOut() {
		ran = "none (two of the longest runs of the guard end within a verdict's 60 s)"
	}
	fmt.Fprintf(&b, "verdicts that ran out: %s; \"not signed\" lines: %d\n", ran, c.NotSigned)
	return b.String()
}

// ---- the sampler -------------------------------------------------------------------------------------------------

type abortKey struct{}

// WithAbort gives Setup the way to end the run when memory runs short.
func WithAbort(ctx context.Context, abort context.CancelCauseFunc) context.Context {
	return context.WithValue(ctx, abortKey{}, abort)
}

type sampler struct {
	stop chan struct{}
	done chan struct{}

	mu      sync.Mutex
	samples []Sample
}

type procStat struct {
	ppid  int
	ticks uint64
	rssMB int
	argv  []string
}

func readProcs() map[int]procStat {
	out := map[int]procStat{}
	entries, _ := os.ReadDir("/proc")
	for _, d := range entries {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + d.Name() + "/stat")
		if err != nil {
			continue
		}
		_, rest, ok := bytes.Cut(stat, []byte(") "))
		f := strings.Fields(string(rest))
		if !ok || len(f) < 22 {
			continue
		}
		cmd, _ := os.ReadFile("/proc/" + d.Name() + "/cmdline")
		p := procStat{argv: strings.Split(strings.TrimRight(string(cmd), "\x00"), "\x00")}
		p.ppid, _ = strconv.Atoi(f[1])
		utime, _ := strconv.ParseUint(f[11], 10, 64)
		stime, _ := strconv.ParseUint(f[12], 10, 64)
		pages, _ := strconv.Atoi(f[21])
		p.ticks, p.rssMB = utime+stime, pages*os.Getpagesize()>>20
		out[pid] = p
	}
	return out
}

// cpuTicks are the busy and all ticks of the processors since the machine started.
func cpuTicks() (busy, all uint64) {
	data, _ := os.ReadFile("/proc/stat")
	line, _, _ := strings.Cut(string(data), "\n")
	f := strings.Fields(line)
	// user nice system idle iowait irq softirq steal; guest time is within user
	for i, v := range f[min(1, len(f)):min(9, len(f))] {
		n, _ := strconv.ParseUint(v, 10, 64)
		all += n
		if i != 3 && i != 4 {
			busy += n
		}
	}
	return busy, all
}

// memory is the used and the available memory and the used swap, in MB.
func memory() (used, available, swap int) {
	data, _ := os.ReadFile("/proc/meminfo")
	kb := map[string]int{}
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Fields(line); len(f) > 1 {
			kb[strings.TrimSuffix(f[0], ":")], _ = strconv.Atoi(f[1])
		}
	}
	return (kb["MemTotal"] - kb["MemAvailable"]) >> 10, kb["MemAvailable"] >> 10, (kb["SwapTotal"] - kb["SwapFree"]) >> 10
}

const ticksPerSecond = 100

// startSampler samples into path every few seconds until Stop. late counts the relayers that say verdict-late; abort,
// when not nil, is called once when memory runs short.
func startSampler(path string, late func() int, abort context.CancelCauseFunc) (*sampler, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	s := &sampler{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		defer f.Close()
		ticks := map[int]uint64{}
		for pid, p := range readProcs() {
			ticks[pid] = p.ticks
		}
		busy, all := cpuTicks()
		var first Sample
		_, first.MemAvailMB, first.SwapMB = memory()
		last := time.Now()
		for {
			select {
			case <-s.stop:
				return
			case <-time.After(sampleEvery):
			}
			now := time.Now()
			x := Sample{At: now.UTC(), Groups: map[string]Group{}, VerdictLate: late()}
			b, a := cpuTicks()
			if a > all {
				x.CPU = 100 * float64(b-busy) / float64(a-all)
			}
			busy, all = b, a
			x.MemUsedMB, x.MemAvailMB, x.SwapMB = memory()
			procs := readProcs()
			names := map[int]string{}
			for pid, p := range procs {
				names[pid] = groupOf(p.argv, "")
			}
			for pid, p := range procs {
				name := groupOf(p.argv, names[p.ppid])
				g := x.Groups[name]
				if before := ticks[pid]; p.ticks >= before {
					g.Cores += float64(p.ticks-before) / ticksPerSecond / now.Sub(last).Seconds()
				}
				g.RSSMB += p.rssMB
				x.Groups[name] = g
				ticks[pid] = p.ticks
			}
			last = now
			s.mu.Lock()
			s.samples = append(s.samples, x)
			s.mu.Unlock()
			if line, err := json.Marshal(x); err == nil {
				_, _ = f.Write(append(line, '\n'))
			}
			if abort != nil {
				if err := overloaded(first, x); err != nil {
					abort(err)
					abort = nil
				}
			}
		}
	}()
	return s, nil
}

func (s *sampler) Stop() {
	close(s.stop)
	<-s.done
}

func (s *sampler) between(from, to time.Time) MachineSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	return summarize(s.samples, from, to)
}

// ---- the Env -----------------------------------------------------------------------------------------------------

// lateVerdicts counts the relayers whose published status holds the alarm verdict-late.
func (e *Env) lateVerdicts() (n int) {
	for i := range e.Relayers {
		files, _ := filepath.Glob(filepath.Join(e.Work, fmt.Sprintf("r%d", i+1), "public", "*", "*", "status.json"))
		for _, f := range files {
			if data, err := os.ReadFile(f); err == nil && bytes.Contains(data, []byte(`"verdict-late"`)) {
				n++
				break
			}
		}
	}
	return n
}

// Figures are the machine's load and the relayers' loops from `from` to `to`, by the machine's clock.
func (e *Env) Figures(from, to time.Time) (MachineSummary, Cycles) {
	logs := make([][]byte, len(e.Relayers))
	for i := range e.Relayers {
		logs[i] = e.RelayerLog(i)
	}
	var m MachineSummary
	if e.sampler != nil {
		m = e.sampler.between(from, to)
	}
	c := cyclesOf(logs, from, to)
	c.LateSamples = m.VerdictLateSamples
	return m, c
}

// Summarise adds text to summary.txt of the work directory, which the workflow shows with the run.
func (e *Env) Summarise(text string) {
	f, err := os.OpenFile(filepath.Join(e.Work, "summary.txt"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err == nil {
		_, err = f.WriteString(text + "\n")
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		e.log("summary.txt: %v", err)
	}
	fmt.Fprintln(os.Stderr, text)
}

// SubmitTurn is the relayers' credits.submit_turn.
func (e *Env) SubmitTurn() string {
	if v := os.Getenv("E2E_SUBMIT_TURN"); v != "" {
		return v
	}
	return "5s"
}

// Readers says what reads run on: an executor for each relayer, or the one that runs the calls.
func (e *Env) Readers() string {
	if len(e.readers) == 0 {
		if e.net != nil {
			return "each node's own executor (the private network)"
		}
		return "one executor for all calls and reads"
	}
	return fmt.Sprintf("an executor of its own for each relayer's reads, -Xmx%sm", e.readers[len(e.readers)-1])
}

// Conclude takes the whole run's figures into Facts and summary.txt: before the report is written.
func (e *Env) Conclude() {
	if e.sampler == nil {
		return
	}
	m, c := e.Figures(e.began, time.Now())
	run := map[string]any{"machine": m, "cycles": c, "noVerdictRanOut": c.NoVerdictRanOut(), "readers": e.Readers(),
		"submitTurn": e.SubmitTurn(), "relayers": len(e.Relayers)}
	// the reads each executor ran, as the harness node last said
	if log, err := os.ReadFile(filepath.Join(e.Work, "logs", "node.log")); err == nil {
		if i := bytes.LastIndex(log, []byte("\nREADS ")); i >= 0 {
			line, _, _ := bytes.Cut(log[i+len("\nREADS "):], []byte("\n"))
			run["reads"] = json.RawMessage(line)
		}
	}
	e.Facts["run"] = run
	e.Summarise(fmt.Sprintf("== the whole run: %d relayers, submit_turn %s, %s\n%s%s", len(e.Relayers), e.SubmitTurn(),
		e.Readers(), m, c))
}
