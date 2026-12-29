//go:build anvil

package evm

// The relayer against the real UsdcVault on a local Anvil. It needs anvil and forge on PATH and the vault built
// (`forge build` in contracts/evm). Every key is a fixed test seed; nothing leaves the machine.
// ANVIL_REQUIRE=1 makes a missing tool a failure; TRACE_UPDATE=1 rewrites testdata/trace.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
)

const (
	anvilChain  = 31337
	evmContract = "../../../contracts/evm"
	usdcUnit    = 1_000_000
)

type anvil struct {
	t     *testing.T
	ctx   context.Context
	rpc   *rpc.Client
	urls  []string
	dev   common.Address // an unlocked account of anvil
	usdc  common.Address
	vault common.Address
	mock  abi.ABI
}

func startAnvil(t *testing.T) *anvil {
	t.Helper()
	for _, tool := range []string{"anvil", "forge"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("ANVIL_REQUIRE") == "1" {
				t.Fatalf("%s not on PATH", tool)
			}
			t.Skipf("%s not on PATH", tool)
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := fmt.Sprint(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	cmd := exec.Command("anvil", "--port", port, "--chain-id", fmt.Sprint(anvilChain), "--silent",
		"--hardfork", "cancun", "--slots-in-an-epoch", "1") // finalized is latest - 2
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	a := &anvil{t: t, ctx: ctx, urls: []string{"http://127.0.0.1:" + port, "http://localhost:" + port}}
	if a.rpc, err = rpc.Dial(a.urls[0]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.rpc.Close)
	for i := 0; ; i++ {
		var accounts []common.Address
		if err = a.rpc.CallContext(ctx, &accounts, "eth_accounts"); err == nil && len(accounts) > 0 {
			a.dev = accounts[0]
			return a
		}
		if i == 200 {
			t.Fatalf("anvil does not answer: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (a *anvil) do(result any, method string, args ...any) {
	a.t.Helper()
	if err := a.rpc.CallContext(a.ctx, result, method, args...); err != nil {
		a.t.Fatalf("%s: %v", method, err)
	}
}

// mine adds n blocks, so that what was sent becomes finalized.
func (a *anvil) mine(n int) {
	a.t.Helper()
	for range n {
		a.do(nil, "evm_mine")
	}
}

func (a *anvil) warp(seconds uint64) {
	a.t.Helper()
	a.do(nil, "evm_increaseTime", seconds)
	a.mine(1)
}

func (a *anvil) now() uint64 {
	a.t.Helper()
	var head types.Header
	a.do(&head, "eth_getBlockByNumber", "latest", false)
	return head.Time
}

func (a *anvil) receipt(h common.Hash) *types.Receipt {
	a.t.Helper()
	for range 200 {
		var r *types.Receipt
		a.do(&r, "eth_getTransactionReceipt", h)
		if r != nil {
			return r
		}
		time.Sleep(50 * time.Millisecond)
	}
	a.t.Fatalf("no receipt of %s", h)
	return nil
}

// send has anvil sign for an unlocked or impersonated account. A gas of 0 is estimated.
func (a *anvil) send(from common.Address, to *common.Address, data []byte, value *big.Int, gas uint64) *types.Receipt {
	a.t.Helper()
	tx := map[string]any{"from": from, "data": hexutil.Bytes(data)}
	if to != nil {
		tx["to"] = to
	}
	if value != nil {
		tx["value"] = (*hexutil.Big)(value)
	}
	if gas != 0 {
		tx["gas"] = hexutil.Uint64(gas)
	}
	var h common.Hash
	a.do(&h, "eth_sendTransaction", tx)
	return a.receipt(h)
}

func (a *anvil) ok(r *types.Receipt) *types.Receipt {
	a.t.Helper()
	if r.Status != types.ReceiptStatusSuccessful {
		a.t.Fatalf("transaction %s failed", r.TxHash)
	}
	return r
}

// revert is the name of the vault error a call reverts with, "" when it does not.
func (a *anvil) revert(from common.Address, data []byte, value *big.Int) string {
	a.t.Helper()
	tx := map[string]any{"from": from, "to": a.vault, "data": hexutil.Bytes(data)}
	if value != nil {
		tx["value"] = (*hexutil.Big)(value)
	}
	err := a.rpc.CallContext(a.ctx, new(hexutil.Bytes), "eth_call", tx, "latest")
	if err == nil {
		return ""
	}
	var de rpc.DataError
	if !errors.As(err, &de) {
		a.t.Fatal(err)
	}
	s, _ := de.ErrorData().(string)
	raw, _ := hexutil.Decode(s)
	for name, e := range vaultABI.Errors {
		if len(raw) >= 4 && bytes.Equal(raw[:4], e.ID[:4]) {
			return name
		}
	}
	a.t.Fatalf("revert without a vault error: %v", err)
	return ""
}

// impersonate gives account POL and lets anvil sign for it.
func (a *anvil) impersonate(account common.Address) {
	a.t.Helper()
	a.do(nil, "anvil_impersonateAccount", account)
	a.fund(account)
}

func (a *anvil) fund(account common.Address) {
	a.t.Helper()
	a.do(nil, "anvil_setBalance", account, hexutil.EncodeBig(new(big.Int).Mul(big.NewInt(1000), big.NewInt(1e18))))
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

// deployArtifact puts the contract of the forge artifact at path on anvil, its libraries (in out, as
// <file>/<name>.json) first, and returns its ABI and address.
func (a *anvil) deployArtifact(out, path string, args ...any) (abi.ABI, common.Address) {
	a.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		a.t.Fatalf("%v (run `forge build` in contracts/evm)", err)
	}
	var art artifact
	if err := json.Unmarshal(data, &art); err != nil {
		a.t.Fatal(err)
	}
	parsed, err := abi.JSON(bytes.NewReader(art.ABI))
	if err != nil {
		a.t.Fatal(err)
	}
	object := []byte(strings.TrimPrefix(art.Bytecode.Object, "0x"))
	// in a fixed order, so that the addresses are the same in every run
	for _, file := range sortedKeys(art.Bytecode.LinkReferences) {
		libraries := art.Bytecode.LinkReferences[file]
		for _, name := range sortedKeys(libraries) {
			places := libraries[name]
			_, at := a.deployArtifact(out, filepath.Join(out, filepath.Base(file), name+".json"))
			for _, p := range places {
				copy(object[2*p.Start:2*(p.Start+p.Length)], hex.EncodeToString(at[:]))
			}
		}
	}
	code, err := hex.DecodeString(string(object))
	if err != nil {
		a.t.Fatalf("%s: %v", path, err)
	}
	packed, err := parsed.Pack("", args...)
	if err != nil {
		a.t.Fatal(err)
	}
	return parsed, a.ok(a.send(a.dev, nil, append(code, packed...), nil, 0)).ContractAddress
}

func sortedKeys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// signer is a relayer of the tests: a signing key from a fixed seed, its node wallet and Polygon wallet.
type signer struct {
	key        *ecdsa.PrivateKey
	address    common.Address
	nodeWallet [32]byte
	evmWallet  common.Address
}

func testSigners(t *testing.T, n int) []signer {
	t.Helper()
	out := make([]signer, n)
	for i := range out {
		seed := func(s string) []byte { return crypto.Keccak256([]byte(fmt.Sprintf("bridge-anvil-%s-%d", s, i))) }
		key, err := crypto.ToECDSA(seed("signer"))
		if err != nil {
			t.Fatal(err)
		}
		out[i] = signer{key, crypto.PubkeyToAddress(key.PublicKey), [32]byte(seed("node")),
			common.BytesToAddress(seed("wallet"))}
	}
	return out
}

func sortSigners(s []signer) []signer {
	s = slices.Clone(s)
	slices.SortFunc(s, func(a, b signer) int { return bytes.Compare(a.address[:], b.address[:]) })
	return s
}

// signAs is the signatures of m for the vault at verifying, sorted by signer.
func signAs(t *testing.T, verifying common.Address, m eip712.Message, by ...signer) [][65]byte {
	t.Helper()
	digest := eip712.Digest(eip712.VaultDomain(big.NewInt(anvilChain), verifying), m)
	var out [][65]byte
	for _, s := range sortSigners(by) {
		sig, err := crypto.Sign(digest[:], s.key)
		if err != nil {
			t.Fatal(err)
		}
		sig[64] += 27
		out = append(out, [65]byte(sig))
	}
	return out
}

func sigBytes(sigs [][65]byte) [][]byte {
	out := make([][]byte, len(sigs))
	for i := range sigs {
		out[i] = sigs[i][:]
	}
	return out
}

type founder struct {
	Signer     common.Address
	NodeWallet [32]byte
	EvmWallet  common.Address
}

// deploy puts a MockUsdc and a vault with these founders on anvil, caps 10,000 and 2,000 USDC.
func (a *anvil) deploy(founders []signer) {
	a.t.Helper()
	const out = evmContract + "/out"
	a.mock, a.usdc = a.deployArtifact(out, out+"/MockUsdc.sol/MockUsdc.json")
	var list []founder
	for _, s := range sortSigners(founders) {
		list = append(list, founder{s.address, s.nodeWallet, s.evmWallet})
	}
	_, a.vault = a.deployArtifact(out, out+"/UsdcVault.sol/UsdcVault.json", a.usdc, list,
		big.NewInt(10_000*usdcUnit), big.NewInt(2_000*usdcUnit), [32]byte(crypto.Keccak256([]byte("credits contract"))))
}

func (a *anvil) pack(parsed abi.ABI, method string, args ...any) []byte {
	a.t.Helper()
	data, err := parsed.Pack(method, args...)
	if err != nil {
		a.t.Fatal(err)
	}
	return data
}

// mintUsdc gives to n USDC; approve lets the vault take them from dev.
func (a *anvil) mintUsdc(to common.Address, n int64) {
	a.t.Helper()
	a.ok(a.send(a.dev, &a.usdc, a.pack(a.mock, "mint", to, big.NewInt(n*usdcUnit)), nil, 0))
}

var gasFee = big.NewInt(1e17) // the vault's initial gasFee, 0.1 POL

func (a *anvil) depositCall(amount, maxCsPrice uint64) []byte {
	return a.pack(vaultABI, "deposit", new(big.Int).SetUint64(amount*usdcUnit),
		[32]byte(crypto.Keccak256([]byte("credits wallet"))), maxCsPrice)
}

func (a *anvil) deposit(amount uint64) *types.Receipt {
	a.t.Helper()
	a.mintUsdc(a.dev, int64(amount))
	a.ok(a.send(a.dev, &a.usdc, a.pack(a.mock, "approve", a.vault, new(big.Int).SetUint64(amount*usdcUnit)), nil, 0))
	return a.ok(a.send(a.dev, &a.vault, a.depositCall(amount, usdcUnit), gasFee, 0))
}

func (a *anvil) balanceOf(account common.Address) uint64 {
	a.t.Helper()
	var out hexutil.Bytes
	a.do(&out, "eth_call", map[string]any{"to": a.usdc, "data": hexutil.Bytes(a.pack(a.mock, "balanceOf", account))}, "latest")
	return new(big.Int).SetBytes(out).Uint64()
}

func (a *anvil) sources() []Source {
	a.t.Helper()
	var out []Source
	for _, u := range a.urls {
		s, err := DialSource(u)
		if err != nil {
			a.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func (a *anvil) submitter(sources []Source) Submitter {
	a.t.Helper()
	path := filepath.Join(a.t.TempDir(), "submitter.key")
	seed := crypto.Keccak256([]byte("bridge-anvil-submitter"))
	if err := os.WriteFile(path, []byte(hex.EncodeToString(seed)), 0o600); err != nil {
		a.t.Fatal(err)
	}
	key, err := keys.LoadECKey(path)
	if err != nil {
		a.t.Fatal(err)
	}
	s, err := NewSubmitter(sources, anvilChain, a.vault, key)
	if err != nil {
		a.t.Fatal(err)
	}
	a.fund(s.Address())
	a.mine(3)
	return s
}

func TestVaultRoundTripOnAnvil(t *testing.T) {
	a := startAnvil(t)
	keys4 := testSigners(t, 4)
	founders, newcomer := keys4[:3], keys4[3]
	a.deploy(founders)
	sources := a.sources()
	multi, err := NewMulti(sources)
	if err != nil {
		t.Fatal(err)
	}
	reader := NewVaultReader(multi, a.vault)
	finalized := func() uint64 {
		t.Helper()
		a.mine(3)
		h, err := multi.CommonFinalized(a.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return h.Number.Uint64()
	}

	// a deposit, read through two URLs
	paid := a.deposit(500)
	deposits, err := multi.Deposits(a.ctx, a.vault, 0, finalized(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(deposits) != 1 || deposits[0].ID != 0 || deposits[0].From != a.dev ||
		deposits[0].Amount.Uint64() != 500*usdcUnit || deposits[0].MaxCsPrice.Uint64() != usdcUnit ||
		deposits[0].CreditsTo != [32]byte(crypto.Keccak256([]byte("credits wallet"))) || deposits[0].TxHash != paid.TxHash {
		t.Fatalf("deposits %+v", deposits)
	}

	// C-1: a price above 10^12 is refused
	a.mintUsdc(a.dev, 100)
	a.ok(a.send(a.dev, &a.usdc, a.pack(a.mock, "approve", a.vault, big.NewInt(100*usdcUnit)), nil, 0))
	if got := a.revert(a.dev, a.depositCall(100, 1_000_000_000_001), gasFee); got != "MaxPriceTooHigh" {
		t.Fatalf("price above the maximum: %q", got)
	}
	if got := a.revert(a.dev, a.depositCall(100, 1_000_000_000_000), gasFee); got != "" {
		t.Fatalf("price at the maximum: %q", got)
	}
	if r := a.send(a.dev, &a.vault, a.depositCall(100, 1_000_000_000_001), gasFee, 500_000); r.Status != 0 {
		t.Fatal("the deposit above the maximum price was mined")
	}

	sub := a.submitter(sources)
	submit := func(kind string, m eip712.Message, sigs [][65]byte) *types.Receipt {
		t.Helper()
		a.mine(3) // the submitter signs from the finalized nonce
		h, err := sub.Submit(a.ctx, SignedUpdate{Kind: kind, Message: m, Sigs: sigs})
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		return a.ok(a.receipt(h))
	}

	// a claim signed by 2 of 3 keys is paid
	to := common.HexToAddress("0x0000000000000000000000000000000000000b0b")
	claim := eip712.Claim{WithdrawalID: 7, To: to, Amount: big.NewInt(100 * usdcUnit)}
	claimSigs := signAs(t, a.vault, claim, founders[0], founders[1])
	sent := submit("claim", claim, claimSigs)
	if got := a.balanceOf(to); got != 100*usdcUnit {
		t.Fatalf("claim paid %d", got)
	}
	events, err := reader.ClaimEvents(a.ctx, sent.BlockNumber.Uint64(), finalized())
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Claim == nil || !equalClaims(*events[0].Claim, claim) ||
		!slices.Equal(events[0].Sigs, claimSigs) || events[0].Undecoded {
		t.Fatalf("claim events %+v", events)
	}

	// updateSigners: one signature below the majority reverts, the majority is applied
	set := eip712.SignerSet{Nonce: 1}
	for _, s := range sortSigners(keys4) {
		set.Signers = append(set.Signers, s.address)
		set.NodeWallets = append(set.NodeWallets, s.nodeWallet)
		set.EvmWallets = append(set.EvmWallets, s.evmWallet)
	}
	short := signAs(t, a.vault, set, founders[0])
	if got := a.revert(sub.Address(), a.pack(vaultABI, "updateSigners", set, sigBytes(short)), nil); got != "NotEnoughSignatures" {
		t.Fatalf("one signature of 3: %q", got)
	}
	if _, err := sub.Submit(a.ctx, SignedUpdate{Kind: "signerset", Message: set, Sigs: short}); !errors.Is(err, ErrBadUpdate) {
		t.Fatalf("one signature of 3: %v", err)
	}
	submit("signerset", set, signAs(t, a.vault, set, founders[0], founders[1]))
	nonce, signers, err := reader.Signers(a.ctx, finalized())
	if err != nil || nonce != 1 || len(signers) != 4 || !slices.Contains(signers, newcomer.address) {
		t.Fatalf("signers %d %v %v", nonce, signers, err)
	}

	// a Cap decrease, refunded to the registered submitter
	a.impersonate(founders[0].evmWallet)
	a.ok(a.send(founders[0].evmWallet, &a.vault, a.pack(vaultABI, "setSubmitter", sub.Address()), nil, 0))
	capDown := eip712.Cap{Nonce: 1, Cap: big.NewInt(9_000 * usdcUnit), DailyCap: big.NewInt(1_800 * usdcUnit)}
	balance := func() *big.Int {
		t.Helper()
		var b hexutil.Big
		a.do(&b, "eth_getBalance", sub.Address(), "latest")
		return b.ToInt()
	}
	before := balance()
	r := submit("cap", capDown, signAs(t, a.vault, capDown, founders[0], founders[1], founders[2]))
	cost := new(big.Int).Mul(r.EffectiveGasPrice, new(big.Int).SetUint64(r.GasUsed))
	refund := new(big.Int).Sub(balance(), new(big.Int).Sub(before, cost))
	if refund.Sign() <= 0 {
		t.Fatalf("refund %v of a cost %v", refund, cost)
	}
	values, err := reader.Values(a.ctx, finalized())
	if err != nil || values.Cap != 9_000*usdcUnit || values.DailyCap != 1_800*usdcUnit {
		t.Fatalf("caps %+v %v", values, err)
	}

	// nonces(8): FounderRemovalCancel has its own counter
	removal := eip712.FounderRemoval{Nonce: 1, Founder: founders[2].address}
	submit("founderremoval", removal, signAs(t, a.vault, removal, founders[0], founders[1], newcomer))
	cancel := eip712.FounderRemovalCancel{Nonce: 1, Founder: founders[2].address}
	submit("founderremovalcancel", cancel, signAs(t, a.vault, cancel, founders[0], founders[1]))
	at := finalized()
	for kind, want := range map[uint8]uint64{KindFounderRemovalCancel: 1, KindFounderRemoval: 1, KindCap: 1, KindWhitelist: 0} {
		if got, err := reader.Nonce(a.ctx, kind, at); err != nil || got != want {
			t.Fatalf("nonces(%d) = %d %v, want %d", kind, got, err, want)
		}
	}

	// a Pause signed now with deadline now + 3600
	pause := eip712.Pause{Nonce: 1, Deadline: a.now() + 3600}
	submit("pause", pause, signAs(t, a.vault, pause, newcomer))
	if paused, full, err := reader.Paused(a.ctx, finalized()); err != nil || !paused || full {
		t.Fatalf("paused %v %v %v", paused, full, err)
	}

	// the shared vector's digest from the vault's own hashTypedData, the vault's code put at the vector's domain
	var vectors struct {
		Domain struct {
			ChainID           string         `json:"chainId"`
			VerifyingContract common.Address `json:"verifyingContract"`
		} `json:"domain"`
		Vectors []struct {
			Name    string         `json:"name"`
			Message map[string]any `json:"message"`
			Digest  common.Hash    `json:"digest"`
		} `json:"vectors"`
	}
	data, err := os.ReadFile("../../../testvectors/eip712.json")
	if err == nil {
		err = json.Unmarshal(data, &vectors)
	}
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(vectors.Vectors, func(v struct {
		Name    string         `json:"name"`
		Message map[string]any `json:"message"`
		Digest  common.Hash    `json:"digest"`
	}) bool {
		return v.Name == "claim-kind0-16.1"
	})
	if i < 0 {
		t.Fatal("no vector claim-kind0-16.1")
	}
	v := vectors.Vectors[i]
	field := func(name string) string {
		s, ok := v.Message[name].(string)
		if !ok {
			t.Fatalf("vector field %s", name)
		}
		return s
	}
	number := func(s string) *big.Int {
		n, ok := new(big.Int).SetString(s, 10)
		if !ok {
			t.Fatalf("number %q", s)
		}
		return n
	}
	vector := eip712.Claim{WithdrawalID: number(field("withdrawalId")).Uint64(), Kind: uint8(number(field("kind")).Uint64()),
		To: common.HexToAddress(field("to")), Amount: number(field("amount")),
		CreditsTo: common.HexToHash(field("creditsTo")), Fallback: common.HexToAddress(field("fallback"))}
	var code hexutil.Bytes
	a.do(&code, "eth_getCode", a.vault, "latest")
	a.do(nil, "anvil_setCode", vectors.Domain.VerifyingContract, code)
	a.do(nil, "anvil_setChainId", number(vectors.Domain.ChainID).Uint64())
	var digest hexutil.Bytes
	a.do(&digest, "eth_call", map[string]any{"to": vectors.Domain.VerifyingContract,
		"data": hexutil.Bytes(a.pack(vaultABI, "hashTypedData", eip712.HashStruct(vector)))}, "latest")
	if common.BytesToHash(digest) != v.Digest {
		t.Fatalf("hashTypedData %s, vector %s", digest, v.Digest)
	}
}

// The limits of a pause (pause.go) against what the vault takes: alone, and when it first applies the largest pending
// whitelist over an old one as large, and both pending caps.
func TestPauseGasOnAnvil(t *testing.T) {
	a := startAnvil(t)
	founders := testSigners(t, 3)
	a.deploy(founders)
	sorted := sortSigners(founders)
	for range 3 {
		a.deposit(10) // the gas pool that refunds the pause
	}
	sender := common.BytesToAddress(crypto.Keccak256([]byte("bridge-anvil-pauser")))
	a.impersonate(sender)
	a.impersonate(founders[0].evmWallet)
	a.ok(a.send(founders[0].evmWallet, &a.vault, a.pack(vaultABI, "setSubmitter", sender), nil, 0))

	call := func(method string, m eip712.Message, by ...signer) {
		t.Helper()
		a.ok(a.send(a.dev, &a.vault, a.pack(vaultABI, method, m, sigBytes(signAs(t, a.vault, m, by...))), nil, 0))
	}
	// measure sends a pause with the limit: its estimate, what it used and whether it was applied
	measure := func(limit uint64) (estimate, used uint64, applied bool) {
		t.Helper()
		var snapshot hexutil.Uint64
		a.do(&snapshot, "evm_snapshot")
		p := eip712.Pause{Nonce: 1, Deadline: a.now() + 3600}
		sig := signAs(t, a.vault, p, sorted[0])[0]
		data := a.pack(vaultABI, "pause", p, sig[:])
		var e hexutil.Uint64
		// at a price, so that the refund of the pause is paid and counted
		a.do(&e, "eth_estimateGas", map[string]any{"from": sender, "to": a.vault, "data": hexutil.Bytes(data),
			"gasPrice": (*hexutil.Big)(minGasPrice)})
		r := a.send(sender, &a.vault, data, nil, limit)
		a.do(nil, "evm_revert", snapshot)
		return uint64(e), r.GasUsed, r.Status == types.ReceiptStatusSuccessful
	}

	estimate, used, applied := measure(minPauseGas)
	t.Logf("pause, nothing pending: estimate %d, used %d, minPauseGas %d", estimate, used, minPauseGas)
	if !applied || estimate > minPauseGas {
		t.Errorf("an ordinary pause does not fit minPauseGas: estimate %d, applied %v", estimate, applied)
	}

	list := func(name string) []common.Address {
		out := make([]common.Address, 64)
		for i := range out {
			out[i] = common.BytesToAddress(crypto.Keccak256([]byte(fmt.Sprintf("%s-%d", name, i))))
		}
		slices.SortFunc(out, func(x, y common.Address) int { return bytes.Compare(x[:], y[:]) })
		return out
	}
	// the old whitelist at once, by the founders; then two founders leave, and 30 days later a majority of the signers
	// schedules the new one and a raise of both caps
	call("setWhitelist", eip712.Whitelist{Nonce: 1, Whitelist: list("old")}, founders[0], founders[1])
	for i, f := range sorted[1:] {
		call("requestFounderRemoval", eip712.FounderRemoval{Nonce: uint64(i + 1), Founder: f.address}, f)
	}
	a.warp(30*24*3600 + 1)
	call("setWhitelist", eip712.Whitelist{Nonce: 2, Whitelist: list("new")}, founders[0], founders[1])
	call("setCap", eip712.Cap{Nonce: 1, Cap: big.NewInt(15_000 * usdcUnit), DailyCap: big.NewInt(3_000 * usdcUnit)},
		founders[0], founders[1])
	a.warp(7*24*3600 + 1)

	estimate, used, applied = measure(maxPauseGas)
	t.Logf("pause, matured 64-key whitelist over 64 and both caps: estimate %d, used %d, maxPauseGas %d", estimate, used, maxPauseGas)
	if !applied || estimate > maxPauseGas {
		t.Errorf("the largest pause does not fit maxPauseGas: estimate %d, applied %v", estimate, applied)
	}
	if _, _, applied = measure(minPauseGas); applied {
		t.Error("the largest pause fits minPauseGas: the two limits are not needed")
	}
}

// frame is what of a callTracer frame does not depend on gas.
type frame struct {
	Type  string  `json:"type"`
	From  string  `json:"from"`
	To    string  `json:"to"`
	Input string  `json:"input"`
	Error string  `json:"error,omitempty"`
	Calls []frame `json:"calls,omitempty"`
}

// The answers of debug_traceTransaction for a claim that did not go straight to the vault (testdata/trace): through a
// contract, the vault's code delegatecalled by another contract, and a call whose parent reverted.
func TestClaimTraceOnAnvil(t *testing.T) {
	a := startAnvil(t)
	founders := testSigners(t, 3)
	a.deploy(founders)
	a.deposit(500)

	project := t.TempDir()
	source, err := os.ReadFile("testdata/trace/Wrapper.sol")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(project, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"src/Wrapper.sol": source,
		"foundry.toml":    []byte("[profile.default]\nsolc = \"0.8.28\"\nevm_version = \"cancun\"\n"),
	} {
		if err := os.WriteFile(filepath.Join(project, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("forge", "build", "--root", project).CombinedOutput(); err != nil {
		t.Fatalf("forge build: %v\n%s", err, out)
	}
	built := filepath.Join(project, "out")
	wrapperABI, wrapper := a.deployArtifact(built, filepath.Join(built, "Wrapper.sol/Wrapper.json"))

	// the decoy: a second vault of the same founders, with a deposit, so that the delegatecalled code finds signers
	// and funds in its storage (the code pays in the first vault's token, its own immutable); its code is then the
	// wrapper's
	vault, usdc := a.vault, a.usdc
	a.deploy(founders)
	a.deposit(500)
	decoy := a.vault
	a.vault, a.usdc = vault, usdc
	a.mintUsdc(decoy, 100)
	var code hexutil.Bytes
	a.do(&code, "eth_getCode", wrapper, "latest")
	a.do(nil, "anvil_setCode", decoy, code)

	to := common.HexToAddress("0x0000000000000000000000000000000000000b0b")
	claimData := func(id uint64, verifying common.Address) []byte {
		c := eip712.Claim{WithdrawalID: id, To: to, Amount: big.NewInt(100 * usdcUnit)}
		tuple := claimTuple{c.WithdrawalID, c.Kind, c.To, c.Amount, c.CreditsTo, c.Fallback}
		return a.pack(vaultABI, "claim", tuple, sigBytes(signAs(t, verifying, c, founders[0], founders[1])))
	}
	cases := []struct {
		name string
		at   common.Address
		data []byte
	}{
		{"wrapper", wrapper, a.pack(wrapperABI, "forward", vault, claimData(1, vault))},
		{"delegatecall", decoy, a.pack(wrapperABI, "decoy", vault, claimData(2, decoy))},
		{"reverted", wrapper, a.pack(wrapperABI, "swallow", vault, claimData(3, vault))},
	}
	for _, c := range cases {
		r := a.send(a.dev, &c.at, c.data, nil, 2_000_000)
		if r.Status != types.ReceiptStatusSuccessful {
			var failed json.RawMessage
			a.do(&failed, "debug_traceTransaction", r.TxHash, map[string]any{"tracer": "callTracer"})
			t.Fatalf("%s failed: %s", c.name, failed)
		}
		var trace json.RawMessage
		a.do(&trace, "debug_traceTransaction", r.TxHash, map[string]any{"tracer": "callTracer"})
		path := filepath.Join("testdata/trace", c.name+".json")
		if os.Getenv("TRACE_UPDATE") == "1" {
			var indented bytes.Buffer
			if err := json.Indent(&indented, trace, "", "  "); err != nil {
				t.Fatal(err)
			}
			indented.WriteByte('\n')
			if err := os.WriteFile(path, indented.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		kept, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var got, want frame
		if err := errors.Join(json.Unmarshal(trace, &got), json.Unmarshal(kept, &want)); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: trace differs from %s:\n%s", c.name, path, trace)
		}
	}
	// only the claim through the wrapper took funds of the vault
	if got := a.balanceOf(vault); got != 400*usdcUnit {
		t.Errorf("the vault holds %d", got)
	}
	reader := NewVaultReader(func() *Multi {
		m, err := NewMulti(a.sources())
		if err != nil {
			t.Fatal(err)
		}
		return m
	}(), vault)
	a.mine(3)
	for id, want := range map[uint64]bool{1: true, 2: false, 3: false} {
		var head hexutil.Uint64
		a.do(&head, "eth_blockNumber")
		if got, err := reader.Claimed(a.ctx, id, uint64(head)-2); err != nil || got != want {
			t.Errorf("claimed(%d) = %v %v, want %v", id, got, err, want)
		}
	}
}
