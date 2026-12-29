// What the stress suites need beside the other suites: many users at once, processes that freeze, Polygon sources that go
// away, and what the relayers use of the machine.

package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/e2e/rpcproxy"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Crowd lets the harness have several transactions of one wallet in flight. Only while none is.
func (e *Env) Crowd(inFlight int) error {
	return e.Credits.Node.SetWallet(credits.WalletOptions{MaxInFlight: inFlight})
}

// Deposited is a deposit as the vault's event has it.
type Deposited struct {
	ID     uint64
	Amount uint64
	Block  uint64
	Tx     common.Hash
}

// DepositMany is DepositUSDC for users that deposit at the same time: the id is the event's, not the next one read before.
func (e *Env) DepositMany(ctx context.Context, user PolygonUser, amount uint64, creditsTo [32]byte,
	maxCsPrice uint64) (d Deposited, err error) {
	if err := e.Anvil.fund(ctx, user.Address); err != nil {
		return d, err
	}
	n := new(big.Int).SetUint64(amount)
	for _, c := range []struct {
		method string
		args   []any
	}{{"mint", []any{user.Address, n}}, {"approve", []any{e.Vault, n}}} {
		data, err := e.usdcABI.Pack(c.method, c.args...)
		if err != nil {
			return d, err
		}
		if _, err := e.Anvil.send(ctx, user.Address, &e.USDC, data, nil); err != nil {
			return d, fmt.Errorf("%s: %w", c.method, err)
		}
	}
	// the fee is the vault's of now: nothing here knows its amount
	var fee *big.Int
	if err := e.Anvil.view(ctx, e.vaultABI, e.Vault, &fee, "currentGasFee"); err != nil {
		return d, err
	}
	data, err := e.vaultABI.Pack("deposit", n, creditsTo, maxCsPrice)
	if err != nil {
		return d, err
	}
	r, err := e.Anvil.send(ctx, user.Address, &e.Vault, data, fee)
	if err != nil {
		return d, fmt.Errorf("deposit: %w", err)
	}
	return depositOf(r, e.Vault, e.vaultABI.Events["Deposit"].ID)
}

// depositOf is the vault's Deposit of a receipt.
func depositOf(r *types.Receipt, vault common.Address, topic common.Hash) (Deposited, error) {
	for _, l := range r.Logs {
		if l.Address == vault && len(l.Topics) == 3 && l.Topics[0] == topic && len(l.Data) >= 32 {
			return Deposited{ID: l.Topics[1].Big().Uint64(), Amount: new(big.Int).SetBytes(l.Data[:32]).Uint64(),
				Block: r.BlockNumber.Uint64(), Tx: r.TxHash}, nil
		}
	}
	return Deposited{}, errors.New("no Deposit in the receipt")
}

// FreezeNode stops the harness node's process without ending it: its API answers nobody and no block is made until
// ThawNode.
func (e *Env) FreezeNode() { e.freeze(e.node, syscall.SIGSTOP) }

// ThawNode ends FreezeNode.
func (e *Env) ThawNode() { e.freeze(e.node, syscall.SIGCONT) }

func (e *Env) freeze(p *Proc, sig syscall.Signal) {
	if p != nil && p.Running() {
		p.signal(sig)
	}
}

// Sources makes the Polygon sources named answer nothing but errors, and the others honest.
func (e *Env) Sources(down ...int) {
	for _, p := range e.Proxies {
		p.ClearFaults()
	}
	for _, i := range down {
		e.Proxies[i].SetFault(rpcproxy.Down{})
	}
}

// Usage is what a relayer's process uses.
type Usage struct {
	RSSKB int64   `json:"rssKb"`
	CPUs  float64 `json:"cpuSeconds"`
	Files int     `json:"storeKb"`
}

