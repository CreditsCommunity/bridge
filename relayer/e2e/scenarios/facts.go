// The runtime facts of the network suite (spec 13.2), recorded in e2e.json under "facts".

package scenarios

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

type measures struct {
	e      *harness.Env
	stop   func() harness.BlockWatch
	at     time.Time  // the block watch's start
	before []units.CS // the relayers' node wallets then
}

func (m *measures) watch(ctx context.Context) {
	m.stop, m.at = m.e.WatchBlocks(ctx), time.Now()
	m.before = nil
	for i := range m.e.Relayers {
		b, err := m.e.Credits.Node.Balance(ctx, m.e.NodeWallet(i))
		if err != nil {
			return
		}
		m.before = append(m.before, b)
	}
}

// since is the time until cond holds, asked every second.
func (m *measures) since(ctx context.Context, start time.Time, what string, cond func() (bool, error)) (string, error) {
	if err := m.e.Wait(ctx, 8*time.Minute, what, cond); err != nil {
		return "", err
	}
	return time.Since(start).Round(time.Second).String(), nil
}

// latencies times each channel once (item 17), and two burns made at once, which their strict channel delivers in
// order.
func (m *measures) latencies(ctx context.Context) (string, error) {
	e := m.e
	got := map[string]string{}
	name := "latency user"
	wallet := harness.TestWallet(name)
	start := time.Now()
	id, err := e.DepositUSDC(ctx, harness.TestUser(name), deposit, wallet.Public(), 0)
	if err != nil {
		return "", err
	}
	got["deposit to Mint"], err = m.since(ctx, start, "the mint", func() (bool, error) {
		r, err := e.Ten.Mint.MintRecord(ctx, id)
		return err == nil && r.Status != 0, nil
	})
	if err != nil {
		return "", err
	}
	minted := time.Now()
	got["MintOrder to Token"], err = m.since(ctx, minted, "the order", func() (bool, error) {
		b, err := e.Ten.Token.BalanceOf(ctx, wallet.Public())
		return b > 0, err
	})
	if err != nil {
		return "", err
	}
	user := harness.TestWallet("user")
	seller := harness.TestWallet("seller")
	paid, err := e.Ten.Token.BalanceOf(ctx, seller.Public())
	if err != nil {
		return "", err
	}
	start = time.Now()
	credit, err := e.ToExchange(ctx, user, "5", harness.ConservativePrice)
	if err != nil {
		return "", err
	}
	got["credit to Exchange"], err = m.since(ctx, start, "the credit in Exchange", func() (bool, error) {
		a, err := e.Ten.Exchange.CreditApplied(ctx, credit)
		return err == nil && a.Amount != 0, nil
	})
	if err != nil {
		return "", err
	}
	applied := time.Now()
	got["debits back to Token"], err = m.since(ctx, applied, "the maker paid", func() (bool, error) {
		b, err := e.Ten.Token.BalanceOf(ctx, seller.Public())
		return b > paid, err
	})
	if err != nil {
		return "", err
	}
	// two burns at once
	var ids [2]int64
	var seqs [2]int64
	var wg sync.WaitGroup
	var failed [2]error
	start = time.Now()
	for k := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := e.Outcome(ctx, user, e.Contracts.Token, "burnForEvm", credits.VDecimal("6"),
				credits.VString("0x"+strings.Repeat("22", 20)))
			if err == nil && (res.Code != 0 || res.Result == nil || res.Result.VLong == nil) {
				err = fmt.Errorf("burnForEvm: status %d %s", res.Code, res.Message)
			}
			if failed[k] = err; err == nil {
				ids[k], seqs[k] = *res.Result.VLong, res.StateID.Seq
			}
		}()
	}
	wg.Wait()
	if err := errors.Join(failed[0], failed[1]); err != nil {
		return "", err
	}
	got["two Burns to Custody"], err = m.since(ctx, start, "both records", func() (bool, error) {
		for _, id := range ids {
			if _, ok, err := e.Ten.Custody.Withdrawal(ctx, uint64(id)); err != nil || !ok {
				return false, nil
			}
		}
		return true, nil
	})
	if err != nil {
		return "", err
	}
	e.Facts["latencies"] = got
	e.Facts["two_burns"] = map[string]any{"ids": ids, "blocks": seqs}
	return fmt.Sprintf("%v; burns %v in blocks %v", got, ids, seqs), nil
}

