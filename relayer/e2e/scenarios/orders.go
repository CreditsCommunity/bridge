// The time line of each mint order on each relayer, from the moments the relayers write (internal/meter, the faults
// build) and the chain: why an order is applied when it is.

package scenarios

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// orderDepth is credits.confirmations of the harness' relayers, the default.
const orderDepth = 10

// mintOrder is what the chain says of a mint order: the block its mint is of and when it was applied, 0 if not.
type mintOrder struct{ mint, applied int64 }

// orderLine is one order on one relayer, in seconds from the start; -1 for what did not happen there.
type orderLine struct {
	Relayer int    `json:"relayer"`
	ID      string `json:"id"`
	// Block is that of the order's record: it is deep 10 blocks later.
	Block       int64   `json:"block"`
	DeepNode    float64 `json:"deepByNode"`
	DeepVerdict float64 `json:"deepByVerdict"`
	Signed      float64 `json:"signed"`
	Quorum      float64 `json:"quorum"`
	Sent        float64 `json:"sent"`
	Applied     float64 `json:"applied"`
}

type moment struct {
	ms, at int64
}

// moments are the events of a relayer's log: its verdicts in order, and the first of each name for each order.
func moments(log []byte) (verdicts []moment, firsts map[[2]string]moment) {
	firsts = map[[2]string]moment{}
	for _, line := range bytes.Split(log, []byte("\n")) {
		var m struct {
			Time                time.Time
			Msg, Kind, Name, ID string
			At                  int64
		}
		if json.Unmarshal(line, &m) != nil || m.Msg != "meter" || m.Kind != "event" {
			continue
		}
		x := moment{m.Time.UnixMilli(), m.At}
		if m.Name == "verdict" {
			verdicts = append(verdicts, x)
		} else if _, ok := firsts[[2]string{m.Name, m.ID}]; !ok {
			firsts[[2]string{m.Name, m.ID}] = x
		}
	}
	return verdicts, firsts
}

// orderLines are the orders on each relayer, from startMs; blockMs is the time of a block.
func orderLines(logs [][]byte, startMs int64, orders map[string]mintOrder,
	blockMs func(int64) (int64, error)) ([]orderLine, error) {
	ids := make([]string, 0, len(orders))
	for id := range orders {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		x, _ := strconv.Atoi(a)
		y, _ := strconv.Atoi(b)
		return x - y
	})
	type relayer struct {
		verdicts []moment
		firsts   map[[2]string]moment
	}
	all := make([]relayer, len(logs))
	for i, log := range logs {
		all[i].verdicts, all[i].firsts = moments(log)
	}
	since := func(ms int64) float64 { return float64(ms-startMs) / 1000 }
	var out []orderLine
	for _, id := range ids {
		o := orders[id]
		for i, r := range all {
			block := o.mint
			// the block the relayer itself held it to, when it signed
			if x, ok := r.firsts[[2]string{"signed", id}]; ok {
				block = x.at
			}
			line := orderLine{Relayer: i + 1, ID: id, Block: block, DeepNode: -1, DeepVerdict: -1, Signed: -1, Quorum: -1,
				Sent: -1, Applied: -1}
			deep, err := blockMs(block + orderDepth)
			if err != nil {
				return nil, err
			}
			if deep > 0 {
				line.DeepNode = since(deep)
			}
			for _, v := range r.verdicts {
				if v.at >= block+orderDepth {
					line.DeepVerdict = since(v.ms)
					break
				}
			}
			for name, into := range map[string]*float64{"signed": &line.Signed, "quorum": &line.Quorum, "sent": &line.Sent} {
				if x, ok := r.firsts[[2]string{name, id}]; ok {
					*into = since(x.ms)
				}
			}
			if o.applied > 0 {
				line.Applied = since(o.applied)
			}
			out = append(out, line)
		}
	}
	return out, nil
}

