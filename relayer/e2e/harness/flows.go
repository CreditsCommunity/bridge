package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/signer/core/apitypes"

	"github.com/CreditsCommunity/bridge/relayer/e2e/rpcproxy"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// Call is a signed call of from to method of the contract at address.
func (e *Env) Call(ctx context.Context, from Wallet, address, method string, params ...*general.Variant) error {
	to, err := Key(address)
	if err != nil {
		return err
	}
	_, err = e.Credits.send(ctx, from, method, func(id uint64) (*api.Transaction, error) {
		return credits.NewCall(from, id, to, method, params, maxFee, time.Now())
	})
	return err
}

// Live moves the test bridge on by total in jumps of step. After each it waits until every running relayer has run a
// whole cycle, and then for settle of real time: a jump in the middle of one leaves its watchdog comparing the two chains at different times, and a
// relayer that never gets through one signs nothing of the hours it passes.
func (e *Env) Live(ctx context.Context, total, step, settle time.Duration) error {
	e.log("living %s in jumps of %s", total, step)
	for total >= time.Second {
		d := min(step, total)
		if err := e.Jump(ctx, d); err != nil {
			return err
		}
		total -= d
		if err := e.cycled(ctx, cycledWait); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(settle):
		}
	}
	return nil
}

// cycledWait is how long Live waits for the relayers' cycles after a jump.
const cycledWait = 2 * time.Minute

// cycled waits, at most limit, until each running relayer has ended a second cycle of after now. One that does not
// is logged and left: what the scenario waits for says whether it mattered. All are asked at the same time: a relayer
// answers its status between two cycles, and one after the other the limit left most of them unasked. The limit ends
// the answer that is waited for too.
func (e *Env) cycled(ctx context.Context, limit time.Duration) error {
	since := e.Now().UnixMilli()
	e.log("waiting for the relayers to run a cycle")
	round, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	done := make([]bool, len(e.Relayers))
	took := make([]string, len(e.Relayers)) // how long each status took: the limit hides it from the length of a jump
	var wg sync.WaitGroup
	for i, p := range e.Relayers {
		if p == nil {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			took[i] = fmt.Sprintf("r%d", i+1)
			for first := int64(0); p.Running() && !done[i]; {
				var status control.Status
				asked := time.Now()
				out, err := e.Ctl(round, i, "status")
				if round.Err() != nil {
					took[i] += fmt.Sprintf(" >%.0fs", time.Since(asked).Seconds())
					return
				}
				took[i] += fmt.Sprintf(" %.0fs", time.Since(asked).Seconds())
				if err == nil {
					err = json.Unmarshal(out, &status)
				}
				switch {
				case err != nil || status.LastCycleMs < since:
				case first == 0:
					first = status.LastCycleMs
				case status.LastCycleMs != first:
					done[i] = true
					return
				}
				select {
				case <-round.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}()
	}
	wg.Wait()
	n := 0
	for i, p := range e.Relayers {
		if p != nil && !p.Running() {
			return fmt.Errorf("relayer %d exited: %v (see logs/r%d.log)", i+1, p.err, i+1)
		}
		if done[i] {
			n++
		}
	}
	e.log("%d of %d relayers ran two cycles; each status took: %s", n, len(e.Relayers), strings.Join(took, ", "))
	return ctx.Err()
}

// certFiles are the certificates published in dir; open.json, beside them, holds the signatures of many.
func certFiles(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	return slices.DeleteFunc(files, func(path string) bool { return filepath.Base(path) == "open.json" }), err
}

// Published lists, by type and key, the certificates the relayers have published.
func (e *Env) Published() (map[cert.Type]map[string]cert.Fact, error) {
	out := map[cert.Type]map[string]cert.Fact{}
	for i, f := range e.founders {
		for t := cert.SignerSet; t <= cert.MintOrder; t++ {
			files, err := certFiles(filepath.Join(f.dir, "public", "31337", e.Contracts.Registry, "certs", t.Name()))
			if err != nil {
				return nil, fmt.Errorf("relayer %d: %w", i+1, err)
			}
			for _, path := range files {
				key := strings.TrimSuffix(filepath.Base(path), ".json")
				if _, seen := out[t][key]; seen {
					continue
				}
				fact, err := readFact(t, path)
				if err != nil {
					return nil, fmt.Errorf("relayer %d: %s: %w", i+1, path, err)
				}
				if out[t] == nil {
					out[t] = map[string]cert.Fact{}
				}
				out[t][key] = fact
			}
		}
	}
	return out, nil
}

// Signed is, for each relayer, the keys of each type it has published a signature of.
func (e *Env) Signed() ([]map[cert.Type][]string, error) {
	var out []map[cert.Type][]string
	for i, f := range e.founders {
		mine := map[cert.Type][]string{}
		for t := cert.SignerSet; t <= cert.MintOrder; t++ {
			files, err := certFiles(filepath.Join(f.dir, "public", "31337", e.Contracts.Registry, "certs", t.Name()))
			if err != nil {
				return nil, fmt.Errorf("relayer %d: %w", i+1, err)
			}
			for _, path := range files {
				mine[t] = append(mine[t], strings.TrimSuffix(filepath.Base(path), ".json"))
			}
		}
		out = append(out, mine)
	}
	return out, nil
}

// readFact is the certificate of a published file.
func readFact(t cert.Type, path string) (cert.Fact, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return cert.Fact{}, err
	}
	var file publish.CertFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return cert.Fact{}, err
	}
	return cert.Parse(t, file.Fields, file.Payload)
}