// refused records the status and message of a call the contract refuses (item 4): a relay of a certificate with no
// signature of the set, a mint by a wallet that is no member and a burn below the minimum.
func (m *measures) refused(ctx context.Context) (string, error) {
	c := m.e.Contracts
	user := harness.TestWallet("user")
	v := credits.VString
	got := map[string]any{}
	for _, call := range []struct {
		contract, method string
		params           []*general.Variant
	}{
		{c.Token, "relay", []*general.Variant{v("Burn"), v("0|0|0"), v(""), v("")}},
		{c.Mint, "mint", []*general.Variant{credits.VLong(1), v("x"), credits.VDecimal("1"), credits.VDecimal("1"), v(""), v("")}},
		{c.Token, "burnForEvm", []*general.Variant{credits.VDecimal("0.000001"), v("0x" + strings.Repeat("22", 20))}},
	} {
		res, err := m.e.Outcome(ctx, user, call.contract, call.method, call.params...)
		if err != nil {
			return "", fmt.Errorf("%s: %w", call.method, err)
		}
		if res.Code == 0 {
			return "", fmt.Errorf("%s was not refused", call.method)
		}
		got[call.method] = map[string]any{"status": res.Code, "message": res.Message, "feeCs": res.FeeCS.String()}
	}
	m.e.Facts["refused_calls"] = got
	out, err := json.Marshal(got)
	return string(out), err
}

// timed is how long f took.
func timed(f func() error) (string, error) {
	start := time.Now()
	err := f()
	return time.Since(start).Round(time.Millisecond).String(), err
}

