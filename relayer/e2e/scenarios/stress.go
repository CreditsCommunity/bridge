// The stress suites: many deposits, withdrawals and purchases at once on the real contracts, alone, under attack and
// for hours with restarts. They look for the number at which something gives, so what they measure is in the report's
// facts whether they pass or not. E2E_STRESS sets them ("n=20+100,seed=7"); every amount a fee touches is read back
// from the contracts, never computed here.

package scenarios

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// stressParams are the settings of a stress suite.
type stressParams struct {
	Seed     uint64
	N        []int // deposits together, one wave after the other
	Minutes  int   // of the soak
	Jump     int   // hours the soak's clock moves on every third wave
	Burns    int   // of the outage
	Spammers int
	// Break has as many relayers sign no Burn as leave too few: a wave with withdrawals must then fail
	Break bool
	// Wake has a user burn once in each hour the outage waits: Token's lazy work, its hourly snapshot too, then runs
	Wake bool
}

func parseStress(s string) (p stressParams, err error) {
	p = stressParams{Seed: 1, N: []int{20}, Minutes: 60, Jump: 6, Burns: 600, Spammers: 8}
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		name, value, _ := strings.Cut(part, "=")
		if name == "n" {
			p.N = nil
			for _, v := range strings.Split(value, "+") {
				n, err := strconv.Atoi(v)
				if err != nil || n < 1 || n > 5000 {
					return p, fmt.Errorf("E2E_STRESS: n=%s", value)
				}
				p.N = append(p.N, n)
			}
			continue
		}
		v, err := strconv.Atoi(value)
		if err != nil || v < 0 {
			return p, fmt.Errorf("E2E_STRESS: %s", part)
		}
		switch name {
		case "seed":
			p.Seed = uint64(v)
		case "minutes":
			p.Minutes = v
		case "jump":
			p.Jump = v
		case "burns":
			p.Burns = v
		case "break":
			p.Break = v > 0
		case "wake":
			p.Wake = v > 0
		case "spammers":
			p.Spammers = v
		default:
			return p, fmt.Errorf("E2E_STRESS: %s", part)
		}
	}
	return p, nil
}

// customer is a user of the stress suites, with what it asked for and what the chains say it has.
type customer struct {
	name    string
	wallet  harness.Wallet
	polygon harness.PolygonUser

	deposit   harness.Deposited
	deposited time.Time
	net       units.CsUSDC // what its order credits, from Mint

	bought  units.CsUSDC
	credit  uint64
	paidIn  time.Time
	burnt   units.CsUSDC
	burn    uint64
	burntAt time.Time
	outcome string // of the claim: paid or queued
}

// stress is a running stress suite.
type stress struct {
	e   *harness.Env
	p   stressParams
	rng *rand.Rand
	// mu guards the relayers' processes: the chaos starts and stops them while others look
	mu    sync.Mutex
	made  int
	waves int
	pool  []*customer // credited, with CS, and not yet gone
	facts []map[string]any
	// faults is the chaos's own randomness: it runs beside the users
	faults *rand.Rand
	// acted is closed when the wave's users have sent all they ask for
	acted chan struct{}
	// owed is what Custody records and the vault has not paid: queued claims and withdrawals nobody claimed
	owed units.CsUSDC
	// wronged signed wrong mints: its own records differ from Mint's for good, and its watchdog rightly goes on failing
	wronged map[int]bool
}

const (
	// atOnce bounds the calls the harness itself has open.
	atOnce = 64
	buying = units.CsUSDC(2_000_000)
)

func newStress(e *harness.Env) *stress { return &stress{e: e} }

// begin reads the parameters: a suite is also listed without an environment.
func (s *stress) begin(ctx context.Context) (string, error) {
	var err error
	if s.p, err = parseStress(os.Getenv("E2E_STRESS")); err != nil {
		return "", err
	}
	s.rng, s.faults = rand.New(rand.NewPCG(s.p.Seed, 0)), rand.New(rand.NewPCG(s.p.Seed, 1))
	state, err := s.e.RegistryState(ctx)
	if err != nil || state != "Normal" {
		return "", fmt.Errorf("Registry is in %q, not Normal: %v", state, err)
	}
	s.e.Facts["stress"] = map[string]any{"params": s.p, "relayers": len(s.e.Relayers)}
	return fmt.Sprintf("%d relayers, %+v", len(s.e.Relayers), s.p), s.e.Crowd(16)
}

