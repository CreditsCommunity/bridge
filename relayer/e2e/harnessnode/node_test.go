//go:build e2enode

// The relayer's own Credits client against the harness node on a real executor (plan Task 38). It starts server.py,
// deploys wave 1 with ../deploy10.py and reads and writes through internal/credits:
//
//	HARNESS_JAR=... HARNESS_JDK=... CREDITS_NODE=... go test -tags e2enode -v ./e2e/harnessnode
package harnessnode_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

type signer struct{ key ed25519.PrivateKey }

func (s signer) Public() [32]byte     { return [32]byte(s.key[32:]) }
func (s signer) Sign(m []byte) []byte { return ed25519.Sign(s.key, m) }

const cs = units.CS(1_000_000)

// USDC of the test variant: any address
const usdc = "0x5fbdb2315678afecb367f032d93f642f64180aa3"

// startNode runs server.py with wallet funded and returns its address.
func startNode(t *testing.T, wallet [32]byte) string {
	t.Helper()
	jar, jdk := os.Getenv("HARNESS_JAR"), os.Getenv("HARNESS_JDK")
	if jar == "" || jdk == "" {
		t.Fatal("set HARNESS_JAR and HARNESS_JDK")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	cmd := exec.Command("python3", "server.py", "--port", strconv.Itoa(port), "--jar", "community="+jar, "--jdk", jdk,
		"--block-ms", "300", "--fund", base58.Encode(wallet[:])+"=1000000", "--work", t.TempDir())
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM) // it stops its executor
		_ = cmd.Wait()
	})
	ready := make(chan bool, 1)
	go func() {
		lines := bufio.NewScanner(out)
		for lines.Scan() {
			t.Log(lines.Text())
			if strings.Contains(lines.Text(), "listening on") {
				ready <- true
				break
			}
		}
		for lines.Scan() {
			fmt.Fprintln(os.Stderr, lines.Text()) // why a call failed; not t.Log, which may not outlive the test
		}
		close(ready)
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("the harness node exited")
		}
	case <-time.After(2 * time.Minute):
		t.Fatal("the harness node did not start")
	}
	return "127.0.0.1:" + strconv.Itoa(port)
}

func deployWave1(t *testing.T, addr string, key signer) (registry, bonds [32]byte) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "deployer.key")
	if err := os.WriteFile(file, []byte(base58.Encode(key.key)), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	cmd := exec.Command("python3", "../deploy10.py", "wave1", "--api", addr, "--deployer-key", file,
		"--consts", "USDC_TOKEN="+usdc)
	cmd.Stdout, cmd.Stderr = &stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("deploy10.py: %v", err)
	}
	var out map[string]string
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("deploy10.py printed %q: %v", stdout.String(), err)
	}
	address := func(name string) (a [32]byte) {
		b, err := base58.Decode(out[name])
		if err != nil || len(b) != 32 {
			t.Fatalf("address of %s: %q", name, out[name])
		}
		return [32]byte(b)
	}
	return address("Registry"), address("Bonds")
}