// facts records what the run cost and how long the reads take.
func (m *measures) facts(ctx context.Context) (string, error) {
	e := m.e
	token, err := harness.Key(e.Contracts.Token)
	if err != nil {
		return "", err
	}
	reads := map[string]string{}
	for name, read := range map[string]func() error{
		"history page of Token (100 rows)": func() error { _, err := e.Credits.Node.ContractTxs(ctx, token, 0, 100); return err },
		"Token getPause":                   func() error { _, err := e.Ten.Token.Pause(ctx); return err },
		"Mint getMint":                     func() error { _, err := e.Ten.Mint.MintRecord(ctx, 0); return err },
	} {
		if reads[name], err = timed(read); err != nil {
			reads[name] += ": " + err.Error()
		}
	}
	// a remote node answers for old blocks (the full-node check's read)
	for i, addr := range e.NodeAPIs() {
		node := credits.Dial(addr, 5*time.Second)
		if reads[fmt.Sprintf("block 1 at node %d", i+1)], err = timed(func() error { _, err := node.Block(ctx, 1); return err }); err != nil {
			reads[fmt.Sprintf("block 1 at node %d", i+1)] += ": " + err.Error()
		}
	}
	reads["16 getMint"], err = timed(func() error {
		for id := range uint64(16) {
			if _, err := e.Ten.Mint.MintRecord(ctx, id); err != nil && !errors.Is(err, contracts.ErrNoRecord) {
				return err
			}
		}
		return nil
	})
	if err != nil {
		reads["16 getMint"] += ": " + err.Error()
	}
	e.Facts["read_times"] = reads
	// only a running relayer answers: the coalition and a slashed one are stopped on purpose
	running := e.RunningRelayers()
	if len(running) == 0 {
		return "", errors.New("no relayer runs")
	}
	var cycles []string
	var cycle control.Status
	for last := int64(0); len(cycles) < 5; {
		if err := ctlJSON(ctx, e, running[0], &cycle, "status"); err != nil {
			return "", err
		}
		if last != 0 && cycle.LastCycleMs != last {
			cycles = append(cycles, (time.Duration(cycle.LastCycleMs-last) * time.Millisecond).String())
		}
		last = cycle.LastCycleMs
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	e.Facts[fmt.Sprintf("cycles_of_relayer_%d", running[0]+1)] = cycles
	ds, err := e.Chain().Delegations(ctx, e.NodeWallet(1))
	if err != nil {
		return "", err
	}
	var delegations []map[string]any
	for _, d := range ds {
		delegations = append(delegations, map[string]any{"cs": d.Sum.String(), "coeff": d.Coeff, "fromTime": d.FromTime,
			"validUntil": d.ValidUntil})
	}
	e.Facts["delegations_of_relayer_2"] = delegations
	// item 7: the first hour's disagreement of the Polygon sources, and the critical alarms
	var disagree []int
	alarms := map[string]int{}
	for i := range e.Relayers {
		lines, err := e.LogLines(i, `"msg":"alarm `)
		if err != nil {
			return "", err
		}
		n := 0
		for _, line := range lines {
			var l struct{ Msg string }
			if json.Unmarshal([]byte(line), &l) == nil {
				alarms[strings.TrimPrefix(l.Msg, "alarm ")]++
				if l.Msg == "alarm evm-disagree" {
					n++
				}
			}
		}
		disagree = append(disagree, n)
	}
	e.Facts["alarm_lines"] = alarms
	e.Facts["evm_disagree_lines_per_relayer"] = disagree
	// item 22: what a replay has to read
	rows := map[string]int{}
	for i, c := range e.Contracts10() {
		key, err := harness.Key(c)
		if err != nil {
			return "", err
		}
		for offset := int64(0); ; offset += 100 {
			page, err := e.Credits.Node.ContractTxs(ctx, key, offset, 100)
			if err != nil {
				return "", err
			}
			rows[tenNames[i]] += len(page)
			if len(page) < 100 {
				break
			}
		}
	}
	e.Facts["history_rows"] = rows
	var relayers []map[string]any
	for i := range e.Relayers {
		balance, err := e.Credits.Node.Balance(ctx, e.NodeWallet(i))
		if err != nil {
			return "", err
		}
		r := map[string]any{"relayer": i + 1, "nodeCs": balance.String()}
		if slices.Contains(running, i) {
			var status control.Status
			if err := ctlJSON(ctx, e, i, &status, "status"); err != nil {
				return "", err
			}
			r["timedReads"], r["timedFeesCs"] = status.TimedReads, status.TimedFeesCS
		} else {
			r["stopped"] = true
		}
		if i < len(m.before) {
			r["spentCs"] = (m.before[i] - balance).String()
		}
		relayers = append(relayers, r)
	}
	e.Facts["relayers"] = relayers
	if m.stop != nil {
		e.Facts["block_watch"] = m.stop()
		e.Facts["block_watch_minutes"] = int(time.Since(m.at) / time.Minute)
		m.stop = nil
	}
	sync, err := e.Credits.Node.Sync(ctx)
	if err != nil {
		return "", err
	}
	e.Facts["last_block"] = sync.LastBlock
	return fmt.Sprintf("reads %v; history rows %v; last block %d", reads, rows, sync.LastBlock), nil
}

var tenNames = []string{"Registry", "Bonds", "Token", "Mint", "Custody", "Exchange", "Attest", "Tally", "Gov", "Rewards"}

// replay rebuilds the records of Token, Mint and Custody from the real node's history on the community executor
// (spec 7.10), and times it.
func (m *measures) replay(ctx context.Context) (string, error) {
	e := m.e
	classes, err := e.ClassHashes()
	if err != nil {
		return "", err
	}
	jar, jdk := e.ExecutorJar()
	root := filepath.Join(e.Work, "replay-protected")
	for _, d := range []string{"keys", "db", "public", "control"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			return "", err
		}
	}
	var protected config.Config
	protected.Keys.Dir = filepath.Join(root, "keys")
	protected.Store.Path = filepath.Join(root, "db", "store.db")
	protected.Publish.Dir = filepath.Join(root, "public")
	protected.Control.Socket = filepath.Join(root, "control", "ctl.sock")
	// only an executor in its module form can replay: the others are not tried
	got := map[string]string{"official": "skipped: the replay needs the executor in its module form " +
		"(executor-community-4 and later)"}
	for _, executor := range []struct{ name, jar string }{{"community", jar}} {
		for _, c := range []struct {
			name, address string
			target        cert.Target
		}{{"token", e.Contracts.Token, cert.TargetToken}, {"mint", e.Contracts.Mint, cert.TargetMint},
			{"custody", e.Contracts.Custody, cert.TargetCustody}} {
			key, err := harness.Key(c.address)
			if err != nil {
				return "", err
			}
			r := archive.NewReplayer(config.ReplayCfg{ExecutorJar: executor.jar, JDK: jdk, Classes: classes}, e.Chain(),
				archive.WithTargets(map[cert.Target][32]byte{c.target: key}),
				archive.WithProtected(archive.ProtectedPaths(protected)))
			bounded, cancel := context.WithTimeout(ctx, 8*time.Minute)
			start := time.Now()
			state, err := r.Replay(bounded, key, func(archive.ReplayState) bool { return false })
			if err != nil {
				cancel()
				return "", fmt.Errorf("replay of %s on the %s executor: %w", c.name, executor.name, err)
			}
			took, n := time.Since(start), state.Transactions()
			state.Close()
			cancel()
			got[executor.name+" "+c.name] = fmt.Sprintf("%d transactions in %s", n, took.Round(time.Millisecond))
		}
	}
	e.Facts["replay"] = got
	out, err := json.Marshal(got)
	return string(out), err
}
