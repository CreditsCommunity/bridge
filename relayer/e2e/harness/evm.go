package harness

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rpc"
)

const (
	chainID = 31337
	// anvilHistory is how far back the chain starts: the relayers ask for blocks of the hours and days before now
	anvilHistory = 4 * 24 * time.Hour
)

// Anvil is the local Polygon.
type Anvil struct {
	URL  string
	rpc  *rpc.Client
	dev  common.Address // an unlocked account with funds
	proc *Proc
}

func startAnvil(ctx context.Context, work string) (*Anvil, error) {
	port, err := anvilPort()
	if err != nil {
		return nil, err
	}
	p, err := start("", nil, filepath.Join(work, "logs", "anvil.log"), "", "anvil", "--port", fmt.Sprint(port),
		"--chain-id", fmt.Sprint(chainID), "--hardfork", "cancun", "--block-time", "1", "--silent",
		"--timestamp", fmt.Sprint(time.Now().Add(-anvilHistory).Unix()))
	if err != nil {
		return nil, err
	}
	a := &Anvil{URL: fmt.Sprintf("http://127.0.0.1:%d", port), proc: p}
	if a.rpc, err = rpc.Dial(a.URL); err != nil {
		p.Kill()
		return nil, err
	}
	err = poll(ctx, 30*time.Second, "anvil to answer", func() (bool, error) {
		var accounts []common.Address
		if err := a.rpc.CallContext(ctx, &accounts, "eth_accounts"); err != nil || len(accounts) == 0 {
			return false, nil
		}
		a.dev = accounts[0]
		return true, nil
	})
	if err == nil {
		err = a.history(ctx)
	}
	if err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

// anvilPort is E2E_ANVIL_PORT (a network that stays up has a fixed one, for tunnels), or a free port.
func anvilPort() (int, error) {
	if v := os.Getenv("E2E_ANVIL_PORT"); v != "" {
		return strconv.Atoi(v)
	}
	return freePort()
}

// advance moves the chain's clock by d and mines enough blocks for the finalized one to be of the new time.
func (a *Anvil) advance(ctx context.Context, d time.Duration) error {
	// the blocks mined are a second apart: those seconds are part of d, or the chain gains them at every jump
	const blocks = finalityLag + 1
	if err := a.call(ctx, nil, "evm_increaseTime", uint64(max(d/time.Second-blocks, 0))); err != nil {
		return err
	}
	return a.call(ctx, nil, "anvil_mine", hexutil.Uint64(blocks), hexutil.Uint64(1))
}

// history mines up to now, a block a minute, and puts the clock of the blocks that follow on time.
func (a *Anvil) history(ctx context.Context) error {
	// no block of its own meanwhile: one mined between the reading of the clock and its setting makes Anvil refuse
	if err := a.call(ctx, nil, "evm_setIntervalMining", 0); err != nil {
		return err
	}
	if err := a.catchUp(ctx); err != nil {
		return err
	}
	return a.call(ctx, nil, "evm_setIntervalMining", 1)
}

func (a *Anvil) catchUp(ctx context.Context) error {
	if err := a.call(ctx, nil, "anvil_mine", hexutil.Uint64(anvilHistory/time.Minute), hexutil.Uint64(60)); err != nil {
		return err
	}
	var latest *types.Header
	if err := a.call(ctx, &latest, "eth_getBlockByNumber", "latest", false); err != nil {
		return err
	}
	// the history may end a little before or after now; a block's time cannot be set back
	if now := uint64(time.Now().Unix()); now > latest.Time {
		if err := a.call(ctx, nil, "evm_setNextBlockTimestamp", now); err != nil {
			return err
		}
		return a.call(ctx, nil, "evm_mine")
	}
	return nil
}

// Close stops Anvil.
func (a *Anvil) Close() {
	a.rpc.Close()
	a.proc.Kill()
}

func (a *Anvil) call(ctx context.Context, result any, method string, args ...any) error {
	if err := a.rpc.CallContext(ctx, result, method, args...); err != nil {
		return fmt.Errorf("anvil: %s: %w", method, err)
	}
	return nil
}

// fund gives account 1000 POL and lets anvil sign for it.
func (a *Anvil) fund(ctx context.Context, account common.Address) error {
	if err := a.call(ctx, nil, "anvil_impersonateAccount", account); err != nil {
		return err
	}
	return a.call(ctx, nil, "anvil_setBalance", account,
		hexutil.EncodeBig(new(big.Int).Mul(big.NewInt(1000), big.NewInt(1e18))))
}

// send has anvil sign and send a transaction of an unlocked or funded account, and wants it to succeed.
func (a *Anvil) send(ctx context.Context, from common.Address, to *common.Address, data []byte,
	value *big.Int) (*types.Receipt, error) {
	tx := map[string]any{"from": from, "data": hexutil.Bytes(data)}
	if to != nil {
		tx["to"] = to
	}
	if value != nil {
		tx["value"] = (*hexutil.Big)(value)
	}
	var h common.Hash
	if err := a.call(ctx, &h, "eth_sendTransaction", tx); err != nil {
		return nil, err
	}
	var r *types.Receipt
	err := poll(ctx, time.Minute, "the receipt of "+h.Hex(), func() (bool, error) {
		if err := a.call(ctx, &r, "eth_getTransactionReceipt", h); err != nil {
			return false, err
		}
		return r != nil, nil
	})
	if err != nil {
		return nil, err
	}
	if r.Status != types.ReceiptStatusSuccessful {
		return nil, fmt.Errorf("anvil: transaction %s failed", h.Hex())
	}
	return r, nil
}

// view is a call of method that reads one value into out.
func (a *Anvil) view(ctx context.Context, contract abi.ABI, at common.Address, out any, method string, args ...any) error {
	data, err := contract.Pack(method, args...)
	if err != nil {
		return err
	}
	var raw hexutil.Bytes
	if err := a.call(ctx, &raw, "eth_call", map[string]any{"to": at, "data": hexutil.Bytes(data)}, "latest"); err != nil {
		return err
	}
	return contract.UnpackIntoInterface(out, method, raw)
}

type artifact struct {
	ABI      json.RawMessage `json:"abi"`
	Bytecode struct {
		Object         string `json:"object"`
		LinkReferences map[string]map[string][]struct {
			Start  int `json:"start"`
			Length int `json:"length"`
		} `json:"linkReferences"`
	} `json:"bytecode"`
}

// deployArtifact deploys the forge artifact <out>/<file>.sol/<name>.json, its libraries first.
func (a *Anvil) deployArtifact(ctx context.Context, out, file, name string, args ...any) (abi.ABI, common.Address,
	uint64, error) {
	var none common.Address
	fail := func(err error) (abi.ABI, common.Address, uint64, error) { return abi.ABI{}, none, 0, err }
	data, err := os.ReadFile(filepath.Join(out, file, name+".json"))
	if err != nil {
		return fail(fmt.Errorf("%w (run `forge build` in contracts/evm)", err))
	}
	var art artifact
	if err := json.Unmarshal(data, &art); err != nil {
		return fail(err)
	}
	parsed, err := abi.JSON(bytes.NewReader(art.ABI))
	if err != nil {
		return fail(err)
	}
	object := []byte(strings.TrimPrefix(art.Bytecode.Object, "0x"))
	for _, f := range sortedKeys(art.Bytecode.LinkReferences) {
		libraries := art.Bytecode.LinkReferences[f]
		for _, library := range sortedKeys(libraries) {
			_, at, _, err := a.deployArtifact(ctx, out, filepath.Base(f), library)
			if err != nil {
				return fail(err)
			}
			for _, p := range libraries[library] {
				copy(object[2*p.Start:2*(p.Start+p.Length)], hex.EncodeToString(at[:]))
			}
		}
	}
	code, err := hex.DecodeString(string(object))
	if err != nil {
		return fail(fmt.Errorf("%s: %w", name, err))
	}
	packed, err := parsed.Pack("", args...)
	if err != nil {
		return fail(fmt.Errorf("%s: constructor: %w", name, err))
	}
	r, err := a.send(ctx, a.dev, nil, append(code, packed...), nil)
	if err != nil {
		return fail(fmt.Errorf("%s: %w", name, err))
	}
	return parsed, r.ContractAddress, r.BlockNumber.Uint64(), nil
}

func sortedKeys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// WarpPolygon moves Anvil's clock forward.
func (e *Env) WarpPolygon(ctx context.Context, d time.Duration) error {
	if err := e.Anvil.call(ctx, nil, "evm_increaseTime", uint64(d.Seconds())); err != nil {
		return err
	}
	return e.Anvil.call(ctx, nil, "evm_mine")
}

// ReorgPolygon replaces Anvil's newest depth blocks with empty ones.
func (e *Env) ReorgPolygon(ctx context.Context, depth uint64) error {
	if depth == 0 {
		return errors.New("a reorg of no block")
	}
	return e.Anvil.call(ctx, nil, "anvil_reorg", depth, []any{})
}
