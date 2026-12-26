// The figures of a load run: for each hop of deposits, withdrawals and purchases how long it took from one start, the
// calls by method and the certificates they carried, what the relayers paid, and the machine's load beside them.

package scenarios

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// hopStat is how long a hop took, in seconds from the start of each item. Missing items never got there.
type hopStat struct {
	N       int     `json:"n"`
	Missing int     `json:"missing"`
	Median  float64 `json:"median"`
	P90     float64 `json:"p90"`
	Max     float64 `json:"max"`
}

// statOf is the hop of the items that got there, of `of` items.
func statOf(took []float64, of int) hopStat {
	s := hopStat{N: len(took), Missing: of - len(took)}
	if s.N == 0 {
		return s
	}
	t := slices.Clone(took)
	slices.Sort(t)
	at := func(q float64) float64 { return t[min(int(q*float64(len(t))), len(t)-1)] }
	s.Median, s.P90, s.Max = at(0.5), at(0.9), t[len(t)-1]
	return s
}

// hopRows are the histories of the four contracts a user's money goes through.
type hopRows struct {
	mint, token, custody, exchange []credits.ContractTx
	exchangeKey                    [32]byte
}

// item is a deposit, a burn or a purchase: its id (the deposit's, the withdrawal's, the credit's), when its chain
// starts and the wallet that gets CS.
type item struct {
	id      uint64
	startMs int64
	wallet  [32]byte
}

type hopItems struct{ deposits, burns, purchases []item }

// hopNames are the hops in the order of their chains.
var hopNames = []string{"deposit.minted", "deposit.credited", "deposit.csDelivered", "withdrawal.recorded",
	"purchase.inExchange", "purchase.settled", "purchase.csDelivered"}

// settledAt is, for each credit, when the last debit that names it was applied in Token.
func settledAt(token []credits.ContractTx) map[string]int64 {
	states := map[credits.TxID]int64{}
	for _, t := range token {
		if t.Kind == credits.KindState {
			states[t.ID] = t.TimeMs
		}
	}
	out := map[string]int64{}
	for _, t := range token {
		if !t.Succeeded() || t.Method != "relay" || len(t.Params) < 3 || t.Params[0] == nil || t.Params[0].VString == nil ||
			*t.Params[0].VString != cert.ExchangeDebits.Name() || t.Params[2] == nil || t.Params[2].VString == nil {
			continue
		}
		// the payload is rows debit:credit:kind:wallet:amount
		for _, row := range strings.Split(*t.Params[2].VString, ",") {
			if f := strings.Split(row, ":"); len(f) == 5 {
				out[f[1]] = max(out[f[1]], states[t.StateTx])
			}
		}
	}
	return out
}

// hopReport is every hop of the items, each from the item's own start.
func hopReport(rows hopRows, items hopItems) (map[string]hopStat, error) {
	at := map[string]map[string]int64{}
	for _, list := range [][]credits.ContractTx{rows.mint, rows.token, rows.custody, rows.exchange} {
		got, err := landed(list)
		if err != nil {
			return nil, err
		}
		for kind, keys := range got {
			at[kind] = keys
		}
	}
	certified := func(kind string) func(item) (int64, bool) {
		return func(i item) (int64, bool) {
			ms, ok := at[kind][strconv.FormatUint(i.id, 10)]
			return ms, ok
		}
	}
	// CS leaves Exchange as a transfer of the contract to the wallet
	delivered := func(i item) (first int64, ok bool) {
		for _, t := range rows.exchange {
			if t.Kind == credits.KindTransfer && t.Source == rows.exchangeKey && t.Target == i.wallet &&
				t.TimeMs >= i.startMs && (!ok || t.TimeMs < first) {
				first, ok = t.TimeMs, true
			}
		}
		return first, ok
	}
	settled := settledAt(rows.token)
	out := map[string]hopStat{}
	for _, h := range []struct {
		name  string
		items []item
		at    func(item) (int64, bool)
	}{
		{"deposit.minted", items.deposits, certified("Mint")},
		{"deposit.credited", items.deposits, certified("MintOrder")},
		{"deposit.csDelivered", items.deposits, delivered},
		{"withdrawal.recorded", items.burns, certified("Burn")},
		{"purchase.inExchange", items.purchases, certified("ExchangeCredit")},
		{"purchase.settled", items.purchases, func(i item) (int64, bool) {
			ms, ok := settled[strconv.FormatUint(i.id, 10)]
			return ms, ok
		}},
		{"purchase.csDelivered", items.purchases, delivered},
	} {
		if len(h.items) == 0 {
			continue
		}
		var took []float64
		for _, i := range h.items {
			if ms, ok := h.at(i); ok {
				took = append(took, float64(ms-i.startMs)/1000)
			}
		}
		out[h.name] = statOf(took, len(h.items))
	}
	return out, nil
}

