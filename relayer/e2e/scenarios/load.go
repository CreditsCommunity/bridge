// The load suite (plan Task 38c): deposits whose Mint is ready together, and how long and how many calls the relayers
// take to mint them all, to apply their mint orders and to convert them.

package scenarios

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// loadDeposits is how many deposits are ready together.
const loadDeposits = 20

// loadLine is what the certificates of one type took: from the first Mint call of the suite to the last call that
// applied one of the type.
type loadLine struct {
	Seconds float64 `json:"seconds"`
	Blocks  int64   `json:"blocks"`
	// Certificates are those applied, alone or in a batch.
	Certificates int `json:"certificates"`
	loadSent
}

// loadSent counts the transactions, as the node answered them to the relayers, refusals the chain never saw included.
type loadSent struct {
	Sent    int `json:"sent"`
	Refused int `json:"refused"`
}

type loadReport struct {
	Deposits       int      `json:"deposits"`
	Mint           loadLine `json:"mint"`
	MintOrder      loadLine `json:"mintOrder"`
	ExchangeCredit loadLine `json:"exchangeCredit"`
	// Other are the relayers' other transactions of the same time.
	Other        int `json:"other"`
	OtherRefused int `json:"otherRefused"`
	// Calls is the time line of the run: every call to Mint, Token and Exchange from the first Mint call on.
	Calls []string `json:"calls"`
	// Orders is each mint order on each relayer (orders.go).
	Orders []orderLine `json:"orders"`
	// Run are the hops, the calls, the CS spent and the machine's load (measure.go).
	Run runFigures `json:"run"`
}

func load(e *harness.Env) []Scenario {
	return []Scenario{
		{"genesis", func(ctx context.Context) (string, error) {
			state, err := e.RegistryState(ctx)
			if err != nil || state != "Normal" {
				return "", fmt.Errorf("Registry is in %q, not Normal: %v", state, err)
			}
			return "Registry is Normal", nil
		}},
		{"load", func(ctx context.Context) (string, error) { return mintLoad(ctx, e) }},
	}
}

func mintLoad(ctx context.Context, e *harness.Env) (string, error) {
	seller := harness.TestWallet("seller")
	polygon := harness.TestUser("depositor")
	// the conversions of the deposits buy from this offer
	if err := e.Credits.Transfer(ctx, e.Master, seller.Public(), 5000*cs); err != nil {
		return "", err
	}
	if err := e.Ask(ctx, seller, 4000*cs, harness.ConservativePrice); err != nil {
		return "", err
	}
	// the deposits are made while no relayer runs, so that they are seen together
	if err := e.StopAll(); err != nil {
		return "", err
	}
	logPath := filepath.Join(e.Work, "logs", "node.log")
	info, err := os.Stat(logPath)
	if err != nil {
		return "", err
	}
	var ids []uint64
	users := make([]harness.Wallet, loadDeposits)
	for i := range users {
		users[i] = harness.TestWallet("load user " + strconv.Itoa(i))
		id, err := e.DepositUSDC(ctx, polygon, deposit, users[i].Public(), 30_000)
		if err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	if err := e.WaitFinalized(ctx); err != nil {
		return "", err
	}
	// the relayers say each second where their time went (internal/meter, the faults build)
	if err := os.Setenv("E2E_METER", "1"); err != nil {
		return "", err
	}
	wave, err := openWindow(ctx, e, fmt.Sprintf("== load: %d deposits", loadDeposits))
	if err != nil {
		return "", err
	}
	wave.start = startCold
	if err := e.StartAll(); err != nil {
		return "", err
	}
	err = e.Wait(ctx, 15*time.Minute, "every deposit to be minted and its order applied", func() (bool, error) {
		window, err := e.Ten.Token.OrdersApplied(ctx)
		return err == nil && window.MintedBelow > ids[len(ids)-1], err
	})
	if err != nil {
		return "", err
	}
	// the calls sent last by the slower relayers are answered
	select {
	case <-time.After(30 * time.Second):
	case <-ctx.Done():
		return "", ctx.Err()
	}
	report, err := measure(ctx, e, logPath, info.Size())
	if err != nil {
		return "", err
	}
	var items hopItems
	for i, id := range ids {
		items.deposits = append(items.deposits, item{id: id, startMs: wave.from.UnixMilli(), wallet: users[i].Public()})
	}
	if report.Run, err = figures(ctx, e, wave, items); err != nil {
		return "", err
	}
	rows, err := contractRows(ctx, e, e.Contracts.Mint)
	if err != nil {
		return "", err
	}
	if report.Orders, err = loadOrders(ctx, e, loadTimes(rows, cert.Mint).first.ms, ids); err != nil {
		return "", err
	}
	e.Summarise(orderTable(report.Orders))
	data, err := json.Marshal(report)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(e.Work, "load.json"), append(data, '\n'), 0o644); err != nil {
		return "", err
	}
	return string(data), nil
}

