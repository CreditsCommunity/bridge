// The smoke suite: after the setup (to the genesis), one deposit minted with its conversion, one withdrawal recorded and
// claimed, and the history the loops read.
package scenarios

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	cs = units.CS(1_000_000)
	// a deposit of 100 USDC with Mint's initial parameters: bridge fee 0.5 % (at least 0.05) = 0.5, conversion budget
	// 2 % of 99.5 = 1.99, so 100 - 0.5 - 1.99 is credited (the swap fee is taken out of the budget)
	deposit    = 100_000_000
	credited   = units.CsUSDC(97_510_000)
	burnAmount = "40"
	burnPaid   = 39_800_000 // less the bridge fee of 0.5 %
)

func smoke(e *harness.Env) []Scenario {
	user, seller := harness.TestWallet("user"), harness.TestWallet("seller")
	polygon, recipient := harness.TestUser("depositor"), harness.TestUser("recipient")
	return []Scenario{
		{"genesis", func(ctx context.Context) (string, error) {
			state, err := e.RegistryState(ctx)
			if err != nil || state != "Normal" {
				return "", fmt.Errorf("Registry is in %q, not Normal: %v", state, err)
			}
			g, _, err := e.Ten.Registry.Genesis(ctx)
			if err != nil || e.Network() {
				return fmt.Sprintf("Registry is Normal; the ten hold the genesis %x", g), err
			}
			rows, err := e.BootstrapRows(ctx)
			if err != nil || rows != len(e.Relayers) {
				return "", fmt.Errorf("Registry took the BootstrapConditions of %d of %d founders: %v", rows,
					len(e.Relayers), err)
			}
			return fmt.Sprintf("Registry is Normal; the ten hold the genesis %x; each of the %d founders' relayers sent "+
				"its own BootstrapConditions and Registry took it", g, rows), nil
		}},
		{"ctl", func(ctx context.Context) (string, error) { return operator(ctx, e) }},
		{"deposit-and-conversion", func(ctx context.Context) (string, error) {
			// The seller's CS is what the conversion buys. The user starts with none, as a newcomer: the relayers deliver
			// what the conversion bought (deliverCs), and it pays the fee of the burn.
			if err := e.Credits.Transfer(ctx, e.Master, seller.Public(), 600*cs); err != nil {
				return "", err
			}
			if err := e.Ask(ctx, seller, 500*cs, harness.ConservativePrice); err != nil {
				return "", err
			}
			return depositDelivered(ctx, e, polygon, user)
		}},
		{"deposit-to-a-wallet-with-cs", func(ctx context.Context) (string, error) {
			// the user holds CS now: what the second conversion buys is delivered all the same
			return depositDelivered(ctx, e, polygon, user)
		}},
		{"withdrawal", func(ctx context.Context) (string, error) {
			id, err := e.BurnForEvm(ctx, user, burnAmount, recipient.Address)
			if err != nil {
				return "", err
			}
			if err := e.WaitRecorded(ctx, id); err != nil {
				return "", err
			}
			outcome, err := e.ClaimViaPage(ctx, 0, id, polygon)
			if err != nil {
				return "", err
			}
			if outcome != "paid" {
				return "", fmt.Errorf("the claim of withdrawal %d was %q, not paid", id, outcome)
			}
			if err := e.WaitPaid(ctx, id); err != nil {
				return "", err
			}
			got, err := e.USDCBalance(ctx, recipient.Address)
			if err != nil || got != burnPaid {
				return "", fmt.Errorf("the recipient holds %d units of USDC, want %d: %v", got, burnPaid, err)
			}
			return fmt.Sprintf("withdrawal %d recorded in Custody, claimed with the page and paid: %d units", id, got), nil
		}},
		{"history", func(ctx context.Context) (string, error) { return history(ctx, e) }},
		{"relayers", func(ctx context.Context) (string, error) { return relayersWell(ctx, e) }},
	}
}