// callCount are the relayers' calls of one method, a batch counted once. Sent and Refused are what the node answered
// (refused: not status 0, a call that failed on the chain included); OnChain, FailedOnChain and Certificates are of
// the calls in the contracts' histories, which were paid.
type callCount struct {
	Sent          int `json:"sent"`
	Refused       int `json:"refused"`
	OnChain       int `json:"onChain"`
	FailedOnChain int `json:"failedOnChain"`
	Certificates  int `json:"certificates"`
}

// callReport counts the relayers' calls: log is the part of the node's log of the run, rows the histories of which the
// calls of members from sinceMs on count.
func callReport(log io.Reader, relayers map[string]bool, rows []credits.ContractTx, members map[[32]byte]bool,
	sinceMs int64) (map[string]callCount, error) {
	out := map[string]callCount{}
	lines := bufio.NewScanner(log)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		p := strings.Fields(lines.Text())
		if len(p) != 5 || p[0] != "flow" || !relayers[p[1]] {
			continue
		}
		c := out[p[2]]
		c.Sent++
		if p[3] != "0" {
			c.Refused++
		}
		out[p[2]] = c
	}
	for _, t := range rows {
		if t.Kind != credits.KindCall || !members[t.Source] || t.TimeMs < sinceMs {
			continue
		}
		method := t.Method
		if (method == "relay" || method == "relayMany") && len(t.Params) > 0 && t.Params[0] != nil &&
			t.Params[0].VString != nil {
			method += ":" + *t.Params[0].VString
		}
		c := out[method]
		c.OnChain++
		if t.State == credits.StateFailed {
			c.FailedOnChain++
		}
		// the target only tells Mint's methods from others of the name: there are none
		c.Certificates += len(contracts.CallEntries(cert.TargetMint, t, ""))
		out[method] = c
	}
	return out, lines.Err()
}