// measure reads the chain for the times and the node's log for the calls.
func measure(ctx context.Context, e *harness.Env, logPath string, from int64) (loadReport, error) {
	out := loadReport{Deposits: loadDeposits}
	relayers := map[string]bool{}
	for i := range e.Relayers {
		w := e.NodeWallet(i)
		relayers[base58.Encode(w[:])] = true
	}
	f, err := os.Open(logPath)
	if err != nil {
		return out, err
	}
	defer f.Close()
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return out, err
	}
	calls, other, err := loadCalls(f, relayers)
	if err != nil {
		return out, err
	}
	out.Other, out.OtherRefused = other.Sent, other.Refused
	// every time is from the first Mint call
	var start at
	for _, line := range []struct {
		ty       cert.Type
		contract string
		into     *loadLine
	}{
		{cert.Mint, e.Contracts.Mint, &out.Mint},
		{cert.MintOrder, e.Contracts.Token, &out.MintOrder},
		{cert.ExchangeCredit, e.Contracts.Exchange, &out.ExchangeCredit},
	} {
		rows, err := contractRows(ctx, e, line.contract)
		if err != nil {
			return out, err
		}
		times := loadTimes(rows, line.ty)
		if line.ty == cert.Mint {
			start = times.first
		}
		*line.into = loadLine{loadSent: calls[line.ty.Name()]}
		out.Calls = append(out.Calls, timeline(rows, start)...)
		// the conversions are not waited for: there may be none yet
		if times.certificates > 0 {
			line.into.Seconds, line.into.Blocks = float64(times.last.ms-start.ms)/1000, times.last.seq-start.seq
			line.into.Certificates = times.certificates
		}
	}
	if out.Mint.Certificates < loadDeposits || out.MintOrder.Certificates < loadDeposits {
		return out, fmt.Errorf("%d mints and %d orders were applied", out.Mint.Certificates, out.MintOrder.Certificates)
	}
	return out, nil
}

// timeline tells each call of a contract's history from the start on: the block and second it was made and took
// effect, counted from the start, who sent it, and how many certificates it carried and applied.
func timeline(rows []credits.ContractTx, start at) []string {
	states := map[credits.TxID]credits.ContractTx{}
	for _, t := range rows {
		if t.Kind == credits.KindState {
			states[t.ID] = t
		}
	}
	var out []string
	for _, t := range rows {
		if t.Kind != credits.KindCall || t.ID.Seq < start.seq {
			continue
		}
		line := fmt.Sprintf("block %d %.1fs %s %s", t.ID.Seq-start.seq, float64(t.TimeMs-start.ms)/1000,
			base58.Encode(t.Source[:])[:4], t.Method)
		if state, ok := states[t.StateTx]; ok {
			carried, applied := hopsOf(t, "", false), hopsOf(t, state.Return, true)
			kind := ""
			if len(carried) > 0 {
				kind = " " + carried[0].kind
			}
			line += fmt.Sprintf("%s %d applied %d, state at block %d %.1fs", kind, len(carried), len(applied),
				state.ID.Seq-start.seq, float64(state.TimeMs-start.ms)/1000)
		}
		out = append(out, line)
	}
	return out
}

// loadCalls counts the relayers' transactions in the node's log, by the certificate type they carried: a batch is one.
// Those that carried none, witness reports among them, are other.
func loadCalls(log io.Reader, relayers map[string]bool) (map[string]loadSent, loadSent, error) {
	out, other := map[string]loadSent{}, loadSent{}
	lines := bufio.NewScanner(log)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		p := strings.Fields(lines.Text())
		if len(p) != 5 || p[0] != "flow" || !relayers[p[1]] {
			continue
		}
		method, kind, _ := strings.Cut(p[2], ":")
		switch method {
		case "mint", "mintMany":
			kind = cert.Mint.Name()
		case "relay", "relayMany":
			if kind != cert.MintOrder.Name() && kind != cert.ExchangeCredit.Name() {
				kind = ""
			}
		default:
			kind = ""
		}
		c := other
		if kind != "" {
			c = out[kind]
		}
		c.Sent++
		if p[3] != "0" {
			c.Refused++
		}
		if kind != "" {
			out[kind] = c
		} else {
			other = c
		}
	}
	return out, other, lines.Err()
}

type at struct{ seq, ms int64 }

// times are the first call that carried a certificate of a type, whatever became of it, the state of the last one that
// applied one, and how many were applied.
type times struct {
	first, last  at
	certificates int
}

// loadTimes reads them from a contract's history, a batch's entries by their answers (contracts.AppliedEntries).
func loadTimes(rows []credits.ContractTx, ty cert.Type) (out times) {
	states, answers := map[credits.TxID]at{}, map[credits.TxID]string{}
	for _, t := range rows {
		if t.Kind == credits.KindState {
			states[t.ID], answers[t.StartTx] = at{t.ID.Seq, t.TimeMs}, t.Return
		}
	}
	applied := map[string]bool{}
	for _, t := range rows {
		if t.Kind != credits.KindCall {
			continue
		}
		if h := hopsOf(t, "", false); len(h) > 0 && h[0].kind == ty.Name() {
			if out.first.seq == 0 || t.ID.Seq < out.first.seq {
				out.first = at{t.ID.Seq, t.TimeMs}
			}
		}
		for _, h := range hopsOf(t, answers[t.ID], true) {
			if h.kind != ty.Name() {
				continue
			}
			applied[h.key] = true
			if s, ok := states[t.StateTx]; ok && s.seq > out.last.seq {
				out.last = s
			}
		}
	}
	out.certificates = len(applied)
	return out
}

// contractRows is the whole history of a contract.
func contractRows(ctx context.Context, e *harness.Env, contract string) ([]credits.ContractTx, error) {
	key, err := harness.Key(contract)
	if err != nil {
		return nil, err
	}
	var rows []credits.ContractTx
	for offset := int64(0); ; offset += 100 {
		page, err := e.Credits.Node.ContractTxs(ctx, key, offset, 100)
		if err != nil {
			return nil, err
		}
		rows = append(rows, page...)
		if len(page) < 100 {
			return rows, nil
		}
	}
}