func (s *stress) list(rest ...Scenario) []Scenario {
	list := append([]Scenario{{"genesis", s.begin}}, rest...)
	return append(list,
		Scenario{"balanced", s.balanced},
		Scenario{"relayers", s.well},
		Scenario{"getters", s.getters},
	)
}

// getters stops the relayers and times reads of the contracts as they now are, on a node with nothing else to do: what
// a relayer's own node spends on each.
func (s *stress) getters(ctx context.Context) (string, error) {
	for _, i := range s.e.RunningRelayers() {
		if err := s.e.StopRelayer(i); err != nil {
			return "", err
		}
	}
	ms, err := s.getterMs(ctx, 21)
	if err != nil {
		return "", err
	}
	s.e.Facts["quietGetterMs"] = ms
	return fmt.Sprintf("median ms of a getter on a quiet node: %v", ms), nil
}

// getterMs is the median of n readings of a getter of four contracts: the state of Mint, Token and Custody grows with every
// transfer, that of Bonds does not.
func (s *stress) getterMs(ctx context.Context, n int) (map[string]float64, error) {
	return s.getters4(ctx, n, func(took []time.Duration) time.Duration {
		slices.Sort(took)
		return took[len(took)/2]
	})
}

// meanGetterMs is getterMs with the mean.
func (s *stress) meanGetterMs(ctx context.Context, n int) (map[string]float64, error) {
	return s.getters4(ctx, n, func(took []time.Duration) (sum time.Duration) {
		for _, d := range took {
			sum += d
		}
		return sum / time.Duration(len(took))
	})
}

func (s *stress) getters4(ctx context.Context, n int,
	of func([]time.Duration) time.Duration) (map[string]float64, error) {
	ten := s.e.Ten
	ms := map[string]float64{}
	for _, g := range []struct {
		name string
		get  func() error
	}{
		{"Mint.MintRecord", func() error { _, err := ten.Mint.MintRecord(ctx, 0); return err }},
		{"Token.TotalSupply", func() error { _, err := ten.Token.TotalSupply(ctx); return err }},
		{"Custody.Withdrawal", func() error { _, _, err := ten.Custody.Withdrawal(ctx, 0); return err }},
		{"Bonds.Bond", func() error { _, _, err := ten.Bonds.Bond(ctx, s.e.NodeWallet(0)); return err }},
	} {
		var took []time.Duration
		for range n {
			begun := time.Now()
			if err := g.get(); err != nil {
				return nil, fmt.Errorf("%s: %w", g.name, err)
			}
			took = append(took, time.Since(begun))
		}
		ms[g.name] = float64(of(took).Microseconds()) / 1000
	}
	return ms, nil
}

// stressLoad is a wave for each n: n deposits seen together by relayers that start, then n deposits, n withdrawals and
// n purchases at the same time.
func stressLoad(e *harness.Env) []Scenario {
	s := newStress(e)
	return s.list(Scenario{"load", func(ctx context.Context) (string, error) {
		var out []string
		for _, n := range s.p.N {
			for _, cold := range []bool{true, false} {
				text, err := s.wave(ctx, waveOptions{n: n, cold: cold})
				out = append(out, text)
				if err != nil {
					return "", fmt.Errorf("%w; before it: %s", err, strings.Join(out, "; "))
				}
			}
		}
		return strings.Join(out, "; "), nil
	}})
}

type waveOptions struct {
	name string
	n    int
	// cold: no relayer runs until the last deposit is final
	cold bool
	// during runs beside the wave and is waited for
	during func(context.Context) error
	// retry: a refused call of a user is tried again (a pause)
	retry bool
	// slack is added to the time everything has to be served in
	slack time.Duration
}