func TestRelayerClientAgainstHarnessNode(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	key := signer{ed25519.NewKeyFromSeed(bytes.Repeat([]byte{11}, 32))}
	donee := signer{ed25519.NewKeyFromSeed(bytes.Repeat([]byte{12}, 32))}.Public()
	wallet := key.Public()
	addr := startNode(t, wallet)
	registry, bonds := deployWave1(t, addr, key)
	node := credits.Dial(addr, 2*time.Minute)

	// reading the chain
	sync, err := node.Sync(ctx)
	if err != nil || sync.LastBlock < 200 || sync.CurrRound != sync.LastBlock+1 {
		t.Fatalf("Sync: %+v, %v", sync, err)
	}
	list, err := node.Blocks(ctx, sync.LastBlock, 100)
	if err != nil || len(list) != 100 {
		t.Fatalf("Blocks: %d, %v", len(list), err)
	}
	for i, b := range list {
		if b.Seq != sync.LastBlock-int64(i) || i > 0 && !bytes.Equal(list[i-1].PrevHash, b.Hash) {
			t.Fatalf("block %d at %d of the list from %d", b.Seq, i, sync.LastBlock)
		}
	}
	one, err := node.Block(ctx, sync.LastBlock)
	if err != nil || !bytes.Equal(one.Hash, list[0].Hash) || len(one.RealTrustedWallets()) == 0 {
		t.Fatalf("Block: %+v, %v", one, err)
	}

	// the block watch: the first update marks the head uncertain, later ones may sign above it
	st, err := store.Open(filepath.Join(t.TempDir(), "state", "relayer.db"),
		store.Identity{ChainID: 31337, Vault: common.HexToAddress("0x01"), Registry: registry, NodeWallet: wallet})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	watch := credits.NewWatch(node, st, 2, 10, time.Now)
	first, err := watch.Update(ctx)
	if err != nil || !first.Synced || first.SafeToSign(first.Head-2) {
		t.Fatalf("first Update: %+v, %v", first, err)
	}
	// updated more often than every 10 blocks, nothing else is uncertain and after 10 blocks it may sign
	health := first
	for deadline := time.Now().Add(time.Minute); !health.SafeToSign(health.Head - 2); {
		if time.Now().After(deadline) {
			t.Fatalf("never safe to sign: %+v", health)
		}
		time.Sleep(500 * time.Millisecond)
		if health, err = watch.Update(ctx); err != nil || !health.Synced || health.LastUncertain != first.Head {
			t.Fatalf("Update: %+v (first %d), %v", health, first.Head, err)
		}
	}

	send := func(build func(inner uint64) (*api.Transaction, error)) credits.SendResult {
		t.Helper()
		res, err := node.Send(ctx, key, build)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	balance := func() units.CS {
		t.Helper()
		b, err := node.Balance(ctx, wallet)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	read := func(method string, params ...*general.Variant) string {
		t.Helper()
		v, err := node.Read(ctx, wallet, bonds, method, params...)
		if err != nil || v.VString == nil {
			t.Fatalf("Read %s: %v, %v", method, v, err)
		}
		return *v.VString
	}
	maxFee := credits.EncodeMaxFee(0.1)

	// a payable and an executed call with an emitted transfer: the bond deposit and back
	before := balance()
	paid := send(func(inner uint64) (*api.Transaction, error) {
		return credits.NewTextTransfer(key, inner, bonds, 1000*cs, []byte("bond"), maxFee, time.Now())
	})
	if paid.Code != 0 || paid.FeeCS <= 0 {
		t.Fatalf("payable: %+v", paid)
	}
	me := credits.VString(base58.Encode(wallet[:]))
	// the plain getter
	if got := read("getBondDeposit", me); !strings.HasPrefix(got, "1000") {
		t.Fatalf("getBondDeposit %q", got)
	}
	back := send(func(inner uint64) (*api.Transaction, error) {
		return credits.NewCall(key, inner, bonds, "withdrawBondDeposit", nil, maxFee, time.Now())
	})
	if back.Code != 0 || back.FeeCS <= paid.FeeCS/2 {
		t.Fatalf("withdrawBondDeposit: %+v", back)
	}
	if got := read("getBondDeposit", me); got != "" {
		t.Fatalf("getBondDeposit after the withdrawal %q", got)
	}
	if spent := before - balance(); spent <= 0 || spent > cs {
		t.Fatalf("the deposit came back but %s CS are missing", spent)
	}

	// a timed getter both ways (Decision 31)
	if _, err := node.Read(ctx, wallet, bonds, "getTime"); !errors.Is(err, credits.ErrGetterFailed) ||
		!strings.HasSuffix(err.Error(), "Credits Node error: Failure: ") {
		t.Fatalf("plain getTime: %v", err)
	}
	v, res, err := node.ReadSigned(ctx, key, bonds, "getTime", maxFee)
	if err != nil || max(v.GetVLong(), v.GetVLongBox()) < time.Now().Add(-time.Minute).UnixMilli() || res.FeeCS <= 0 {
		t.Fatalf("signed getTime: %v, %+v, %v", v, res, err)
	}

	// a call that throws, as the node answers it
	bad := []*general.Variant{credits.VString("NoSuchType"), credits.VString(""), credits.VString(""), credits.VString("")}
	failed := send(func(inner uint64) (*api.Transaction, error) {
		return credits.NewCall(key, inner, bonds, "relay", bad, maxFee, time.Now())
	})
	if failed.Code != 1 || failed.Message != "call to contract failed" {
		t.Fatalf("relay of a bad type: %+v", failed)
	}

	txs, err := node.ContractTxs(ctx, bonds, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var methods []string
	for _, tx := range txs {
		if tx.Method != "" {
			methods = append(methods, tx.Method)
			if tx.Source != wallet || tx.FeeCS <= 0 || tx.TimeMs <= 0 {
				t.Errorf("%s: %+v", tx.Method, tx)
			}
		}
	}
	if !slices.Equal(methods, []string{"relay", "getTime", "withdrawBondDeposit"}) {
		t.Errorf("methods %v", methods)
	}
	if i := slices.IndexFunc(txs, func(t credits.ContractTx) bool { return t.Method == "relay" }); i < 0 ||
		len(txs[i].Params) != 4 || txs[i].Params[0].GetVString() != "NoSuchType" {
		t.Errorf("parameters of relay: %+v", txs)
	}

	// what the relayer dates records from: each row's kind, outcome and the block of its new state (Decision 8)
	states := map[credits.TxID]credits.ContractTx{}
	row := func(what string, match func(credits.ContractTx) bool) credits.ContractTx {
		t.Helper()
		i := slices.IndexFunc(txs, match)
		if i < 0 {
			t.Fatalf("no row: %s in %+v", what, txs)
		}
		return txs[i]
	}
	for _, tx := range txs {
		if tx.Kind == credits.KindState {
			states[tx.StartTx] = tx
		}
		if tx.Malformed {
			t.Errorf("malformed row %+v", tx)
		}
	}
	outcome := func(tx credits.ContractTx, want credits.TxState) {
		t.Helper()
		st, ok := states[tx.ID]
		if !ok || tx.State != want || tx.StateTx != st.ID || st.Success != (want == credits.StateSuccess) ||
			tx.StateTx.Seq <= tx.ID.Seq {
			t.Errorf("row %+v: state row %v %+v", tx, ok, st)
		}
	}
	call := func(method string) credits.ContractTx {
		return row(method, func(t credits.ContractTx) bool { return t.Kind == credits.KindCall && t.Method == method })
	}
	deployed := row("deploy", func(t credits.ContractTx) bool { return t.Kind == credits.KindDeploy })
	outcome(deployed, credits.StateSuccess)
	withdraw := call("withdrawBondDeposit")
	outcome(withdraw, credits.StateSuccess)
	if !withdraw.Succeeded() || withdraw.StateTx != back.StateID || back.StateID == (credits.TxID{}) {
		t.Errorf("withdrawBondDeposit: row %+v, sent %+v", withdraw, back)
	}
	relay := call("relay")
	outcome(relay, credits.StateFailed)
	if relay.Succeeded() || failed.StateID != (credits.TxID{}) {
		t.Errorf("relay: row %+v, sent %+v", relay, failed)
	}
	payment := row("payment", func(t credits.ContractTx) bool { return t.Kind == credits.KindTransfer && t.Target == bonds })
	outcome(payment, credits.StateSuccess)
	if payment.Source != wallet || payment.Amount.Integral != 1000 || payment.Amount.Fraction != 0 ||
		string(payment.UserFields) != "bond" || payment.StateTx != paid.StateID {
		t.Errorf("payment: %+v, sent %+v", payment, paid)
	}
	returned := row("returned deposit", func(t credits.ContractTx) bool {
		return t.Kind == credits.KindTransfer && t.Source == bonds
	})
	if returned.Target != wallet || returned.Amount.Integral != 1000 || returned.ID.Seq != withdraw.StateTx.Seq {
		t.Errorf("returned deposit: %+v", returned)
	}
	// pages as the node's: newest first from the offset
	page, err := node.ContractTxs(ctx, bonds, 2, 3)
	if err != nil || len(page) != 3 || page[0].ID != txs[2].ID || page[2].ID != txs[4].ID {
		t.Errorf("page: %+v, %v", page, err)
	}

	// a one-year delegation, read back with its coefficient
	year := uint64(time.Now().Unix()) + 365*86_400
	if d := send(func(inner uint64) (*api.Transaction, error) {
		return credits.NewDelegation(key, inner, donee, 300_000*cs, year, maxFee, time.Now())
	}); d.Code != 0 {
		t.Fatalf("delegation: %+v", d)
	}
	ds, err := node.Delegations(ctx, donee)
	if err != nil || len(ds) != 1 || ds[0].From != wallet || ds[0].Sum != 300_000*cs || ds[0].Coeff != 4 ||
		ds[0].ValidUntil != int64(year) || ds[0].FromTime <= 0 {
		t.Fatalf("Delegations: %+v, %v", ds, err)
	}
}
