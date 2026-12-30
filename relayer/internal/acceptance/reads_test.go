//go:build faults && acceptance

// The reads of a cycle (design of the batches, section 2): how many a relayer makes in the Credits node and in Polygon,
// by step, idle and with 100 deposits, 120 burns and 120 purchases open. READS_DELAY_MS adds a delay to every read of
// relayer 0 and prints the length of its cycle and of its guard (Refresh and Watchdog).
package acceptance_test

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

const (
	// maxIdleReads and maxLoadedReads bound the reads of one cycle of one relayer.
	// An idle cycle in which FlagStep takes its periodic reading of the flags (Flag, about 35 reads, which has no page
	// getter) goes above 450.
	maxIdleReads   = 500
	maxLoadedReads = 900
	readCycles     = 4
)

// writes are the calls of a contract that change its state; every other call of an adapter is a read.
var writes = []string{"ActivateBootstrap", "Appeal", "ApplyRelayer", "ApproveUnpause", "AttachReserveList", "Attest",
	"BindBond", "BindUpdate", "CancelApplication", "DeliverCs", "Leave", "LeaveBond", "LockBond", "Mint", "PauseCall",
	"PayReserve", "Post", "Propose", "ProveFalseSignature", "Register", "RegisterVoter", "Relay", "ReleaseExcessBond",
	"ReportMintSigs", "ReturnSlash", "RotateSigner", "SetRelayerReturn", "SetSignatureURL", "SlashUnbound",
	"SubmitDigest", "SubmitVoters", "Vote", "VoteApplication", "WithdrawBond", "WithdrawBondDeposit", "RelayMany",
	"MintMany", "ReportMany", "Submit"}

// tally counts the reads of the relayers, by the step that made them.
type tally struct {
	mu    sync.Mutex
	delay time.Duration // of each read of relayer 0
	// step is the running step of each relayer, began when it started
	step  map[int]string
	began map[int]time.Time
	// reads are by relayer and by "step method"; polygon are those not of the Credits node
	reads   []map[string]int
	polygon []int
	took    []map[string]time.Duration
}

func newTally(n int) *tally {
	y := &tally{step: map[int]string{}, began: map[int]time.Time{}}
	y.reads, y.polygon, y.took = make([]map[string]int, n), make([]int, n), make([]map[string]time.Duration, n)
	y.reset()
	return y
}

func (y *tally) reset() {
	y.mu.Lock()
	defer y.mu.Unlock()
	for i := range y.reads {
		y.reads[i], y.polygon[i], y.took[i] = map[string]int{}, 0, map[string]time.Duration{}
	}
}

func (y *tally) enter(i int, step string) {
	y.mu.Lock()
	defer y.mu.Unlock()
	now := time.Now()
	if s := y.step[i]; s != "" {
		y.took[i][s] += now.Sub(y.began[i])
	}
	y.step[i], y.began[i] = step, now
}

func (y *tally) count(i int, class, name string) {
	method := name[strings.LastIndex(name, ".")+1:]
	if slices.Contains(writes, method) {
		return
	}
	y.mu.Lock()
	y.reads[i][y.step[i]+" "+name]++
	if class != "ten" && class != "chain" {
		y.polygon[i]++
	}
	d := y.delay
	y.mu.Unlock()
	if i == 0 && d > 0 {
		time.Sleep(d)
	}
}

func (y *tally) wire(x *node, d *relayer.Deps) {
	p := &process{x: x, w: &weather{}, counts: map[string]uint64{},
		count: func(class, name string) { y.count(x.i, class, name) }}
	world := x.c.W
	d.Ten = flakyTen(d.Ten, p)
	d.Chain = flakyChain{world.ChainOf(x.i), p, "chain"}
	var sources []evm.Source
	for i := range 2 {
		sources = append(sources, flakySource{world.Source(i), p, "polygon" + strconv.Itoa(i)})
	}
	polygon, err := evm.NewMulti(sources)
	must(x.c.t, err)
	d.Polygon = polygon
	d.Vault = flakyVault{d.Vault.(vaultAll), p, "vault"}
	d.OnStep = func(name string) { y.enter(x.i, name) }
}