// wave has n newcomers deposit and everybody of the pool buy and burn all the rest, all at once, waits until all of it
// is served, claims the withdrawals and checks every amount.
func (s *stress) wave(ctx context.Context, o waveOptions) (string, error) {
	e := s.e
	s.waves++
	if o.name == "" {
		o.name = "wave"
	}
	name := fmt.Sprintf("%s-%d n=%d cold=%t", o.name, s.waves, o.n, o.cold)
	e.Logf("stress: %s", name)
	fact := map[string]any{"wave": name}
	s.facts = append(s.facts, fact)
	e.Facts["waves"] = s.facts
	// before the wave's window: what the relayers wait for the new one is no part of its figures
	freshExecutor, err := e.FreshExecutor(ctx)
	if err != nil {
		return "", fmt.Errorf("%s: a fresh executor: %w", name, err)
	}
	if err := s.offer(ctx, o.n); err != nil {
		return "", fmt.Errorf("%s: the offer: %w", name, err)
	}
	before, err := s.costs(ctx)
	if err != nil {
		return "", err
	}
	fresh := make([]*customer, o.n)
	for i := range fresh {
		s.made++
		who := fmt.Sprintf("stress %d customer %d", s.p.Seed, s.made)
		fresh[i] = &customer{name: who, wallet: harness.TestWallet(who), polygon: harness.TestUser(who)}
	}
	leaving := s.pool
	s.pool = nil
	// with the relayers running, as at the wave's end
	started := s.executorStart(ctx)
	if s.p.Break && !o.cold {
		for i := range (len(e.Relayers) + 1) / 2 {
			if err := restart(e, "withhold=Burn", i); err != nil {
				return "", err
			}
		}
	}
	if o.cold {
		// nobody leaves in a cold wave: its deposits alone are what the relayers find
		s.pool, leaving = leaving, nil
		if err := e.StopAll(); err != nil {
			return "", err
		}
	}
	bctx, stop := context.WithCancel(ctx)
	defer stop()
	s.acted = make(chan struct{})
	during := make(chan error, 1)
	if o.during == nil {
		during <- nil
	} else {
		go func() { during <- o.during(bctx) }()
	}
	sampled := s.sample(bctx, fact)
	measured, err := openWindow(ctx, e, "== "+name)
	if err != nil {
		return "", err
	}

	first, err := s.e.Credits.Node.Sync(ctx)
	if err != nil {
		return "", err
	}
	begun := time.Now()
	if err := s.act(ctx, o, fresh, leaving); err != nil {
		return "", fmt.Errorf("%s: the users: %w", name, err)
	}
	close(s.acted)
	fact["submitSeconds"] = time.Since(begun).Seconds()
	// with a cold wave's relayers still stopped
	held, err := s.window(ctx, fact, name, fresh)
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	from := time.Time{}
	if o.cold {
		if err := e.WaitFinalized(ctx); err != nil {
			return "", err
		}
		from = e.Now()
		measured.from, measured.start = from, startCold
		if err := e.StartAll(); err != nil {
			return "", err
		}
	}
	limit := 15*time.Minute + time.Duration(o.n)*4*time.Second + o.slack + held
	if s.p.Break && len(leaving) > 0 {
		limit = 4 * time.Minute
	}
	served := s.served(ctx, limit, fresh, leaving, fact)
	stop2 := time.Since(begun)
	fact["servedSeconds"] = stop2.Seconds()
	// far above the node's 1,260 ms the executor is what gave, and the delays are the machine's
	if last, err := s.e.Credits.Node.Sync(ctx); err == nil && last.LastBlock > first.LastBlock {
		fact["blockMs"] = stop2.Milliseconds() / (last.LastBlock - first.LastBlock)
	}
	// beside the running relayers, which ask the same executor
	if ms, err := s.getterMs(ctx, 5); err == nil {
		fact["getterMs"] = ms
	}
	if served != nil {
		stop()
		<-sampled
		s.figures(ctx, fact, measured, waveItems(from, fresh, leaving))
		s.executorEnd(ctx, fact, started, freshExecutor, name)
		return "", errors.Join(fmt.Errorf("%s: %w", name, served), <-during)
	}
	if err := <-during; err != nil {
		return "", fmt.Errorf("%s: beside it: %w", name, err)
	}
	stop()
	<-sampled
	if err := s.delays(ctx, fact, from, fresh, leaving); err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	after, err := s.costs(ctx)
	if err != nil {
		return "", err
	}
	fact["relayersPaidCs"] = (before - after).String()
	s.figures(ctx, fact, measured, waveItems(from, fresh, leaving))
	s.executorEnd(ctx, fact, started, freshExecutor, name)
	if err := s.claim(ctx, leaving, fact); err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	if err := s.settled(ctx, fresh, leaving); err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	s.pool = append(s.pool, fresh...)
	fact["usage"] = s.usage(ctx)
	return fmt.Sprintf("%s: %d deposits, %d withdrawals and %d purchases served in %s", name, o.n, len(leaving),
		len(leaving), stop2.Round(time.Second)), nil
}

// figures puts the wave's figures in fact. That they cannot be taken is written there and fails nothing.
func (s *stress) figures(ctx context.Context, fact map[string]any, w window, items hopItems) {
	got, err := figures(ctx, s.e, w, items)
	if err != nil {
		s.e.Logf("stress: %s: the figures: %v", w.name, err)
		fact["figuresError"] = err.Error()
		return
	}
	fact["figures"] = got
}

