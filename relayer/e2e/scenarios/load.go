// The load suite (plan Task 38c): deposits whose Mint is ready together, and how long and how many calls the relayers
// take to mint them all and to apply their mint orders.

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

// loadLine is what the calls of one kind took: from the first call of the suite to the last that succeeded.
type loadLine struct {
	Seconds float64 `json:"seconds"`
	Blocks  int64   `json:"blocks"`
	// Sent and Refused count what the node answered to the relayers, refusals the chain never saw included.
	Sent    int `json:"sent"`
	Refused int `json:"refused"`
}

type loadReport struct {
	Deposits  int      `json:"deposits"`
	Mint      loadLine `json:"mint"`
	MintOrder loadLine `json:"mintOrder"`
	// Other are the relayers' other transactions of the same time.
	Other        int `json:"other"`
	OtherRefused int `json:"otherRefused"`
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
	first, mint, err := callTimes(ctx, e, e.Contracts.Mint, func(t credits.ContractTx) bool { return carries(t, cert.Mint) })
	if err != nil {
		return out, err
	}
	_, order, err := callTimes(ctx, e, e.Contracts.Token,
		func(t credits.ContractTx) bool { return carries(t, cert.MintOrder) })
	if err != nil {
		return out, err
	}
	out.Mint.Seconds, out.Mint.Blocks = float64(mint.ms-first.ms)/1000, mint.seq-first.seq
	out.MintOrder.Seconds, out.MintOrder.Blocks = float64(order.ms-first.ms)/1000, order.seq-first.seq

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
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		p := strings.Fields(lines.Text())
		if len(p) != 5 || p[0] != "flow" || !relayers[p[1]] {
			continue
		}
		sent, refused := &out.Other, &out.OtherRefused
		switch p[2] {
		case "mint":
			sent, refused = &out.Mint.Sent, &out.Mint.Refused
		case "relay:MintOrder":
			sent, refused = &out.MintOrder.Sent, &out.MintOrder.Refused
		}
		*sent++
		if p[3] != "0" {
			*refused++
		}
	}
	if out.Mint.Sent < loadDeposits || out.MintOrder.Sent < loadDeposits {
		return out, fmt.Errorf("the node's log holds %d mints and %d orders", out.Mint.Sent, out.MintOrder.Sent)
	}
	return out, lines.Err()
}

// carries reports that call t was sent with certificates of type ty, alone or in a batch.
func carries(t credits.ContractTx, ty cert.Type) bool {
	h := hopsOf(t, "", false)
	return len(h) > 0 && h[0].kind == ty.Name()
}

type at struct{ seq, ms int64 }

// callTimes are the first call of contract that match keeps and the state of the last one that succeeded.
func callTimes(ctx context.Context, e *harness.Env, contract string, match func(credits.ContractTx) bool) (first,
	last at, err error) {
	key, err := harness.Key(contract)
	if err != nil {
		return first, last, err
	}
	var rows []credits.ContractTx
	for offset := int64(0); ; offset += 100 {
		page, err := e.Credits.Node.ContractTxs(ctx, key, offset, 100)
		if err != nil {
			return first, last, err
		}
		rows = append(rows, page...)
		if len(page) < 100 {
			break
		}
	}
	states := map[credits.TxID]at{}
	for _, t := range rows {
		if t.Kind == credits.KindState {
			states[t.ID] = at{t.ID.Seq, t.TimeMs}
		}
	}
	for _, t := range rows {
		if t.Kind != credits.KindCall || !match(t) {
			continue
		}
		if first.seq == 0 || t.ID.Seq < first.seq {
			first = at{t.ID.Seq, t.TimeMs}
		}
		if s, ok := states[t.StateTx]; ok && t.Succeeded() && s.seq > last.seq {
			last = s
		}
	}
	if first.seq == 0 || last.seq == 0 {
		return first, last, fmt.Errorf("no successful call found in the history of %s", contract)
	}
	return first, last, nil
}
