// The network suite (plan Task 40): the bridge on five real Credits nodes (harness/network.go). The steps of the other
// suites that need no jump of time, then what only real nodes show.

package scenarios

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// networkStart is genesis and the named scenarios of the smoke, with the block watch from the first one.
func networkStart(m *measures, names ...string) (out []Scenario) {
	smoked := smoke(m.e)
	for _, name := range append([]string{"genesis"}, names...) {
		out = append(out, smoked[slices.IndexFunc(smoked, func(s Scenario) bool { return s.Name == name })])
	}
	first := out[0].Run
	out[0].Run = func(ctx context.Context) (string, error) {
		m.watch(context.WithoutCancel(ctx))
		return first(ctx)
	}
	return out
}

func networkEnd(m *measures, list []Scenario) []Scenario {
	return append(list,
		Scenario{"facts", m.facts},
		Scenario{"one-state-on-every-node", m.oneState},
	)
}

// networkSuite is the user's path, what real nodes answer to calls, how long each channel takes, a restart of a node
// and the replay of the contracts' history.
func networkSuite(e *harness.Env) []Scenario {
	m := &measures{e: e}
	list := networkStart(m, "ctl", "deposit-and-conversion", "withdrawal", "history", "relayers")
	list = append(list,
		Scenario{"exchange-buy-delivered", func(ctx context.Context) (string, error) { return buyDelivered(ctx, e) }},
		Scenario{"latencies", m.latencies},
		Scenario{"refused-calls", m.refused},
		Scenario{"wallet-calls", m.walletCalls},
		Scenario{"wallet-links", m.walletLinks},
		Scenario{"node-restart", m.restart},
		Scenario{"band-day", m.bandDay},
		Scenario{"replay", m.replay},
	)
	return networkEnd(m, list)
}

// networkSmoke is the smallest thing that can fail: genesis and one deposit, both hops.
func networkSmoke(e *harness.Env) []Scenario {
	m := &measures{e: e}
	return networkEnd(m, networkStart(m, "deposit-and-conversion"))
}

// networkFaults is relayers that are silent or publish by post alone.
func networkFaults(e *harness.Env) []Scenario {
	m := &measures{e: e}
	f := &faulty{e: e}
	list := networkStart(m, "deposit-and-conversion")
	return networkEnd(m, append(list,
		Scenario{"withheld-relays", f.withheldRelays},
		Scenario{"https-down", f.httpsDown},
		Scenario{"post-alone", func(ctx context.Context) (string, error) { return m.postAlone(ctx, f) }},
	))
}

// networkFalseClaim is one relayer that signs a false claim. Its members read a peer's claim index once an hour, so it
// runs on its own: after a withdrawal they may have read it already, and the proof would wait for the next hour.
func networkFalseClaim(e *harness.Env) []Scenario {
	m := &measures{e: e}
	return networkEnd(m, append(networkStart(m, "deposit-and-conversion"),
		Scenario{"false-claim-of-one", m.falseClaim}))
}

// networkCoalition is the first part of the coalition of T: the false claim, the pause and the proofs.
func networkCoalition(e *harness.Env) []Scenario {
	m := &measures{e: e}
	return networkEnd(m, append(networkStart(m),
		Scenario{"false-claims", func(ctx context.Context) (string, error) { return falseClaims(ctx, e) }}))
}