// waveItems are the wave's deposits, burns and purchases, each from the user's own request, or from `from` in a cold
// wave.
func waveItems(from time.Time, fresh, leaving []*customer) (out hopItems) {
	start := func(own time.Time) int64 {
		if !from.IsZero() {
			return from.UnixMilli()
		}
		return own.UnixMilli()
	}
	for _, c := range fresh {
		out.deposits = append(out.deposits, item{c.deposit.ID, start(c.deposited), c.wallet.Public()})
	}
	for _, c := range leaving {
		out.burns = append(out.burns, item{id: c.burn, startMs: start(c.burntAt)})
		out.purchases = append(out.purchases, item{c.credit, start(c.paidIn), c.wallet.Public()})
	}
	return out
}

// offer has a new seller ask at the band's reference for more CS than the wave buys.
func (s *stress) offer(ctx context.Context, n int) error {
	market, err := s.e.Ten.Exchange.Market(ctx)
	if err != nil {
		return err
	}
	if market.Ref <= 0 {
		return fmt.Errorf("the market's reference is %s", market.Ref)
	}
	// more than the conversions of these deposits (2 % of less than 10) and the purchases spend
	spend := int64(n)*300_000 + int64(len(s.pool))*int64(buying)
	amount := units.CS(spend*1_000_000/int64(market.Ref)) + 20*cs
	seller := harness.TestWallet(fmt.Sprintf("stress %d seller %d", s.p.Seed, s.waves))
	if err := s.e.Credits.Transfer(ctx, s.e.Master, seller.Public(), amount+5*cs); err != nil {
		return err
	}
	return s.e.Ask(ctx, seller, amount, market.Ref.String())
}

// costs is what the relayers' node wallets hold together.
func (s *stress) costs(ctx context.Context) (sum units.CS, err error) {
	for i := range s.e.Relayers {
		b, err := s.e.Credits.Node.Balance(ctx, s.e.NodeWallet(i))
		if err != nil {
			return 0, err
		}
		sum += b
	}
	return sum, nil
}

// act sends what the users ask for, all at once in an order of the seed's.
func (s *stress) act(ctx context.Context, o waveOptions, fresh, leaving []*customer) error {
	var jobs []func(context.Context) error
	for _, c := range fresh {
		amount := uint64(9_000_000 + s.rng.IntN(900_000))
		jobs = append(jobs, func(ctx context.Context) (err error) {
			c.deposit, err = s.e.DepositMany(ctx, c.polygon, amount, c.wallet.Public(), 0)
			c.deposited = s.e.Now()
			return err
		})
	}
	for _, c := range leaving {
		buyFirst := s.rng.IntN(2) == 0
		jobs = append(jobs, func(ctx context.Context) error { return s.leave(ctx, o.retry, c, buyFirst) })
	}
	s.rng.Shuffle(len(jobs), func(i, j int) { jobs[i], jobs[j] = jobs[j], jobs[i] })
	return together(ctx, atOnce, jobs)
}

// leave has the customer buy CS with a part of what it holds and burn the rest.
func (s *stress) leave(ctx context.Context, retry bool, c *customer, buyFirst bool) error {
	held, err := s.e.Ten.Token.BalanceOf(ctx, c.wallet.Public())
	if err != nil {
		return err
	}
	c.bought, c.burnt = buying, held-buying
	buy := func() (err error) {
		c.credit, err = s.e.ToExchange(ctx, c.wallet, c.bought.String(), "0")
		c.paidIn = s.e.Now()
		return err
	}
	burn := func() (err error) {
		c.burn, err = s.e.BurnForEvm(ctx, c.wallet, c.burnt.String(), c.polygon.Address)
		c.burntAt = s.e.Now()
		return err
	}
	steps := []func() error{burn, buy}
	if buyFirst {
		slices.Reverse(steps)
	}
	for _, step := range steps {
		// a refusal changed nothing; any other failure may have landed and is not tried again
		err := step()
		for end := time.Now().Add(20 * time.Minute); retry && err != nil && refusedCall(err) && time.Now().Before(end); {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Second):
			}
			err = step()
		}
		if err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}
	}
	return nil
}

func refusedCall(err error) bool { return strings.Contains(err.Error(), "status 1:") }

// together runs the jobs, at most n at once, and joins the first few errors.
func together(ctx context.Context, n int, jobs []func(context.Context) error) error {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	failed := 0
	slots := make(chan struct{}, n)
	for _, job := range jobs {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			if err := job(ctx); err != nil {
				mu.Lock()
				defer mu.Unlock()
				if failed++; len(errs) < 3 {
					errs = append(errs, err)
				}
			}
		}()
	}
	wg.Wait()
	if failed > 0 {
		return fmt.Errorf("%d of %d failed: %w", failed, len(jobs), errors.Join(errs...))
	}
	return nil
}