// CtlSigned runs `relayer ctl` against relayer i for an operation that the relayer's Polygon wallet signs: it takes
// the typed data the first run writes, signs it with the test wallet and runs it again with the signature.
func (e *Env) CtlSigned(ctx context.Context, i int, args ...string) ([]byte, error) {
	f := e.founders[i]
	path := filepath.Join(f.dir, "control", "typed-data.json")
	first, err := e.Ctl(ctx, i, append(slices.Clone(args), "--typed-data-out", path)...)
	if err == nil {
		return first, fmt.Errorf("%s asked for no signature: %s", strings.Join(args, " "), first)
	}
	raw, rerr := run(ctx, f.user, nil, nil, "cat", path)
	if rerr != nil {
		return nil, fmt.Errorf("%w; %w", err, rerr)
	}
	var typed apitypes.TypedData
	if err := json.Unmarshal(raw, &typed); err != nil {
		return nil, err
	}
	digest, _, err := apitypes.TypedDataAndHash(typed)
	if err != nil {
		return nil, err
	}
	sig, err := crypto.Sign(digest, f.wallet)
	if err != nil {
		return nil, err
	}
	sig[64] += 27
	return e.Ctl(ctx, i, append(slices.Clone(args), "--wallet-sig", hexutil.Encode(sig))...)
}

// NewSignerKey makes a new signing key of relayer i, in its key directory, and returns its file.
func (e *Env) NewSignerKey(ctx context.Context, i int) (string, error) {
	path := filepath.Join(e.founders[i].dir, "keys", "signer2.key")
	// keygen refuses while the relayer runs
	if err := e.StopRelayer(i); err != nil {
		return "", err
	}
	_, err := e.Relayer(ctx, i, "keygen", "-out", path)
	if err != nil {
		return "", err
	}
	return path, e.StartRelayer(i, "", "")
}

// UseSignerKey restarts relayer i with the signing key of the file.
func (e *Env) UseSignerKey(i int, path string) error {
	if err := e.StopRelayer(i); err != nil {
		return err
	}
	f := e.founders[i]
	raw, err := os.ReadFile(f.conf)
	if err != nil {
		return err
	}
	old := filepath.Join(f.dir, "keys", "signer.key")
	if err := os.WriteFile(f.conf, []byte(strings.ReplaceAll(string(raw), old, path)), 0o644); err != nil {
		return err
	}
	return e.StartRelayer(i, "", "")
}

// ClaimPayments sets claim_payments of every relayer and restarts those that run. Off, a withdrawal is claimed only
// by who sends the claim itself, as the claim page does.
func (e *Env) ClaimPayments(on bool) error {
	const off = "claim_payments = false\n"
	for i := range e.Relayers {
		f := e.founders[i]
		raw, err := os.ReadFile(f.conf)
		if err != nil {
			return err
		}
		text := strings.ReplaceAll(string(raw), off, "")
		if !on {
			text = strings.Replace(text, "[polygon]\n", "[polygon]\n"+off, 1)
		}
		if err := os.WriteFile(f.conf, []byte(text), 0o644); err != nil {
			return err
		}
		if p := e.Relayers[i]; p != nil && p.Running() {
			if err := e.StopRelayer(i); err != nil {
				return err
			}
			if err := e.StartRelayer(i, "", ""); err != nil {
				return err
			}
		}
	}
	return nil
}

// VaultNonce is the vault's signer set nonce.
func (e *Env) VaultNonce(ctx context.Context) (uint64, error) {
	var n uint64
	err := e.Anvil.view(ctx, e.vaultABI, e.Vault, &n, "signerNonce")
	return n, err
}

// VaultSigners is the vault's signer set.
func (e *Env) VaultSigners(ctx context.Context) ([]common.Address, error) {
	var out []common.Address
	err := e.Anvil.view(ctx, e.vaultABI, e.Vault, &out, "signers")
	return out, err
}

// VaultUserUsdc is what the vault holds for users, in USDC units.
func (e *Env) VaultUserUsdc(ctx context.Context) (*big.Int, error) {
	n := new(big.Int)
	err := e.Anvil.view(ctx, e.vaultABI, e.Vault, &n, "userUsdc")
	return n, err
}