// cycles runs n rounds and prints one table of each, the reads of each step (the mean over the relayers and the most of
// one) and their total; it answers the most reads of one relayer in one of the cycles.
func (y *tally) cycles(c *cluster, what string, n int) (most int) {
	t := c.t
	for r := 1; r <= n; r++ {
		y.reset()
		var cycle time.Duration
		for _, x := range c.N {
			y.mu.Lock()
			y.step[x.i] = ""
			y.mu.Unlock()
			start := time.Now()
			x.cycle()
			y.enter(x.i, "")
			if x.i == 0 {
				cycle = time.Since(start)
			}
		}
		c.W.Advance(round)
		bySteps := map[string][]int{}
		methods := map[string]int{}
		totals := make([]int, len(c.N))
		for i, m := range y.reads {
			for k, v := range m {
				step, method, _ := strings.Cut(k, " ")
				if bySteps[step] == nil {
					bySteps[step] = make([]int, len(c.N))
				}
				bySteps[step][i] += v
				methods[step+" "+method] += v
				totals[i] += v
			}
		}
		var b strings.Builder
		var keys []string
		for k := range bySteps {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b string) int {
			return cmp.Or(sum(bySteps[b])-sum(bySteps[a]), cmp.Compare(a, b))
		})
		fmt.Fprintf(&b, "READS %s, cycle %d: a relayer mean %d, most %d (of them Polygon mean %d)\n", what, r,
			sum(totals)/len(totals), slices.Max(totals), sum(y.polygon)/len(y.polygon))
		for _, s := range keys {
			var top []string
			for k, v := range methods {
				if strings.HasPrefix(k, s+" ") && v/len(c.N) >= 1 {
					top = append(top, fmt.Sprintf("%s %d", k[len(s)+1:], v/len(c.N)))
				}
			}
			slices.Sort(top)
			fmt.Fprintf(&b, "  %-18s mean %4d most %4d  %s\n", cmp.Or(s, "(no step)"), sum(bySteps[s])/len(c.N),
				slices.Max(bySteps[s]), strings.Join(top, ", "))
		}
		if y.delay > 0 {
			guard := y.took[0]["Refresh"] + y.took[0]["Watchdog"]
			var lane time.Duration
			for _, name := range []string{"Deposit", "MintOrder", "ReportMint", "Burns", "Debits", "Credits",
				"Withdrawal", "Pipe.Collect", "Pipe.Post", "Pipe.Submit", "Deliver", "QueuePay", "ClaimPay"} {
				lane += y.took[0][name]
				if d := y.took[0][name]; d > 500*time.Millisecond {
					fmt.Fprintf(&b, "  TIME relayer 0: %s %.1f s\n", name, d.Seconds())
				}
			}
			fmt.Fprintf(&b, "  TIME relayer 0: cycle %.1f s, Refresh %.1f s, Watchdog %.1f s, guard %.1f s, lane %.1f s, reads %d\n",
				cycle.Seconds(), y.took[0]["Refresh"].Seconds(), y.took[0]["Watchdog"].Seconds(), guard.Seconds(), lane.Seconds(),
				totals[0])
		}
		t.Log(b.String())
		most = max(most, slices.Max(totals))
	}
	return most
}

func sum(v []int) (n int) {
	for _, x := range v {
		n += x
	}
	return n
}

// The scenario of the design paper: 7 relayers, 120 holders, then 100 deposits, 120 burns and 120 purchases at once.
func TestReadsOfACycle(t *testing.T) {
	const deposits, holders = 100, 120
	y := newTally(7)
	c := newCluster(t, options{wire: y.wire})
	c.backed()
	maker := user(200)
	c.W.SetBalance(maker, 9_000_000*cs)
	for range 5 {
		_, err := c.W.Ask(maker, 100_000*cs, price)
		must(t, err)
	}
	for i := range holders {
		c.W.Deposit(wallet(5000+i), 60*usdc, 0)
	}
	c.run(30)
	delay := 0
	if s := os.Getenv("READS_DELAY_MS"); s != "" {
		var err error
		delay, err = strconv.Atoi(s)
		must(t, err)
	}
	y.delay = time.Duration(delay) * time.Millisecond
	idle := y.cycles(c, "idle", readCycles)
	for i := range deposits {
		c.W.Deposit(wallet(9000+i), 5*usdc, 0)
	}
	for i := range holders {
		_, err := c.W.BurnForEvm(wallet(5000+i), 5*usdc, common.Address{0: 1, 19: byte(i)})
		must(t, err)
		_, err = c.W.ToExchange(wallet(5000+i), 2*usdc, 0)
		must(t, err)
	}
	loaded := y.cycles(c, "loaded", readCycles)
	if idle > maxIdleReads {
		t.Errorf("idle: %d reads in a cycle, at most %d", idle, maxIdleReads)
	}
	if loaded > maxLoadedReads {
		t.Errorf("loaded: %d reads in a cycle, at most %d", loaded, maxLoadedReads)
	}
}