// until asks cond every two seconds. Unlike Env.Wait it does not look at the relayers' processes, which the chaos ends.
func until(ctx context.Context, end time.Time, what string, cond func() (bool, error)) error {
	var last error
	for {
		ok, err := cond()
		if ok && err == nil {
			return nil
		}
		if final := (finalError{}); errors.As(err, &final) {
			return fmt.Errorf("%s: %w", what, err)
		}
		last = err
		if !time.Now().Before(end) {
			return fmt.Errorf("not in time: %s: %v", what, last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// waveHop is something a wave waits for: left are those it has not been seen for. What is seen once stays seen.
type waveHop struct {
	name string
	left []*customer
	done func(*customer) (bool, error)
}

// hops are what served waits for, in order.
func (s *stress) hops(ctx context.Context, fresh, leaving []*customer) []waveHop {
	e := s.e
	return []waveHop{
		{"minted", fresh, func(c *customer) (bool, error) {
			r, err := e.Ten.Mint.MintRecord(ctx, c.deposit.ID)
			return r.Status != 0, err
		}},
		{"credited", fresh, func(c *customer) (bool, error) {
			b, err := e.Ten.Token.BalanceOf(ctx, c.wallet.Public())
			return b > 0, err
		}},
		{"recorded", leaving, func(c *customer) (bool, error) {
			_, _, recorded, err := s.withdrawn(ctx, c.burn)
			return recorded, err
		}},
		{"settled", leaving, func(c *customer) (bool, error) {
			r, ok, err := e.Ten.Token.Credit(ctx, c.credit)
			// a settled credit is dropped once 512 later ones came
			return !ok || r.Residual == 0, err
		}},
		{"delivered", fresh, func(c *customer) (bool, error) {
			b, err := e.Credits.Node.Balance(ctx, c.wallet.Public())
			if err != nil || b > 0 {
				return b > 0, err
			}
			return false, s.conversionBack(ctx, c)
		}},
	}
}

// served waits until every deposit is minted, credited and its CS delivered, every withdrawal recorded and every credit
// applied in Exchange and settled in Token. What is missing at the end is counted in fact and in the error.
func (s *stress) served(ctx context.Context, limit time.Duration, fresh, leaving []*customer,
	fact map[string]any) error {
	e, end := s.e, time.Now().Add(limit)
	hops := s.hops(ctx, fresh, leaving)
	for i := range hops {
		h := &hops[i]
		h.left = slices.Clone(h.left)
		err := until(ctx, end, h.name, func() (bool, error) {
			var firstErr error
			// the ones asked for last tend to be served last: from the end, so that a poll mostly asks for one
			for len(h.left) > 0 {
				ok, err := h.done(h.left[len(h.left)-1])
				if err != nil || !ok {
					firstErr = err
					break
				}
				h.left = h.left[:len(h.left)-1]
			}
			return len(h.left) == 0, firstErr
		})
		if err != nil {
			missing := map[string][]string{}
			for j := i; j < len(hops); j++ {
				for _, c := range hops[j].left {
					if ok, _ := hops[j].done(c); !ok {
						missing[hops[j].name] = append(missing[hops[j].name], fmt.Sprintf("%s (deposit %d, burn %d, credit %d)",
							c.name, c.deposit.ID, c.burn, c.credit))
					}
				}
			}
			fact["missing"] = missing
			fact["signed"] = s.signed(ctx)
			counts := map[string]int{}
			for k, v := range missing {
				counts[k] = len(v)
			}
			p, perr := e.Ten.Token.Pause(ctx)
			return fmt.Errorf("%w; missing %v; Token's pause %d (%v); %s", err, counts, p.Kind, perr, s.states(ctx))
		}
	}
	return nil
}

// signed says why a queue stands: how many certificates each relayer has signed, and who signed the withdrawal Custody
// waits for. With enough signatures there it is the sending that does not happen.
func (s *stress) signed(ctx context.Context) map[string]any {
	out := map[string]any{}
	all, err := s.e.Signed()
	next, nerr := s.e.Ten.Custody.NextWithdrawalID(ctx)
	if err = errors.Join(err, nerr); err != nil {
		out["error"] = err.Error()
	}
	var counts []map[string]int
	var holders []int
	for i, mine := range all {
		n := map[string]int{}
		for t, keys := range mine {
			n[t.Name()] = len(keys)
		}
		counts = append(counts, n)
		if slices.Contains(mine[cert.Burn], strconv.FormatUint(next, 10)) {
			holders = append(holders, i+1)
		}
	}
	out["certsOfEachRelayer"], out["nextWithdrawal"], out["itsSigners"] = counts, next, holders
	return out
}

// states is what each relayer publishes of itself.
func (s *stress) states(ctx context.Context) string {
	var out []string
	for i := range s.e.Relayers {
		st, err := status(ctx, s.e, i)
		out = append(out, fmt.Sprintf("r%d: watchdog %s, alarms %v, waits %v (%v)", i+1, st.Watchdog, st.Alarms, st.Waits, err))
	}
	return strings.Join(out, "; ")
}

// spread is how long the calls of one hop took, in seconds.
type spread struct {
	N      int     `json:"n"`
	Median float64 `json:"median"`
	P95    float64 `json:"p95"`
	Max    float64 `json:"max"`
	// PerMinute is how many landed a minute, from the first to the last.
	PerMinute float64 `json:"perMinute"`
}

// spreadOf takes the seconds of each item and when each landed, in ms.
func spreadOf(took []float64, landed []int64) (out spread) {
	if out.N = len(took); out.N == 0 {
		return out
	}
	t := slices.Clone(took)
	slices.Sort(t)
	at := func(q float64) float64 { return t[min(int(q*float64(len(t))), len(t)-1)] }
	out.Median, out.P95, out.Max = at(0.5), at(0.95), t[len(t)-1]
	if ms := slices.Max(landed) - slices.Min(landed); ms > 0 {
		out.PerMinute = float64(out.N-1) * 60_000 / float64(ms)
	}
	return out
}

// hop is a certificate a call carried, by its type and key.
type hop struct{ kind, key string }

// hopsOf are the certificates a call of a contract carried, one for each entry of a batch: with applied only those
// that took effect, given what the call returned.
func hopsOf(t credits.ContractTx, answer string, applied bool) (out []hop) {
	// the target only tells mint and its kin apart from another contract's method of the name: these rows are Mint's
	// or have no such method
	entries := contracts.CallEntries(cert.TargetMint, t, answer)
	if applied {
		entries = contracts.AppliedEntries(cert.TargetMint, t, answer)
	}
	for _, e := range entries {
		if !e.Report {
			out = append(out, hop{e.Type.Name(), e.ID})
		}
	}
	return out
}

// landed is when each certificate took effect, by type and key. A second success of one key is an error: that is a
// payment made twice.
func landed(rows []credits.ContractTx) (map[string]map[string]int64, error) {
	states, answers := map[credits.TxID]int64{}, map[credits.TxID]string{}
	for _, t := range rows {
		if t.Kind == credits.KindState {
			states[t.ID], answers[t.StartTx] = t.TimeMs, t.Return
		}
	}
	out := map[string]map[string]int64{}
	for _, t := range rows {
		if !t.Succeeded() {
			continue
		}
		for _, h := range hopsOf(t, answers[t.ID], true) {
			switch h.kind {
			case "Mint", "MintOrder", "Burn", "ExchangeCredit":
			default:
				continue
			}
			at, ok := states[t.StateTx]
			if !ok {
				at = t.TimeMs
			}
			if _, twice := out[h.kind][h.key]; twice {
				return nil, fmt.Errorf("%s %s was applied twice", h.kind, h.key)
			}
			if out[h.kind] == nil {
				out[h.kind] = map[string]int64{}
			}
			out[h.kind][h.key] = at
		}
	}
	return out, nil
}

// delays reads the four contracts' histories for when each certificate landed, and what of the relayers' calls was
// refused on the chain.
func (s *stress) delays(ctx context.Context, fact map[string]any, from time.Time, fresh, leaving []*customer) error {
	c := s.e.Contracts
	at := map[string]map[string]int64{}
	members := map[[32]byte]bool{}
	for i := range s.e.Relayers {
		members[s.e.NodeWallet(i)] = true
	}
	calls, refused := map[string]int{}, map[string]int{}
	var rows int
	for _, contract := range []string{c.Mint, c.Token, c.Custody, c.Exchange} {
		list, err := s.e.Rows(ctx, contract)
		if err != nil {
			return err
		}
		rows += len(list)
		got, err := landed(list)
		if err != nil {
			return err
		}
		maps.Copy(at, got)
		for _, t := range list {
			if t.Kind != credits.KindCall || !members[t.Source] {
				continue
			}
			// the calls are counted, a batch once, by the type of its certificates
			kind := t.Method
			if h := hopsOf(t, "", false); len(h) > 0 {
				kind = h[0].kind
			}
			calls[kind]++
			if t.State == credits.StateFailed {
				refused[kind]++
			}
		}
	}
	add := func(name, kind string, list []*customer, id func(*customer) uint64, start func(*customer, int64) int64) error {
		var took []float64
		var when []int64
		for _, x := range list {
			ms, ok := at[kind][strconv.FormatUint(id(x), 10)]
			if !ok {
				return fmt.Errorf("the history holds no %s %d", kind, id(x))
			}
			took, when = append(took, float64(ms-start(x, ms))/1000), append(when, ms)
		}
		if len(took) > 0 {
			fact[name] = spreadOf(took, when)
		}
		return nil
	}
	deposit := func(x *customer) uint64 { return x.deposit.ID }
	since := func(x *customer, _ int64) int64 {
		if !from.IsZero() {
			return from.UnixMilli()
		}
		return x.deposited.UnixMilli()
	}
	err := errors.Join(
		add("depositToMint", "Mint", fresh, deposit, since),
		add("mintToToken", "MintOrder", fresh, deposit, func(x *customer, _ int64) int64 {
			return at["Mint"][strconv.FormatUint(x.deposit.ID, 10)]
		}),
		add("depositToToken", "MintOrder", fresh, deposit, since),
		add("burnToCustody", "Burn", leaving, func(x *customer) uint64 { return x.burn },
			func(x *customer, _ int64) int64 { return x.burntAt.UnixMilli() }),
		add("creditToExchange", "ExchangeCredit", leaving, func(x *customer) uint64 { return x.credit },
			func(x *customer, _ int64) int64 { return x.paidIn.UnixMilli() }))
	// of the whole run so far, not of this wave
	fact["relayerCallsSoFar"], fact["relayerCallsRefusedSoFar"], fact["historyRows"] = calls, refused, rows
	return err
}

// claim has everybody that left claim with the claim page, a few at a time.
func (s *stress) claim(ctx context.Context, leaving []*customer, fact map[string]any) error {
	if len(leaving) == 0 {
		return nil
	}
	var mu sync.Mutex
	outcomes := map[string]int{}
	var jobs []func(context.Context) error
	for _, c := range leaving {
		i := s.rng.IntN(len(s.e.Relayers))
		jobs = append(jobs, func(ctx context.Context) error {
			s.mu.Lock()
			for s.e.Relayers[i] == nil {
				i = (i + 1) % len(s.e.Relayers)
			}
			s.mu.Unlock()
			got, err := s.e.ClaimViaPage(ctx, i, c.burn, c.polygon)
			if err != nil {
				return fmt.Errorf("claim of withdrawal %d: %w", c.burn, err)
			}
			// a relayer may have claimed it first: what the vault did is what counts
			got = strings.TrimPrefix(got, "already-")
			mu.Lock()
			defer mu.Unlock()
			outcomes[got]++
			c.outcome = got
			return nil
		})
	}
	begun := time.Now()
	err := together(ctx, 4, jobs)
	fact["claims"], fact["claimSeconds"] = outcomes, time.Since(begun).Seconds()
	return err
}

// settled checks every amount: what a deposit brought is what the user, the fee and the conversion got; who left holds
// no more than the change of its purchase, and was paid what Custody records, which is what Token burnt, once.
func (s *stress) settled(ctx context.Context, fresh, leaving []*customer) error {
	e := s.e
	for _, c := range fresh {
		o, ok, err := e.Ten.Mint.Order(ctx, c.deposit.ID)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("Mint keeps no order of deposit %d", c.deposit.ID)
		}
		held, err := e.Ten.Token.BalanceOf(ctx, c.wallet.Public())
		if err != nil {
			return err
		}
		if uint64(o.Net+o.Fee+o.Conversion) != c.deposit.Amount || o.To != c.wallet.Public() {
			return fmt.Errorf("deposit %d of %d units became net %s, fee %s, conversion %s", c.deposit.ID, c.deposit.Amount,
				o.Net, o.Fee, o.Conversion)
		}
		// what the conversion did not spend comes back
		if held < o.Net || held > o.Net+o.Conversion {
			return fmt.Errorf("deposit %d: the user holds %s, its order says %s", c.deposit.ID, held, o.Net)
		}
		c.net = held
	}
	for _, c := range leaving {
		w, kept, recorded, err := s.withdrawn(ctx, c.burn)
		if err != nil || !recorded {
			return fmt.Errorf("Custody has no withdrawal %d: %v", c.burn, err)
		}
		if !kept {
			if err := s.paidWithoutRecord(ctx, c); err != nil {
				return err
			}
		} else if w.To != c.polygon.Address || w.Amount <= 0 || w.Amount > c.burnt {
			return fmt.Errorf("withdrawal %d: %s to %s, the user burnt %s for %s", c.burn, w.Amount, w.To, c.burnt,
				c.polygon.Address)
		}
		got, err := e.USDCBalance(ctx, c.polygon.Address)
		if err != nil {
			return err
		}
		if kept && got != uint64(w.Amount) && got != 0 {
			return fmt.Errorf("withdrawal %d of %s paid %d units", c.burn, w.Amount, got)
		}
		if kept && got == 0 && c.outcome == "queued" {
			s.owed += w.Amount
		} else if kept && got == 0 {
			if err := e.WaitPaid(ctx, c.burn); err != nil {
				return err
			}
		}
		held, err := e.Ten.Token.BalanceOf(ctx, c.wallet.Public())
		if err != nil {
			return err
		}
		if held > c.bought {
			return fmt.Errorf("%s burnt and spent all, and holds %s", c.name, held)
		}
	}
	return nil
}

// sample notes every 10 seconds how far the targets are behind their sources, until ctx ends.
func (s *stress) sample(ctx context.Context, fact map[string]any) <-chan struct{} {
	done := make(chan struct{})
	most := map[string]int64{}
	go func() {
		defer close(done)
		note := func(name string, v int64) { most[name] = max(most[name], v) }
		e := s.e
		for ctx.Err() == nil {
			next, err1 := e.NextDepositID(ctx)
			mint, err2 := e.Ten.Mint.Window(ctx)
			token, err3 := e.Ten.Token.OrdersApplied(ctx)
			if errors.Join(err1, err2, err3) == nil {
				note("deposits not minted", int64(next)-int64(mint.MintedBelow))
				note("mints not in Token", int64(mint.MintedBelow)-int64(token.MintedBelow))
			}
			asked, err1 := e.Ten.Token.NextWithdrawalID(ctx)
			held, err2 := e.Ten.Custody.NextWithdrawalID(ctx)
			if errors.Join(err1, err2) == nil {
				note("burns not in Custody", int64(asked)-int64(held))
			}
			if o, err := e.Ten.Token.OpenCredits(ctx); err == nil {
				note("credits open", int64(o.Open))
			}
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
			}
		}
		fact["mostWaiting"] = most
	}()
	return done
}

func (s *stress) usage(ctx context.Context) map[string]harness.Usage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]harness.Usage{}
	for i := range s.e.Relayers {
		if u, ok := s.e.Usage(ctx, i); ok {
			out[fmt.Sprintf("r%d", i+1)] = u
		}
	}
	return out
}