// walletCalls is several calls of one wallet at once, an inner id out of order, one used twice, and the operator's own
// transfer from a relayer's wallet while the relayer runs.
func (m *measures) walletCalls(ctx context.Context) (string, error) {
	e := m.e
	user := harness.TestWallet("caller")
	if err := e.Credits.Transfer(ctx, e.Master, user.Public(), 100*cs); err != nil {
		return "", err
	}
	got, said, err := bursts(ctx, e, user)
	e.Facts["wallet_calls"] = got
	if err != nil {
		return "", err
	}
	last, err := e.LastInnerID(ctx, user.Public())
	if err != nil {
		return "", err
	}
	raw := map[string]string{}
	for _, c := range []struct {
		name  string
		inner uint64
	}{{"two-ahead", last + 3}, {"then-the-one-before", last + 1}, {"same-again", last + 1}} {
		code, message, err := e.SendRaw(ctx, user, c.inner, e.Contracts.Token, "register")
		raw[c.name] = fmt.Sprintf("%d %s", code, message)
		if err != nil {
			raw[c.name] = err.Error()
		}
	}
	// the operator sends from the node wallet of a relayer: the relayer goes on
	if err := e.Credits.Transfer(ctx, harness.TestWallet("node 0"), user.Public(), 1*cs); err != nil {
		return "", fmt.Errorf("the operator's transfer: %w", err)
	}
	f := &faulty{e: e, deposits: 100}
	id, who, err := f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	if err := f.credit(ctx, id, who); err != nil {
		return "", err
	}
	got["raw"] = raw
	return fmt.Sprintf("%s%v; deposit %d minted after the operator's transfer", said, raw, id), nil
}

// bandDay wants a BandDay applied once the UTC day of the genesis is over: a real node's time is not moved, so a run
// that stays within one day cannot have one.
func (m *measures) bandDay(ctx context.Context) (string, error) {
	genesisDay, today := m.e.T0Ms/86_400_000, time.Now().UnixMilli()/86_400_000
	if today == genesisDay {
		m.e.Facts["band_day"] = "not exercised: the run stayed within one UTC day"
		return "not exercised: the run stayed within the genesis' UTC day (e2e-harness epoch covers BandDay)", nil
	}
	if err := waitApplied(ctx, m.e, 10*time.Minute, cert.BandDay); err != nil {
		return "", err
	}
	m.e.Facts["band_day"] = "applied"
	return "a UTC day passed since the genesis and a BandDay is applied", nil
}

// postAlone has every relayer publish nothing: all signatures of a deposit and of a burn go through Registry's post.
func (m *measures) postAlone(ctx context.Context, f *faulty) (string, error) {
	all := []int{0, 1, 2, 3, 4, 5, 6}
	before := make([]int, len(all))
	for _, i := range all {
		n, err := m.e.Posts(ctx, i)
		if err != nil {
			return "", err
		}
		before[i] = n
	}
	if err := f.restart("no-https", all...); err != nil {
		return "", err
	}
	start := time.Now()
	id, user, err := f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	if err := f.credit(ctx, id, user); err != nil {
		return "", err
	}
	minted := time.Since(start).Round(time.Second)
	start = time.Now()
	burned, err := f.burn(ctx)
	if err != nil {
		return "", err
	}
	if err := m.e.WaitRecorded(ctx, burned); err != nil {
		return "", err
	}
	recorded := time.Since(start).Round(time.Second)
	posts := 0
	for _, i := range all {
		n, err := m.e.Posts(ctx, i)
		if err != nil {
			return "", err
		}
		posts += n - before[i]
	}
	m.e.Facts["post_alone"] = map[string]any{"depositCredited": minted.String(), "burnRecorded": recorded.String(),
		"postsTaken": posts}
	if posts == 0 {
		return "", errors.New("Registry took no post, with nobody publishing")
	}
	return fmt.Sprintf("on post alone: deposit %d credited after %s, burn %d recorded after %s, %d posts taken", id, minted,
		burned, recorded, posts), f.restart("", all...)
}

