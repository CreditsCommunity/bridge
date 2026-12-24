//go:build faults && acceptance

// What a relayer pays in a day and in a week (Running costs): the calls and the paid reads each node wallet makes, by
// contract and method, the refused ones apart. COSTS_N is a list of numbers of relayers.
package acceptance_test

import (
	"cmp"
	"context"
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
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

const (
	callCS = 0.0175  // a call that changes the state (spec §13)
	readCS = 0.00874 // a paid read (task 40, on real nodes)
)

// counting is a submitter that counts the vault updates it sent.
type counting struct {
	evm.Submitter
	mu  *sync.Mutex
	out map[string]int
}

func (s counting) Submit(ctx context.Context, u evm.SignedUpdate) (common.Hash, error) {
	h, err := s.Submitter.Submit(ctx, u)
	if err == nil {
		s.mu.Lock()
		s.out[u.Kind]++
		s.mu.Unlock()
	}
	return h, err
}

type costs struct {
	*cluster
	vault map[string]int
	what  string
}

func newCosts(t *testing.T, n int, what string) *costs {
	c := &costs{vault: map[string]int{}, what: fmt.Sprintf("N=%d %s", n, what)}
	var mu sync.Mutex
	c.cluster = newCluster(t, options{Options: sim.Options{Relayers: n, TimedReads: 500}, wire: func(_ *node, d *relayer.Deps) {
		d.Submitter = counting{d.Submitter, &mu, c.vault}
	}})
	c.backed()
	for _, id := range c.W.Identities {
		c.W.SetBalance(id.NodeWallet, 100_000*cs)
	}
	c.run(2)
	return c
}

// print is the table of one window: the average of a relayer, and the dearest one.
func (c *costs) print(from, to int64) {
	n := float64(len(c.N))
	total := map[sim.Call]int{}
	var calls, refused, reads int
	var least, most float64
	for i, m := range c.W.Calls(from, to) {
		own := 0.0
		for k, v := range m {
			total[k] += v
			switch {
			case strings.HasPrefix(k.Method, "get"):
				reads += v
				own += float64(v) * readCS
			case k.Refused:
				refused += v
				own += float64(v) * callCS
			default:
				calls += v
				own += float64(v) * callCS
			}
		}
		if i == 0 || own < least {
			least = own
		}
		most = max(most, own)
	}
	var keys []sim.Call
	for k := range total {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b sim.Call) int {
		return cmp.Or(cmp.Compare(a.Contract, b.Contract), cmp.Compare(a.Method, b.Method), cmp.Compare(fmt.Sprint(a.Refused), fmt.Sprint(b.Refused)))
	})
	for _, k := range keys {
		c.t.Logf("COST-ROW %s | %s.%s%s | %d in all | %.2f a relayer", c.what, k.Contract, k.Method,
			map[bool]string{true: " REFUSED"}[k.Refused], total[k], float64(total[k])/n)
	}
	paid := float64(calls+refused)*callCS + float64(reads)*readCS
	c.t.Logf("COST-SUM %s | calls %.1f | refused %.1f | paid reads %.1f | CS a relayer %.3f (least %.3f, most %.3f) | all relayers %.2f CS | vault updates %v",
		c.what, float64(calls)/n, float64(refused)/n, float64(reads)/n, paid/n, least, most, paid, c.vault)
}

// midnight goes to the start of a UTC day, its last hour before it lived, so that nothing of before is left to do.
func (c *costs) midnight() int64 {
	now := c.W.Clock.Now().UTC()
	day := now.Truncate(24 * time.Hour).Add(24 * time.Hour)
	if d := day.Add(-65 * time.Minute).Sub(now); d > 0 {
		c.jump(d)
	}
	for c.W.Clock.Now().Before(day) {
		c.step()
	}
	return c.W.NowMs()
}

// day is one UTC day with a cycle every round, and users deposits and as many withdrawals spread over 22 hours of it.
func (c *costs) dayOf(users int) {
	maker, holder := user(200), user(201)
	c.W.SetBalance(maker, 2_000_000*cs)
	for range 4 {
		_, err := c.W.Ask(maker, 100_000*cs, price)
		must(c.t, err)
	}
	c.fund(holder, 3_000*usdc)
	for range 30 {
		c.hour()
	}
	from := c.midnight()
	clear(c.vault)
	const lasts = 24 * time.Hour
	start := c.W.Clock.Now()
	var ids []uint64
	made := 0
	for c.W.Clock.Now().Sub(start) < lasts {
		if made < users && c.W.Clock.Now().Sub(start) >= time.Duration(made)*22*time.Hour/time.Duration(users) {
			ids = append(ids, c.W.Deposit(wallet(made), 20*usdc, price))
			if _, err := c.W.BurnForEvm(holder, 10*usdc, evmUser(1)); err != nil {
				c.t.Fatal(err, c.W.LastRefusal())
			}
			made++
		}
		c.step()
	}
	for _, id := range ids {
		if !c.W.Credited(id) {
			c.t.Error("not credited", id)
		}
	}
	c.print(from, from+lasts.Milliseconds())
}

func TestCosts(t *testing.T) {
	list := os.Getenv("COSTS_N")
	if list == "" {
		t.Skip("a measure: give COSTS_N, e.g. 3,7,16")
	}
	for _, s := range strings.Split(list, ",") {
		n, err := strconv.Atoi(s)
		must(t, err)
		for _, users := range []int{0, 20, 100} {
			t.Run(fmt.Sprintf("N%d/day%d", n, users), func(t *testing.T) {
				t.Parallel()
				c := newCosts(t, n, fmt.Sprintf("day, %d+%d", users, users))
				c.dayOf(users)
			})
		}
		// a whole week in the third epoch, two rounds an hour: it holds the end, the close and the payout of an epoch
		t.Run(fmt.Sprintf("N%d/week", n), func(t *testing.T) {
			t.Parallel()
			c := newCosts(t, n, "week, idle")
			c.fund(user(1), 1_000*usdc) // the fee fund has something to share out
			for range 14 * 24 {
				c.hour()
			}
			from := c.W.NowMs()
			clear(c.vault)
			for range 7 * 24 {
				c.hour()
			}
			c.print(from, from+7*24*time.Hour.Milliseconds())
		})
	}
}
