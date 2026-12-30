// The stress suites under attack, for hours, and after an outage.

package scenarios

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/e2e/rpcproxy"
	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// stressAttack is a wave under each attack that N - T relayers, a Polygon source or strangers can make. It wants 7
// relayers: T is 4 and the attackers are at most 3.
func stressAttack(e *harness.Env) []Scenario {
	s := newStress(e)
	n := func() int { return s.p.N[0] }
	wave := func(name string, o waveOptions, during func(context.Context) error) Scenario {
		return Scenario{name, func(ctx context.Context) (string, error) {
			o.name, o.n, o.during = name, n(), during
			return s.wave(ctx, o)
		}}
	}
	return s.list(
		Scenario{"first-users", func(ctx context.Context) (string, error) {
			if len(e.Relayers) != 7 {
				return "", fmt.Errorf("the attacks want 7 relayers, not %d", len(e.Relayers))
			}
			return s.wave(ctx, waveOptions{n: n(), cold: true})
		}},
		Scenario{"spam", func(ctx context.Context) (string, error) { return s.spammed(ctx, n()) }},
		wave("lying-source", waveOptions{slack: 10 * time.Minute}, s.lyingSource),
		wave("false-signers", waveOptions{slack: 10 * time.Minute}, s.falseSigners),
		wave("wrong-mint", waveOptions{slack: 30 * time.Minute, retry: true}, s.wrongMints),
		wave("slash", waveOptions{slack: 45 * time.Minute, retry: true}, func(ctx context.Context) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			text, err := falseClaim(ctx, e, 6, 40*time.Minute)
			e.Logf("stress: %s", text)
			return err
		}),
	)
}

// lyingSource has the first source hide one coming deposit in two and alter the others for three minutes.
func (s *stress) lyingSource(ctx context.Context) error {
	next, err := s.e.NextDepositID(ctx)
	if err != nil {
		return err
	}
	for i := range uint64(s.p.N[0]) {
		if i%2 == 0 {
			s.e.Proxies[0].SetFault(rpcproxy.DropDepositLog{ID: next + i})
		} else {
			s.e.Proxies[0].SetFault(rpcproxy.AlterDepositLog{ID: next + i})
		}
	}
	defer s.e.Sources()
	return sleep(ctx, 3*time.Minute)
}

// falseSigners has two relayers sign every credit tenfold and a third sign nothing: T honest ones are left.
func (s *stress) falseSigners(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := errors.Join(restart(s.e, "false-cert=ExchangeCredit", 4, 5), restart(s.e, "withhold=all", 6)); err != nil {
		return err
	}
	if err := sleep(ctx, 5*time.Minute); err != nil {
		return err
	}
	return restart(s.e, "", 4, 5, 6)
}

// wrongMints has one relayer sign every deposit with a unit more until its watchdog pauses Token; then it is mended and
// the operators lift the pause.
func (s *stress) wrongMints(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := restart(s.e, "wrong-mint", 5); err != nil {
		return err
	}
	s.wronged = map[int]bool{5: true}
	err := s.e.Wait(ctx, pauseBound+4*time.Minute, "the faulted relayer to pause", func() (bool, error) {
		p, err := s.e.Ten.Token.Pause(ctx)
		return err == nil && p.Kind != 0, err
	})
	if err != nil {
		return err
	}
	if err := restart(s.e, "", 5); err != nil {
		return err
	}
	begun := time.Now()
	if err := unpause(ctx, s.e); err != nil {
		return err
	}
	s.e.Facts["unpauseSeconds"] = time.Since(begun).Seconds()
	return nil
}

// spammed is a wave while strangers call the contracts as fast as they are answered.
func (s *stress) spammed(ctx context.Context, n int) (string, error) {
	e := s.e
	var sent, refused atomic.Int64
	var spammers []harness.Wallet
	for i := range s.p.Spammers {
		w := harness.TestWallet(fmt.Sprintf("stress %d spammer %d", s.p.Seed, i))
		if err := e.Credits.Transfer(ctx, e.Master, w.Public(), 500*cs); err != nil {
			return "", err
		}
		spammers = append(spammers, w)
	}
	text, err := s.wave(ctx, waveOptions{name: "spam", n: n, slack: 20 * time.Minute, during: func(ctx context.Context) error {
		sctx, stop := context.WithCancel(ctx)
		defer stop()
		for i, w := range spammers {
			go s.spam(sctx, w, i, &sent, &refused)
		}
		select {
		case <-ctx.Done():
		// longer than an unspammed wave takes: what is not served by then has to be served while it goes on
		case <-time.After(10 * time.Minute):
		}
		return nil
	}})
	e.Facts["spam"] = map[string]int64{"sent": sent.Load(), "refused": refused.Load()}
	return fmt.Sprintf("%s; %d calls of %d strangers, %d refused", text, sent.Load(), len(spammers), refused.Load()), err
}