// writeCalls adds the relayers' calls of the histories to logs/calls.tsv: block, place, time, method, state, caller.
func writeCalls(e *harness.Env, rows []credits.ContractTx, members map[[32]byte]bool, sinceMs int64) error {
	f, err := os.OpenFile(filepath.Join(e.Work, "logs", "calls.tsv"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	for _, t := range rows {
		if t.Kind == credits.KindCall && members[t.Source] && t.TimeMs >= sinceMs {
			if _, err := fmt.Fprintf(f, "%d\t%d\t%d\t%s\t%d\t%s\n", t.ID.Seq, t.ID.Index, t.TimeMs, t.Method, t.State,
				base58.Encode(t.Source[:])); err != nil {
				return errors.Join(err, f.Close())
			}
		}
	}
	return f.Close()
}

// runFigures are the figures of one wave of a load run.
type runFigures struct {
	// Start names the instant each hop is measured from.
	Start      string                 `json:"start"`
	Relayers   int                    `json:"relayers"`
	SubmitTurn string                 `json:"submitTurn"`
	Readers    string                 `json:"readers"`
	Hops       map[string]hopStat     `json:"hops"`
	Calls      map[string]callCount   `json:"calls"`
	SpentCS    string                 `json:"relayersSpentCs"`
	Machine    harness.MachineSummary `json:"machine"`
	Cycles     harness.Cycles         `json:"cycles"`
}

// window is the part of a run that figures are of.
type window struct {
	name, start string
	// from is by the chains' clock, which a soak moves ahead; began by the machine's, for its load
	from, began time.Time
	logFrom     int64
	paidBefore  units.CS
}

const (
	startCold = "the relayers' start, every deposit already final"
	startOwn  = "the moment the user's own request was sealed (deposit on Polygon, burn or purchase on Credits)"
)

// relayerCS is what the relayers' node wallets hold together.
func relayerCS(ctx context.Context, e *harness.Env) (sum units.CS, err error) {
	for i := range e.Relayers {
		b, err := e.Credits.Node.Balance(ctx, e.NodeWallet(i))
		if err != nil {
			return 0, err
		}
		sum += b
	}
	return sum, nil
}

func nodeLog(e *harness.Env) string { return filepath.Join(e.Work, "logs", "node.log") }

// openWindow notes where the log and the relayers' wallets stand; from is set by the caller when the clock starts.
func openWindow(ctx context.Context, e *harness.Env, name string) (window, error) {
	w := window{name: name, start: startOwn, from: e.Now(), began: time.Now()}
	// the private network has no log of the harness node: its calls are counted on the chain only
	if info, err := os.Stat(nodeLog(e)); err == nil {
		w.logFrom = info.Size()
	}
	var err error
	w.paidBefore, err = relayerCS(ctx, e)
	return w, err
}

// figures reads the histories and the logs of the window and writes their summary.
func figures(ctx context.Context, e *harness.Env, w window, items hopItems) (runFigures, error) {
	out := runFigures{Start: w.start, Relayers: len(e.Relayers), SubmitTurn: e.SubmitTurn(), Readers: e.Readers()}
	var rows hopRows
	var all []credits.ContractTx
	var other []credits.ContractTx
	c := e.Contracts
	for _, x := range []struct {
		address string
		into    *[]credits.ContractTx
	}{{c.Mint, &rows.mint}, {c.Token, &rows.token}, {c.Custody, &rows.custody}, {c.Exchange, &rows.exchange},
		{c.Registry, &other}, {c.Bonds, &other}, {c.Attest, &other}, {c.Tally, &other}, {c.Rewards, &other},
		{c.Gov, &other}} {
		list, err := e.Rows(ctx, x.address)
		if err != nil {
			return out, err
		}
		*x.into, all = list, append(all, list...)
	}
	var err error
	if rows.exchangeKey, err = harness.Key(e.Contracts.Exchange); err != nil {
		return out, err
	}
	if out.Hops, err = hopReport(rows, items); err != nil {
		return out, err
	}
	relayers, members := map[string]bool{}, map[[32]byte]bool{}
	for i := range e.Relayers {
		key := e.NodeWallet(i)
		members[key], relayers[base58.Encode(key[:])] = true, true
	}
	var log io.Reader = strings.NewReader("")
	if f, err := os.Open(nodeLog(e)); err == nil {
		defer f.Close()
		if _, err := f.Seek(w.logFrom, io.SeekStart); err != nil {
			return out, err
		}
		log = f
	}
	if out.Calls, err = callReport(log, relayers, all, members, w.from.UnixMilli()); err != nil {
		return out, err
	}
	if err := writeCalls(e, all, members, w.from.UnixMilli()); err != nil {
		return out, err
	}
	paid, err := relayerCS(ctx, e)
	if err != nil {
		return out, err
	}
	out.SpentCS = (w.paidBefore - paid).String()
	out.Machine, out.Cycles = e.Figures(w.began, time.Now())
	e.Summarise(w.name + "\n" + out.String())
	return out, nil
}

func (f runFigures) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d relayers, submit_turn %s, %s\nseconds from %s\n", f.Relayers, f.SubmitTurn, f.Readers, f.Start)
	fmt.Fprintf(&b, "  %-22s %5s %7s %7s %7s %7s\n", "hop", "n", "missing", "median", "p90", "slowest")
	for _, name := range hopNames {
		if s, ok := f.Hops[name]; ok {
			fmt.Fprintf(&b, "  %-22s %5d %7d %7.1f %7.1f %7.1f\n", name, s.N, s.Missing, s.Median, s.P90, s.Max)
		}
	}
	fmt.Fprintf(&b, "  %-28s %6s %7s %7s %6s %6s %9s\n", "calls of the relayers", "sent", "refused", "onChain",
		"failed", "certs", "certs/call")
	methods := make([]string, 0, len(f.Calls))
	for m := range f.Calls {
		methods = append(methods, m)
	}
	slices.Sort(methods)
	for _, m := range methods {
		c := f.Calls[m]
		each := 0.0
		if c.OnChain > 0 {
			each = float64(c.Certificates) / float64(c.OnChain)
		}
		fmt.Fprintf(&b, "  %-28s %6d %7d %7d %6d %6d %9.2f\n", m, c.Sent, c.Refused, c.OnChain, c.FailedOnChain,
			c.Certificates, each)
	}
	fmt.Fprintf(&b, "the relayers spent %s CS\n%s%s", f.SpentCS, f.Machine, f.Cycles)
	return b.String()
}