// Refunds counts the gas the vault has paid back to the relayers' submitters.
func (e *Env) Refunds(ctx context.Context) (int, error) {
	event, ok := e.vaultABI.Events["Refunded"]
	if !ok {
		return 0, errors.New("the vault's ABI has no Refunded")
	}
	var logs []types.Log
	if err := e.Anvil.call(ctx, &logs, "eth_getLogs", map[string]any{"address": e.Vault, "fromBlock": "0x0",
		"topics": []common.Hash{event.ID}}); err != nil {
		return 0, err
	}
	n := 0
	for _, l := range logs {
		values := map[string]any{}
		if err := event.Inputs.NonIndexed().UnpackIntoMap(values, l.Data); err != nil {
			return 0, err
		}
		paid, _ := values["ok"].(bool)
		if paid && len(l.Topics) > 1 && slices.ContainsFunc(e.founders, func(f *founder) bool {
			return f.submitter == common.BytesToAddress(l.Topics[1].Bytes())
		}) {
			n++
		}
	}
	return n, nil
}

// WriteAs writes data to a file of relayer i's directory as its own user, and returns the path.
func (e *Env) WriteAs(ctx context.Context, i int, name string, data []byte) (string, error) {
	f := e.founders[i]
	path := filepath.Join(f.dir, "control", name)
	if _, err := run(ctx, f.user, nil, data, "tee", path); err != nil {
		return "", err
	}
	return path, nil
}

// NextDepositID is the id the vault gives its next deposit.
func (e *Env) NextDepositID(ctx context.Context) (uint64, error) {
	var n uint64
	err := e.Anvil.view(ctx, e.vaultABI, e.Vault, &n, "nextDepositId")
	return n, err
}

// Unfinalized holds the finalized block of both sources where it is now and marks the chain: what is sent after is in
// blocks that are not final. replace takes those blocks away; final lets the finalized block follow again.
func (e *Env) Unfinalized(ctx context.Context) (replace func() error, final func(), err error) {
	var latest hexutil.Uint64
	if err := e.Anvil.call(ctx, &latest, "eth_blockNumber"); err != nil {
		return nil, nil, err
	}
	at := uint64(latest) - min(uint64(latest), finalityLag)
	for _, p := range e.Proxies {
		p.SetFault(rpcproxy.HoldFinalized{At: at})
	}
	final = func() {
		for _, p := range e.Proxies {
			p.ClearFaults()
		}
	}
	var snapshot string
	if err := e.Anvil.call(ctx, &snapshot, "evm_snapshot"); err != nil {
		final()
		return nil, nil, err
	}
	replace = func() error {
		var done bool
		if err := e.Anvil.call(ctx, &done, "evm_revert", snapshot); err != nil || !done {
			return fmt.Errorf("evm_revert: %t %w", done, err)
		}
		return nil
	}
	return replace, final, nil
}

// VaultPaused is whether the vault is paused, at the latest block.
func (e *Env) VaultPaused(ctx context.Context) (bool, error) {
	var paused bool
	err := e.Anvil.view(ctx, e.vaultABI, e.Vault, &paused, "paused")
	return paused, err
}

// Logf writes a line of the harness' log.
func (e *Env) Logf(format string, a ...any) { e.log(format, a...) }

// Posts counts the posts of relayer i that Registry took.
func (e *Env) Posts(ctx context.Context, i int) (int, error) {
	return e.takenCalls(ctx, e.Contracts.Registry, "post", i)
}

// Pauses counts the pauses of relayer i that Token took.
func (e *Env) Pauses(ctx context.Context, i int) (int, error) {
	return e.takenCalls(ctx, e.Contracts.Token, "pause", i)
}

// takenCalls counts the calls of method that contract took from relayer i.
func (e *Env) takenCalls(ctx context.Context, contract, method string, i int) (int, error) {
	target, err := Key(contract)
	if err != nil {
		return 0, err
	}
	// pages overlap: a call's outcome is read from the page that holds its state row too
	const page, step = 100, 50
	taken := map[credits.TxID]bool{}
	for offset := int64(0); ; offset += step {
		rows, err := e.Credits.Node.ContractTxs(ctx, target, offset, page)
		if err != nil {
			return 0, err
		}
		takenBy(rows, method, e.NodeWallet(i), taken)
		if len(rows) < page {
			return len(taken), nil
		}
	}
}

// BootstrapRows counts the founders whose own BootstrapConditions row Registry took: the type is never published, so
// its call is the proof. In the harness each founder's relayer signs and sends its row; on a network the harness writes
// them.
func (e *Env) BootstrapRows(ctx context.Context) (int, error) {
	n := 0
	for i := range e.founders {
		took, err := e.takenCalls(ctx, e.Contracts.Registry, "relay:"+cert.BootstrapConditions.Name(), i)
		if err != nil {
			return 0, err
		}
		n += min(took, 1)
	}
	return n, nil
}

// takenBy adds to taken the calls of method in rows that the contract took from wallet. "relay:T" is a relay of the
// type T.
func takenBy(rows []credits.ContractTx, method string, wallet [32]byte, taken map[credits.TxID]bool) {
	for _, r := range rows {
		name := r.Method
		if name == "relay" && len(r.Params) > 0 && r.Params[0].VString != nil && strings.Contains(method, ":") {
			name += ":" + *r.Params[0].VString
		}
		if name == method && r.Source == wallet && r.Succeeded() {
			taken[r.ID] = true
		}
	}
}