// Usage reads the memory and the processor time of relayer i, and the size of its store. ok is false when it is not
// running.
func (e *Env) Usage(ctx context.Context, i int) (u Usage, ok bool) {
	p := e.Relayers[i]
	if p == nil || !p.Running() {
		return u, false
	}
	out, err := run(ctx, "", nil, nil, "pgrep", "-f", "-x", pattern(p.argv))
	if err != nil {
		return u, false
	}
	pid := string(bytes.TrimSpace(bytes.Split(out, []byte("\n"))[0]))
	statm, err := os.ReadFile("/proc/" + pid + "/statm")
	if err != nil {
		return u, false
	}
	stat, err := os.ReadFile("/proc/" + pid + "/stat")
	if err != nil {
		return u, false
	}
	u, err = usageOf(string(statm), string(stat))
	if err != nil {
		return u, false
	}
	f := e.founders[i]
	if out, err := run(ctx, f.user, nil, nil, "du", "-sk", f.dir+"/db"); err == nil {
		if fields := strings.Fields(string(out)); len(fields) > 0 {
			u.Files, _ = strconv.Atoi(fields[0])
		}
	}
	return u, true
}

// usageOf parses /proc/PID/statm (pages of 4 KiB) and /proc/PID/stat (ticks of 10 ms).
func usageOf(statm, stat string) (u Usage, err error) {
	m := strings.Fields(statm)
	// the command, in parentheses, may hold blanks
	s := strings.Fields(stat[strings.LastIndex(stat, ")")+1:])
	if len(m) < 2 || len(s) < 13 {
		return u, errors.New("/proc: short")
	}
	pages, err1 := strconv.ParseInt(m[1], 10, 64)
	user, err2 := strconv.ParseInt(s[11], 10, 64)
	sys, err3 := strconv.ParseInt(s[12], 10, 64)
	return Usage{RSSKB: pages * 4, CPUs: float64(user+sys) / 100}, errors.Join(err1, err2, err3)
}

// VaultPOL is what the vault holds in wei.
func (e *Env) VaultPOL(ctx context.Context) (*big.Int, error) { return e.pol(ctx, e.Vault) }

// SubmitterPOL is what relayer i's submitter holds in wei.
func (e *Env) SubmitterPOL(ctx context.Context, i int) (*big.Int, error) {
	return e.pol(ctx, e.founders[i].submitter)
}

func (e *Env) pol(ctx context.Context, a common.Address) (*big.Int, error) {
	var text string
	if err := e.Anvil.call(ctx, &text, "eth_getBalance", a, "latest"); err != nil {
		return nil, err
	}
	n, ok := new(big.Int).SetString(strings.TrimPrefix(text, "0x"), 16)
	if !ok {
		return nil, fmt.Errorf("balance %q", text)
	}
	return n, nil
}

// TransferCsUSDC sends amount csUSDC of from to to.
func (e *Env) TransferCsUSDC(ctx context.Context, from Wallet, to Wallet, amount units.CsUSDC) error {
	return e.Call(ctx, from, e.Contracts.Token, "transfer", credits.VString(to.B58()), credits.VDecimal(amount.String()))
}

// Rows is the whole history of a contract, newest first. A row added while it is read may come twice.
func (e *Env) Rows(ctx context.Context, contract string) (rows []credits.ContractTx, err error) {
	key, err := Key(contract)
	if err != nil {
		return nil, err
	}
	seen := map[credits.TxID]bool{}
	for offset := int64(0); ; offset += 100 {
		page, err := e.Credits.Node.ContractTxs(ctx, key, offset, 100)
		if err != nil {
			return nil, err
		}
		for _, t := range page {
			if !seen[t.ID] {
				seen[t.ID] = true
				rows = append(rows, t)
			}
		}
		if len(page) < 100 {
			return rows, nil
		}
	}
}

// StartAfter starts relayer i again without faults, giving what it left behind a moment to go.
func (e *Env) StartAfter(ctx context.Context, i int, wait time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
	}
	return e.StartRelayer(i, "", "")
}