// spam sends the cheapest calls that leave a row in a history the relayers read: junk certificates, successful calls that
// do nothing, payments that come back and the smallest asks.
func (s *stress) spam(ctx context.Context, w harness.Wallet, seed int, sent, refused *atomic.Int64) {
	e, c := s.e, s.e.Contracts
	v := credits.VString
	for i := seed; ctx.Err() == nil; i++ {
		var err error
		switch i % 5 {
		case 0:
			err = e.Call(ctx, w, c.Token, "register")
		case 1:
			err = e.Call(ctx, w, c.Token, "relay", v("MintOrder"), v(fmt.Sprintf("%d|0|0", i)), v(""), v(""))
		case 2:
			err = e.Call(ctx, w, c.Custody, "relay", v("Burn"), v(strings.Repeat("9", 18)), v(""), v(""))
		case 3:
			err = e.Call(ctx, w, c.Exchange, "relay", v("ExchangeCredit"), v("1|1"), v(""), v(""))
		case 4:
			err = e.Ask(ctx, w, 10*cs, harness.ConservativePrice)
		}
		if ctx.Err() != nil {
			return
		}
		sent.Add(1)
		if err != nil {
			refused.Add(1)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// ---- the soak -----------------------------------------------------------------------------------------------------------

func stressSoak(e *harness.Env) []Scenario {
	s := newStress(e)
	return s.list(Scenario{"soak", s.soak})
}

// soak is wave after wave for the minutes asked, each with a few faults of the seed's, and the clock moved on.
func (s *stress) soak(ctx context.Context) (string, error) {
	end := time.Now().Add(time.Duration(s.p.Minutes) * time.Minute)
	n := s.p.N[0]
	if _, err := s.wave(ctx, waveOptions{n: n, cold: true}); err != nil {
		return "", err
	}
	faults := map[string]int{}
	waves := 1
	for ; time.Now().Before(end); waves++ {
		_, err := s.wave(ctx, waveOptions{name: "soak", n: n, slack: 15 * time.Minute, retry: true,
			during: func(ctx context.Context) error { return s.chaos(ctx, faults) }})
		if err != nil {
			return "", fmt.Errorf("after %d good waves, faults %v: %w", waves, faults, err)
		}
		if err := noPause(ctx, s.e); err != nil {
			return "", fmt.Errorf("after %d waves, faults %v: %w", waves+1, faults, err)
		}
		if s.p.Jump > 0 && waves%3 == 0 {
			if err := s.e.Live(ctx, time.Duration(s.p.Jump)*time.Hour, time.Hour, 0); err != nil {
				return "", err
			}
		}
	}
	s.e.Facts["faults"] = faults
	return fmt.Sprintf("%d waves of %d in %d minutes, faults %v", waves, n, s.p.Minutes, faults), nil
}

// chaos makes three to eight faults, one after the other or two at once, and mends them all before it returns.
func (s *stress) chaos(ctx context.Context, count map[string]int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.e
	// a user whose own call is cut off would not know its outcome: the harness, not the bridge
	select {
	case <-s.acted:
	case <-ctx.Done():
		return ctx.Err()
	}
	for range 3 + s.faults.IntN(6) {
		r := s.faults
		// some seconds between two faults, so that some hit the restart of the last
		if err := sleep(ctx, time.Duration(r.IntN(25))*time.Second); err != nil {
			return err
		}
		away := time.Duration(5+r.IntN(55)) * time.Second
		name := []string{"kill one", "kill some", "kill all", "stop some", "node away", "one source away",
			"both sources away", "kill while the node is away"}[r.IntN(8)]
		count[name]++
		e.Logf("chaos: %s for %s", name, away)
		var gone []int
		switch name {
		case "kill one":
			gone = r.Perm(len(e.Relayers))[:1]
		case "kill some", "stop some", "kill while the node is away":
			gone = r.Perm(len(e.Relayers))[:1+r.IntN(len(e.Relayers))]
		case "kill all":
			gone = r.Perm(len(e.Relayers))
		}
		if strings.Contains(name, "node") {
			e.FreezeNode()
		}
		if name == "one source away" {
			e.Sources(r.IntN(2))
		}
		if name == "both sources away" {
			e.Sources(0, 1)
		}
		for _, i := range gone {
			if p := e.Relayers[i]; p == nil || !p.Running() {
				e.ThawNode()
				return fmt.Errorf("relayer %d had exited by itself before %q", i+1, name)
			}
			if name == "stop some" {
				if err := e.StopRelayer(i); err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
			} else {
				e.KillRelayer(i)
			}
		}
		err := sleep(ctx, away)
		e.ThawNode()
		e.Sources()
		for _, i := range gone {
			err = errors.Join(err, e.StartRelayer(i, "", ""))
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	for i, p := range e.Relayers {
		if p == nil || !p.Running() {
			return fmt.Errorf("relayer %d has exited by itself", i+1)
		}
	}
	return nil
}

// ---- the outage --------------------------------------------------------------------------------------------------------

// stressOutage has more withdrawals asked while no relayer runs than Token keeps requests of (512).
func stressOutage(e *harness.Env) []Scenario {
	s := newStress(e)
	return s.list(
		Scenario{"first-users", func(ctx context.Context) (string, error) {
			return s.wave(ctx, waveOptions{n: s.p.N[0], cold: true})
		}},
		Scenario{"outage", s.outage})
}

func (s *stress) outage(ctx context.Context) (string, error) {
	e := s.e
	params, err := e.Ten.Token.Params(ctx)
	if err != nil {
		return "", err
	}
	least, err := units.ParseCsUSDC(params["minWithdrawal"])
	if err != nil {
		return "", fmt.Errorf("Token's parameters %v: %w", params, err)
	}
	// one rich user burns the least amount again and again, 16 at a time
	who := "stress rich " + fmt.Sprint(s.p.Seed)
	rich := &customer{name: who, wallet: harness.TestWallet(who), polygon: harness.TestUser(who)}
	if err := e.Credits.Transfer(ctx, e.Master, rich.wallet.Public(), 1000*cs); err != nil {
		return "", err
	}
	amount := uint64(least)*uint64(s.p.Burns)*21/20 + 50_000_000
	if rich.deposit, err = e.DepositMany(ctx, rich.polygon, amount, rich.wallet.Public(), 0); err != nil {
		return "", err
	}
	err = until(ctx, time.Now().Add(10*time.Minute), "the rich user's credit", func() (bool, error) {
		b, err := e.Ten.Token.BalanceOf(ctx, rich.wallet.Public())
		return b > 0, err
	})
	if err != nil {
		return "", err
	}
	if err := e.StopAll(); err != nil {
		return "", err
	}
	// these withdrawals are counted as owed: no relayer claims them for their user when it is back
	if err := e.ClaimPayments(false); err != nil {
		return "", err
	}
	before, err := e.Ten.Token.NextWithdrawalID(ctx)
	if err != nil {
		return "", err
	}
	var jobs []func(context.Context) error
	for i := range s.p.Burns {
		jobs = append(jobs, func(ctx context.Context) error {
			_, err := e.BurnForEvm(credits.WithSubject(ctx, fmt.Sprintf("outage %d", i)), rich.wallet, least.String(),
				rich.polygon.Address)
			return err
		})
	}
	if err := together(ctx, 16, jobs); err != nil {
		return "", err
	}
	after, err := e.Ten.Token.NextWithdrawalID(ctx)
	if err != nil || after-before != uint64(s.p.Burns) {
		return "", fmt.Errorf("%d burns asked, Token counts %d: %v", s.p.Burns, after-before, err)
	}
	if err := e.StartAll(); err != nil {
		return "", err
	}
	begun := time.Now()
	var held uint64
	recorded := func(want uint64) func() (bool, error) {
		return func() (bool, error) {
			var err error
			held, err = e.Ten.Custody.NextWithdrawalID(ctx)
			return held >= want, err
		}
	}
	// what Token keeps no more is replayed, and a replayed record holds only once an hourly snapshot taken after it
	// is certified: the clock has to pass the hour
	hours := 0
	var seen []string
	look := func() { seen = append(seen, s.tokenHour(ctx)) }
	look()
	for err = until(ctx, begun.Add(8*time.Minute), "the first burn", recorded(before+1)); err != nil && hours < 4; hours++ {
		if err := e.Live(ctx, time.Hour, time.Hour, 0); err != nil {
			return "", err
		}
		if s.p.Wake {
			if _, err := e.BurnForEvm(credits.WithSubject(ctx, "wake"), rich.wallet, least.String(), rich.polygon.Address); err != nil {
				return "", err
			}
			after++
		}
		err = until(ctx, time.Now().Add(6*time.Minute), "the first burn", recorded(before+1))
		look()
	}
	if err == nil {
		err = until(ctx, time.Now().Add(90*time.Minute), "Custody to record every burn", recorded(after))
	}
	e.Facts["outage"] = map[string]any{"burns": s.p.Burns, "recorded": int64(held) - int64(before),
		"seconds": time.Since(begun).Seconds(), "hoursJumped": hours, "token": seen}
	if err != nil {
		e.Facts["outageReplay"] = s.replayToken(ctx)
		return "", fmt.Errorf("%w; Custody stands at %d of %d to %d; %s", err, held, before, after, s.states(ctx))
	}
	list, err := s.owedFrom(ctx, before, after)
	if err != nil {
		return "", err
	}
	// the page pays the first and the last of them
	for _, id := range []uint64{before, after - 1} {
		if _, err := e.ClaimViaPage(ctx, 0, id, rich.polygon); err != nil {
			return "", fmt.Errorf("claim of withdrawal %d: %w", id, err)
		}
	}
	s.owed += list
	return fmt.Sprintf("%d burns asked while no relayer ran, all recorded %s after they came back; the first and the last "+
		"claimed", s.p.Burns, time.Since(begun).Round(time.Second)), nil
}

// tokenHour is what a replay of Token is confirmed by: the hours of the snapshots Token serves, beside the clock's.
func (s *stress) tokenHour(ctx context.Context) string {
	snaps, err := s.e.Ten.Token.Snapshot(ctx)
	epoch, err1 := s.e.Ten.Token.Epoch(ctx)
	var hours []uint64
	for _, x := range snaps {
		hours = append(hours, x.Period)
	}
	return fmt.Sprintf("clock %d, snapshots %v, epoch %d slot %d (%v)", s.e.Now().UnixMilli()/3_600_000, hours, epoch.Epoch,
		epoch.Slot, errors.Join(err, err1))
}

// replayToken replays Token as a relayer does, with the snapshots Token serves now, and tells each hour of it: the calls
// that succeeded, the next burn, the snapshots of the replayed state and the hour that is confirmed.
func (s *stress) replayToken(ctx context.Context) (out []string) {
	e := s.e
	fail := func(err error) []string { return append(out, err.Error()) }
	classes, err := e.ClassHashes()
	if err != nil {
		return fail(err)
	}
	key, err := harness.Key(e.Contracts.Token)
	if err != nil {
		return fail(err)
	}
	protected, err := replayGuard(e)
	if err != nil {
		return fail(err)
	}
	jar, jdk := e.ExecutorJar()
	asked := map[uint64]bool{}
	r := archive.NewReplayer(config.ReplayCfg{ExecutorJar: jar, JDK: jdk, Classes: classes}, e.Chain(),
		archive.WithTargets(map[cert.Target][32]byte{cert.TargetToken: key}), archive.WithProtected(protected),
		archive.WithSnapshots(func(ctx context.Context, _ cert.Target, period uint64) ([][32]byte, bool, error) {
			snaps, err := e.Ten.Token.Snapshot(ctx)
			for _, x := range snaps {
				if x.Period == period {
					asked[period] = true
					return x.Words, true, err
				}
			}
			asked[period] = asked[period]
			return nil, false, err
		}))
	bounded, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	last, calls := uint64(0), map[string]int{}
	state, err := r.Replay(bounded, key, func(st archive.ReplayState) bool {
		method, _, ok, seq := st.Applied()
		calls[fmt.Sprintf("%s %v", method, ok)]++
		hour, _ := st.NewestSnapshot(bounded)
		if hour != last {
			verified, proven := st.Verified()
			out = append(out, fmt.Sprintf("transaction %d (%s, block %d): newest snapshot %d, confirmed %d %v, before it %v",
				st.Transactions(), method, seq, hour, verified, proven, calls))
			last, calls = hour, map[string]int{}
		}
		return false
	})
	if err != nil {
		return fail(fmt.Errorf("replay: %w; snapshots asked %v", err, asked))
	}
	defer state.Close()
	verified, proven := state.Verified()
	return append(out, fmt.Sprintf("end after %d transactions: confirmed %d %v, then %v, snapshots asked %v",
		state.Transactions(), verified, proven, calls, asked))
}

// owedFrom is the sum of Custody's withdrawals between the first id and the one past the last, which nobody claims, but
// the first and the last themselves, which are claimed.
func (s *stress) owedFrom(ctx context.Context, from, to uint64) (sum units.CsUSDC, err error) {
	for id := from; id < to; {
		list, err := s.e.Ten.Custody.WithdrawalsFrom(ctx, id, 100)
		if err != nil {
			return 0, err
		}
		if len(list) == 0 {
			// Custody keeps the newest: an older one is of the same user and amount
			w, ok, err := s.e.Ten.Custody.Withdrawal(ctx, to-1)
			if err != nil || !ok {
				return 0, fmt.Errorf("Custody has no withdrawal %d: %v", to-1, err)
			}
			sum, id = sum+w.Amount, id+1
			continue
		}
		for _, w := range list {
			if w.ID >= id && w.ID < to {
				sum += w.Amount * units.CsUSDC(w.ID-id) // the list starts at the oldest one kept
				sum, id = sum+w.Amount, w.ID+1
			}
		}
	}
	first, _, err := s.e.Ten.Custody.Withdrawal(ctx, to-1)
	return sum - 2*first.Amount, err
}