// falseClaim is the attack suite's false claim of one, with the times of its channels: FalseClaim from Custody to
// Bonds, and the set without the slashed key to the nine copies.
func (m *measures) falseClaim(ctx context.Context) (string, error) {
	e := m.e
	const i = 6
	before, _, err := e.Ten.Registry.SignerSetRecord(ctx, -1)
	if err != nil {
		return "", err
	}
	watch, stop := context.WithCancel(ctx)
	var proven, slashed, copied time.Time
	done := make(chan struct{})
	go func() {
		defer close(done)
		for watch.Err() == nil && copied.IsZero() {
			switch {
			case proven.IsZero():
				if _, ok, err := e.Ten.Custody.FalseClaim(watch, 0); err == nil && ok {
					proven = time.Now()
				}
			case slashed.IsZero():
				if b, ok, err := e.Ten.Bonds.Bond(watch, e.NodeWallet(i)); err == nil && ok && b.SlashID >= 0 {
					slashed = time.Now()
				}
			default:
				all := true
				for _, t := range cert.Targets(cert.Fact{Type: cert.SignerSet}) {
					c, err := e.Ten.Target(t).CopySet(watch, -1)
					all = all && err == nil && c.Nonce > before.Nonce
				}
				if all {
					copied = time.Now()
				}
			}
			select {
			case <-watch.Done():
			case <-time.After(time.Second):
			}
		}
	}()
	out, err := falseClaimOfOne(ctx, e, i)
	if err == nil {
		err = e.Wait(ctx, 8*time.Minute, "the next set on the nine copies", func() (bool, error) {
			select {
			case <-done:
				return true, nil
			default:
				return false, nil
			}
		})
	}
	stop()
	<-done
	if err != nil {
		return "", err
	}
	l := map[string]any{"falseClaimToBonds": slashed.Sub(proven).Round(time.Second).String(),
		"slashToNineCopies": copied.Sub(slashed).Round(time.Second).String()}
	e.Facts["false_claim_latency"] = l
	return fmt.Sprintf("%s; %v", out, l), nil
}

// restartSeen is how long the watched node was away, and whether it came back.
func restartSeen(events []harness.NodeEvent) (away time.Duration, back bool) {
	var down time.Time
	for _, ev := range events {
		switch {
		case !ev.Up:
			down = ev.At
		case !down.IsZero():
			return ev.At.Sub(down), true
		}
	}
	return 0, false
}

// awayAt is whether the node was down at t, by what was seen of it.
func awayAt(events []harness.NodeEvent, t time.Time) (away bool) {
	for _, ev := range events {
		if !ev.At.After(t) {
			away = !ev.Up
		}
	}
	return away
}

// restart waits for run.sh to stop its last node (RESTART_AT) and has a deposit go through while it is away: the
// relayers that use that node and the others go on. Then the node comes back.
func (m *measures) restart(ctx context.Context) (string, error) {
	err := m.e.Wait(ctx, 25*time.Minute, "run.sh to stop its last node", func() (bool, error) {
		return slices.ContainsFunc(m.e.NodeEvents(), func(ev harness.NodeEvent) bool { return !ev.Up }), nil
	})
	if err != nil {
		return "", err
	}
	f := &faulty{e: m.e}
	start := time.Now()
	id, user, err := f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	made := awayAt(m.e.NodeEvents(), start)
	if err := f.credit(ctx, id, user); err != nil {
		return "", err
	}
	credited := time.Now()
	var away time.Duration
	err = m.e.Wait(ctx, 25*time.Minute, "the restarted node to be back", func() (bool, error) {
		var back bool
		away, back = restartSeen(m.e.NodeEvents())
		return back, nil
	})
	if err != nil {
		return "", err
	}
	before := awayAt(m.e.NodeEvents(), credited)
	m.e.Facts["node_events"] = m.e.NodeEvents()
	m.e.Facts["node_restart"] = map[string]any{"away": away.String(), "depositMadeWhileAway": made,
		"creditedAfter": credited.Sub(start).String(), "creditedWhileAway": before}
	return fmt.Sprintf("the node was away %s; deposit %d, made while it was away: %t, credited %s after, before it was "+
		"back: %t", away.Round(time.Second), id, made, credited.Sub(start).Round(time.Second), before), nil
}

// oneState waits for every node to hold each of the ten contracts with one state.
func (m *measures) oneState(ctx context.Context) (string, error) {
	var out []string
	for _, c := range m.e.Contracts10() {
		h, err := m.e.SameState(ctx, 5*time.Minute, c)
		if err != nil {
			return "", err
		}
		out = append(out, h)
	}
	m.e.Facts["state_hashes"] = out
	return fmt.Sprintf("ten contracts, one state each on %d nodes: %s", m.e.Nodes, strings.Join(out, " ")), nil
}