// depositDelivered deposits for user and waits until the csUSDC are credited and the CS of the conversion are in its
// wallet, with nothing left to collect.
func depositDelivered(ctx context.Context, e *harness.Env, polygon harness.PolygonUser,
	user harness.Wallet) (string, error) {
	held, err := e.Ten.Token.BalanceOf(ctx, user.Public())
	if err != nil {
		return "", err
	}
	before, err := e.Credits.Node.Balance(ctx, user.Public())
	if err != nil {
		return "", err
	}
	// made with the deposit page's code, as a person makes it
	id, err := e.DepositViaPage(ctx, polygon, deposit, user.Public(), 30_000)
	if err != nil {
		return "", err
	}
	if err := e.WaitMinted(ctx, id); err != nil {
		return "", err
	}
	want := held + credited
	err = e.Wait(ctx, 5*time.Minute, "the mint order to credit the user", func() (bool, error) {
		b, err := e.Ten.Token.BalanceOf(ctx, user.Public())
		if err == nil && b != held && b != want {
			return false, fmt.Errorf("the user holds %s csUSDC, want %s", b, want)
		}
		return b == want, err
	})
	if err != nil {
		return "", err
	}
	var bought units.CS
	err = e.Wait(ctx, 8*time.Minute, "the CS of the conversion to reach the user", func() (bool, error) {
		bought, err = delivered(ctx, e, user.Public(), before)
		return bought > 0, err
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("deposit %d made with the page and minted; %s csUSDC credited; %s CS bought by the conversion and delivered", id,
		credited, bought), nil
}

// delivered is how much more than before the wallet holds, once Exchange has nothing for it to collect.
func delivered(ctx context.Context, e *harness.Env, wallet [32]byte, before units.CS) (units.CS, error) {
	claim, err := e.Ten.Exchange.CsClaimable(ctx, wallet)
	if err != nil || claim > 0 {
		return 0, err
	}
	after, err := e.Credits.Node.Balance(ctx, wallet)
	return max(0, after-before), err
}

// operator asks the first relayer, through its control socket, for its status and for what is pending.
func operator(ctx context.Context, e *harness.Env) (string, error) {
	out, err := e.Ctl(ctx, 0, "status")
	if err != nil {
		return "", err
	}
	var status control.Status
	if err := json.Unmarshal(out, &status); err != nil {
		return "", fmt.Errorf("ctl status printed %q: %w", out, err)
	}
	if status.Relayer == nil || status.Relayer.Status != "Active" {
		return "", fmt.Errorf("ctl status shows no Active relayer: %s", out)
	}
	if out, err = e.Ctl(ctx, 0, "pending"); err != nil {
		return "", err
	}
	var pending control.Pending
	if err := json.Unmarshal(out, &pending); err != nil {
		return "", fmt.Errorf("ctl pending printed %q: %w", out, err)
	}
	return fmt.Sprintf("status: relayer %d is Active, watchdog %s; pending: %d certificates", status.Relayer.ID,
		status.Watchdog, len(pending.Certificates)), nil
}

// kinds are the argument forms of a call as the history gives them.
func kinds(t credits.ContractTx) string {
	var out []string
	for _, p := range t.Params {
		switch {
		case p == nil:
			out = append(out, "nil")
		case p.VString != nil:
			out = append(out, "String")
		case p.VLong != nil:
			out = append(out, "long")
		case p.VBigDecimal != nil:
			out = append(out, "BigDecimal")
		default:
			out = append(out, "other")
		}
	}
	return strings.Join(out, ",")
}

// forms are those the loops read (conflicts.go, mintorder.go, rewards_history.go).
var forms = map[string]string{
	"relay":           "String,String,String,String",
	"mint":            "long,String,BigDecimal,BigDecimal,String,String",
	"reportMintSigs":  "long,String,BigDecimal,BigDecimal,String,String",
	"closeAccounting": "",
	// the calls of several certificates (spec 5.4)
	"relayMany":  "String,String",
	"mintMany":   "String",
	"reportMany": "String",
}

// history reads the calls of the ten contracts as the loops do, and checks the forms of the arguments the loops parse
// and that no row is unreadable.
func history(ctx context.Context, e *harness.Env) (string, error) {
	c := e.Contracts
	seen := map[string]int{}
	returns := map[string]bool{}
	for name, address := range map[string]string{"Registry": c.Registry, "Token": c.Token, "Mint": c.Mint,
		"Custody": c.Custody, "Bonds": c.Bonds, "Exchange": c.Exchange, "Attest": c.Attest, "Tally": c.Tally,
		"Rewards": c.Rewards, "Gov": c.Gov} {
		key, err := harness.Key(address)
		if err != nil {
			return "", err
		}
		methods := map[credits.TxID]string{}
		var rows []credits.ContractTx
		for offset := int64(0); ; offset += 100 {
			page, err := e.Credits.Node.ContractTxs(ctx, key, offset, 100)
			if err != nil {
				return "", fmt.Errorf("history of %s: %w", name, err)
			}
			rows = append(rows, page...)
			if len(page) < 100 {
				break
			}
		}
		for _, t := range rows {
			if t.Malformed {
				return "", fmt.Errorf("%s: a row the relayer cannot read: %+v", name, t.ID)
			}
			if t.Kind != credits.KindCall {
				continue
			}
			methods[t.ID] = t.Method
			want, checked := forms[t.Method]
			if checked && t.Succeeded() {
				if got := kinds(t); got != want && t.Method != "closeAccounting" {
					return "", fmt.Errorf("%s.%s has arguments (%s), the loops read (%s)", name, t.Method, got, want)
				}
				seen[name+"."+t.Method]++
			}
		}
		for _, t := range rows {
			if t.Kind == credits.KindState && t.Success && t.Return != "" {
				if m := methods[t.StartTx]; m == "relay" || m == "reportMintSigs" {
					returns[m+"="+t.Return] = true
				}
			}
		}
	}
	for _, need := range []string{"Mint.mint", "Custody.relay", "Token.relay"} {
		if seen[need] == 0 {
			return "", fmt.Errorf("no successful %s in the history: %v", need, seen)
		}
	}
	if len(returns) == 0 {
		return "", errors.New("no returnValue of a relay in any state row")
	}
	var calls, answers []string
	for k, n := range seen {
		calls = append(calls, fmt.Sprintf("%s=%d", k, n))
	}
	for k := range returns {
		answers = append(answers, k)
	}
	slices.Sort(calls)
	slices.Sort(answers)
	return fmt.Sprintf("calls %s; returnValue %s", strings.Join(calls, " "), strings.Join(answers, " ")), nil
}

// relayersWell checks what the relayers say of themselves: the watchdog passes, and no step panicked.
func relayersWell(ctx context.Context, e *harness.Env) (string, error) {
	var out []string
	for i := range e.Relayers {
		text, err := relayerWell(ctx, e, i)
		if err != nil {
			return "", err
		}
		out = append(out, text)
	}
	return strings.Join(out, "; "), nil
}

func relayerWell(ctx context.Context, e *harness.Env, i int) (string, error) {
	client := e.HTTPClient()
	url := fmt.Sprintf("https://%s/31337/%s/status.json", e.ListenAddress(i), e.Contracts.Registry)
	var s publish.Status
	var last error
	err := e.Wait(ctx, 2*time.Minute, fmt.Sprintf("a good status of relayer %d", i+1), func() (bool, error) {
		req, err := client.Get(url)
		if err != nil {
			return false, err
		}
		defer req.Body.Close()
		if err := json.NewDecoder(req.Body).Decode(&s); err != nil {
			return false, err
		}
		last = fmt.Errorf("watchdog %s, alarms %v", s.Watchdog, s.Alarms)
		return s.Watchdog == "ok" && s.Phase == "", last
	})
	if err != nil {
		return "", err
	}
	panics, errorsSeen, err := logFindings(filepath.Join(e.Work, "logs", fmt.Sprintf("r%d.log", i+1)))
	if err != nil {
		return "", err
	}
	if panics != "" {
		return "", fmt.Errorf("relayer %d panicked: %s", i+1, panics)
	}
	return fmt.Sprintf("r%d: watchdog ok, alarms now %v, ERROR lines seen %v", i+1, s.Alarms, errorsSeen), nil
}

// logFindings is the first panic of a relayer's log and how often each ERROR message is in it.
func logFindings(path string) (panics string, errorsSeen map[string]int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	errorsSeen = map[string]int{}
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		line := lines.Text()
		if panics == "" && (strings.HasPrefix(line, "panic:") || strings.Contains(line, "step-panic") ||
			strings.Contains(line, "runtime error")) {
			panics = line
		}
		var l struct{ Level, Msg, Step string }
		if json.Unmarshal([]byte(line), &l) == nil && l.Level == "ERROR" {
			errorsSeen[strings.TrimSpace(l.Msg+" "+l.Step)]++
		}
	}
	return panics, errorsSeen, lines.Err()
}