// balanced wants the csUSDC in circulation and what the vault still owes to be the USDC it holds for users, nothing
// paused, and every running relayer to see both ends of each channel equal.
func (s *stress) balanced(ctx context.Context) (string, error) {
	var supply units.CsUSDC
	err := s.e.Wait(ctx, 8*time.Minute, "circulation and vault to agree", func() (bool, error) {
		var err error
		if supply, err = s.e.Ten.Token.TotalSupply(ctx); err != nil {
			return false, err
		}
		held, err := s.e.VaultUserUsdc(ctx)
		if err != nil {
			return false, err
		}
		return held.IsInt64() && held.Int64() == int64(supply+s.owed),
			fmt.Errorf("%s csUSDC in circulation, %s owed, %s units for users in the vault", supply, s.owed, held)
	})
	if err != nil {
		return "", err
	}
	for _, i := range s.e.RunningRelayers() {
		if _, err := aligned(ctx, s.e, i); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%s csUSDC in circulation and %s owed are what the vault holds; every channel aligned on %d relayers",
		supply, s.owed, len(s.e.RunningRelayers())), noPause(ctx, s.e)
}

// well wants the watchdog of every running relayer that signed no wrong mint well and no panic in its log.
func (s *stress) well(ctx context.Context) (string, error) {
	var out []string
	for _, i := range s.e.RunningRelayers() {
		if s.wronged[i] {
			out = append(out, fmt.Sprintf("r%d signed wrong mints and is not asked", i+1))
			continue
		}
		text, err := relayerWell(ctx, s.e, i)
		if err != nil {
			return "", err
		}
		out = append(out, text)
	}
	return strings.Join(out, "; "), nil
}