// orderTable is the lines summed up by relayer (median and latest of each milestone) and then one by one.
func orderTable(lines []orderLine) string {
	var b strings.Builder
	columns := []struct {
		name string
		of   func(orderLine) float64
	}{{"deep(node)", func(l orderLine) float64 { return l.DeepNode }},
		{"deep(verdict)", func(l orderLine) float64 { return l.DeepVerdict }},
		{"signed", func(l orderLine) float64 { return l.Signed }},
		{"T sigs", func(l orderLine) float64 { return l.Quorum }},
		{"sent", func(l orderLine) float64 { return l.Sent }},
		{"applied", func(l orderLine) float64 { return l.Applied }}}
	b.WriteString("mint orders, seconds from the first Mint call (median/latest of the orders that got there)\n     ")
	byRelayer := map[int][]orderLine{}
	for _, l := range lines {
		byRelayer[l.Relayer] = append(byRelayer[l.Relayer], l)
	}
	for _, c := range columns {
		fmt.Fprintf(&b, " %16s", c.name)
	}
	b.WriteString("\n")
	for i := 1; i <= len(byRelayer); i++ {
		fmt.Fprintf(&b, "  r%-2d", i)
		for _, c := range columns {
			var v []float64
			for _, l := range byRelayer[i] {
				if x := c.of(l); x >= 0 {
					v = append(v, x)
				}
			}
			if len(v) == 0 {
				fmt.Fprintf(&b, " %16s", "-")
				continue
			}
			s := statOf(v, len(v))
			fmt.Fprintf(&b, " %16s", fmt.Sprintf("%.1f/%.1f (%d)", s.Median, s.Max, s.N))
		}
		b.WriteString("\n")
	}
	b.WriteString("\n  order r  block")
	for _, c := range columns {
		fmt.Fprintf(&b, " %13s", c.name)
	}
	b.WriteString("\n")
	for _, l := range lines {
		fmt.Fprintf(&b, "  %5s %d %6d", l.ID, l.Relayer, l.Block)
		for _, c := range columns {
			fmt.Fprintf(&b, " %13.1f", c.of(l))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// loadOrders is the time line of the run's mint orders: the chain's blocks and the relayers' moments, from startMs.
func loadOrders(ctx context.Context, e *harness.Env, startMs int64, ids []uint64) ([]orderLine, error) {
	mint, err := contractRows(ctx, e, e.Contracts.Mint)
	if err != nil {
		return nil, err
	}
	token, err := contractRows(ctx, e, e.Contracts.Token)
	if err != nil {
		return nil, err
	}
	minted, applied := appliedAt(mint, cert.Mint), appliedAt(token, cert.MintOrder)
	orders := map[string]mintOrder{}
	for _, id := range ids {
		key := strconv.FormatUint(id, 10)
		orders[key] = mintOrder{mint: minted[key].seq, applied: applied[key].ms}
	}
	sync, err := e.Credits.Node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	times := map[int64]int64{}
	blockMs := func(seq int64) (int64, error) {
		if seq > sync.LastBlock {
			return 0, nil
		}
		if ms, ok := times[seq]; ok {
			return ms, nil
		}
		b, err := e.Credits.Node.Block(ctx, seq)
		if err != nil {
			return 0, err
		}
		times[seq] = b.TimeMs
		return b.TimeMs, nil
	}
	logs := make([][]byte, len(e.Relayers))
	for i := range e.Relayers {
		logs[i] = e.RelayerLog(i)
	}
	return orderLines(logs, startMs, orders, blockMs)
}

// appliedAt is the state of the call that applied each certificate of a type.
func appliedAt(rows []credits.ContractTx, ty cert.Type) map[string]at {
	states, answers := map[credits.TxID]at{}, map[credits.TxID]string{}
	for _, t := range rows {
		if t.Kind == credits.KindState {
			states[t.ID], answers[t.StartTx] = at{t.ID.Seq, t.TimeMs}, t.Return
		}
	}
	out := map[string]at{}
	for _, t := range rows {
		for _, h := range hopsOf(t, answers[t.ID], true) {
			if s, ok := states[t.StateTx]; ok && h.kind == ty.Name() {
				if _, seen := out[h.key]; !seen {
					out[h.key] = s
				}
			}
		}
	}
	return out
}
