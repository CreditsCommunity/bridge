// The runtime facts of the network suite (spec 13.2), recorded in e2e.json under "facts".

package scenarios

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

type measures struct {
	e    *harness.Env
	stop func() harness.BlockWatch
	at   time.Time // the block watch's start
}

func (m *measures) watch(ctx context.Context) {
	m.stop, m.at = m.e.WatchBlocks(ctx), time.Now()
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
	e.Facts["read_times"] = reads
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
		var status control.Status
		if err := ctlJSON(ctx, e, i, &status, "status"); err != nil {
			return "", err
		}
		balance, err := e.Credits.Node.Balance(ctx, e.NodeWallet(i))
		if err != nil {
			return "", err
		}
		relayers = append(relayers, map[string]any{"relayer": i + 1, "timedReads": status.TimedReads,
			"timedFeesCs": status.TimedFeesCS, "nodeCs": balance.String()})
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
